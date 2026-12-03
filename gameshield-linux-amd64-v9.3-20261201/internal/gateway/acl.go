package gateway

import (
	"context"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"gameshield/internal/geoip"
)

// ---------------------------------------------------------------------
// 策略 DTO (控制中心下发, 网关侧只依赖这几个结构)
// ---------------------------------------------------------------------

// BlacklistEntry IP/CIDR 黑名单条目。
type BlacklistEntry struct {
	IPCIDR string    `json:"ip_cidr"`
	AppID  int64     `json:"app_id"`
	Reason string    `json:"reason"`
	Expire time.Time `json:"expire"`

	network *net.IPNet
}

// CountryRule 国家 ACL 规则。
type CountryRule struct {
	AppID     int64    `json:"app_id"`
	ServiceID string   `json:"service_id"`
	Mode      string   `json:"mode"` // allow / deny
	Countries []string `json:"countries"`

	countrySet map[string]bool
}

// CCRule CC 限流规则。
type CCRule struct {
	AppID       int64  `json:"app_id"`
	ServiceID   string `json:"service_id"`
	WindowSec   int    `json:"window_sec"`
	MaxRequests int    `json:"max_requests"`
	Action      string `json:"action"` // reject / ban
	BanMinutes  int    `json:"ban_minutes"`
}

// PolicyPayload 策略包 (随路由表一起下发)。
type PolicyPayload struct {
	Blacklist  []BlacklistEntry `json:"blacklist"`
	CountryACL []CountryRule    `json:"country_acl"`
	CCPolicies []CCRule         `json:"cc_policies"`
}

// Violation 违规事件 (网关 → 控制中心上报)。
type Violation struct {
	NodeID  int64  `json:"node_id"`
	AppID   int64  `json:"app_id"`
	IP      string `json:"ip"`
	Type    string `json:"type"` // bad_signature / replay / flood / scan / cc / country
	Detail  string `json:"detail"`
	Ban     bool   `json:"ban"`     // 是否同时写控制中心的 IP 黑名单
	Minutes int    `json:"minutes"` // 封禁时长
}

// CheckResult 策略检查结果。
type CheckResult struct {
	Allowed   bool
	Country   string
	Reason    string // "" / ip_blacklist / country_denied / cc_denied
	Violation *Violation
}

// ---------------------------------------------------------------------
// ACLManager 策略执行器
// ---------------------------------------------------------------------

// ACLManager 本地策略执行: IP黑名单 → 国家ACL → CC限流。
type ACLManager struct {
	mu        sync.RWMutex
	blacklist []BlacklistEntry
	country   []CountryRule
	cc        []CCRule
	localBan  map[string]time.Time
	ccHits    map[string][]time.Time
	geo       *geoip.Resolver
	nodeID    int64
	onViolate func(Violation)
	logger    *slog.Logger
}

// NewACLManager 创建策略执行器。
func NewACLManager(nodeID int64, geo *geoip.Resolver, logger *slog.Logger,
	onViolate func(Violation)) *ACLManager {
	return &ACLManager{
		nodeID: nodeID, geo: geo, logger: logger, onViolate: onViolate,
		localBan: map[string]time.Time{}, ccHits: map[string][]time.Time{},
	}
}

// Update 原子替换策略包并预编译 CIDR/国家集合。
func (m *ACLManager) Update(p PolicyPayload) {
	for i := range p.Blacklist {
		e := &p.Blacklist[i]
		if strings.Contains(e.IPCIDR, "/") {
			_, n, err := net.ParseCIDR(e.IPCIDR)
			if err == nil {
				e.network = n
			}
		} else if ip := net.ParseIP(e.IPCIDR); ip != nil {
			bits := 128
			if ip.To4() != nil {
				bits = 32
			}
			e.network = &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)}
		}
	}
	for i := range p.CountryACL {
		r := &p.CountryACL[i]
		r.countrySet = map[string]bool{}
		for _, c := range r.Countries {
			r.countrySet[strings.ToUpper(strings.TrimSpace(c))] = true
		}
	}
	m.mu.Lock()
	m.blacklist = p.Blacklist
	m.country = p.CountryACL
	m.cc = p.CCPolicies
	m.mu.Unlock()
	m.logger.Info("acl: policies synced",
		"blacklist", len(p.Blacklist), "country", len(p.CountryACL), "cc", len(p.CCPolicies))
}

