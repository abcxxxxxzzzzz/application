// Package config 统一加载 YAML 配置, 启动时校验必填项 (fail fast)。
package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ConsoleConfig 控制中心配置。
type ConsoleConfig struct {
	ListenAddr          string        `yaml:"listen_addr"`
	AdminTokenTTL       time.Duration `yaml:"admin_token_ttl"`
	NodeToken           string        `yaml:"node_token"`
	MySQL               MySQLConfig   `yaml:"mysql"`
	SchedulerPrivateKey string        `yaml:"scheduler_private_key"`
	OSSPushURL          string        `yaml:"oss_push_url"`
	CORSOrigins         []string      `yaml:"cors_origins"`
	NodeOfflineAfter    time.Duration `yaml:"node_offline_after"` // 心跳超时判定离线, 默认30s
	// 来源城市解析 (本地 CIDR 表 -> 本地 mmdb 库 -> HTTP API 兜底)
	GeoIPCIDRFile   string        `yaml:"geoip_cidr_file"`
	GeoIPMMDBFile   string        `yaml:"geoip_mmdb_file"`
	GeoIPURL        string        `yaml:"geoip_url"`
	GeoIPCacheTTL   time.Duration `yaml:"geoip_cache_ttl"`
	GeoIPAPIQPM     int           `yaml:"geoip_api_qpm"`     // 三方接口每分钟上限, 0=默认40, 负数=不限
	GeoIPAPITimeout time.Duration `yaml:"geoip_api_timeout"` // 单次三方请求超时, 默认 800ms
}

// EdgeConfig 边缘节点网关配置。
type EdgeConfig struct {
	NodeID             int64         `yaml:"node_id"`
	NodeToken          string        `yaml:"node_token"`
	ConsoleURL         string        `yaml:"console_url"`
	TCPListen          string        `yaml:"tcp_listen"`
	UDPListen          string        `yaml:"udp_listen"`
	GABackendTCPListen string        `yaml:"ga_backend_tcp_listen"` // GA 回源专用监听, 逗号分隔多个端口, 强制解析 PP 头; 留空不启用
	FirstPacketTimeout time.Duration `yaml:"first_packet_timeout"`
	ReplayWindow       int64         `yaml:"replay_window"`
	KCPKey             string        `yaml:"kcp_key"`
	// EnableUDP 是否启用 UDP(KCP) 接入。客户端只用 TCP 隧道时置 false,
	// 节点不再监听 udp_listen, 也就不需要配置 kcp_key。默认 true。
	EnableUDP           bool          `yaml:"enable_udp"`
	FloodThreshold      int           `yaml:"flood_threshold"`
	BanExpire           time.Duration `yaml:"ban_expire"`
	EnableProxyProtocol bool          `yaml:"enable_proxy_protocol"` // 上游有 LB 时才开启

	// GeoIP 来源国家解析 (本地 CIDR 表 / 本地 mmdb 优先, HTTP API 兜底, 结果缓存)
	GeoIPCIDRFile   string        `yaml:"geoip_cidr_file"`
	GeoIPMMDBFile   string        `yaml:"geoip_mmdb_file"`
	GeoIPURL        string        `yaml:"geoip_url"`
	GeoIPCacheTTL   time.Duration `yaml:"geoip_cache_ttl"`
	GeoIPAPIQPM     int           `yaml:"geoip_api_qpm"`
	GeoIPAPITimeout time.Duration `yaml:"geoip_api_timeout"`

	HeartbeatInterval time.Duration `yaml:"heartbeat_interval"` // 默认5s
	LogFlushInterval  time.Duration `yaml:"log_flush_interval"` // 默认5s
}

// MySQLConfig 数据库连接。
type MySQLConfig struct {
	DSN          string `yaml:"dsn"`
	MaxOpenConns int    `yaml:"max_open_conns"`
	MaxIdleConns int    `yaml:"max_idle_conns"`
}

// LoadConsole 加载控制中心配置。
func LoadConsole(path string) (*ConsoleConfig, error) {
	c := &ConsoleConfig{
		ListenAddr:       ":8080",
		AdminTokenTTL:    12 * time.Hour,
		NodeOfflineAfter: 30 * time.Second,
		GeoIPCacheTTL:    24 * time.Hour,
		GeoIPAPIQPM:      40,
		GeoIPAPITimeout:  800 * time.Millisecond,
	}
	if err := load(path, c); err != nil {
		return nil, err
	}
	if c.MySQL.DSN == "" {
		return nil, fmt.Errorf("config: mysql.dsn is required")
	}
	c.MySQL.DSN = withFoundRows(c.MySQL.DSN)
	return c, nil
}

// withFoundRows 在 DSN 中强制开启 clientFoundRows。
//
// 背景: MySQL 的 UPDATE 默认返回「实际变更的行数」, 内容没变化时就是 0。
// 代码里大量用 `RowsAffected()==0` 判断「记录不存在」, 不加这个标志会出现
// 「节点心跳 404」「保存设置报不存在」这类假故障 —— 尤其是心跳这种
// 负载值经常不变的场景, 几乎必然触发。
//
// 开启后 UPDATE 返回「匹配到的行数」, 记录存在就是 >=1, 语义才正确。
// 用户自己写了 clientFoundRows=false 也会被纠正, 避免踩坑。
func withFoundRows(dsn string) string {
	base, query, hasQuery := strings.Cut(dsn, "?")
	if !hasQuery {
		return base + "?clientFoundRows=true"
	}
	parts := strings.Split(query, "&")
	kept := make([]string, 0, len(parts)+1)
	for _, p := range parts {
		if p == "" {
			continue
		}
		if k, _, _ := strings.Cut(p, "="); k == "clientFoundRows" {
			continue // 丢掉旧值, 下面统一追加
		}
		kept = append(kept, p)
	}
	kept = append(kept, "clientFoundRows=true")
	return base + "?" + strings.Join(kept, "&")
}

// LoadEdge 加载节点网关配置。
func LoadEdge(path string) (*EdgeConfig, error) {
	c := &EdgeConfig{
		TCPListen:          ":9001",
		UDPListen:          ":9002",
		EnableUDP:          true,
		FirstPacketTimeout: 2 * time.Second,
		ReplayWindow:       30,
		FloodThreshold:     100,
		BanExpire:          24 * time.Hour,
		GeoIPCacheTTL:      24 * time.Hour,
		GeoIPAPIQPM:        40,
		GeoIPAPITimeout:    800 * time.Millisecond,
		HeartbeatInterval:  5 * time.Second,
		LogFlushInterval:   5 * time.Second,
	}
	if err := load(path, c); err != nil {
		return nil, err
	}
	if c.NodeID == 0 {
		return nil, fmt.Errorf("config: node_id is required")
	}
	if c.ConsoleURL == "" {
		return nil, fmt.Errorf("config: console_url is required")
	}
	if c.NodeToken == "" {
		return nil, fmt.Errorf("config: node_token is required")
	}
	// 只用 TCP 隧道时 enable_udp: false, 此时 kcp_key 可以不配
	if c.EnableUDP && c.KCPKey == "" {
		return nil, fmt.Errorf("config: kcp_key is required (若只用 TCP 隧道, 置 enable_udp: false 后可不配)")
	}
	return c, nil
}

func load(path string, v any) error {
	if path == "" {
		return fmt.Errorf("config: config path is required (use -c)")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("config: read %s: %w", path, err)
	}
	if err := yaml.Unmarshal(data, v); err != nil {
		return fmt.Errorf("config: parse %s: %w", path, err)
	}
	return nil
}
