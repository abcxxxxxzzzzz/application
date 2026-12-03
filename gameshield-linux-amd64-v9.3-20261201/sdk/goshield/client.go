// Package goshield 游戏盾客户端 SDK (Go 内核)。
//
// 集成三步 (客户侧零 IP 配置):
//  1. gs := goshield.New(appKey, appSecret)
//  2. gs.Start() // 内置防失联调度器自动拉取节点
//  3. 游戏连接 127.0.0.1:localPort (由 gs.StartLocalPort / StartLocalUDP 分配)
package goshield

import (
	"errors"
	"log"
	"strings"
	"sync"
	"time"
)

// Client 游戏盾客户端。
type Client struct {
	appKey    string
	appSecret string
	opts      Options

	mu       sync.RWMutex
	tunnel   *tunnel    // 当前活跃隧道 (TCP/多路复用)
	kcpT     *kcpTunnel // 当前活跃 UDP 隧道
	blacklst map[string]time.Time
	nodes    []Node
	schedIdx int // 上次成功的调度中心下标
	stopCh   chan struct{}
	started  bool
	closed   bool
}

// Node 调度下发的接入节点。
type Node struct {
	IP      string `json:"ip"`
	TCPPort int    `json:"tcp_port"`
	UDPPort int    `json:"udp_port"`
	ISP     string `json:"isp"`
	Region  string `json:"region"`
	LoadPct int    `json:"load_pct"`
}

// Options 可调参数。
type Options struct {
	// SchedulerURL 单个调度地址 (兼容旧用法)。
	// 写成逗号分隔的多个地址也可以, 会被自动拆分。
	SchedulerURL string
	// SchedulerURLs 调度中心列表, 按顺序尝试, 前一个不可用自动切下一个。
	// 客户端会「粘」在最近一次成功的那个上, 不会每次都从故障地址开始试。
	SchedulerURLs []string
	OSSSeedURL    string        // 多云 OSS 静态签名 JSON 源 (兜底1)
	AnycastIPs    []string      // 兜底 Anycast IP (兜底2)
	ProbeInterval time.Duration // 隧道探测周期, 默认 3s
	RTTThreshold  time.Duration // 高延迟阈值, 默认 300ms
	GracePeriod   time.Duration // 旧隧道延迟关闭时长, 默认 3s
	// TunnelDrainMax 旧隧道上仍有活跃业务流 (长连接/WebSocket) 时最长等待多久再强制关闭,
	// 默认 5 分钟。隧道切换不会立刻掐断已建立的长连接, 而是等流自然结束。
	TunnelDrainMax time.Duration
	TLSServerName  string // 置空则使用明文 TCP (测试)
	KCPKey         string // KCP+AES 加密密钥 (须与边缘网关 kcp_key 一致)
	SchedulePubKey string // 调度响应验签公钥 (hex, 可选)
	EnableUDP      bool   // 启用 UDP 游戏加速 (KCP+AES+FEC)
	TerminalID     string // 终端唯一 ID (默认自动生成)
	ClientType     string // 终端类型: go/java/ws/android/ios/web
	ClientVersion  string // 客户端版本
}

// ErrNoNode 无可用节点。
var ErrNoNode = errors.New("goshield: 无可用节点 (候选节点全部不可达或已被熔断, 30s 后自动重试)")

// New 创建客户端 (不连接)。
func New(appKey, appSecret string, opts ...func(*Options)) *Client {
	o := Options{
		ProbeInterval:  3 * time.Second,
		RTTThreshold:   300 * time.Millisecond,
		GracePeriod:    3 * time.Second,
		TunnelDrainMax: 5 * time.Minute,
	}
	for _, f := range opts {
		f(&o)
	}
	if o.TunnelDrainMax <= 0 {
		o.TunnelDrainMax = 5 * time.Minute
	}
	return &Client{
		appKey:    appKey,
		appSecret: appSecret,
		opts:      o,
		blacklst:  map[string]time.Time{},
		stopCh:    make(chan struct{}),
	}
}

// WithSchedulerURL 设置调度 API。
// 支持逗号分隔的多个地址, 如 "https://a.example.com,https://b.example.com"。
func WithSchedulerURL(u string) func(*Options) { return func(o *Options) { o.SchedulerURL = u } }

// WithSchedulerURLs 设置多个调度中心 (主备/多活), 按顺序尝试。
func WithSchedulerURLs(urls ...string) func(*Options) {
	return func(o *Options) { o.SchedulerURLs = urls }
}

// schedulerList 返回生效的调度地址列表 (去空、去重、去尾部斜杠)。
// 同时兼容 SchedulerURL (可逗号分隔) 与 SchedulerURLs 两种写法。
func (c *Client) schedulerList() []string {
	raw := c.opts.SchedulerURLs
	if len(raw) == 0 && c.opts.SchedulerURL != "" {
		raw = strings.Split(c.opts.SchedulerURL, ",")
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		u = strings.TrimRight(strings.TrimSpace(u), "/")
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	return out
}

// schedIndex 上次成功的调度中心下标 (粘性, 避免每次都从故障地址开始试)。
func (c *Client) schedIndex() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.schedIdx
}

func (c *Client) setSchedIndex(i int) {
	c.mu.Lock()
	c.schedIdx = i
	c.mu.Unlock()
}

// WithOSSSeedURL 设置 OSS 兜底种子源。
func WithOSSSeedURL(u string) func(*Options) { return func(o *Options) { o.OSSSeedURL = u } }

// WithAnycastIPs 设置 Anycast 兜底 IP。
func WithAnycastIPs(ips ...string) func(*Options) {
	return func(o *Options) { o.AnycastIPs = ips }
}

