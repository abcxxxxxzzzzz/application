package store

// 路由决策引擎。
//
// 一条线路 = 一个 APP 独占的线路组, 组内包含:
//   主用: 阿里云 GA 入口 (多端口 -> 组内某个 SDK 节点) + 该大区 SDK 节点
//   兜底: 默认节点 (大区无节点时使用)
//   备用: 自购云服务器节点, 仅在主线路全部不可用时切换
//
// 决策顺序 (来源 IP -> 省份 -> 大区):
//   1) 该大区 GA 入口                role=ga
//   2) 该大区 primary 节点直连        role=primary
//   3) 该大区 default 节点            role=default
//   4) 组内 default 节点 (任意大区)
//   5) 组内 primary 节点 (任意大区)
//   6) 备用节点                       role=backup, fallback=true
//   7) 全集群健康节点 (仅未绑定线路组时兜底)

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
)

// 调度角色。
const (
	RoleGA      = "ga"      // 主用: 阿里云 GA 加速入口
	RolePrimary = "primary" // 大区主节点直连
	RoleDefault = "default" // 默认节点兜底
	RoleBackup  = "backup"  // 备用节点 (仅主线路异常)
)

// RouteNode 一个候选节点 (含入口角色与优先级, 数字越小越优先)。
type RouteNode struct {
	Node     Node        `json:"node"`
	Role     string      `json:"role"`
	Priority int         `json:"priority"`
	ViaGA    bool        `json:"via_ga"`
	GA       *GAEndpoint `json:"ga,omitempty"`
}

// RoutePlan 一次调度决策的完整结果, 便于控制台排障。
type RoutePlan struct {
	AppID    int64       `json:"app_id"`
	Group    string      `json:"group"`
	Province string      `json:"province"`
	Area     string      `json:"area"`
	Strategy string      `json:"strategy"`
	Fallback bool        `json:"fallback"`         // true = 主线路不可用, 已切备用
	Reason   string      `json:"reason,omitempty"` // Nodes 为空时的可读原因
	Nodes    []RouteNode `json:"nodes"`
}

// ResolveRoute 计算某个 APP 对某个来源省份的最优线路。
// country 用于海外/港澳台兜底: 省份无法映射到大区时, 按国家代码归入「海外」或「港澳台」。
func (s *Store) ResolveRoute(ctx context.Context, appID int64, province, country string, offlineAfterSec int) (*RoutePlan, error) {
	plan := &RoutePlan{AppID: appID, Province: NormalizeProvince(province)}
	plan.Area = AreaForProvince(province)
	if plan.Area == "" {
		plan.Area = areaForCountry(country)
	}

	lg, err := s.GroupByApp(ctx, appID)
	if err != nil {
		return nil, err
	}
	if lg != nil {
		plan.Group = lg.Name
	}

	nodes, err := s.groupNodes(ctx, plan.Group, offlineAfterSec)
	if err != nil {
		return nil, err
	}
	primary, defaults, backups := splitByRole(nodes)

	ga, err := s.pickGA(ctx, lg, nodes, plan.Area, offlineAfterSec)
	if err != nil {
		return nil, err
	}

	out, strategy, fallback := selectCandidates(primary, defaults, backups, plan.Area, ga)

	// 显式绑定的备用节点可能不在组内, 单独按 ID 取 (仍要求在线)
	if len(out) == 0 && lg != nil && lg.BackupNodeID > 0 {
		if bn, bErr := s.NodeByID(ctx, lg.BackupNodeID, durationFromSec(offlineAfterSec)); bErr == nil &&
			bn.Alive && bn.Status == "online" {
			out = []RouteNode{{Node: *bn, Role: RoleBackup, Priority: 6}}
			strategy, fallback = "backup", true
		}
	}

	// 最后兜底: 仅未绑定线路组的 APP 才允许使用全集群节点。
	// 已绑定线路组的租户严格限制在组内, 避免跨租户共用节点。
	if len(out) == 0 && plan.Group == "" {
		all, err := s.ListNodes(ctx, true, durationFromSec(offlineAfterSec))
		if err != nil {
			return nil, err
		}
		for _, n := range all {
			out = append(out, RouteNode{Node: n, Role: RolePrimary, Priority: 7})
		}
		strategy = "all"
	}

	plan.Nodes = out
	plan.Strategy = strategy
	plan.Fallback = fallback
	if len(out) == 0 {
		plan.Reason = EmptyRouteReason(plan)
	}
	return plan, nil
}

