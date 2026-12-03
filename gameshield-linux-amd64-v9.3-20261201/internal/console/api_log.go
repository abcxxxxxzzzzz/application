package console

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"gameshield/internal/store"
)

// 敏感字段: 请求体/查询串中出现这些 key 时值替换为 ***
var sensitiveKeys = map[string]bool{
	"password": true, "app_secret": true, "secret": true, "token": true,
	"sig": true, "signature": true, "access_key_secret": true,
	"private_key": true, "new_secret": true, "authorization": true,
}

// APICallSink 异步批量写入接口调用日志。
type APICallSink struct {
	st      *store.Store
	logger  *slog.Logger
	ch      chan store.APICallLog
	dropped int64
}

func NewAPICallSink(st *store.Store, logger *slog.Logger) *APICallSink {
	return &APICallSink{st: st, logger: logger, ch: make(chan store.APICallLog, 2000)}
}

// Push 非阻塞入队; 队列满则丢弃并计数, 不影响业务请求。
func (s *APICallSink) Push(l store.APICallLog) {
	select {
	case s.ch <- l:
	default:
		s.dropped++
	}
}

// Run 后台 goroutine: 按间隔批量落库, 直到 ctx 取消。
func (s *APICallSink) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.flush()
			return
		case <-tick.C:
			s.flush()
		}
	}
}

func (s *APICallSink) flush() {
	batch := make([]store.APICallLog, 0, 256)
	for {
		select {
		case l := <-s.ch:
			batch = append(batch, l)
			if len(batch) >= 256 {
				s.write(batch)
				batch = batch[:0]
			}
		default:
			if len(batch) > 0 {
				s.write(batch)
			}
			return
		}
	}
}

func (s *APICallSink) write(batch []store.APICallLog) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, l := range batch {
		if err := s.st.InsertAPICall(ctx, &l); err != nil {
			s.logger.Warn("api_log: insert failed", "path", l.Path, "err", err)
			return
		}
	}
	s.logger.Debug("api_log: flushed", "count", len(batch))
}

// captureWriter 捕获响应体摘要 (最多 limit 字节), 同时正常写给客户端。
type captureWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
	limit  int
}

func (c *captureWriter) WriteHeader(code int) {
	c.status = code
	c.ResponseWriter.WriteHeader(code)
}

func (c *captureWriter) Write(p []byte) (int, error) {
	if c.buf.Len() < c.limit {
		remain := c.limit - c.buf.Len()
		if len(p) < remain {
			remain = len(p)
		}
		c.buf.Write(p[:remain])
	}
	return c.ResponseWriter.Write(p)
}

// clientIP 从 RemoteAddr 取客户端 IP (忽略 X-Forwarded-For 防伪造)。
func clientIPFromRequest(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

// classifySource 根据路径判断调用来源。
func classifySource(path string) string {
	switch {
	case path == "/internal/terminal":
		return "sdk" // SDK 终端心跳
	case strings.HasPrefix(path, "/internal/"):
		return "node"
	case strings.HasPrefix(path, "/api/schedule"):
		return "schedule"
	case strings.HasPrefix(path, "/api/auth/"):
		return "public"
	case strings.HasPrefix(path, "/api/"):
		return "admin"
	default:
		return "public"
	}
}

// sanitizeQuery 脱敏查询串中的敏感参数。
func sanitizeQuery(raw string) string {
	if raw == "" {
		return ""
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return "[invalid query]"
	}
	for k := range q {
		if sensitiveKeys[strings.ToLower(k)] {
			q.Set(k, "***")
		}
	}
	out := q.Encode()
	if len(out) > 512 {
		out = out[:512] + "..."
	}
	return out
}

// sanitizeBody 请求/响应体脱敏并截断。
func sanitizeBody(body []byte, limit int) string {
	if len(body) == 0 {
		return ""
	}
	var obj any
	if json.Unmarshal(body, &obj) == nil {
		obj = scrubValue(obj)
		if b, err := json.Marshal(obj); err == nil {
			body = b
		}
	}
	s := string(body)
	if len(s) > limit {
		s = s[:limit] + "..."
	}
	return s
}

func scrubValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if sensitiveKeys[strings.ToLower(k)] {
				out[k] = "***"
			} else {
				out[k] = scrubValue(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = scrubValue(val)
		}
		return out
	default:
		return v
	}
}

// readBodyPreview 读取请求体预览并恢复 Body, 使后续 handler 仍可正常读取。
func readBodyPreview(r *http.Request, limit int) []byte {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, int64(limit+1)))
	if err != nil {
		return nil
	}
	r.Body = io.NopCloser(bytes.NewReader(buf))
	if len(buf) > limit {
		buf = buf[:limit]
	}
	return buf
}
