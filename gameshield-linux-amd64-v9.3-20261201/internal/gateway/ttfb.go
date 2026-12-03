package gateway

import (
	"net"
	"strconv"
	"sync"
	"time"
)

// ttfbConn 包装回源连接, 记录从拨号开始到源站首字节返回的耗时 (TTFB),
// 并从首包中嗅探 HTTP 响应状态码 (非 HTTP 流量记为 0)。
type ttfbConn struct {
	net.Conn
	start   time.Time
	mu      sync.Mutex
	once    sync.Once
	firstMS int
	status  int
}

func wrapTTFB(c net.Conn, start time.Time) *ttfbConn {
	return &ttfbConn{Conn: c, start: start}
}

func (c *ttfbConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.once.Do(func() {
			c.mu.Lock()
			c.firstMS = int(time.Since(c.start).Milliseconds())
			if c.firstMS < 0 {
				c.firstMS = 0
			}
			c.status = sniffHTTPStatus(p[:n])
			c.mu.Unlock()
		})
	}
	return n, err
}

func (c *ttfbConn) values() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.firstMS, c.status
}

// sniffHTTPStatus 从首包前若干字节识别 "HTTP/1.x 200" 状态码。
func sniffHTTPStatus(b []byte) int {
	// 允许前导空白 (部分 TCP 服务会先回 banner)
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\r' || b[0] == '\n' || b[0] == '\t') {
		b = b[1:]
	}
	if len(b) < 12 || string(b[:7]) != "HTTP/1." {
		return 0
	}
	i := 8
	for i < len(b) && b[i] == ' ' {
		i++
	}
	if i+3 > len(b) {
		return 0
	}
	code, err := strconv.Atoi(string(b[i : i+3]))
	if err != nil || code < 100 || code > 599 {
		return 0
	}
	return code
}
