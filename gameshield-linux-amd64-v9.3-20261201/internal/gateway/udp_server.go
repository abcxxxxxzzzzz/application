package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	kcp "github.com/xtaci/kcp-go/v5"

	"gameshield/internal/config"
	"gameshield/internal/protocol"
)

// UDPServer 边缘 UDP 接入服务 (KCP 会话 + 策略 + 链路日志)。
type UDPServer struct {
	cfg     *config.EdgeConfig
	router  *Router
	acl     *ACLManager
	counter *StatsCounter
	logs    *LogSink
	logger  *slog.Logger
	replay  *protocol.ReplayCache
	flood   *floodLimiter
}

// NewUDPServer 创建 UDP 服务。
func NewUDPServer(cfg *config.EdgeConfig, r *Router, acl *ACLManager,
	counter *StatsCounter, logs *LogSink, logger *slog.Logger) *UDPServer {
	return &UDPServer{
		cfg: cfg, router: r, acl: acl, counter: counter, logs: logs, logger: logger,
		replay: protocol.NewReplayCache(cfg.ReplayWindow),
		flood:  newFloodLimiter(cfg.FloodThreshold),
	}
}

// Serve 启动 KCP 监听。
func (s *UDPServer) Serve(ctx context.Context) error {
	var block kcp.BlockCrypt
	if s.cfg.KCPKey != "" {
		var err error
		block, err = kcp.NewAESBlockCrypt(deriveKCPKey(s.cfg.KCPKey))
		if err != nil {
			return fmt.Errorf("gateway: kcp key: %w", err)
		}
	}
	ln, err := kcp.ListenWithOptions(s.cfg.UDPListen, block, 10, 3)
	if err != nil {
		return fmt.Errorf("gateway: udp listen %s: %w", s.cfg.UDPListen, err)
	}
	s.logger.Info("gateway: udp(kcp) listening", "addr", s.cfg.UDPListen)

	go func() { <-ctx.Done(); _ = ln.Close() }()
	for {
		conn, err := ln.AcceptKCP()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("gateway: udp accept: %w", err)
		}
		go s.handleSession(ctx, conn)
	}
}

