// Package protocol 实现游戏盾私有协议:
//   - 32字节动态握手头: Magic(4B) + Timestamp(8B) + Nonce(8B) + HMAC-SHA256(12B)
//   - ServiceID 业务帧 (TCP 多路复用流内)
//   - Nonce 防重放缓存
package protocol

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// HandshakeLen 32字节握手头总长。
const HandshakeLen = 32

// Magic 协议魔数 "GSHD" (GameSHielD)。
var Magic = [4]byte{'G', 'S', 'H', 'D'}

var (
	ErrBadMagic     = errors.New("protocol: bad magic")
	ErrBadSignature = errors.New("protocol: bad signature")
	ErrReplay       = errors.New("protocol: replay detected")
	ErrExpired      = errors.New("protocol: timestamp expired")
)

// BuildHandshake 生成 32 字节握手头。
// 签名输入: Magic + Timestamp + Nonce, 以 appSecret 为 HMAC key。
func BuildHandshake(appKey, appSecret string, ts int64, nonce uint64) []byte {
	buf := make([]byte, HandshakeLen)
	copy(buf[0:4], Magic[:])
	binary.BigEndian.PutUint64(buf[4:12], uint64(ts))
	binary.BigEndian.PutUint64(buf[12:20], nonce)
	mac := hmac.New(sha256.New, []byte(appSecret))
	mac.Write(buf[0:20])
	copy(buf[20:32], mac.Sum(nil)[:12])
	return buf
}

// VerifyHandshake 遍历候选密钥表校验握手头 (密钥表由控制中心下发的活跃 AppKey/Secret 组成),
// 返回匹配的 appKey。租户规模在数千以内时逐个 HMAC 校验的开销可忽略。
func VerifyHandshake(buf []byte, secrets map[string]string) (string, error) {
	if len(buf) < HandshakeLen {
		return "", ErrBadMagic
	}
	if string(buf[0:4]) != string(Magic[:]) {
		return "", ErrBadMagic
	}
	var expect [12]byte
	for appKey, secret := range secrets {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(buf[0:20])
		copy(expect[:], mac.Sum(nil))
		if hmac.Equal(expect[:], buf[20:32]) {
			return appKey, nil
		}
	}
	return "", ErrBadSignature
}

// Timestamp 返回握手头内的时间戳。
func Timestamp(buf []byte) int64 {
	if len(buf) < 20 {
		return 0
	}
	return int64(binary.BigEndian.Uint64(buf[4:12]))
}

// Nonce 返回握手头内的 Nonce。
func Nonce(buf []byte) uint64 {
	if len(buf) < 20 {
		return 0
	}
	return binary.BigEndian.Uint64(buf[12:20])
}

// ValidateTimestamp 检查时间戳是否在窗口内。
func ValidateTimestamp(buf []byte, window time.Duration) error {
	delta := time.Since(time.Unix(Timestamp(buf), 0))
	if delta > window || delta < -window {
		return ErrExpired
	}
	return nil
}

// ---------------------------------------------------------------------
// Nonce 防重放缓存
// ---------------------------------------------------------------------

// ReplayCache 记录窗口期内出现过的 Nonce, 重复即重放。
type ReplayCache struct {
	mu     sync.Mutex
	window time.Duration
	seen   map[uint64]time.Time
	lastGC time.Time
}

// NewReplayCache 创建缓存, window 为时间窗。
func NewReplayCache(windowSec int64) *ReplayCache {
	return &ReplayCache{
		window: time.Duration(windowSec) * time.Second,
		seen:   make(map[uint64]time.Time),
		lastGC: time.Now(),
	}
}

// Check 返回 true 表示首次出现; false 表示重放。
func (c *ReplayCache) Check(nonce uint64) bool {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Sub(c.lastGC) > c.window {
		for k, t := range c.seen {
			if now.Sub(t) > c.window {
				delete(c.seen, k)
			}
		}
		c.lastGC = now
	}
	if t, ok := c.seen[nonce]; ok && now.Sub(t) <= c.window {
		return false
	}
	c.seen[nonce] = now
	return true
}

// ---------------------------------------------------------------------
// ServiceID 业务帧 (smux 流内首帧, 标识业务类型: login/trade/chat/battle...)
// ---------------------------------------------------------------------

// WriteFrame 将 ServiceID 帧写入流。
func WriteFrame(w io.Writer, serviceID string) error {
	if len(serviceID) == 0 || len(serviceID) > 255 {
		return fmt.Errorf("protocol: invalid service id %q", serviceID)
	}
	head := []byte{1, byte(len(serviceID))}
	if _, err := w.Write(head); err != nil {
		return err
	}
	_, err := io.WriteString(w, serviceID)
	return err
}

// ReadFrame 从流读取 ServiceID 帧。
func ReadFrame(r io.Reader) (string, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(r, head); err != nil {
		return "", err
	}
	if head[0] != 1 {
		return "", fmt.Errorf("protocol: unsupported frame version %d", head[0])
	}
	id := make([]byte, head[1])
	if _, err := io.ReadFull(r, id); err != nil {
		return "", err
	}
	sid := string(id)
	if sid == "" {
		return "", fmt.Errorf("protocol: empty service id")
	}
	return sid, nil
}

// RandomNonce 生成随机 Nonce。
func RandomNonce() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return binary.BigEndian.Uint64(b[:])
}

// RandomHex 生成 n 字节随机 hex (AppKey/AppSecret 生成用)。
func RandomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
