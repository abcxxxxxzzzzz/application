// Package services — MFA (TOTP) 二次认证服务
package services

import (
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// MFAService TOTP 二次认证
type MFAService struct {
	issuer string // 显示在 Authenticator App 中的发行方名称
}

func NewMFAService(issuer string) *MFAService {
	return &MFAService{issuer: issuer}
}

// GenerateSecret 生成新的 TOTP 密钥
// 返回 (secret, otpauthURL, error)
// otpauthURL 可用于生成二维码
func (s *MFAService) GenerateSecret(username string) (string, string, error) {
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      s.issuer,
		AccountName: username,
		Algorithm:   otp.AlgorithmSHA1,
		Digits:      otp.DigitsSix,
		Period:      30,
	})
	if err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

// ValidateCode 验证 TOTP 验证码
func (s *MFAService) ValidateCode(code, secret string) bool {
	return totp.Validate(code, secret)
}
