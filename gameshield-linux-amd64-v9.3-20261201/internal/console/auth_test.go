package console

// 修改密码的校验规则: 强度检查 + 会话吊销。

import (
	"strings"
	"testing"
	"time"
)

func TestCheckPasswordStrength(t *testing.T) {
	cases := []struct {
		name string
		pwd  string
		ok   bool
	}{
		{"正常", "admin2026", true},
		{"只有字母", "abcdefghij", false},
		{"只有数字", "1234567890", false},
		{"太短", "abc123", false},
		{"刚好8位", "abcd1234", true},
		{"带符号", "Admin@2026!", true},
		{"超长", strings.Repeat("a1", 40), false},
		{"空", "", false},
	}
	for _, c := range cases {
		msg := checkPasswordStrength(c.pwd)
		if c.ok && msg != "" {
			t.Errorf("%s: 应通过, 但提示 %q", c.name, msg)
		}
		if !c.ok && msg == "" {
			t.Errorf("%s: 应被拒绝, 但通过了", c.name)
		}
	}
}

// 改密后当前会话保留、同用户其他会话被吊销, 其他用户不受影响。
func TestRevokeOtherSessions(t *testing.T) {
	a := NewAuthService(nil, time.Hour)
	now := time.Now()
	a.tokens["tok-current"] = tokenInfo{username: "admin", exp: now.Add(time.Hour)}
	a.tokens["tok-other"] = tokenInfo{username: "admin", exp: now.Add(time.Hour)}
	a.tokens["tok-bob"] = tokenInfo{username: "bob", exp: now.Add(time.Hour)}

	// 模拟 ChangePassword 尾部的吊销逻辑
	a.mu.Lock()
	for tok, info := range a.tokens {
		if info.username == "admin" && tok != "tok-current" {
			delete(a.tokens, tok)
		}
	}
	a.mu.Unlock()

	if !a.Validate("tok-current") {
		t.Error("当前会话应保持有效")
	}
	if a.Validate("tok-other") {
		t.Error("同用户的其他会话应被吊销")
	}
	if !a.Validate("tok-bob") {
		t.Error("其他用户的会话不应受影响")
	}
}

func TestUsernameLookup(t *testing.T) {
	a := NewAuthService(nil, time.Hour)
	a.tokens["t1"] = tokenInfo{username: "admin", exp: time.Now().Add(time.Hour)}
	a.tokens["t2"] = tokenInfo{username: "admin", exp: time.Now().Add(-time.Minute)}

	if u, ok := a.Username("t1"); !ok || u != "admin" {
		t.Errorf("有效令牌应能取到用户名, got=%q ok=%v", u, ok)
	}
	if _, ok := a.Username("t2"); ok {
		t.Error("过期令牌不应返回用户名")
	}
	if _, ok := a.Username("nope"); ok {
		t.Error("未知令牌不应返回用户名")
	}
}

// 离线改密入口与在线改密必须用同一套强度规则, 避免出现「网页不让设、命令行能设」的漏洞。
func TestExportedStrengthMatchesInternal(t *testing.T) {
	for _, p := range []string{"admin2026", "short1", "alllettersonly", "12345678", "Admin@2026"} {
		if got, want := CheckPasswordStrength(p), checkPasswordStrength(p); got != want {
			t.Errorf("%q: 导出版与内部版规则不一致: %q vs %q", p, got, want)
		}
	}
}
