package store

import (
	"strings"
	"testing"
)

// 正常情况: 该大区 GA + 该大区主节点, 备用节点绝不出现。
func TestSelectCandidatesGAPrimary(t *testing.T) {
	primary := []Node{
		{ID: 1, Name: "广州-1", Area: "华南", NodeRole: "primary", LoadPct: 20},
		{ID: 2, Name: "杭州-1", Area: "华东", NodeRole: "primary", LoadPct: 10},
	}
	backup := []Node{{ID: 9, Name: "备用-1", NodeRole: "backup"}}
	ga := &GAEndpoint{ID: 100, Area: "华南", BackendNodeID: 1, PublicIP: "1.1.1.1"}

	out, strategy, fallback := selectCandidates(primary, nil, backup, "华南", ga)
	if strategy != "ga+华南" {
		t.Errorf("strategy = %q, want ga+华南", strategy)
	}
	if fallback {
		t.Error("正常线路不应标记 fallback")
	}
	if len(out) != 2 {
		t.Fatalf("候选数 = %d, want 2 (GA + 本区主节点)", len(out))
	}
	if out[0].Role != RoleGA || out[0].Priority != 1 || !out[0].ViaGA {
		t.Errorf("首个候选应为 GA: %+v", out[0])
	}
	if out[1].Role != RolePrimary || out[1].Node.ID != 1 {
		t.Errorf("次选应为华南主节点: %+v", out[1])
	}
	for _, rn := range out {
		if rn.Role == RoleBackup {
			t.Error("备用节点不应出现在正常调度结果中")
		}
	}
}

// 无 GA 时降级为直连主节点。
func TestSelectCandidatesPrimaryOnly(t *testing.T) {
	primary := []Node{{ID: 1, Area: "华南", NodeRole: "primary"}}
	out, strategy, fallback := selectCandidates(primary, nil, nil, "华南", nil)
	if strategy != "primary+华南" || fallback {
		t.Errorf("strategy=%q fallback=%v", strategy, fallback)
	}
	if len(out) != 1 || out[0].Role != RolePrimary || out[0].Priority != 2 {
		t.Errorf("out = %+v", out)
	}
}

// 该大区无节点时使用组内默认节点。
func TestSelectCandidatesDefault(t *testing.T) {
	defaults := []Node{{ID: 5, Area: "华北", NodeRole: "default"}}
	out, strategy, fallback := selectCandidates(nil, defaults, nil, "华南", nil)
	if strategy != "default" || fallback {
		t.Errorf("strategy=%q fallback=%v", strategy, fallback)
	}
	if len(out) != 1 || out[0].Role != RoleDefault || out[0].Priority != 4 {
		t.Errorf("out = %+v", out)
	}
}

// 大区有默认节点时优先该大区的默认节点。
func TestSelectCandidatesAreaDefault(t *testing.T) {
	defaults := []Node{
		{ID: 5, Area: "华南", NodeRole: "default"},
		{ID: 6, Area: "华北", NodeRole: "default"},
	}
	out, strategy, _ := selectCandidates(nil, defaults, nil, "华南", nil)
	if strategy != "default+华南" {
		t.Errorf("strategy = %q, want default+华南", strategy)
	}
	if len(out) != 1 || out[0].Node.ID != 5 || out[0].Priority != 3 {
		t.Errorf("out = %+v", out)
	}
}

// 来源大区没有专属节点时, 落到「默认」大区的兜底节点 (步骤 4)。
func TestSelectCandidatesFallbackToDefaultArea(t *testing.T) {
	nodes := []Node{
		{ID: 1, Area: "华北", NodeRole: "primary"},
		{ID: 2, Area: AreaDefault, NodeRole: "default"},
	}
	primary, defaults, backup := splitByRole(nodes)
	out, strategy, fallback := selectCandidates(primary, defaults, backup, "华南", nil)
	if strategy != "default" || fallback {
		t.Errorf("strategy=%q fallback=%v, want default/false", strategy, fallback)
	}
	if len(out) != 1 || out[0].Node.ID != 2 || out[0].Role != RoleDefault || out[0].Priority != 4 {
		t.Errorf("out = %+v", out)
	}
	// 来源大区有节点时直接命中该大区, 不会退到默认节点
	out, strategy, _ = selectCandidates(primary, defaults, backup, "华北", nil)
	if strategy != "primary+华北" || len(out) != 1 || out[0].Node.ID != 1 {
		t.Errorf("strategy=%q out=%+v", strategy, out)
	}
}