// EmptyRouteReason 解释「调度成功但 0 个节点」的具体原因, 供 SDK 与控制台直接展示。
// 空节点是最常见的接入阻塞点, 这里把可操作的处理办法一并写进去。
func EmptyRouteReason(plan *RoutePlan) string {
	if plan == nil {
		return "没有可用节点"
	}
	if plan.Group == "" {
		return "该 APP 未绑定线路组，且全集群没有任何在线节点（心跳超时）。" +
			"请先在「节点集群」启动至少一个 edge 节点，或在「APP 租户」为其绑定线路组"
	}
	return "线路组「" + plan.Group + "」内没有在线节点。" +
		"请确认：1) 节点已「归组」到该线路组（控制台线路组详情的「归组」按钮，写入 nodes.node_group）；" +
		"2) 节点进程已启动且心跳正常（Alive=true，30s 内上报过）；" +
		"3) 节点 status=online"
}

// areaForCountry 省份无法识别时按国家代码归类: 港澳台单独一档, 其他境外归「海外」。
// 中国大陆 (CN) 或未知返回空串, 交由默认节点兜底。
func areaForCountry(country string) string {
	switch strings.ToUpper(strings.TrimSpace(country)) {
	case "HK", "MO", "TW":
		return AreaHMT
	case "", "CN", Unknown:
		return ""
	default:
		return AreaOverseas
	}
}

// Unknown 未知国家代码, 与 geoip.Unknown 保持一致 (避免 store 反向依赖 geoip)。
const Unknown = "ZZ"

// selectCandidates 按优先级挑选候选节点 (纯函数, 无数据库依赖, 便于单测)。
// 返回: 候选列表 / 策略标记 / 是否已降级到备用线路。
func selectCandidates(primary, defaults, backup []Node, area string, ga *GAEndpoint) ([]RouteNode, string, bool) {
	out := make([]RouteNode, 0, 8)
	seen := make(map[string]bool, 8)
	add := func(n Node, role string, prio int, viaGA bool, g *GAEndpoint) {
		key := role + ":" + strconv.FormatInt(n.ID, 10)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, RouteNode{Node: n, Role: role, Priority: prio, ViaGA: viaGA, GA: g})
	}
	strategy := ""

	// 1) 主用 GA 入口 (该大区优先, 由 pickGA 保证)
	if ga != nil {
		pool := make([]Node, 0, len(primary)+len(defaults)+len(backup))
		pool = append(pool, primary...)
		pool = append(pool, defaults...)
		pool = append(pool, backup...)
		if be, ok := nodeByID(pool, ga.BackendNodeID); ok {
			add(be, RoleGA, 1, true, ga)
			strategy = "ga"
			if area != "" {
				strategy = "ga+" + area
			}
		}
	}

	// 2) 该大区主节点直连 (GA 故障时的同节点直连兜底)
	if area != "" {
		for _, n := range filterArea(primary, area) {
			add(n, RolePrimary, 2, false, nil)
		}
		if strategy == "" && len(out) > 0 {
			strategy = "primary+" + area
		}
	}

	// 3) 该大区默认节点
	if len(out) == 0 && area != "" {
		for _, n := range filterArea(defaults, area) {
			add(n, RoleDefault, 3, false, nil)
		}
		if len(out) > 0 {
			strategy = "default+" + area
		}
	}

	// 4) 组内默认节点 (该大区无节点)
	if len(out) == 0 {
		for _, n := range defaults {
			add(n, RoleDefault, 4, false, nil)
		}
		if len(out) > 0 {
			strategy = "default"
		}
	}

	// 5) 组内主节点 (任意大区)
	if len(out) == 0 {
		for _, n := range primary {
			add(n, RolePrimary, 5, false, nil)
		}
		if len(out) > 0 {
			strategy = "primary"
		}
	}

	// 6) 备用节点: 只有主线路全部不可用时才启用
	fallback := false
	if len(out) == 0 {
		for _, n := range backup {
			add(n, RoleBackup, 6, false, nil)
		}
		if len(out) > 0 {
			strategy = "backup"
			fallback = true
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].Node.LoadPct < out[j].Node.LoadPct
	})
	if len(out) > 8 {
		out = out[:8]
	}
	return out, strategy, fallback
}

