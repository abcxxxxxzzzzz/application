package gateway

// 心跳失败时给运维的提示: 必须指向可执行的动作, 否则等于没提示。

import (
	"net/http"
	"strings"
	"testing"
)

func TestHeartbeatHint(t *testing.T) {
	cases := []struct {
		status int
		want   []string // 关键词, 全部命中才算通过
	}{
		// 404: 节点 ID 在控制台不存在 —— 这次线上遇到的情形
		{http.StatusNotFound, []string{"node_id=7", "节点集群", "edge.yaml"}},
		// 401: token 不一致
		{http.StatusUnauthorized, []string{"node_token", "console.yaml"}},
		// 422: node_id 为 0
		{http.StatusUnprocessableEntity, []string{"node_id", "不能为 0"}},
		// 其他: 兜底
		{http.StatusInternalServerError, []string{"控制台日志"}},
	}
	for _, c := range cases {
		got := heartbeatHint(c.status, 7)
		if got == "" {
			t.Errorf("status %d: 提示为空", c.status)
			continue
		}
		for _, kw := range c.want {
			if !strings.Contains(got, kw) {
				t.Errorf("status %d: 提示缺少 %q\n  实际: %s", c.status, kw, got)
			}
		}
	}

	// 404 提示里必须带上真实的 node_id, 方便直接对照填配置
	if s := heartbeatHint(http.StatusNotFound, 42); !strings.Contains(s, "42") {
		t.Errorf("应包含节点 ID: %s", s)
	}
}
