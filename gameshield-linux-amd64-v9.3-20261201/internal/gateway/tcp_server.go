package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/pires/go-proxyproto"
	"github.com/xtaci/smux"

	"gameshield/internal/config"
	"gameshield/internal/protocol"
)

// TCPServer 边缘 TCP 接入服务。
type TCPServer struct {
	cfg           *config.EdgeConfig
	listenAddr    string
	proxyProtocol bool
	router        *Router
	acl           *ACLManager
	counter       *StatsCounter
	logs          *LogSink
	logger        *slog.Logger
	replay        *protocol.ReplayCache
	flood         *floodLimiter
}

// NewTCPServer 创建直连 TCP 服务。
func NewTCPServer(cfg *config.EdgeConfig, r *Router, acl *ACLManager,
	counter *StatsCounter, logs *LogSink, logger *slog.Logger) *TCPServer {
	return &TCPServer{
		cfg: cfg, listenAddr: cfg.TCPListen, proxyProtocol: cfg.EnableProxyProtocol,
		router: r, acl: acl, counter: counter, logs: logs, logger: logger,
		replay: protocol.NewReplayCache(cfg.ReplayWindow),
		flood:  newFloodLimiter(cfg.FloodThreshold),
	}
}

// NewGATCPServer 创建 GA 回源专用监听: 独立端口且强制解析 Proxy Protocol 头。
// 与直连端口分离，避免直连流量因 PP 头解析失败，同时还原经 GA 的玩家真实 IP。
func NewGATCPServer(cfg *config.EdgeConfig, listenAddr string, r *Router, acl *ACLManager,
	counter *StatsCounter, logs *LogSink, logger *slog.Logger) *TCPServer {
	s := NewTCPServer(cfg, r, acl, counter, logs, logger)
	s.listenAddr = listenAddr
	s.proxyProtocol = true
	return s
}

// Serve 启动监听。
func (s *TCPServer) Serve(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.listenAddr)
	if err != nil {
		return fmt.Errorf("gateway: tcp listen %s: %w", s.listenAddr, err)
	}
	if s.proxyProtocol {
		ln = &proxyproto.Listener{Listener: ln,
			Policy: func(upstream net.Addr) (proxyproto.Policy, error) { return proxyproto.USE, nil }}
	}
	s.logger.Info("gateway: tcp listening", "addr", s.listenAddr,
		"proxy_protocol", s.proxyProtocol)

	go func() { <-ctx.Done(); _ = ln.Close() }()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("gateway: tcp accept: %w", err)
		}
		go s.handleConn(ctx, conn)
	}
}

// connAuth 连接级鉴权结果, 透传给各业务流用于链路日志。
type connAuth struct {
	appKey     string
	appID      int64
	traceID    string
	connected  time.Time
	authResult string
	country    string
	countryRes string
	ccResult   string
}