// Check 执行三层策略检查。appID=0 表示尚未鉴权 (仅检查全局规则)。
func (m *ACLManager) Check(ctx context.Context, ip string, appID int64, serviceID string) CheckResult {
	// 0. 本地临时封禁 (CC/违规触发)
	m.mu.RLock()
	if exp, ok := m.localBan[ip]; ok && time.Now().Before(exp) {
		m.mu.RUnlock()
		return CheckResult{Reason: "ip_blacklist"}
	}
	m.mu.RUnlock()

	// 来源国家解析 (缓存命中为纯内存操作)
	country := m.geo.Country(ctx, ip)

	m.mu.RLock()
	defer m.mu.RUnlock()

	// 1. IP / CIDR 黑名单
	for _, e := range m.blacklist {
		if e.AppID != 0 && e.AppID != appID {
			continue
		}
		if e.Expire.Before(time.Now()) && !e.Expire.IsZero() {
			continue
		}
		if e.network != nil && e.network.Contains(net.ParseIP(ip)) {
			return CheckResult{Allowed: false, Country: country, Reason: "ip_blacklist"}
		}
	}

	// 2. 国家 ACL: APP 级规则覆盖全局规则
	var applicable []CountryRule
	for _, r := range m.country {
		if r.ServiceID != "" && r.ServiceID != serviceID {
			continue
		}
		if r.AppID == appID || (r.AppID == 0 && appID != 0) {
			applicable = append(applicable, r)
		}
	}
	for _, r := range applicable {
		hit := r.countrySet[country]
		if r.Mode == "deny" && hit {
			return CheckResult{Allowed: false, Country: country, Reason: "country_denied",
				Violation: &Violation{NodeID: m.nodeID, AppID: appID, IP: ip,
					Type: "country", Detail: "country " + country + " denied"}}
		}
		if r.Mode == "allow" && !hit {
			return CheckResult{Allowed: false, Country: country, Reason: "country_denied",
				Violation: &Violation{NodeID: m.nodeID, AppID: appID, IP: ip,
					Type: "country", Detail: "country " + country + " not in allowlist"}}
		}
	}

	// 3. CC 滑动窗口限流 (key: app+service+ip)
	now := time.Now()
	for _, rule := range m.cc {
		if rule.AppID != 0 && rule.AppID != appID {
			continue
		}
		if rule.ServiceID != "" && rule.ServiceID != serviceID {
			continue
		}
		key := formatKey(appID, serviceID, ip)
		hits := m.ccHits[key]
		cutoff := now.Add(-time.Duration(rule.WindowSec) * time.Second)
		fresh := hits[:0]
		for _, t := range hits {
			if t.After(cutoff) {
				fresh = append(fresh, t)
			}
		}
		fresh = append(fresh, now)
		m.ccHits[key] = fresh
		if len(fresh) > rule.MaxRequests {
			v := &Violation{NodeID: m.nodeID, AppID: appID, IP: ip, Type: "cc",
				Detail: "cc limit exceeded: " + formatKey(appID, serviceID, "") +
					" " + itoa(len(fresh)) + "/" + itoa(rule.MaxRequests) + " per " + itoa(rule.WindowSec) + "s"}
			if rule.Action == "ban" {
				minutes := rule.BanMinutes
				if minutes <= 0 {
					minutes = 60
				}
				m.mu.RUnlock()
				m.localBan[ip] = now.Add(time.Duration(minutes) * time.Minute)
				m.mu.RLock()
				v.Ban = true
				v.Minutes = minutes
			}
			return CheckResult{Allowed: false, Country: country, Reason: "cc_denied", Violation: v}
		}
	}
	return CheckResult{Allowed: true, Country: country}
}

// Violate 记录违规: 本地即时封禁 + 异步上报控制中心。
func (m *ACLManager) Violate(v Violation) {
	if v.NodeID == 0 {
		v.NodeID = m.nodeID
	}
	if v.Ban {
		m.mu.Lock()
		m.localBan[v.IP] = time.Now().Add(time.Duration(max(v.Minutes, 60)) * time.Minute)
		m.mu.Unlock()
	}
	m.logger.Warn("acl: violation", "type", v.Type, "ip", v.IP, "detail", v.Detail)
	if m.onViolate != nil {
		go m.onViolate(v)
	}
}

// IsBanned 兼容检查本地封禁。
func (m *ACLManager) IsBanned(ip string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	exp, ok := m.localBan[ip]
	return ok && time.Now().Before(exp)
}

func formatKey(appID int64, serviceID, ip string) string {
	return formatInt64(appID) + "|" + serviceID + "|" + ip
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func formatInt64(v int64) string { return itoa(int(v)) }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
