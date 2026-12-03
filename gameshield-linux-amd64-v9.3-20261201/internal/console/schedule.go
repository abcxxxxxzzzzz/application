package console

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"gameshield/internal/store"
)

// offlineAfter 节点离线判定窗口。
func (s *Scheduler) offlineAfter() time.Duration {
	if s.st == nil {
		return 30 * time.Second
	}
	return s.offline
}

// Scheduler 调度中心:
//  1. 根据客户端 IP 归属地/运营商 + 节点实时负载与心跳下发最优节点列表
//  2. 服务端 Ed25519 私钥签名响应, 防篡改/防伪造调度
//  3. 推送签名结果至多云 OSS/CDN 边缘缓存, 确保调度接口本身抗 DDoS
type Scheduler struct {
	st       *store.Store
	logger   *slog.Logger
	ossURL   string
	offline  time.Duration
	priv     ed25519.PrivateKey
	pub      ed25519.PublicKey
	mu       sync.RWMutex
	ossCache []byte // 最近一次推送到 OSS 的签名快照
	// alertFn 异常通知回调 (由 Server 注入, 避免 store 层依赖通知实现)。
	alertFn func(level, typ, title, detail string, appID, nodeID int64)
}

// NewScheduler 创建调度中心, 私钥 hex 为空则自动生成。
func NewScheduler(st *store.Store, logger *slog.Logger, privHex, ossURL string, offline time.Duration) (*Scheduler, error) {
	s := &Scheduler{st: st, logger: logger, ossURL: ossURL, offline: offline}
	if privHex != "" {
		seed, err := hex.DecodeString(privHex)
		if err != nil || len(seed) != ed25519.SeedSize {
			return nil, errors.New("scheduler: invalid scheduler_private_key (need 64 hex chars)")
		}
		s.priv = ed25519.NewKeyFromSeed(seed)
	} else {
		_, s.priv, _ = ed25519.GenerateKey(rand.Reader)
	}
	s.pub = s.priv.Public().(ed25519.PublicKey)
	return s, nil
}

// PublicKeyHex 返回公钥 (供 SDK 校验签名)。
func (s *Scheduler) PublicKeyHex() string {
	return hex.EncodeToString(s.pub)
}

// SignedSchedule 签名后的调度响应。
type SignedSchedule struct {
	Payload   []byte `json:"payload"`    // 签名原文 (JSON)
	Signature string `json:"signature"`  // Ed25519 签名 hex
	PublicKey string `json:"public_key"` // 服务端公钥 hex
}

type schedulePayload struct {
	UpdatedAt string         `json:"updated_at"`
	Strategy  string         `json:"strategy"`           // 决策链路标记, 便于排障
	Area      string         `json:"area,omitempty"`     // 来源大区
	Group     string         `json:"group,omitempty"`    // 独占线路组
	Fallback  bool           `json:"fallback,omitempty"` // true=主线路不可用, 已切备用
	Reason    string         `json:"reason,omitempty"`   // nodes 为空时的原因说明 (SDK 直接透出)
	Nodes     []scheduleNode `json:"nodes"`
	ExpiresAt int64          `json:"expires_at"`
}

// schedulePort GA 端口映射 (一个 GA 入口的多个监听端口)。
type schedulePort struct {
	ServiceID string `json:"service_id,omitempty"`
	Protocol  string `json:"protocol"`
	Port      int    `json:"port"`
}

type scheduleNode struct {
	ID            int64          `json:"id"`
	IP            string         `json:"ip"`
	TCPPort       int            `json:"tcp_port"`
	UDPPort       int            `json:"udp_port"`
	ISP           string         `json:"isp"`
	Region        string         `json:"region"`
	Area          string         `json:"area,omitempty"`
	Country       string         `json:"country"`
	LoadPct       int            `json:"load_pct"`
	Weight        int            `json:"weight"`
	Role          string         `json:"role"`             // ga / primary / default / backup
	Priority      int            `json:"priority"`         // 越小越优先
	ViaGA         bool           `json:"via_ga,omitempty"` // true=GA 加速入口
	BackendNodeID int64          `json:"backend_node_id,omitempty"`
	Ports         []schedulePort `json:"ports,omitempty"`    // GA 多端口映射
	Fallback      bool           `json:"fallback,omitempty"` // 备用线路
}

