package mobile

import (
	"strings"
	"testing"
)

// 未填 AppKey/AppSecret 时 Start 必须直接报错，而不是去发网络请求。
func TestStartRequiresCredentials(t *testing.T) {
	c := NewClient("", "")
	if err := c.Start(); err == nil {
		t.Fatal("空密钥应返回错误")
	}
	if c.IsRunning() {
		t.Fatal("失败后不应处于运行状态")
	}

	c2 := NewClient("key", "")
	if err := c2.Start(); err == nil {
		t.Fatal("空 secret 应返回错误")
	}
}

// 未 Start 时调用业务方法应返回明确错误，而不是 panic。
func TestAddTCPBeforeStart(t *testing.T) {
	c := NewClient("k", "s")
	if err := c.AddTCP("login", 7777); err == nil {
		t.Fatal("未启动时应返回错误")
	}
	if err := c.AddUDP("battle", 7778); err == nil {
		t.Fatal("未启动时应返回错误")
	}
	if c.Healthy() || c.Ping() || c.IsRunning() {
		t.Fatal("未启动时健康检查应为 false")
	}
	if c.NodeIP() != "" {
		t.Fatal("未启动时节点 IP 应为空")
	}
}

// 移动端默认只走 TCP（省电省流量），要 UDP 必须显式开。
func TestDefaultDisablesUDP(t *testing.T) {
	c := NewClient("k", "s")
	if c.enableUDP {
		t.Fatal("移动端默认应关闭 UDP")
	}
	c.SetEnableUDP(true)
	if !c.enableUDP {
		t.Fatal("SetEnableUDP(true) 应生效")
	}
}

// Close 幂等，重复调用不 panic。
func TestCloseIdempotent(t *testing.T) {
	c := NewClient("k", "s")
	c.Close()
	c.Close()
}

// logWriter 按行拆分，且忽略空行。
func TestLogWriterSplitsLines(t *testing.T) {
	var got []string
	w := logWriter{logger: &collector{fn: func(s string) { got = append(got, s) }}}
	n, err := w.Write([]byte("line1\nline2\n\n"))
	if err != nil || n != len("line1\nline2\n\n") {
		t.Fatalf("Write 返回值不对: n=%d err=%v", n, err)
	}
	if len(got) != 2 || got[0] != "line1" || got[1] != "line2" {
		t.Fatalf("按行拆分不正确: %v", got)
	}
}

// Logger 为 nil 时不应 panic。
func TestLogWriterNilLogger(t *testing.T) {
	w := logWriter{}
	if _, err := w.Write([]byte("x\n")); err != nil {
		t.Fatalf("nil logger 不应报错: %v", err)
	}
}

// 调度地址允许逗号分隔的多个，且首尾空白会被裁掉。
func TestSetSchedulerTrims(t *testing.T) {
	c := NewClient("k", "s")
	c.SetScheduler("  https://a.example.com,https://b.example.com  ")
	if c.scheduler != "https://a.example.com,https://b.example.com" {
		t.Fatalf("调度地址未正确裁剪: %q", c.scheduler)
	}
	if !strings.Contains(c.scheduler, ",") {
		t.Fatal("多个地址应保留逗号")
	}
}

type collector struct{ fn func(string) }

func (c *collector) OnLog(line string) { c.fn(line) }
