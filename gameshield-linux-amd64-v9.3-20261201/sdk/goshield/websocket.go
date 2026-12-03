package goshield

// 本地 WebSocket 长连接网关 — 把本地浏览器的 WS 连接桥接到盾隧道业务流。
// 仅用标准库实现 RFC6455 服务端子集 (text/binary/ping/pong/close), 无第三方依赖。

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// WSConn 表示一路 WS 长连接, 业务数据通过 c.Dial(serviceID) 的隧道流承载。
type WSConn struct {
	net.Conn
	rw *bufio.ReadWriter
	mu sync.Mutex
}

// StartLocalWS 在本地启动 WebSocket 服务, 接受 ws://127.0.0.1:port/path,
// 每个连接对应一条游戏盾长连接业务流 (serviceID 决定回源目标)。
func (c *Client) StartLocalWS(serviceID string, localPort int, path string) error {
	if path == "" {
		path = "/"
	}
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			http.Error(w, "websocket upgrade required", http.StatusBadRequest)
			return
		}
		ws, err := upgradeWS(w, r)
		if err != nil {
			log.Printf("[goshield] ws upgrade failed: %v", err)
			return
		}
		defer ws.Close()

		stream, err := c.Dial(serviceID)
		if err != nil {
			log.Printf("[goshield] ws dial tunnel failed: %v", err)
			return
		}
		defer stream.Close()
		_ = stream.SetDeadline(time.Time{})

		// 双向桥接: WS 帧 <-> 隧道字节流
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = io.Copy(stream, ws) // 隧道写: WS 帧解出的 payload
		}()
		go func() {
			defer wg.Done()
			buf := make([]byte, 32*1024)
			for {
				n, err := stream.Read(buf)
				if n > 0 {
					if werr := ws.WriteMessage(2, buf[:n]); werr != nil {
						return
					}
				}
				if err != nil {
					return
				}
			}
		}()
		wg.Wait()
	})
	addr := fmt.Sprintf("127.0.0.1:%d", localPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("goshield: ws listen %s: %w", addr, err)
	}
	log.Printf("[goshield] service %q (websocket) -> ws://%s%s", serviceID, addr, path)
	go func() {
		<-c.stopCh
		_ = ln.Close()
	}()
	go func() {
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		_ = srv.Serve(ln)
	}()
	return nil
}

// upgradeWS 完成 RFC6455 握手, 返回只读解帧 + 写帧的连接视图。
func upgradeWS(w http.ResponseWriter, r *http.Request) (*WSConn, error) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if key == "" {
		return nil, errors.New("missing Sec-WebSocket-Key")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("hijack unsupported")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(key + wsGUID))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	_, _ = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\n"+
		"Upgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Accept: %s\r\n\r\n", accept)
	if err := rw.Flush(); err != nil {
		conn.Close()
		return nil, err
	}
	return &WSConn{Conn: conn, rw: rw}, nil
}

// Read 实现 io.Reader: 解出 WS 帧 payload (自动响应 ping)。
func (ws *WSConn) Read(p []byte) (int, error) {
	for {
		header, err := ws.rw.Reader.Peek(2)
		if err != nil {
			return 0, err
		}
		b1, b2 := header[0], header[1]
		opcode := b1 & 0x0F
		masked := b2&0x80 != 0
		length := int(b2 & 0x7F)
		nhead := 2
		if length == 126 {
			ext, err := ws.rw.Reader.Peek(4)
			if err != nil {
				return 0, err
			}
			length = int(binary.BigEndian.Uint16(ext[2:4]))
			nhead = 4
		} else if length == 127 {
			ext, err := ws.rw.Reader.Peek(10)
			if err != nil {
				return 0, err
			}
			length = int(binary.BigEndian.Uint64(ext[2:10]))
			nhead = 10
		}
		hdr := make([]byte, nhead)
		if _, err := io.ReadFull(ws.rw.Reader, hdr); err != nil {
			return 0, err
		}
		var mask []byte
		if masked {
			mask = make([]byte, 4)
			if _, err := io.ReadFull(ws.rw.Reader, mask); err != nil {
				return 0, err
			}
		}
		payload := make([]byte, length)
		if _, err := io.ReadFull(ws.rw.Reader, payload); err != nil {
			return 0, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		switch opcode {
		case 0x1, 0x2, 0x0: // text / binary / continuation
			if len(p) < len(payload) {
				return 0, fmt.Errorf("goshield: ws buffer too small (%d < %d)", len(p), len(payload))
			}
			copy(p, payload)
			return len(payload), nil
		case 0x8: // close
			return 0, io.EOF
		case 0x9: // ping -> pong
			_ = ws.WriteMessage(0xA, payload)
			continue
		case 0xA: // pong
			continue
		default:
			continue
		}
	}
}

// WriteMessage 写一帧 WS 消息 (服务端不掩码)。
func (ws *WSConn) WriteMessage(opcode byte, payload []byte) error {
	n := len(payload)
	var hdr []byte
	switch {
	case n < 126:
		hdr = []byte{0x80 | opcode, byte(n)}
	case n <= 65535:
		hdr = []byte{0x80 | opcode, 126, byte(n >> 8), byte(n)}
	default:
		hdr = []byte{0x80 | opcode, 127, 0, 0, 0, 0, 0, 0, 0, 0}
		binary.BigEndian.PutUint64(hdr[2:], uint64(n))
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if _, err := ws.rw.Writer.Write(hdr); err != nil {
		return err
	}
	if _, err := ws.rw.Writer.Write(payload); err != nil {
		return err
	}
	return ws.rw.Writer.Flush()
}

// Dial 返回一条到 serviceID 的长连接 TCP socket (smux 业务流),
// 调用方可直接在上面读写私有协议, 生命周期由调用方管理。
func (c *Client) Dial(serviceID string) (net.Conn, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		t := c.currentTunnel()
		if t == nil {
			nt, err := c.buildTunnel()
			if err != nil {
				return nil, err
			}
			c.swapTunnel(nt)
			continue
		}
		stream, err := t.openStream(serviceID)
		if err != nil {
			c.ban(t.node.IP, 10*time.Second)
			nt, err2 := c.buildTunnel()
			if err2 != nil {
				return nil, err2
			}
			c.swapTunnel(nt)
			lastErr = err
			continue
		}
		return stream, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("goshield: dial tunnel unavailable")
}
