// Package services — JWT 令牌服务
package services

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// JWTService JWT 签发与验证
type JWTService struct {
	key []byte
}

func NewJWTService(key string) *JWTService {
	return &JWTService{key: []byte(key)}
}

// Claims 自定义 JWT Payload
type Claims struct {
	AdminID  int    `json:"admin_id"`
	Username string `json:"username"`
	MFA      bool   `json:"mfa"` // 是否已通过 MFA 验证
	jwt.RegisteredClaims
}

// GenerateToken 签发 token
func (s *JWTService) GenerateToken(adminID int, username string, mfa bool) (string, error) {
	claims := &Claims{
		AdminID:  adminID,
		Username: username,
		MFA:      mfa,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(24 * time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.key)
}

// ParseToken 解析 token
func (s *JWTService) ParseToken(tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return s.key, nil
	})
	if err != nil {
		return nil, err
	}
	if claims, ok := token.Claims.(*Claims); ok && token.Valid {
		return claims, nil
	}
	return nil, errors.New("invalid token")
}