// handleSession 单 UDP 会话: 策略 → 鉴权 → ServiceID → 回源 → 链路日志。
func (s *UDPServer) handleSession(ctx context.Context, conn *kcp.UDPSession) {
	defer conn.Close()

	remoteIP := clientIP(conn.RemoteAddr())
	traceID := NewTraceID()
	connTime := time.Now()
	auth := &connAuth{traceID: traceID, connected: connTime, authResult: "pass",
		countryRes: "pass", ccResult: "pass"}

	// 1. 全局策略
	res := s.acl.Check(ctx, remoteIP, 0, "")
	auth.country = res.Country
	if !res.Allowed {
		s.counter.AddBlocked(0)
		if res.Violation != nil {
			s.acl.Violate(*res.Violation)
		}
		s.emitUDPLog(auth, remoteIP, "", "rejected", res.Reason, nil, "", nil, 0, 0)
		return
	}

	if s.flood.hit(remoteIP) {
		s.acl.Violate(Violation{IP: remoteIP, Type: "flood",
			Detail: "udp session rate over threshold", Ban: true, Minutes: 60})
		s.emitUDPLog(auth, remoteIP, "", "rejected", "flood", nil, "", nil, 0, 0)
		return
	}

	// 2. 首包强鉴权
	_ = conn.SetReadDeadline(time.Now().Add(s.cfg.FirstPacketTimeout))
	hs := make([]byte, protocol.HandshakeLen)
	if _, err := readFullKCP(conn, hs); err != nil {
		s.acl.Violate(Violation{IP: remoteIP, Type: "scan", Detail: err.Error()})
		auth.authResult = "timeout"
		s.emitUDPLog(auth, remoteIP, "", "timeout", err.Error(), nil, "", nil, 0, 0)
		return
	}
	appKey, err := protocol.VerifyHandshake(hs, s.router.Secrets())
	if err != nil {
		s.counter.AddBlocked(0)
		s.acl.Violate(Violation{IP: remoteIP, Type: "bad_signature", Detail: err.Error(),
			Ban: true, Minutes: 60})
		auth.authResult = "bad_signature"
		s.emitUDPLog(auth, remoteIP, "", "rejected", err.Error(), nil, "", nil, 0, 0)
		return
	}
	appKey = trimPrev(appKey)
	auth.appKey = appKey
	auth.appID = s.router.AppIDByKey(appKey)
	if err := protocol.ValidateTimestamp(hs, time.Duration(s.cfg.ReplayWindow)*time.Second); err != nil {
		s.acl.Violate(Violation{IP: remoteIP, AppID: auth.appID, Type: "replay",
			Detail: "stale timestamp", Ban: true, Minutes: 60})
		auth.authResult = "replay"
		s.emitUDPLog(auth, remoteIP, "", "rejected", "stale timestamp", nil, "", nil, 0, 0)
		return
	}
	if !s.replay.Check(protocol.Nonce(hs)) {
		s.acl.Violate(Violation{IP: remoteIP, AppID: auth.appID, Type: "replay",
			Detail: "duplicate nonce", Ban: true, Minutes: 60})
		auth.authResult = "replay"
		s.emitUDPLog(auth, remoteIP, "", "rejected", "duplicate nonce", nil, "", nil, 0, 0)
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	serviceID, err := protocol.ReadFrame(conn)
	if err != nil {
		return
	}

	// 3. 业务级策略
	res = s.acl.Check(ctx, remoteIP, auth.appID, serviceID)
	if !res.Allowed {
		s.counter.AddBlocked(auth.appID)
		if res.Violation != nil {
			s.acl.Violate(*res.Violation)
		}
		s.emitUDPLog(auth, remoteIP, serviceID, "rejected", res.Reason, nil, "", nil, 0, 0)
		return
	}

	route, ok := s.router.Route(appKey, serviceID)
	if !ok || route.Protocol != "udp" {
		s.emitUDPLog(auth, remoteIP, serviceID, "rejected", "no route", nil, "", nil, 0, 0)
		return
	}
	s.counter.AddConn(route.AppID)
	defer s.counter.DelConn(route.AppID)

	originAddr := fmt.Sprintf("%s:%d", route.OriginIP, route.OriginPort)
	dialStart := time.Now()
	origin, err := net.Dial("udp", originAddr)
	dialMS := time.Since(dialStart).Milliseconds()
	if err != nil {
		s.emitUDPLog(auth, remoteIP, serviceID, "upstream_failed", err.Error(),
			&route, originAddr, &dialMS, 0, 0)
		return
	}
	defer origin.Close()

	var bytesIn, bytesOut int64
	timed := wrapTTFB(origin, dialStart)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // 游戏包 -> 源站 (2B长度 + 4B真实IPv4 + payload)
		defer wg.Done()
		var hdr [6]byte
		for {
			var pkt [1500]byte
			n, err := conn.Read(pkt[:])
			if n > 0 {
				binary.BigEndian.PutUint16(hdr[:2], uint16(n))
				copy(hdr[2:], ip4Bytes(remoteIP))
				buf := append(hdr[:], pkt[:n]...)
				if _, werr := origin.Write(buf); werr != nil {
					return
				}
				bytesIn += int64(n)
				s.counter.AddBytes(route.AppID, int64(n), 0)
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { // 源站 -> 游戏 (报文模式保留边界)
		defer wg.Done()
		buf := make([]byte, 2048)
		for {
			n, err := timed.Read(buf)
			if n > 0 {
				if _, werr := conn.Write(buf[:n]); werr != nil {
					return
				}
				bytesOut += int64(n)
				s.counter.AddBytes(route.AppID, 0, int64(n))
			}
			if err != nil {
				return
			}
		}
	}()
	wg.Wait()
	ttfbMS, upStatus := timed.values()
	s.emitUDPLog(auth, remoteIP, serviceID, "success", "", &route,
		originAddr, &dialMS, bytesIn, bytesOut, ttfbMS, upStatus)
}

// emitUDPLog 组装 UDP 链路日志。
func (s *UDPServer) emitUDPLog(auth *connAuth, ip, serviceID, status, reason string,
	route *Route, originAddr string, dialMS *int64, bytesIn, bytesOut int64,
	ttfbOpt ...int) {
	detail := map[string]any{"handshake": auth.authResult,
		"country_acl": auth.countryRes, "cc_policy": auth.ccResult}
	e := LogEntry{
		TraceID: auth.traceID, AppID: auth.appID, ServiceID: serviceID,
		Protocol: "udp", ClientIP: ip, Country: auth.country,
		ConnectedAt: auth.connected.Format("2006-01-02 15:04:05.000"),
		AuthResult:  auth.authResult, CountryResult: auth.countryRes, CCResult: auth.ccResult,
		BytesIn: bytesIn, BytesOut: bytesOut, Status: status, CloseReason: reason,
		DurationMS: time.Since(auth.connected).Milliseconds(),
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
	if len(ttfbOpt) >= 1 && ttfbOpt[0] > 0 {
		e.UpstreamFirstByteMS = ttfbOpt[0]
		detail["origin_first_byte_ms"] = ttfbOpt[0]
	}
	if len(ttfbOpt) >= 2 && ttfbOpt[1] > 0 {
		e.UpstreamStatus = ttfbOpt[1]
		detail["origin_http_status"] = ttfbOpt[1]
	}
	raw, _ := json.Marshal(detail)
	e.Detail = string(raw)
	s.logs.Push(e)
}

func readFullKCP(r net.Conn, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
		if n == 0 {
			return total, fmt.Errorf("kcp read no progress")
		}
	}
	return total, nil
}

func ip4Bytes(ip string) []byte {
	b := net.ParseIP(ip).To4()
	if b == nil {
		return make([]byte, 4)
	}
	return b
}

func deriveKCPKey(secret string) []byte {
	sum := sha256.Sum256([]byte("gameshield-kcp|" + secret))
	return sum[:]
}
