package goshield

import (
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"github.com/xtaci/smux"

	"gameshield/internal/protocol"
)

// tunnel TLS/TCP + smux 多路复用隧道。
type tunnel struct {
	mu      sync.Mutex
	conn    net.Conn
	sess    *smux.Session
	node    Node
	created time.Time
	closed  bool
}

// buildTunnel 竞速选节点 -> (TLS) -> 发送 32B 强鉴权握手 -> 建立 smux 会话。
func (c *Client) buildTunnel() (*tunnel, error) {
	node, rtt, err := c.pickNode()
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("%s:%d", node.IP, node.TCPPort)
	dialer := &net.Dialer{Timeout: 5 * time.Second}

	var raw net.Conn
	if c.opts.TLSServerName != "" {
		raw, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{
			ServerName: c.opts.TLSServerName,
			MinVersion: tls.VersionTLS12,
		})
	} else {
		raw, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		c.ban(node.IP, 30*time.Second)
		return nil, fmt.Errorf("goshield: dial %s: %w", addr, err)
	}

	// 首包强鉴权: 32字节动态握手头
	hs := protocol.BuildHandshake(c.appKey, c.appSecret, time.Now().Unix(), protocol.RandomNonce())
	if _, err := raw.Write(hs); err != nil {
		raw.Close()
		c.ban(node.IP, 30*time.Second)
		return nil, fmt.Errorf("goshield: handshake: %w", err)
	}
	// 网关不回复, 直接进入 smux 协商 (握手失败即断开)
	_ = raw.SetDeadline(time.Time{})

	sess, err := smux.Client(raw, smux.DefaultConfig())
	if err != nil {
		raw.Close()
		c.ban(node.IP, 30*time.Second)
		return nil, fmt.Errorf("goshield: smux: %w", err)
	}
	log.Printf("[goshield] tunnel established via %s (rtt %dms)", node.IP, rtt.Milliseconds())
	return &tunnel{conn: raw, sess: sess, node: *node, created: time.Now()}, nil
}

// openStream 打开业务流并发送 ServiceID 标签。
func (t *tunnel) openStream(serviceID string) (net.Conn, error) {
	t.mu.Lock()
	sess := t.sess
	t.mu.Unlock()
	if sess == nil || sess.IsClosed() {
		return nil, fmt.Errorf("goshield: tunnel closed")
	}
	stream, err := sess.OpenStream()
	if err != nil {
		return nil, err
	}
	if err := protocol.WriteFrame(stream, serviceID); err != nil {
		stream.Close()
		return nil, err
	}
	return stream, nil
}

func (t *tunnel) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	t.closed = true
	if t.sess != nil {
		_ = t.sess.Close()
	}
	if t.conn != nil {
		_ = t.conn.Close()
	}
}

func (t *tunnel) isClosed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.closed || t.sess.IsClosed()
}

// activeStreams 当前隧道上还活着的业务流数量 (长连接 / WebSocket 各占一条)。
// 旧隧道退役时用它判断「还能不能安全关闭」。
func (t *tunnel) activeStreams() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.sess == nil || t.sess.IsClosed() {
		return 0
	}
	return t.sess.NumStreams()
}

// serveLocal 本地端口监听: 127.0.0.1:localPort -> 隧道。
// proto = tcp: 本地 TCP 监听 (经 smux 多路复用)
// proto = udp: 本地 UDP 监听 (经 KCP 加速隧道)
func (c *Client) serveLocal(proto, serviceID string, localPort int) error {
	addr := fmt.Sprintf("127.0.0.1:%d", localPort)
	if proto == "udp" {
		pc, err := net.ListenPacket("udp", addr)
		if err != nil {
			return fmt.Errorf("goshield: local listen %s: %w", addr, err)
		}
		log.Printf("[goshield] service %q (udp) -> %s", serviceID, addr)
		stopCh := make(chan struct{})
		go func() {
			<-c.stopCh
			close(stopCh)
			_ = pc.Close()
		}()
		go c.bridgeUDP(serviceID, pc, stopCh)
		return nil
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("goshield: local listen %s: %w", addr, err)
	}
	log.Printf("[goshield] service %q (tcp) -> %s", serviceID, addr)

	go func() {
		<-c.stopCh
		_ = ln.Close()
	}()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go c.handleLocalConn(proto, serviceID, conn)
		}
	}()
	return nil
}

// handleLocalConn 将一条本地连接桥接到隧道业务流。
func (c *Client) handleLocalConn(proto, serviceID string, local net.Conn) {
	defer local.Close()

	if proto != "tcp" {
		return
	}
	var stream net.Conn
	for attempt := 0; attempt < 2; attempt++ {
		t := c.currentTunnel()
		if t == nil {
			// 隧道不可用: 重建一次
			nt, err := c.buildTunnel()
			if err != nil {
				return
			}
			c.swapTunnel(nt)
			continue
		}
		s, err := t.openStream(serviceID)
		if err != nil {
			// 隧道可能已死: 熔断当前节点并重建
			c.ban(t.node.IP, 10*time.Second)
			nt, err2 := c.buildTunnel()
			if err2 != nil {
				return
			}
			c.swapTunnel(nt)
			continue
		}
		stream = s
		break
	}
	if stream == nil {
		return
	}
	defer stream.Close()

	// 双向桥接
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(stream, local); done <- struct{}{} }()
	go func() { _, _ = io.Copy(local, stream); done <- struct{}{} }()
	<-done
}
