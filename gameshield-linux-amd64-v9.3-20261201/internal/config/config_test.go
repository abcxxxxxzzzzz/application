package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeEdge 写一份最小可用的 edge.yaml，用于验证校验逻辑。
func writeEdge(t *testing.T, extra string) string {
	t.Helper()
	body := "node_id: 1\n" +
		"node_token: \"tok\"\n" +
		"console_url: \"http://127.0.0.1:8080\"\n" +
		extra
	p := filepath.Join(t.TempDir(), "edge.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatalf("写入临时配置失败: %v", err)
	}
	return p
}

// 默认（未写 enable_udp）应视为启用 UDP，kcp_key 必填。
func TestLoadEdgeRequiresKCPKeyByDefault(t *testing.T) {
	p := writeEdge(t, "")
	if _, err := LoadEdge(p); err == nil {
		t.Fatal("未配 kcp_key 且默认启用 UDP 时应报错")
	}
}

// enable_udp: false 时 kcp_key 可以不填（纯 TCP 部署）。
func TestLoadEdgeTCPOnlySkipsKCPKey(t *testing.T) {
	p := writeEdge(t, "enable_udp: false\n")
	c, err := LoadEdge(p)
	if err != nil {
		t.Fatalf("纯 TCP 部署不应要求 kcp_key, got=%v", err)
	}
	if c.EnableUDP {
		t.Fatal("enable_udp: false 应解析为 false")
	}
	if c.KCPKey != "" {
		t.Fatalf("kcp_key 应为空, got=%q", c.KCPKey)
	}
}

// enable_udp: true 且配了 kcp_key 时正常通过，且默认值生效。
func TestLoadEdgeUDPWithKey(t *testing.T) {
	p := writeEdge(t, "enable_udp: true\nkcp_key: \"f69372a41050778b45dff26886deaddf\"\n")
	c, err := LoadEdge(p)
	if err != nil {
		t.Fatalf("配置完整应通过, got=%v", err)
	}
	if !c.EnableUDP {
		t.Fatal("enable_udp: true 应解析为 true")
	}
	if c.TCPListen != ":9001" {
		t.Fatalf("TCPListen 默认值丢失: %q", c.TCPListen)
	}
	if c.UDPListen != ":9002" {
		t.Fatalf("UDPListen 默认值丢失: %q", c.UDPListen)
	}
}

// DSN 必须强制带上 clientFoundRows: 否则「内容没变的 UPDATE」返回 0 行,
// 会被业务层误判成「记录不存在」(节点心跳 404 就是这么来的)。
func TestWithFoundRows(t *testing.T) {
	cases := []struct{ in, want string }{
		// 没有任何查询参数
		{"u:p@tcp(127.0.0.1:3306)/db", "u:p@tcp(127.0.0.1:3306)/db?clientFoundRows=true"},
		// 有参数但没有这个
		{"u:p@tcp(h:3306)/db?parseTime=true&charset=utf8mb4",
			"u:p@tcp(h:3306)/db?parseTime=true&charset=utf8mb4&clientFoundRows=true"},
		// 用户写了 false, 要被纠正
		{"u:p@tcp(h:3306)/db?clientFoundRows=false&parseTime=true",
			"u:p@tcp(h:3306)/db?parseTime=true&clientFoundRows=true"},
		// 已经写了 true, 不应重复追加
		{"u:p@tcp(h:3306)/db?parseTime=true&clientFoundRows=true",
			"u:p@tcp(h:3306)/db?parseTime=true&clientFoundRows=true"},
		// 空的查询串
		{"u:p@tcp(h:3306)/db?", "u:p@tcp(h:3306)/db?clientFoundRows=true"},
	}
	for _, c := range cases {
		if got := withFoundRows(c.in); got != c.want {
			t.Errorf("withFoundRows(%q)\n  得到 %q\n  期望 %q", c.in, got, c.want)
		}
	}
	// 幂等: 跑两次结果一致
	once := withFoundRows(cases[0].in)
	if twice := withFoundRows(once); twice != once {
		t.Errorf("非幂等: %q -> %q", once, twice)
	}
}

// LoadConsole 加载后 DSN 应已自动补上 clientFoundRows。
func TestLoadConsoleInjectsFoundRows(t *testing.T) {
	p := filepath.Join(t.TempDir(), "console.yaml")
	body := "mysql:\n  dsn: \"u:p@tcp(127.0.0.1:3306)/gs?parseTime=true\"\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatalf("写配置失败: %v", err)
	}
	c, err := LoadConsole(p)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if !strings.Contains(c.MySQL.DSN, "clientFoundRows=true") {
		t.Fatalf("DSN 未注入 clientFoundRows: %q", c.MySQL.DSN)
	}
	if !strings.Contains(c.MySQL.DSN, "parseTime=true") {
		t.Fatalf("原有参数被破坏: %q", c.MySQL.DSN)
	}
}
