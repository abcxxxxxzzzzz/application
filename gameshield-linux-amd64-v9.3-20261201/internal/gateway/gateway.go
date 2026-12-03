package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"gameshield/internal/config"
	"gameshield/internal/geoip"
)

// Gateway 边缘节点网关主程序。
type Gateway struct {
	cfg     *config.EdgeConfig
	router  *Router
	acl     *ACLManager
	counter *StatsCounter
	logs    *LogSink
	logger  *slog.Logger
	client  *http.Client
}

// New 组装网关 (GeoIP 初始化失败则拒绝启动)。
func New(cfg *config.EdgeConfig, logger *slog.Logger) (*Gateway, error) {
	geo, err := geoip.NewWithOptions(geoip.Options{
		CIDRFile:   cfg.GeoIPCIDRFile,
		MMDBFile:   cfg.GeoIPMMDBFile,
		APIURL:     cfg.GeoIPURL,
		CacheTTL:   cfg.GeoIPCacheTTL,
		APIQPM:     cfg.GeoIPAPIQPM,
		APITimeout: cfg.GeoIPAPITimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("gateway: geoip: %w", err)
	}
	st := geo.Stats()
	logger.Info("geoip 已加载",
		"cidr_ranges", st.CIDRRanges, "mmdb_files", st.MMDBFiles,
		"mmdb_type", st.MMDBType, "api", st.APIMode)
	g := &Gateway{
		cfg: cfg, router: NewRouter(), counter: NewStatsCounter(),
		logger: logger, client: &http.Client{Timeout: 10 * time.Second},
	}
	g.logs = NewLogSink(cfg.ConsoleURL, cfg.NodeID, logger)
	g.acl = NewACLManager(cfg.NodeID, geo, logger, g.reportViolation)
	return g, nil
}

// Run 启动全部组件, 阻塞直至 ctx 取消。
func (g *Gateway) Run(ctx context.Context) error {
	// 启动前同步路由与策略, 拿不到密钥则拒绝服务 (fail fast)
	if err := g.syncRoutes(ctx); err != nil {
		return fmt.Errorf("gateway: initial route sync: %w", err)
	}

	errCh := make(chan error, 3)
	go func() {
		if err := NewTCPServer(g.cfg, g.router, g.acl, g.counter, g.logs, g.logger).Serve(ctx); err != nil {
			select {
			case errCh <- err:
			default:
			}
		}
	}()
	// UDP(KCP) 接入: 客户端只用 TCP 隧道时 enable_udp: false, 这里不监听也不占端口
	if g.cfg.EnableUDP {
		go func() {
			if err := NewUDPServer(g.cfg, g.router, g.acl, g.counter, g.logs, g.logger).Serve(ctx); err != nil {
				select {
				case errCh <- err:
				default:
				}
			}
		}()
	} else {
		g.logger.Info("UDP 接入已关闭 (enable_udp: false), 仅提供 TCP 隧道")
	}
	// GA 回源专用监听: 支持逗号分隔多个端口 (不同 GA 入口可回源到不同端口),
	// 每个端口都强制解析 PP 头, 还原经 GA 接入的玩家真实 IP。
	for _, addr := range splitListens(g.cfg.GABackendTCPListen) {
		addr := addr
		go func() {
			if err := NewGATCPServer(g.cfg, addr,
				g.router, g.acl, g.counter, g.logs, g.logger).Serve(ctx); err != nil {
				select {
				case errCh <- err:
				default:
				}
			}
		}()
	}
	go g.syncLoop(ctx)
	go g.reportLoop(ctx)
	go g.heartbeatLoop(ctx)
	go g.logs.Run(ctx, g.cfg.LogFlushInterval)

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		g.logger.Info("gateway: shutting down")
		return nil
	}
}

// syncLoop 每 10 秒拉取路由表、密钥与策略。
func (g *Gateway) syncLoop(ctx context.Context) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := g.syncRoutes(ctx); err != nil {
				g.logger.Warn("gateway: route/policy sync failed", "err", err)
			}
		}
	}
}

