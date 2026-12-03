// Package console 控制中心: 多租户商业后台 + 调度中心 + 内部节点接口。
package console

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"gameshield/internal/store"
)

// AuthService 管理员认证 (HMAC 会话令牌)。
type AuthService struct {
	st     *store.Store
	ttl    time.Duration
	mu     sync.RWMutex
	tokens map[string]tokenInfo // token -> 会话信息
}

// tokenInfo 会话记录。
type tokenInfo struct {
	username string
	exp      time.Time
}

// NewAuthService 创建认证服务。
func NewAuthService(st *store.Store, ttl time.Duration) *AuthService {
	return &AuthService{st: st, ttl: ttl, tokens: map[string]tokenInfo{}}
}

// EnsureAdmin 启动时确保管理员存在 (默认 admin / admin@2026)。
func (a *AuthService) EnsureAdmin(ctx context.Context) error {
	var count int
	if err := a.st.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM admin_users`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	password := osGetenvDefault("ADMIN_PASSWORD", "admin@2026")
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = a.st.DB().ExecContext(ctx,
		`INSERT INTO admin_users (username, password_hash) VALUES ('admin', ?)
		 ON DUPLICATE KEY UPDATE password_hash = password_hash`, string(hash))
	return err
}

// Login 校验用户名密码, 签发会话令牌。
func (a *AuthService) Login(ctx context.Context, username, password string) (string, error) {
	var hash string
	err := a.st.DB().QueryRowContext(ctx,
		`SELECT password_hash FROM admin_users WHERE username=?`, username).Scan(&hash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrUnauthorized // 用户不存在与密码错误返回一致, 防枚举
		}
		return "", err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return "", ErrUnauthorized
	}
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)
	a.mu.Lock()
	a.tokens[token] = tokenInfo{username: username, exp: time.Now().Add(a.ttl)}
	a.mu.Unlock()
	_, _ = a.st.DB().ExecContext(ctx,
		`UPDATE admin_users SET last_login_at=NOW() WHERE username=?`, username)
	return token, nil
}

// Validate 校验令牌。
func (a *AuthService) Validate(token string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	t, ok := a.tokens[token]
	return ok && time.Now().Before(t.exp)
}

// Username 由令牌反查用户名, 供改密等需要知道「我是谁」的接口使用。
func (a *AuthService) Username(token string) (string, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	t, ok := a.tokens[token]
	if !ok || time.Now().After(t.exp) {
		return "", false
	}
	return t.username, true
}

// ChangePassword 校验旧密码后更新为新密码。
// keepToken 之外的该用户会话全部失效 (改密后其他设备应重新登录), 保留当前会话避免自己掉线。
func (a *AuthService) ChangePassword(ctx context.Context, username, oldPwd, newPwd, keepToken string) error {
	var hash string
	err := a.st.DB().QueryRowContext(ctx,
		`SELECT password_hash FROM admin_users WHERE username=?`, username).Scan(&hash)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUnauthorized
		}
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(oldPwd)) != nil {
		return ErrWrongPassword
	}
	if oldPwd == newPwd {
		return ErrSamePassword
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(newPwd), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if _, err := a.st.DB().ExecContext(ctx,
		`UPDATE admin_users SET password_hash=? WHERE username=?`, string(newHash), username); err != nil {
		return err
	}
	// 吊销同用户的其他会话
	a.mu.Lock()
	for tok, info := range a.tokens {
		if info.username == username && tok != keepToken {
			delete(a.tokens, tok)
		}
	}
	a.mu.Unlock()
	return nil
}

// GC 清理过期令牌。
func (a *AuthService) GC() {
	tick := time.NewTicker(time.Hour)
	for range tick.C {
		now := time.Now()
		a.mu.Lock()
		for t, info := range a.tokens {
			if now.After(info.exp) {
				delete(a.tokens, t)
			}
		}
		a.mu.Unlock()
	}
}

func osGetenvDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// EnsureAdmin 供 main 调用: 启动时确保管理员账号存在。
func (s *Server) EnsureAdmin(ctx context.Context) error {
	return s.auth.EnsureAdmin(ctx)
}

// bearerToken 取请求里的原始令牌。
func bearerToken(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// handleMe GET /api/auth/me — 当前登录账号信息。
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	username, ok := s.auth.Username(bearerToken(r))
	if !ok {
		writeErr(w, http.StatusUnauthorized, ErrUnauthorized)
		return
	}
	resp := map[string]any{"username": username}
	var lastLogin sql.NullString
	var created sql.NullString
	if err := s.st.DB().QueryRowContext(r.Context(),
		`SELECT DATE_FORMAT(last_login_at,'%Y-%m-%d %H:%i:%s'),
		        DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s')
		 FROM admin_users WHERE username=?`, username).Scan(&lastLogin, &created); err == nil {
		resp["last_login_at"] = lastLogin.String
		resp["created_at"] = created.String
	}
	writeOK(w, resp)
}

// handleChangePassword POST /api/auth/password — 修改当前账号密码。
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	username, ok := s.auth.Username(token)
	if !ok {
		writeErr(w, http.StatusUnauthorized, ErrUnauthorized)
		return
	}
	var req struct {
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := readBody(r, &req); err != nil || req.OldPassword == "" || req.NewPassword == "" {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	if msg := checkPasswordStrength(req.NewPassword); msg != "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": msg})
		return
	}
	switch err := s.auth.ChangePassword(r.Context(), username, req.OldPassword, req.NewPassword, token); {
	case err == nil:
		writeOK(w, map[string]string{"message": "密码已修改，其他设备已强制下线"})
	case errors.Is(err, ErrUnauthorized), errors.Is(err, ErrWrongPassword), errors.Is(err, ErrSamePassword):
		writeErr(w, http.StatusUnprocessableEntity, err)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
}

// checkPasswordStrength 返回空串表示通过。
// 规则: 8~64 位, 且至少包含字母与数字两类字符。
func checkPasswordStrength(p string) string {
	if len(p) < 8 {
		return "新密码至少 8 位"
	}
	if len(p) > 64 {
		return "新密码最长 64 位"
	}
	var hasLetter, hasDigit bool
	for _, c := range p {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			hasLetter = true
		case c >= '0' && c <= '9':
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return "新密码需同时包含字母和数字"
	}
	return ""
}
