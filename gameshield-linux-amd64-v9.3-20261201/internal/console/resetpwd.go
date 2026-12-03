package console

// 离线改密: 给 `console -reset-password` 用, 不依赖 HTTP 服务。

import (
	"context"
	"database/sql"
	"errors"

	"golang.org/x/crypto/bcrypt"

	"gameshield/internal/store"
)

// CheckPasswordStrength 返回空串表示通过。
// 规则: 8~64 位, 且至少包含字母与数字两类字符。
func CheckPasswordStrength(p string) string { return checkPasswordStrength(p) }

// ReadPassword 交互式读取密码 (不回显)。供 cmd/console 离线改密使用。
func ReadPassword() (string, error) { return termReadPassword() }

// ResetPassword 直接改写指定管理员的密码哈希 (需管理员已存在)。
func ResetPassword(ctx context.Context, st *store.Store, username, newPwd string) error {
	if msg := checkPasswordStrength(newPwd); msg != "" {
		return errors.New(msg)
	}
	var exists string
	err := st.DB().QueryRowContext(ctx,
		`SELECT username FROM admin_users WHERE username=?`, username).Scan(&exists)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("账号不存在: " + username)
		}
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPwd), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = st.DB().ExecContext(ctx,
		`UPDATE admin_users SET password_hash=? WHERE username=?`, string(hash), username)
	return err
}
