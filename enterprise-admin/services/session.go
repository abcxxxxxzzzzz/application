// Package services — 会话缓存服务
// 将 JWT token 存入 Redis，支持主动踢出 / 单点登录控制
package services

import (
	"fmt"
	"time"

	"enterprise-admin/dao/redis"
)

const sessionPrefix = "session:"

// SessionService 会话管理
type SessionService struct{}

// Set 存储会话（adminID → token），过期 24h
func (SessionService) Set(adminID int, token string) error {
	key := fmt.Sprintf("%s%d", sessionPrefix, adminID)
	return redis.Set(key, token, 86400)
}

// Get 获取会话 token
func (SessionService) Get(adminID int) (string, error) {
	return redis.Get(fmt.Sprintf("%s%d", sessionPrefix, adminID))
}

// Del 删除会话（登出）
func (SessionService) Del(adminID int) error {
	return redis.Del(fmt.Sprintf("%s%d", sessionPrefix, adminID))
}

// Exists 检查会话是否存在
func (SessionService) Exists(adminID int) (bool, error) {
	return redis.Exists(fmt.Sprintf("%s%d", sessionPrefix, adminID))
}

// SetMFAVerified 标记当前会话已通过 MFA
func (SessionService) SetMFAVerified(adminID int) error {
	return redis.Set(fmt.Sprintf("mfa:%d", adminID), "1", 3600) // 1h 有效
}

// IsMFAVerified 检查是否已通过 MFA
func (SessionService) IsMFAVerified(adminID int) (bool, error) {
	return redis.Exists(fmt.Sprintf("mfa:%d", adminID))
}

// ClearMFAVerified 清除 MFA 标记
func (SessionService) ClearMFAVerified(adminID int) error {
	return redis.Del(fmt.Sprintf("mfa:%d", adminID))
}

// SetLoginAttempt 登录尝试次数限制（防暴力破解）
func (SessionService) SetLoginAttempt(ip string) error {
	key := fmt.Sprintf("login_attempt:%s", ip)
	val, err := redis.Get(key)
	count := 1
	if err == nil {
		fmt.Sscanf(val, "%d", &count)
		count++
	}
	return redis.Set(key, fmt.Sprintf("%d", count), 900) // 15分钟窗口
}

// GetLoginAttempt 获取尝试次数
func (SessionService) GetLoginAttempt(ip string) int {
	val, err := redis.Get(fmt.Sprintf("login_attempt:%s", ip))
	if err != nil {
		return 0
	}
	var count int
	fmt.Sscanf(val, "%d", &count)
	return count
}

// _ 防止 time 未使用
var _ = time.Now
