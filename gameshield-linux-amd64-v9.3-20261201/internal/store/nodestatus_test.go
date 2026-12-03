package store

// 节点状态机: 心跳到达后 status 应如何变化。

import "testing"

func TestNodeStatusOnHeartbeat(t *testing.T) {
	cases := []struct {
		current string
		want    string
		why     string
	}{
		{"offline", "online", "心跳恢复后必须改回 online, 否则节点永远显示离线且调度发不出去"},
		{"online", "online", "本来就是在线, 不变"},
		{"drain", "drain", "管理员手动置的排空中状态, 心跳不能覆盖"},
		{"", "online", "空值按离线处理, 恢复为 online"},
	}
	for _, c := range cases {
		if got := NodeStatusOnHeartbeat(c.current); got != c.want {
			t.Errorf("status=%q 应变为 %q, 实际 %q (%s)", c.current, c.want, got, c.why)
		}
	}
}