// handleConn 单连接处理。
func (s *TCPServer) handleConn(ctx context.Context, raw net.Conn) {
	defer raw.Close()

	realIP := clientIP(raw.RemoteAddr())
	if ppConn, ok := raw.(*proxyproto.Conn); ok && ppConn.ProxyHeader() != nil {
		if src := ppConn.ProxyHeader().SourceAddr; src != nil {
			realIP = src.String()
		}
	}
	traceID := NewTraceID()
	connTime := time.Now()

	auth := &connAuth{traceID: traceID, connected: connTime, authResult: "pass",
		countryRes: "pass", ccResult: "pass"}

	// 1. 全局策略检查 (未鉴权阶段: IP黑名单/全局国家ACL/全局CC)
	res := s.acl.Check(ctx, realIP, 0, "")
	auth.country = res.Country
	if !res.Allowed {
		s.counter.AddBlocked(0)
		auth.authResult = map[string]string{
			"ip_blacklist": "banned", "country_denied": "country_denied", "cc_denied": "cc_denied",
		}[res.Reason]
		if res.Violation != nil {
			s.acl.Violate(*res.Violation)
		}
		s.emitLog(auth, realIP, 0, "", "tcp", "rejected", res.Reason,
			nil, "", nil)
		return
	}

	// 2. 首包强鉴权 (2 秒读超时)
	_ = raw.SetReadDeadline(time.Now().Add(s.cfg.FirstPacketTimeout))
	hs := make([]byte, protocol.HandshakeLen)
	if _, err := io.ReadFull(raw, hs); err != nil {
		s.acl.Violate(Violation{AppID: 0, IP: realIP, Type: "scan",
			Detail: "tcp handshake not received: " + err.Error(), Ban: false})
		auth.authResult = "timeout"
		s.emitLog(auth, realIP, 0, "", "tcp", "timeout", err.Error(),
			nil, "", nil)
		return
	}
	appKey, err := protocol.VerifyHandshake(hs, s.router.Secrets())
	if err != nil {
		s.counter.AddBlocked(0)
		s.acl.Violate(Violation{AppID: 0, IP: realIP, Type: "bad_signature",
			Detail: err.Error(), Ban: true, Minutes: 60})
		auth.authResult = "bad_signature"
		s.emitLog(auth, realIP, 0, "", "tcp", "rejected", err.Error(),
			nil, "", nil)
		return
	}
	appKey = trimPrev(appKey)
	auth.appKey = appKey
	auth.appID = s.router.AppIDByKey(appKey)
	if err := protocol.ValidateTimestamp(hs, time.Duration(s.cfg.ReplayWindow)*time.Second); err != nil {
		s.acl.Violate(Violation{AppID: auth.appID, IP: realIP, Type: "replay",
			Detail: "stale timestamp", Ban: true, Minutes: 60})
		auth.authResult = "replay"
		s.emitLog(auth, realIP, auth.appID, "", "tcp", "rejected", "stale timestamp",
			nil, "", nil)
		return
	}
	if !s.replay.Check(protocol.Nonce(hs)) {
		s.acl.Violate(Violation{AppID: auth.appID, IP: realIP, Type: "replay",
			Detail: "duplicate nonce", Ban: true, Minutes: 60})
		auth.authResult = "replay"
		s.emitLog(auth, realIP, auth.appID, "", "tcp", "rejected", "duplicate nonce",
			nil, "", nil)
		return
	}
	_ = raw.SetReadDeadline(time.Time{})

	// 3. smux 多路复用会话
	sess, err := smux.Server(raw, smux.DefaultConfig())
	if err != nil {
		return
	}
	defer sess.Close()

	for {
		stream, err := sess.AcceptStream()
		if err != nil {
			return
		}
		go s.handleStream(ctx, auth, realIP, stream)
	}
}

// handleStream 单业务流: 二次策略检查 -> 查路由 -> 回源 -> 记录完整链路日志。
func (s *TCPServer) handleStream(ctx context.Context, auth *connAuth, realIP string, stream *smux.Stream) {
	defer stream.Close()

	serviceID, err := protocol.ReadFrame(stream)
	if err != nil {
		return
	}

	// 业务级策略检查 (按 APP + ServiceID 匹配规则)
	res := s.acl.Check(ctx, realIP, auth.appID, serviceID)
	if !res.Allowed {
		s.counter.AddBlocked(auth.appID)
		auth.countryRes = map[string]string{"country_denied": "denied"}[res.Reason]
		auth.ccResult = map[string]string{"cc_denied": "denied"}[res.Reason]
		if res.Violation != nil {
			s.acl.Violate(*res.Violation)
		}
		s.emitLog(auth, realIP, auth.appID, serviceID, "tcp", "rejected", res.Reason,
			nil, "", nil)
		return
	}

	route, ok := s.router.Route(auth.appKey, serviceID)
	if !ok || route.Protocol != "tcp" {
		s.emitLog(auth, realIP, auth.appID, serviceID, "tcp", "rejected", "no route",
			nil, "", nil)
		return
	}
	s.counter.AddConn(route.AppID)
	defer s.counter.DelConn(route.AppID)

	originAddr := fmt.Sprintf("%s:%d", route.OriginIP, route.OriginPort)
	dialStart := time.Now()
	origin, err := net.DialTimeout("tcp", originAddr, 5*time.Second)
	dialMS := time.Since(dialStart).Milliseconds()
	if err != nil {
		s.emitLog(auth, realIP, route.AppID, serviceID, "tcp", "upstream_failed", err.Error(),
			&route, originAddr, &dialMS)
		return
	}
	defer origin.Close()

	// 回源透传真实 IP
	switch route.PassthroughMode {
	case "proxy_protocol_v1", "proxy_protocol_v2":
		version := byte(1)
		if route.PassthroughMode == "proxy_protocol_v2" {
			version = 2
		}
		header := proxyproto.HeaderProxyFromAddrs(version, mustTCP(realIP), origin.RemoteAddr())
		if _, err := header.WriteTo(origin); err != nil {
			s.emitLog(auth, realIP, route.AppID, serviceID, "tcp", "upstream_failed",
				"write proxy header: "+err.Error(), &route, originAddr, &dialMS)
			return
		}
	}

	// TTFB: 从拨号开始计时, 包装回源连接记录源站首字节耗时与 HTTP 状态码。
	timed := wrapTTFB(origin, dialStart)
	traced := &tracedConn{Conn: stream}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); relay(route.AppID, s.counter, timed, traced, true) }()
	go func() { defer wg.Done(); relay(route.AppID, s.counter, traced, timed, false) }()
	wg.Wait()
	traced.ttfbMS, traced.upstreamStatus = timed.values()
	s.emitLog(auth, realIP, route.AppID, serviceID, "tcp", "success", "",
		&route, originAddr, &dialMS, traced)
}