// Schedule 生成最优线路并签名。
// appID 用于定位该租户独占的线路组; province 由控制中心按来源 IP 解析后传入。
func (s *Scheduler) Schedule(ctx context.Context, clientIP string, appID int64, province, country string) (*SignedSchedule, error) {
	plan, err := s.st.ResolveRoute(ctx, appID, province, country, int(s.offlineAfter().Seconds()))
	if err != nil {
		return nil, err
	}
	s.logger.Debug("scheduler: route resolved", "app", appID, "province", plan.Province,
		"area", plan.Area, "group", plan.Group, "strategy", plan.Strategy,
		"fallback", plan.Fallback, "count", len(plan.Nodes))

	// 线路降级到备用节点属于严重异常, 触发全局通知 (内部 5 分钟去重)
	if plan.Fallback && s.alertFn != nil {
		area := plan.Area
		if area == "" {
			area = "未知大区"
		}
		s.alertFn("critical", "route_fallback",
			"线路降级：已切换备用节点",
			fmt.Sprintf("APP #%d 在「%s」无可用主线路（GA/主节点/默认节点均不可用），已下发备用节点：%s",
				appID, area, nodeNames(plan.Nodes)),
			appID, 0)
	}

	candidates := make([]scheduleNode, 0, len(plan.Nodes))
	for _, rn := range plan.Nodes {
		n := rn.Node
		sn := scheduleNode{
			ID: n.ID, IP: n.PublicIP, TCPPort: n.TCPPort, UDPPort: n.UDPPort,
			ISP: n.ISP, Region: n.Region, Area: store.AreaOfNode(n.Area, n.Province),
			Country: n.Country, LoadPct: n.LoadPct, Weight: n.Weight,
			Role: rn.Role, Priority: rn.Priority,
		}
		// GA 入口: 下发加速 IP 与该入口的全部端口映射
		if rn.ViaGA && rn.GA != nil {
			ga := rn.GA
			sn.IP = ga.PublicIP
			sn.ViaGA = true
			sn.BackendNodeID = ga.BackendNodeID
			sn.ISP = "ga"
			sn.TCPPort, sn.UDPPort = 0, 0
			for _, p := range ga.Ports {
				if !p.Enabled {
					continue
				}
				sn.Ports = append(sn.Ports, schedulePort{
					ServiceID: p.ServiceID, Protocol: p.Protocol, Port: p.ListenPort,
				})
				if p.Protocol == "udp" && sn.UDPPort == 0 {
					sn.UDPPort = p.ListenPort
				}
				if p.Protocol == "tcp" && sn.TCPPort == 0 {
					sn.TCPPort = p.ListenPort
				}
			}
		}
		if rn.Role == store.RoleBackup {
			sn.Fallback = true
		}
		candidates = append(candidates, sn)
	}

	payload := schedulePayload{
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Strategy:  plan.Strategy,
		Area:      plan.Area,
		Group:     plan.Group,
		Fallback:  plan.Fallback,
		ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
		Nodes:     candidates,
	}
	if len(candidates) == 0 {
		payload.Reason = plan.Reason
		if payload.Reason == "" {
			payload.Reason = store.EmptyRouteReason(plan)
		}
		s.logger.Warn("scheduler: 下发 0 个节点", "app", appID, "province", plan.Province,
			"area", plan.Area, "group", plan.Group, "reason", payload.Reason)
	}
	raw, _ := json.Marshal(payload)
	sig := ed25519.Sign(s.priv, raw)
	signed := &SignedSchedule{
		Payload:   raw,
		Signature: hex.EncodeToString(sig),
		PublicKey: s.PublicKeyHex(),
	}
	// 异步推送边缘缓存
	rawSig, _ := json.Marshal(signed)
	s.mu.Lock()
	s.ossCache = rawSig
	s.mu.Unlock()
	if s.ossURL != "" {
		go s.pushOSS(rawSig)
	}
	return signed, nil
}

// nodeNames 取候选节点名称摘要 (通知展示用)。
func nodeNames(nodes []store.RouteNode) string {
	if len(nodes) == 0 {
		return "无"
	}
	parts := make([]string, 0, 2)
	for i, n := range nodes {
		if i >= 2 {
			parts = append(parts, "…")
			break
		}
		name := n.Node.Name
		if name == "" {
			name = fmt.Sprintf("#%d", n.Node.ID)
		}
		parts = append(parts, name)
	}
	return strings.Join(parts, "、")
}

func (s *Scheduler) pushOSS(body []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.ossURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.logger.Warn("scheduler: oss push failed", "err", err)
		return
	}
	resp.Body.Close()
	s.logger.Info("scheduler: oss pushed", "bytes", len(body))
}

// LatestOSSCache 返回最近一次边缘缓存快照。
func (s *Scheduler) LatestOSSCache() []byte {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ossCache
}

// verifyScheduleReq 校验客户端调度请求 HMAC (app_key + ts + nonce, 以 appSecret 签名)。
func (s *Scheduler) verifyScheduleReq(ctx context.Context, appKey, sig string, ts int64, nonce string) (int64, error) {
	// 简化实现: 直接查库获取密钥 (可加缓存)
	var secret string
	var appID int64
	err := s.st.DB().QueryRowContext(ctx,
		`SELECT id, app_secret FROM apps WHERE app_key=? AND status='active'`, appKey).
		Scan(&appID, &secret)
	if err != nil {
		return 0, errors.New("unknown app key")
	}
	if time.Since(time.Unix(ts, 0)) > time.Minute || time.Since(time.Unix(ts, 0)) < -time.Minute {
		return 0, errors.New("stale timestamp")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(appKey + "|" + strconv.FormatInt(ts, 10) + "|" + nonce))
	if !hmac.Equal(mac.Sum(nil), mustHex(sig)) {
		return 0, errors.New("bad signature")
	}
	return appID, nil
}

func mustHex(s string) []byte {
	b, _ := hex.DecodeString(s)
	return b
}