// 主线路全空才启用备用节点。
func TestSelectCandidatesBackupFallback(t *testing.T) {
	backup := []Node{{ID: 7, NodeRole: "backup"}}
	out, strategy, fallback := selectCandidates(nil, nil, backup, "华南", nil)
	if strategy != "backup" || !fallback {
		t.Errorf("strategy=%q fallback=%v, want backup/true", strategy, fallback)
	}
	if len(out) != 1 || out[0].Role != RoleBackup || out[0].Priority != 6 {
		t.Errorf("out = %+v", out)
	}
}

// 全部为空时返回空结果 (由调用方决定是否全集群兜底)。
func TestSelectCandidatesEmpty(t *testing.T) {
	out, strategy, fallback := selectCandidates(nil, nil, nil, "华南", nil)
	if len(out) != 0 || strategy != "" || fallback {
		t.Errorf("out=%v strategy=%q fallback=%v", out, strategy, fallback)
	}
}

// 同一节点被 GA 与直连同时命中时, 角色不同应各保留一条。
func TestSelectCandidatesGADirectSameNode(t *testing.T) {
	primary := []Node{{ID: 1, Area: "华南", NodeRole: "primary"}}
	ga := &GAEndpoint{ID: 100, Area: "华南", BackendNodeID: 1}
	out, _, _ := selectCandidates(primary, nil, nil, "华南", ga)
	if len(out) != 2 {
		t.Fatalf("GA 与直连应各保留一条, got %d", len(out))
	}
	if out[0].Node.ID != 1 || out[1].Node.ID != 1 {
		t.Error("两条候选应指向同一节点")
	}
	if out[0].ViaGA == out[1].ViaGA {
		t.Error("两条候选的 via_ga 应不同")
	}
}

// 省份无法识别时按国家代码归类: 港澳台单独一档, 其他境外归「海外」。
func TestAreaForCountry(t *testing.T) {
	cases := map[string]string{
		"HK": AreaHMT, "mo": AreaHMT, "TW": AreaHMT,
		"US": AreaOverseas, "JP": AreaOverseas, "SG": AreaOverseas,
		"CN": "", "": "", "ZZ": "",
	}
	for in, want := range cases {
		if got := areaForCountry(in); got != want {
			t.Errorf("areaForCountry(%q) = %q, want %q", in, got, want)
		}
	}
}

// 未绑定线路组且全集群无节点时, 原因要指向「启动节点 / 绑定线路组」。
func TestEmptyRouteReasonUnbound(t *testing.T) {
	got := EmptyRouteReason(&RoutePlan{Group: ""})
	if !strings.Contains(got, "未绑定线路组") {
		t.Fatalf("未绑定线路组的提示缺失, got=%q", got)
	}
	if !strings.Contains(got, "节点集群") {
		t.Fatalf("应提示去「节点集群」启动节点, got=%q", got)
	}
}

// 已绑定线路组但组内无在线节点时, 原因必须带出组名, 否则用户不知道是哪个组。
func TestEmptyRouteReasonGroup(t *testing.T) {
	got := EmptyRouteReason(&RoutePlan{Group: "华南-游戏A"})
	if !strings.Contains(got, "华南-游戏A") {
		t.Fatalf("提示里必须包含线路组名, got=%q", got)
	}
	if !strings.Contains(got, "node_group") {
		t.Fatalf("应提示核对 node_group, got=%q", got)
	}
	if !strings.Contains(got, "Alive") {
		t.Fatalf("应提示确认节点 Alive, got=%q", got)
	}
}

// 任何输入下都不能返回空串, 否则 SDK 侧又会打印出无信息量的错误。
func TestEmptyRouteReasonNeverEmpty(t *testing.T) {
	for _, g := range []string{"", "g1", "默认-华南"} {
		if got := EmptyRouteReason(&RoutePlan{Group: g}); got == "" {
			t.Fatalf("group=%q 时原因为空", g)
		}
	}
	if got := EmptyRouteReason(nil); got == "" {
		t.Fatal("nil plan 时原因为空")
	}
}