// WithTLS 启用 TLS 隧道。
func WithTLS(serverName string) func(*Options) {
	return func(o *Options) { o.TLSServerName = serverName }
}

// WithKCPKey 设置 KCP 加密密钥 (须与边缘网关 kcp_key 一致)。
func WithKCPKey(key string) func(*Options) {
	return func(o *Options) { o.KCPKey = key }
}

// WithUDP 启用 UDP 游戏加速。
func WithUDP() func(*Options) { return func(o *Options) { o.EnableUDP = true } }

// WithTerminal 设置终端标识与类型, 用于控制台「活跃终端 / 来源终端」统计。
func WithTerminal(id, clientType, version string) func(*Options) {
	return func(o *Options) { o.TerminalID, o.ClientType, o.ClientVersion = id, clientType, version }
}

// Start 启动客户端: 拉取调度 -> 建立初始隧道 -> 启动弱网自适应循环。
func (c *Client) Start() error {
	// refreshNodes 已经产出带 "goshield:" 前缀、可自我诊断的错误信息,
	// 这里不再套一层 "scheduler failed", 否则「请求被拒」和「返回空列表」会混成一句。
	if err := c.refreshNodes(); err != nil {
		return err
	}
	t, err := c.buildTunnel()
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.tunnel = t
	c.started = true
	c.mu.Unlock()

	if c.opts.EnableUDP {
		kt, err := c.buildKCPTunnel()
		if err == nil {
			c.mu.Lock()
			c.kcpT = kt
			c.mu.Unlock()
		} // UDP 隧道失败不阻塞启动, 按 serviceID 用到时重试
	}

	go c.mbbLoop()      // 极端网络自适应: 先建后断
	go c.seedLoop()     // 定期刷新调度种子
	go c.terminalLoop() // 终端活跃心跳 (控制台统计来源终端)
	return nil
}

// StartLocalPort 为 TCP 业务分配本地端口, 游戏客户端连 127.0.0.1:localPort 即可。
func (c *Client) StartLocalPort(serviceID string, localPort int) error {
	return c.serveLocal("tcp", serviceID, localPort)
}

// StartLocalUDP 为 UDP 业务分配本地端口 (KCP 加速)。
func (c *Client) StartLocalUDP(serviceID string, localPort int) error {
	if !c.opts.EnableUDP {
		return errors.New("goshield: UDP acceleration disabled (use WithUDP)")
	}
	return c.serveLocal("udp", serviceID, localPort)
}

// Close 关闭全部隧道与本地监听。
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	close(c.stopCh)
	if c.tunnel != nil {
		c.tunnel.close()
	}
	if c.kcpT != nil {
		c.kcpT.close()
	}
}

// isBanned 检查熔断黑名单。
func (c *Client) isBanned(ip string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if until, ok := c.blacklst[ip]; ok {
		return time.Now().Before(until)
	}
	return false
}

// ban 异常节点进入临时熔断黑名单。
func (c *Client) ban(ip string, d time.Duration) {
	c.mu.Lock()
	c.blacklst[ip] = time.Now().Add(d)
	c.mu.Unlock()
}

// currentTunnel 获取当前隧道。
func (c *Client) currentTunnel() *tunnel {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.tunnel
}

// Healthy 当前隧道是否可用 (供移动端/宿主语言做健康检查)。
// 只判断隧道对象是否存活, 不发网络包, 开销极低; 真正的链路探测由 mbbLoop 负责。
func (c *Client) Healthy() bool {
	t := c.currentTunnel()
	return t != nil && !t.isClosed()
}

// NodeIP 当前使用的节点 IP (排障展示用), 未建立隧道时返回空串。
func (c *Client) NodeIP() string {
	t := c.currentTunnel()
	if t == nil {
		return ""
	}
	return t.node.IP
}

// swapTunnel 原子替换隧道, 旧隧道延迟宽限关闭 (make-before-break)。
func (c *Client) swapTunnel(nt *tunnel) {
	c.mu.Lock()
	old := c.tunnel
	c.tunnel = nt
	c.mu.Unlock()
	if old != nil {
		go c.retireTunnel(old, "tcp")
	}
}

// retireTunnel 优雅退役旧隧道。
//
// 先等 GracePeriod, 让切换瞬间正在建流的请求落定; 之后若旧隧道上还有活跃业务流
// (TCP 长连接、WebSocket、KCP 会话), 就继续等它们自然结束, 最长 TunnelDrainMax。
// 这样高延迟抖动触发的隧道切换不会把玩家的长连接全部掐断 —— 新连接走新隧道,
// 老连接在原隧道上跑完, 是真正的 make-before-break。
func (c *Client) retireTunnel(old *tunnel, kind string) {
	grace := c.opts.GracePeriod
	if grace <= 0 {
		grace = 3 * time.Second
	}
	time.Sleep(grace)

	maxWait := c.opts.TunnelDrainMax
	if maxWait <= 0 {
		maxWait = 5 * time.Minute
	}
	deadline := time.Now().Add(maxWait)
	for {
		n := old.activeStreams()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			log.Printf("[goshield] %s 旧隧道仍有 %d 条活跃流, 已达最长等待 %s, 强制关闭", kind, n, maxWait)
			break
		}
		select {
		case <-c.stopCh:
			old.close()
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	old.close()
}

// currentKCPTunnel 获取当前 UDP 隧道。
func (c *Client) currentKCPTunnel() *kcpTunnel {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.kcpT
}

// swapKCPTunnel 原子替换 UDP 隧道。
func (c *Client) swapKCPTunnel(nt *kcpTunnel) {
	c.mu.Lock()
	old := c.kcpT
	c.kcpT = nt
	c.mu.Unlock()
	if old != nil {
		time.AfterFunc(c.opts.GracePeriod, old.close)
	}
}
