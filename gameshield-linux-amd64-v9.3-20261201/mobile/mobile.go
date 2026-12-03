// Package mobile 是给 Android / iOS 用的 gomobile 绑定层。
//
// 移动端不能像桌面那样启动外部进程（sidecar），所以这里把 Go 内核直接编译成
// 动态库（Android: .aar，iOS: .xcframework），在 APP 进程内运行。
// 对外只暴露 gomobile 能识别的类型（string / int / bool / error / 本包类型），
// Kotlin 与 Swift 侧看到的 API 完全对称。
//
// 构建方式见 package-mobile.sh，用法见 sdk/mobile/INTEGRATION-MOBILE.md。
//
// 典型流程（Kotlin）：
//
//	val c = Mobile.newClient(appKey, appSecret)
//	c.setScheduler("https://shield-a.yourgame.com,https://shield-b.yourgame.com")
//	c.setEnableUDP(false)
//	c.setLogger(logger)
//	if (c.start() == null) {          // null 表示成功
//	    c.addTCP("login", 7777)       // 游戏连 127.0.0.1:7777
//	}
package mobile

import (
	"errors"
	"io"
	"log"
	"strings"
	"sync"

	"gameshield/sdk/goshield"
)

// Logger 日志回调。Kotlin/Swift 侧实现这个接口即可拿到 SDK 内部日志。
type Logger interface {
	OnLog(line string)
}

// Client 移动端客户端。一个 APP 进程只创建一个实例。
type Client struct {
	mu        sync.Mutex
	appKey    string
	appSecret string

	scheduler string
	kcpKey    string
	publicKey string
	enableUDP bool
	logger    Logger

	gs *goshield.Client
}

// NewClient 创建客户端（不连接）。appKey/appSecret 从控制台「APP 租户」获取。
func NewClient(appKey, appSecret string) *Client {
	return &Client{
		appKey:    appKey,
		appSecret: appSecret,
		enableUDP: false, // 移动端默认只走 TCP，省电省流量；需要 UDP 再显式开
	}
}

// SetScheduler 设置调度中心。多个地址用逗号分隔，按顺序尝试、自动切换。
func (c *Client) SetScheduler(urls string) {
	c.mu.Lock()
	c.scheduler = strings.TrimSpace(urls)
	c.mu.Unlock()
}

// SetKCPKey 设置 KCP 密钥（与节点 edge.yaml 的 kcp_key 一致）。只用 TCP 时不用设。
func (c *Client) SetKCPKey(key string) {
	c.mu.Lock()
	c.kcpKey = strings.TrimSpace(key)
	c.mu.Unlock()
}

// SetPublicKey 固定调度响应验签公钥（hex）。留空表示使用响应自带公钥。
func (c *Client) SetPublicKey(hexKey string) {
	c.mu.Lock()
	c.publicKey = strings.TrimSpace(hexKey)
	c.mu.Unlock()
}

// SetEnableUDP 是否启用 UDP(KCP) 加速。默认 false（纯 TCP）。
func (c *Client) SetEnableUDP(v bool) {
	c.mu.Lock()
	c.enableUDP = v
	c.mu.Unlock()
}

// SetLogger 设置日志回调，传 nil 表示不输出。
// 建议在 Start 之前设置，否则启动阶段的日志拿不到。
func (c *Client) SetLogger(l Logger) {
	c.mu.Lock()
	c.logger = l
	c.mu.Unlock()
}

// Start 拉调度、选节点、建隧道。约 200ms，建议放在后台线程/协程调用。
// 返回 nil 表示成功。
func (c *Client) Start() error {
	c.mu.Lock()
	if c.gs != nil {
		c.mu.Unlock()
		return errors.New("gameshield: already started")
	}
	if strings.TrimSpace(c.appKey) == "" || strings.TrimSpace(c.appSecret) == "" {
		c.mu.Unlock()
		return errors.New("gameshield: appKey/appSecret is required")
	}
	opts := []func(*goshield.Options){}
	if c.scheduler != "" {
		opts = append(opts, goshield.WithSchedulerURL(c.scheduler))
	}
	if c.kcpKey != "" {
		opts = append(opts, goshield.WithKCPKey(c.kcpKey))
	}
	if c.publicKey != "" {
		pk := c.publicKey
		opts = append(opts, func(o *goshield.Options) { o.SchedulePubKey = pk })
	}
	if c.enableUDP {
		opts = append(opts, goshield.WithUDP())
	}
	// 终端类型标记为 android/ios，控制台「活跃终端」能区分来源
	opts = append(opts, goshield.WithTerminal("", "mobile", ""))
	logger := c.logger
	c.mu.Unlock()

	if logger != nil {
		// 把 SDK 内部 log.Printf 的输出接到回调上
		log.SetOutput(logWriter{logger: logger})
	}

	gs := goshield.New(c.appKey, c.appSecret, opts...)
	if err := gs.Start(); err != nil {
		return err
	}

	c.mu.Lock()
	c.gs = gs
	c.mu.Unlock()
	return nil
}

// AddTCP 为 TCP 业务分配本地端口。ServiceID 必须与控制台「转发规则」一致。
// 之后游戏连接 127.0.0.1:port 即可。
func (c *Client) AddTCP(serviceID string, port int) error {
	gs := c.instance()
	if gs == nil {
		return errors.New("gameshield: not started")
	}
	return gs.StartLocalPort(serviceID, port)
}

// AddUDP 为 UDP 业务分配本地端口（KCP 加速）。需要先 SetEnableUDP(true)。
func (c *Client) AddUDP(serviceID string, port int) error {
	gs := c.instance()
	if gs == nil {
		return errors.New("gameshield: not started")
	}
	return gs.StartLocalUDP(serviceID, port)
}

// Healthy 隧道是否可用。用于「切后台回来 / 网络切换后」做健康检查，
// 返回 false 时业务重连本地端口即可（SDK 会自动重建隧道）。
func (c *Client) Healthy() bool {
	gs := c.instance()
	if gs == nil {
		return false
	}
	return gs.Healthy()
}

// NodeIP 当前使用的节点 IP（排障展示用），未建立隧道时返回空串。
func (c *Client) NodeIP() string {
	gs := c.instance()
	if gs == nil {
		return ""
	}
	return gs.NodeIP()
}

// Ping 探活：隧道可用返回 true。等价于 Healthy，保留是为了和 Java/Go 侧命名一致。
func (c *Client) Ping() bool {
	return c.Healthy()
}

// IsRunning 是否已启动且未关闭。
func (c *Client) IsRunning() bool {
	return c.instance() != nil
}

// Close 关闭全部隧道与本地监听。APP 退出时调用。
func (c *Client) Close() {
	c.mu.Lock()
	gs := c.gs
	c.gs = nil
	c.mu.Unlock()
	if gs != nil {
		gs.Close()
	}
}

func (c *Client) instance() *goshield.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gs
}

// logWriter 把 log 输出按行转给 Logger。
type logWriter struct {
	logger Logger
}

func (w logWriter) Write(p []byte) (int, error) {
	if w.logger != nil {
		for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
			if strings.TrimSpace(line) != "" {
				w.logger.OnLog(line)
			}
		}
	}
	return len(p), nil
}

// 确保 logWriter 满足 io.Writer（编译期断言）。
var _ io.Writer = logWriter{}