// syncRoutes 调用控制中心 /internal/routes。
func (g *Gateway) syncRoutes(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		g.cfg.ConsoleURL+"/internal/routes?node_id="+formatNodeID(g.cfg.NodeID), nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Node-Token", g.cfg.NodeToken)
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("console returned %d", resp.StatusCode)
	}
	var envelope struct {
		Data RoutesPayload `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return err
	}
	payload := envelope.Data
	g.router.Update(&payload)
	g.acl.Update(payload.Policies)
	g.logger.Info("gateway: routes & policies synced",
		"secrets", len(payload.Secrets), "routes", len(payload.Routes),
		"blacklist", len(payload.Policies.Blacklist),
		"country_acl", len(payload.Policies.CountryACL),
		"cc", len(payload.Policies.CCPolicies))
	return nil
}

// heartbeatLoop 周期上报节点可用性 (控制中心据此调度与标记离线)。
func (g *Gateway) heartbeatLoop(ctx context.Context) {
	interval := g.cfg.HeartbeatInterval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()

	var lastNewConns int64
	// 用来自检心跳结果: 404 表示控制中心里没有这个 node_id,
	// 之前静默失败, 运维只能从控制台日志里翻。现在只在状态变化时告警, 避免刷屏。
	var lastBadStatus int
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			_, newConns, blocked := g.counter.Totals()
			rps := (newConns - lastNewConns) / int64(interval.Seconds())
			if rps < 0 {
				rps = 0
			}
			lastNewConns = newConns

			// 探测控制中心 RTT 作为链路质量指标
			latency := g.probeLatency(ctx)
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			memPct := int(ms.Sys / (1024 * 1024 * 128)) // 粗略估算, 上限裁剪
			if memPct > 100 {
				memPct = 100
			}

			body, _ := json.Marshal(map[string]any{
				"node_id":     g.cfg.NodeID,
				"connections": currentActive(g.counter),
				"new_conns":   newConns,
				"rps":         rps,
				"cpu_pct":     0, // 用户态无可靠 CPU 指标, 由部署侧 agent 补充
				"mem_pct":     memPct,
				"latency_ms":  latency,
				"blocked":     blocked,
			})
			req, err := http.NewRequestWithContext(ctx, http.MethodPost,
				g.cfg.ConsoleURL+"/internal/node/heartbeat", bytes.NewReader(body))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Node-Token", g.cfg.NodeToken)
			resp, err := g.client.Do(req)
			if err != nil {
				g.logger.Warn("gateway: heartbeat failed", "err", err)
				continue
			}
			// 服务端返回非 2xx 必须让运维看见, 否则节点「看起来在跑」但调度里永远离线
			if resp.StatusCode != http.StatusOK {
				if resp.StatusCode != lastBadStatus {
					g.logger.Error("gateway: heartbeat rejected",
						"status", resp.StatusCode, "node_id", g.cfg.NodeID,
						"hint", heartbeatHint(resp.StatusCode, g.cfg.NodeID))
					lastBadStatus = resp.StatusCode
				}
			} else if lastBadStatus != 0 {
				g.logger.Info("gateway: heartbeat recovered", "node_id", g.cfg.NodeID)
				lastBadStatus = 0
			}
			resp.Body.Close()
		}
	}
}

// heartbeatHint 把常见的非 2xx 状态翻成可执行的排查建议。
func heartbeatHint(status int, nodeID int64) string {
	switch status {
	case http.StatusNotFound:
		return "控制台没有 node_id=" + strconv.FormatInt(nodeID, 10) +
			" 的节点：去控制台「节点集群」新建节点，把返回的 ID 填到 deploy/edge.yaml 的 node_id"
	case http.StatusUnauthorized:
		return "node_token 与控制中心不一致：核对 deploy/edge.yaml 与 deploy/console.yaml 的 node_token"
	case http.StatusUnprocessableEntity:
		return "请求体不合法（node_id 不能为 0），检查 deploy/edge.yaml 的 node_id"
	default:
		return "控制中心返回异常，查看控制台日志与服务健康状态"
	}
}

// probeLatency 测量到控制中心的 HTTP RTT (毫秒)。
func (g *Gateway) probeLatency(ctx context.Context) int64 {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		g.cfg.ConsoleURL+"/health", nil)
	if err != nil {
		return 0
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return time.Since(start).Milliseconds()
}

// reportViolation 违规上报: 控制中心写安全事件 + 按 ban 标记写 IP 黑名单。
func (g *Gateway) reportViolation(v Violation) {
	body, _ := json.Marshal(v)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		g.cfg.ConsoleURL+"/internal/violations", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Node-Token", g.cfg.NodeToken)
	resp, err := g.client.Do(req)
	if err != nil {
		g.logger.Warn("gateway: violation report failed", "err", err)
		return
	}
	resp.Body.Close()
}

// reportLoop 每 30 秒上报流量统计。
func (g *Gateway) reportLoop(ctx context.Context) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			g.report(ctx)
		}
	}
}

func (g *Gateway) report(ctx context.Context) {
	snap := g.counter.Snapshot()
	if len(snap) == 0 {
		return
	}
	payload := map[string]any{"node_id": g.cfg.NodeID, "stats": snap}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		g.cfg.ConsoleURL+"/internal/report", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Node-Token", g.cfg.NodeToken)
	resp, err := g.client.Do(req)
	if err != nil {
		g.logger.Warn("gateway: report failed", "err", err)
		return
	}
	resp.Body.Close()
}

// splitListens 拆分逗号分隔的监听地址, 去空去重。
func splitListens(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" && !seen[part] {
			seen[part] = true
			out = append(out, part)
		}
	}
	return out
}

func formatNodeID(id int64) string {
	return fmt.Sprintf("%d", id)
}

func currentActive(c *StatsCounter) int64 {
	active, _, _ := c.Totals()
	return active
}
