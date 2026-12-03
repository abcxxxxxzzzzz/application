package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// LogEntry 单条请求链路日志 (与后端 request_logs 表字段对应)。
type LogEntry struct {
	TraceID             string `json:"trace_id"`
	NodeID              int64  `json:"node_id"`
	AppID               int64  `json:"app_id"`
	ServiceID           string `json:"service_id"`
	Protocol            string `json:"protocol"`
	ClientIP            string `json:"client_ip"`
	Country             string `json:"country"`
	ClientPort          int    `json:"client_port"`
	ConnectedAt         string `json:"connected_at"`
	AuthResult          string `json:"auth_result"`
	CountryResult       string `json:"country_result"`
	CCResult            string `json:"cc_result"`
	UpstreamIP          string `json:"upstream_ip"`
	UpstreamPort        int    `json:"upstream_port"`
	UpstreamMode        string `json:"upstream_mode"`
	UpstreamConnected   bool   `json:"upstream_connected"`
	UpstreamConnectMS   int    `json:"upstream_connect_ms"`
	UpstreamFirstByteMS int    `json:"upstream_first_byte_ms"` // 源站首字节耗时 (TTFB)
	UpstreamStatus      int    `json:"upstream_status"`        // 回源 HTTP 状态码 (非 HTTP 为 0)
	BytesIn             int64  `json:"bytes_in"`
	BytesOut            int64  `json:"bytes_out"`
	Status              string `json:"status"`
	CloseReason         string `json:"close_reason"`
	DurationMS          int64  `json:"duration_ms"`
	Detail              string `json:"detail"` // JSON 字符串, 时间线明细
}

// LogSink 批量日志上报 (避免每条日志一次 HTTP 请求)。
type LogSink struct {
	mu     sync.Mutex
	buf    []LogEntry
	cfg    *edgeConfig
	logger *slog.Logger
	client *http.Client
}

// edgeConfig LogSink 仅用到最小配置面。
type edgeConfig struct {
	ConsoleURL string
	NodeID     int64
}

// NewLogSink 创建日志上报器。
func NewLogSink(consoleURL string, nodeID int64, logger *slog.Logger) *LogSink {
	return &LogSink{
		cfg:    &edgeConfig{ConsoleURL: consoleURL, NodeID: nodeID},
		logger: logger,
		client: &http.Client{Timeout: 10 * time.Second},
	}
}

// Push 写入缓冲 (非阻塞)。
func (s *LogSink) Push(e LogEntry) {
	if e.NodeID == 0 {
		e.NodeID = s.cfg.NodeID
	}
	if e.ConnectedAt == "" {
		e.ConnectedAt = time.Now().Format("2006-01-02 15:04:05.000")
	}
	s.mu.Lock()
	s.buf = append(s.buf, e)
	s.mu.Unlock()
}

// Run 周期冲刷缓冲。
func (s *LogSink) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.flush(context.Background())
			return
		case <-tick.C:
			s.flush(ctx)
		}
	}
}

func (s *LogSink) flush(ctx context.Context) {
	s.mu.Lock()
	if len(s.buf) == 0 {
		s.mu.Unlock()
		return
	}
	batch := s.buf
	s.buf = nil
	s.mu.Unlock()

	body, err := json.Marshal(map[string]any{
		"node_id": s.cfg.NodeID,
		"logs":    batch,
	})
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		s.cfg.ConsoleURL+"/internal/logs", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		s.logger.Warn("logs: report failed, requeue", "count", len(batch), "err", err)
		s.mu.Lock()
		s.buf = append(batch, s.buf...) // 失败回放, 保证链路日志不丢
		s.mu.Unlock()
		return
	}
	resp.Body.Close()
}

// NewTraceID 生成 24 位 hex trace id (8B 随机)。
func NewTraceID() string {
	b := make([]byte, 12)
	_, _ = cryptoRand(b)
	return hexEncode(b)
}
