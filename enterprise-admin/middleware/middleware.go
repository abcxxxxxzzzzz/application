// Package middleware — 请求日志 + JWT鉴权 + MFA验证
package middleware

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"time"

	"enterprise-admin/dao/db"
	"enterprise-admin/models"
	"enterprise-admin/services"

	"github.com/gin-gonic/gin"
)

// responseWriter 包装 gin.ResponseWriter 以捕获响应体
type responseWriter struct {
	gin.ResponseWriter
	body *bytes.Buffer
}

func (w responseWriter) Write(b []byte) (int, error) {
	w.body.Write(b)
	return w.ResponseWriter.Write(b)
}

// RequestLogger 记录每个接口请求到 MySQL
func RequestLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		// 跳过静态资源
		if strings.HasPrefix(path, "/static/") || path == "/favicon.ico" {
			c.Next()
			return
		}

		start := time.Now()

		// 读取请求参数
		var params string
		if c.Request.Method == "POST" || c.Request.Method == "PUT" || c.Request.Method == "DELETE" {
			bodyBytes, _ := io.ReadAll(c.Request.Body)
			c.Request.Body = io.NopCloser(bytes.NewBuffer(bodyBytes))
			params = string(bodyBytes)
			if len(params) > 2000 {
				params = params[:2000] + "..."
			}
		} else {
			params = c.Request.URL.RawQuery
		}

		// 包装 response writer
		rw := &responseWriter{ResponseWriter: c.Writer, body: &bytes.Buffer{}}
		c.Writer = rw

		c.Next()

		duration := time.Since(start).Milliseconds()
		statusCode := c.Writer.Status()

		// 异步写入日志
		go func() {
			log := &models.RequestLog{
				Method:     c.Request.Method,
				Path:       path,
				StatusCode: statusCode,
				IP:         c.ClientIP(),
				UserAgent:  c.Request.UserAgent(),
				Duration:   int(duration),
				Params:     params,
			}
			db.LogDAOInst.Create(log)
		}()
	}
}

// AuthRequired JWT 鉴权中间件
func AuthRequired(jwtSvc *services.JWTService) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		// 白名单：登录相关页面和API
		whitelist := []string{"/login", "/api/login", "/api/mfa/verify", "/api/mfa/setup", "/"}
		for _, w := range whitelist {
			if path == w {
				c.Next()
				return
			}
		}

		// 读取 token（Cookie 优先，其次 Header）
		token, _ := c.Cookie("token")
		if token == "" {
			auth := c.GetHeader("Authorization")
			if strings.HasPrefix(auth, "Bearer ") {
				token = auth[7:]
			}
		}

		if token == "" {
			handleUnauthorized(c, path)
			return
		}

		claims, err := jwtSvc.ParseToken(token)
		if err != nil {
			handleUnauthorized(c, path)
			return
		}

		// 注入用户信息
		c.Set("admin_id", claims.AdminID)
		c.Set("username", claims.Username)
		c.Set("mfa_verified", claims.MFA)
		c.Next()
	}
}

// MFARequired MFA 二次验证中间件
// 如果用户开启了 MFA 但 token 中 mfa=false，则拦截（登录后需先验证 MFA）
func MFARequired() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.Request.URL.Path
		// 白名单
		whitelist := []string{"/login", "/api/login", "/api/mfa/verify", "/api/mfa/setup", "/api/logout", "/"}
		for _, w := range whitelist {
			if path == w {
				c.Next()
				return
			}
		}

		adminID, exists := c.Get("admin_id")
		if !exists {
			c.Next()
			return
		}

		// 查询用户是否开启了 MFA
		admin, err := db.AdminDAOInst.FindByID(adminID.(int))
		if err != nil || admin.MFAEnabled == 0 {
			// 未开启 MFA，直接放行
			c.Next()
			return
		}

		// 已开启 MFA，检查 token 中是否标记已验证
		mfaVerified, _ := c.Get("mfa_verified")
		if verified, ok := mfaVerified.(bool); ok && verified {
			c.Next()
			return
		}

		// 需要验证 MFA
		if strings.HasPrefix(path, "/api/") {
			c.JSON(http.StatusOK, gin.H{"code": 403, "msg": "请先完成MFA二次验证", "require_mfa": true})
		} else {
			c.HTML(http.StatusOK, "mfa.html", gin.H{})
		}
		c.Abort()
	}
}

// handleUnauthorized 统一处理未授权
func handleUnauthorized(c *gin.Context, path string) {
	if strings.HasPrefix(path, "/api/") {
		c.JSON(http.StatusOK, gin.H{"code": 401, "msg": "未登录或登录已过期"})
	} else {
		c.Redirect(http.StatusFound, "/login")
	}
	c.Abort()
}
