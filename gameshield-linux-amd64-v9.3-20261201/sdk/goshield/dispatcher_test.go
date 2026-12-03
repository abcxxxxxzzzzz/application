package goshield

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestNoNodeErrorEmptyList 请求成功但下发 0 个节点时, 错误信息必须能看懂,
// 且不能出现 Go 的 %!w(<nil>) 格式化残留。
func TestNoNodeErrorEmptyList(t *testing.T) {
	err := noNodeError(nil, &scheduleMeta{Group: "华南-游戏A", Area: "华南"})
	msg := err.Error()
	if strings.Contains(msg, "%!w") {
		t.Fatalf("仍出现 %%!w 残留: %q", msg)
	}
	if strings.Contains(msg, "调度失败") {
		t.Fatalf("空列表不应报「调度失败」: %q", msg)
	}
	if !strings.Contains(msg, "0 个节点") {
		t.Fatalf("应明确说明下发 0 个节点: %q", msg)
	}
	if !strings.Contains(msg, "华南-游戏A") {
		t.Fatalf("应带出线路组名: %q", msg)
	}
}

// TestNoNodeErrorUsesServerReason 服务端给了 reason 就原样透出。
func TestNoNodeErrorUsesServerReason(t *testing.T) {
	err := noNodeError(nil, &scheduleMeta{Reason: "线路组「A」内没有在线节点。"})
	if !strings.Contains(err.Error(), "线路组「A」内没有在线节点。") {
		t.Fatalf("未透出服务端原因: %q", err.Error())
	}
}

// TestNoNodeErrorRequestFailed 真·请求失败时必须保留原始错误 (便于定位网络/403)。
func TestNoNodeErrorRequestFailed(t *testing.T) {
	origin := errors.New("scheduler 403: forbidden")
	msg := noNodeError(origin, nil).Error()
	if !strings.Contains(msg, "调度失败") {
		t.Fatalf("请求失败应报「调度失败」: %q", msg)
	}
	if !strings.Contains(msg, "scheduler 403") {
		t.Fatalf("原始错误被吞掉: %q", msg)
	}
}

// TestNoNodeErrorNilMeta 没有 meta 时也要有可读提示。
func TestNoNodeErrorNilMeta(t *testing.T) {
	msg := noNodeError(nil, nil).Error()
	if msg == "" || strings.Contains(msg, "%!w") {
		t.Fatalf("提示不可读: %q", msg)
	}
}

// TestDescribeNoNode describeNoNode 永远不返回空串。
func TestDescribeNoNode(t *testing.T) {
	if got := describeNoNode(errors.New("boom"), nil); got != "boom" {
		t.Fatalf("应返回原始错误, got=%q", got)
	}
	if got := describeNoNode(nil, &scheduleMeta{Reason: "r"}); got != "r" {
		t.Fatalf("应返回 reason, got=%q", got)
	}
	if got := describeNoNode(nil, nil); got == "" {
		t.Fatal("兜底说明不能为空")
	}
}

// TestSchedulerListParsing 逗号分隔、去空、去重、去尾部斜杠。
func TestSchedulerListParsing(t *testing.T) {
	c := New("k", "s", WithSchedulerURL(" https://a.example.com/ , ,https://b.example.com,https://a.example.com"))
	got := c.schedulerList()
	if len(got) != 2 {
		t.Fatalf("应解析出 2 个地址, got=%v", got)
	}
	if got[0] != "https://a.example.com" || got[1] != "https://b.example.com" {
		t.Fatalf("地址归一化不对: %v", got)
	}

	// SchedulerURLs 优先级高于 SchedulerURL
	c2 := New("k", "s", WithSchedulerURL("https://old.example.com"),
		WithSchedulerURLs("https://x.example.com"))
	if g := c2.schedulerList(); len(g) != 1 || g[0] != "https://x.example.com" {
		t.Fatalf("SchedulerURLs 应覆盖 SchedulerURL, got=%v", g)
	}

	// 都没配时返回空
	if g := New("k", "s").schedulerList(); len(g) != 0 {
		t.Fatalf("未配置时应为空, got=%v", g)
	}
}

// TestSchedulerFailover 第一个调度中心 500 时自动切到第二个, 且之后粘在可用的那个上。
func TestSchedulerFailover(t *testing.T) {
	var badHits, goodHits int32

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&badHits, 1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer bad.Close()

	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&goodHits, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"nodes":[{"ip":"1.2.3.4","tcp_port":9001}],"strategy":"primary"}`))
	}))
	defer good.Close()

	c := New("k", "s", WithSchedulerURLs(bad.URL, good.URL))
	if err := c.refreshNodes(); err != nil {
		t.Fatalf("应能切到备用调度中心, got=%v", err)
	}
	c.mu.RLock()
	n := len(c.nodes)
	c.mu.RUnlock()
	if n != 1 {
		t.Fatalf("应拿到 1 个节点, got=%d", n)
	}
	if atomic.LoadInt32(&goodHits) == 0 {
		t.Fatal("备用调度中心应被请求")
	}

	// 第二次: 应粘在备用上, 不再打故障的那个
	badBefore := atomic.LoadInt32(&badHits)
	if err := c.refreshNodes(); err != nil {
		t.Fatalf("第二次刷新失败: %v", err)
	}
	if atomic.LoadInt32(&badHits) != badBefore {
		t.Fatal("应粘在最近成功的调度中心, 不应再请求故障地址")
	}
}

// TestSchedulerAllEmpty 所有调度中心都返回空列表时, 应透出原因而不是报超时。
func TestSchedulerAllEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"nodes":[],"reason":"线路组「A」内没有在线节点"}`))
	}))
	defer srv.Close()

	c := New("k", "s", WithSchedulerURL(srv.URL))
	err := c.refreshNodes()
	if err == nil {
		t.Fatal("空节点应返回错误")
	}
	if !strings.Contains(err.Error(), "线路组「A」内没有在线节点") {
		t.Fatalf("应透出服务端原因: %v", err)
	}
	if strings.Contains(err.Error(), "%!w") {
		t.Fatalf("不应出现格式化残留: %v", err)
	}
}