// tracedConn 统计单条业务流的收发字节 (链路日志用)。
type tracedConn struct {
	net.Conn
	in, out        int64
	ttfbMS         int // 回源首字节耗时
	upstreamStatus int // 回源 HTTP 状态码
}

func (t *tracedConn) Read(p []byte) (int, error) {
	n, err := t.Conn.Read(p)
	t.in += int64(n)
	return n, err
}
func (t *tracedConn) Write(p []byte) (int, error) {
	n, err := t.Conn.Write(p)
	t.out += int64(n)
	return n, err
}

// emitLog 组装并投递链路日志 (detail 为 JSON 时间线)。
func (s *TCPServer) emitLog(auth *connAuth, ip string, appID int64, serviceID, proto,
	status, reason string, route *Route, originAddr string, dialMS *int64, traced ...*tracedConn) {
	detail := map[string]any{
		"handshake":   auth.authResult,
		"country_acl": auth.countryRes,
		"cc_policy":   auth.ccResult,
	}
	e := LogEntry{
		TraceID: auth.traceID, AppID: appID, ServiceID: serviceID, Protocol: proto,
		ClientIP: ip, Country: auth.country, ClientPort: clientPort(ip),
		ConnectedAt: auth.connected.Format("2006-01-02 15:04:05.000"),
		AuthResult:  auth.authResult, CountryResult: auth.countryRes, CCResult: auth.ccResult,
		Status: status, CloseReason: reason, DurationMS: time.Since(auth.connected).Milliseconds(),
	}
	if reason != "" {
		switch reason {
		case "ip_blacklist":
			e.AuthResult = "banned"
		case "country_denied":
			e.CountryResult = "denied"
		case "cc_denied":
			e.CCResult = "denied"
		}
	}
	if route != nil {
		e.UpstreamIP = route.OriginIP
		e.UpstreamPort = route.OriginPort
		e.UpstreamMode = route.PassthroughMode
		e.UpstreamConnected = status != "upstream_failed"
		detail["origin"] = originAddr
	}
	if dialMS != nil {
		e.UpstreamConnectMS = int(*dialMS)
		detail["origin_connect_ms"] = *dialMS
	}
	if len(traced) > 0 {
		e.BytesIn = traced[0].in
		e.BytesOut = traced[0].out
		e.UpstreamFirstByteMS = traced[0].ttfbMS
		e.UpstreamStatus = traced[0].upstreamStatus
		if traced[0].ttfbMS > 0 {
			detail["origin_first_byte_ms"] = traced[0].ttfbMS
		}
		if traced[0].upstreamStatus > 0 {
			detail["origin_http_status"] = traced[0].upstreamStatus
		}
	}
	raw, _ := json.Marshal(detail)
	e.Detail = string(raw)
	s.logs.Push(e)
}

func clientPort(ip string) int {
	// 上游 LB 场景端口由 PP 头携带; 明文连接此处留 0, 链路日志保留 IP 维度
	return 0
}

func mustTCP(addr string) net.Addr {
	tcpAddr, err := net.ResolveTCPAddr("tcp", addr)
	if err != nil {
		return &net.TCPAddr{}
	}
	return tcpAddr
}

func trimPrev(k string) string {
	for i := len(k) - 1; i >= 0; i-- {
		if k[i] == '#' {
			return k[:i]
		}
	}
	return k
}

func clientIP(addr net.Addr) string {
	if a, ok := addr.(*net.TCPAddr); ok {
		return a.IP.String()
	}
	if host, _, err := net.SplitHostPort(addr.String()); err == nil {
		return host
	}
	return addr.String()
}

// newFloodLimiter 单 IP 新建连接速率限制。
type floodLimiter struct {
	mu     sync.Mutex
	window time.Time
	counts map[string]int
	limit  int
}

func newFloodLimiter(limit int) *floodLimiter {
	return &floodLimiter{counts: map[string]int{}, window: time.Now(), limit: limit}
}

// hit 返回 true 表示超限。
func (f *floodLimiter) hit(ip string) bool {
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if now.Sub(f.window) > time.Minute {
		f.counts = map[string]int{}
		f.window = now
	}
	f.counts[ip]++
	return f.counts[ip] > f.limit
}
