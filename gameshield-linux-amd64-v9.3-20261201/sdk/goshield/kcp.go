package goshield

import (
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	kcp "github.com/xtaci/kcp-go/v5"

	"gameshield/internal/protocol"
)

// kcpTunnel KCP + AES + FEC UDP 加速隧道 (报文模式, 保留边界)。
type kcpTunnel struct {
	mu     sync.Mutex
	conn   *kcp.UDPSession
	node   Node
	bound  bool
	closed bool
}

// buildKCPTunnel 建立 UDP 加速隧道: KCP 竞速握手。
func (c *Client) buildKCPTunnel() (*kcpTunnel, error) {
	node, _, err := c.pickNode()
	if err != nil {
		return nil, err
	}
	addr := fmt.Sprintf("%s:%d", node.IP, node.UDPPort)
	// 参数与网关对称: dataShards=10, parityShards=3 (FEC)
	block, err := kcp.NewAESBlockCrypt(c.kcpKey())
	if err != nil {
		return nil, fmt.Errorf("goshield: kcp key: %w", err)
	}
	conn, err := kcp.DialWithOptions(addr, block, 10, 3)
	if err != nil {
		c.ban(node.IP, 30*time.Second)
		return nil, fmt.Errorf("goshield: kcp dial %s: %w", addr, err)
	}
	conn.SetStreamMode(false) // 报文模式, 保留边界

	// 首包强鉴权: 32字节动态握手头 (单包)
	hs := protocol.BuildHandshake(c.appKey, c.appSecret, time.Now().Unix(), protocol.RandomNonce())
	if _, err := conn.Write(hs); err != nil {
		conn.Close()
		return nil, fmt.Errorf("goshield: kcp handshake: %w", err)
	}
	log.Printf("[goshield] udp tunnel established via %s", node.IP)
	return &kcpTunnel{conn: conn, node: *node}, nil
}

// bindService 发送 ServiceID 业务帧 (单包)。
func (t *kcpTunnel) bindService(serviceID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.bound {
		return nil
	}
	head := []byte{1, byte(len(serviceID))}
	if _, err := t.conn.Write(append(head, serviceID...)); err != nil {
		return err
	}
	t.bound = true
	return nil
}

func (t *kcpTunnel) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	t.closed = true
	if t.conn != nil {
		_ = t.conn.Close()
	}
}

// bridgeUDP 本地游戏 UDP 端口 <-> KCP 隧道。
// 游戏每个 UDP 报文 = 一个 KCP 包, 网关保留边界转发至源站。
func (c *Client) bridgeUDP(serviceID string, pc net.PacketConn, stopCh chan struct{}) {
	// 获取或重建 UDP 隧道
	t := c.currentKCPTunnel()
	if t == nil || t.conn == nil || t.closed {
		kt, err := c.buildKCPTunnel()
		if err != nil {
			log.Printf("[goshield] udp tunnel rebuild failed: %v", err)
			return
		}
		c.swapKCPTunnel(kt)
		t = kt
	}
	if err := t.bindService(serviceID); err != nil {
		return
	}

	// 游戏包 -> KCP 隧道 (单个游戏客户端地址; 多客户端各自走独立本地端口)
	gameAddr := ""
	go func() {
		buf := make([]byte, 1500)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if gameAddr == "" {
				gameAddr = addr.String()
			}
			if _, werr := t.conn.Write(buf[:n]); werr != nil {
				return
			}
		}
	}()
	// KCP 隧道 -> 游戏
	go func() {
		buf := make([]byte, 2048)
		for {
			n, err := t.conn.Read(buf)
			if n > 0 && gameAddr != "" {
				dst, _ := net.ResolveUDPAddr("udp", gameAddr)
				_, _ = pc.WriteTo(buf[:n], dst)
			}
			if err != nil {
				return
			}
		}
	}()
	<-stopCh
}
