package console

// 异常通知的纯逻辑测试: 掩码、订阅过滤、级别阈值、去重、消息格式。

import (
	"strings"
	"testing"
	"time"

	"gameshield/internal/store"
)

func TestMaskToken(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"short", "****"},
		{"1234567890:AAEabcdefghijklmn", "123456****klmn"},
	}
	for _, c := range cases {
		if got := maskToken(c.in); got != c.want {
			t.Errorf("maskToken(%q)=%q want %q", c.in, got, c.want)
		}
	}
	// 掩码不得泄露中段原文
	masked := maskToken("1234567890:AAEabcdefghijklmn")
	if strings.Contains(masked, "abcdefghij") {
		t.Errorf("mask 泄露原文: %q", masked)
	}
}

func TestAlertSubscribed(t *testing.T) {
	all := &store.AlertSettings{Types: ""}
	if !alertSubscribed(all, "node_offline") || !alertSubscribed(all, "cc_ban") {
		t.Error("types 为空应订阅全部类型")
	}
	some := &store.AlertSettings{Types: "node_offline, route_fallback"}
	if !alertSubscribed(some, "node_offline") {
		t.Error("应命中已订阅类型")
	}
	if !alertSubscribed(some, "route_fallback") {
		t.Error("逗号分隔应去空格后命中")
	}
	if alertSubscribed(some, "country_deny") {
		t.Error("未订阅类型不应通过")
	}
	// test 类型永远放行, 便于用户随时验证连通性
	if !alertSubscribed(some, "test") {
		t.Error("test 应始终放行")
	}
}

func TestLevelRank(t *testing.T) {
	if levelRank("critical") <= levelRank("warning") || levelRank("warning") <= levelRank("info") {
		t.Fatal("级别排序应为 critical > warning > info")
	}
	if levelRank("unknown") != levelRank("info") {
		t.Error("未知级别按 info 处理")
	}
}

func TestAlertGateDedup(t *testing.T) {
	s := &Server{alertLast: make(map[string]time.Time)}
	if !s.alertGate("node_offline") {
		t.Fatal("首次告警应放行")
	}
	if s.alertGate("node_offline") {
		t.Fatal("5 分钟内同类告警应被去重")
	}
	if !s.alertGate("cc_ban") {
		t.Fatal("不同类型互不影响")
	}
	// 超过窗口后重新放行
	s.alertMu.Lock()
	s.alertLast["node_offline"] = time.Now().Add(-6 * time.Minute)
	s.alertMu.Unlock()
	if !s.alertGate("node_offline") {
		t.Fatal("超过 5 分钟应重新放行")
	}
	// test 不做去重
	for i := 0; i < 3; i++ {
		if !s.alertGate("test") {
			t.Fatal("test 类型不应去重")
		}
	}
}

func TestFormatAlertMessage(t *testing.T) {
	msg := formatAlertMessage("critical", "route_fallback",
		"线路降级 <主线路不可用>", "APP 已切到备用节点 & 请检查", 7, 12)
	for _, want := range []string{"🔴", "[严重]", "线路降级 &lt;主线路不可用&gt;",
		"APP: #7", "节点: #12", "类型: 线路降级（切换备用）", "时间: "} {
		if !strings.Contains(msg, want) {
			t.Errorf("消息缺少 %q\n%s", want, msg)
		}
	}
	// 未转义的尖括号会破坏 Telegram HTML 解析
	if strings.Contains(msg, "<主线路") {
		t.Error("detail/title 必须做 HTML 转义")
	}
	// 无 APP/节点时不出现空行字段
	if m := formatAlertMessage("info", "test", "t", "", 0, 0); strings.Contains(m, "APP: #") {
		t.Error("appID=0 不应输出 APP 字段")
	}
}

func TestAlertTypeDefsUnique(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range alertTypeDefs {
		if seen[d.Key] {
			t.Errorf("重复类型: %s", d.Key)
		}
		seen[d.Key] = true
		if d.Name == "" {
			t.Errorf("类型 %s 缺少中文名", d.Key)
		}
	}
	for _, must := range []string{"node_offline", "route_fallback", "upstream_failed", "signature", "cc_ban", "country_deny"} {
		if !seen[must] {
			t.Errorf("缺少必备类型 %s", must)
		}
	}
}