// groupNodes 取线路组内健康节点。
// 已绑定线路组时严格返回组内节点 (可能为空), 不会跨租户借用其他组的节点;
// 未绑定线路组时才回退全集群健康节点。
func (s *Store) groupNodes(ctx context.Context, group string, offlineAfterSec int) ([]Node, error) {
	if group != "" {
		return s.NodesInGroup(ctx, group, offlineAfterSec)
	}
	return s.ListNodes(ctx, true, durationFromSec(offlineAfterSec))
}

// pickGA 选择主用 GA 入口:
//   - 线路组显式绑定了 GA: 只认这个 (不健康就降级为直连, 不会误用其他租户的入口)
//   - 未绑定: 从组内节点上的健康 GA 入口中按大区 + 负载择优
func (s *Store) pickGA(ctx context.Context, lg *LineGroup, nodes []Node, area string, offlineAfterSec int) (*GAEndpoint, error) {
	if lg != nil && lg.GAEndpointID > 0 {
		ga, err := s.GAEndpointByID(ctx, lg.GAEndpointID, durationFromSec(offlineAfterSec))
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if ga.Enabled && ga.BackendAlive {
			return ga, nil
		}
		return nil, nil
	}
	all, err := s.ListHealthyGAEndpoints(ctx, durationFromSec(offlineAfterSec))
	if err != nil {
		return nil, err
	}
	ids := make(map[int64]bool, len(nodes))
	for _, n := range nodes {
		ids[n.ID] = true
	}
	var best *GAEndpoint
	for i := range all {
		g := &all[i]
		if !ids[g.BackendNodeID] {
			continue // GA 回源节点不在本租户线路组内
		}
		// 未指定大区 (或填「默认」) 的入口对任意大区可用
		if area != "" && !IsAreaDefault(g.Area) && g.Area != area {
			continue
		}
		if best == nil || g.LoadPct < best.LoadPct {
			best = g
		}
	}
	return best, nil
}

// splitByRole 按节点角色拆分 (is_default 兼容为 default)。
// 「默认」大区的节点表示不限大区, 一律归入兜底池, 不参与大区专属匹配。
func splitByRole(nodes []Node) (primary, defaults, backup []Node) {
	for _, n := range nodes {
		switch {
		case n.NodeRole == "backup":
			backup = append(backup, n)
		case n.NodeRole == "default" || n.IsDefault || AreaOfNode(n.Area, n.Province) == AreaDefault:
			defaults = append(defaults, n)
		default:
			primary = append(primary, n)
		}
	}
	return
}

// filterArea 按大区过滤 (节点 area 为空时按 province 反查)。
// 「默认」大区的节点不属于任何具体大区, 不会被大区匹配命中。
func filterArea(nodes []Node, area string) []Node {
	if area == "" {
		return nodes
	}
	out := make([]Node, 0, len(nodes))
	for _, n := range nodes {
		if AreaOfNode(n.Area, n.Province) == area {
			out = append(out, n)
		}
	}
	return out
}

func nodeByID(nodes []Node, id int64) (Node, bool) {
	for _, n := range nodes {
		if n.ID == id {
			return n, true
		}
	}
	return Node{}, false
}
