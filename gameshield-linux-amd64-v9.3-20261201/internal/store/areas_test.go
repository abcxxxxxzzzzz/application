package store

import "testing"

func TestNormalizeProvince(t *testing.T) {
	cases := map[string]string{
		"广东":       "广东",
		"广东省":      "广东",
		" 广东 ":     "广东",
		"内蒙古自治区":   "内蒙古",
		"广西壮族自治区":  "广西",
		"宁夏回族自治区":  "宁夏",
		"新疆维吾尔自治区": "新疆",
		"香港特别行政区":  "香港",
		"北京市":      "北京",
		"":         "",
	}
	for in, want := range cases {
		if got := NormalizeProvince(in); got != want {
			t.Errorf("NormalizeProvince(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAreaForProvince(t *testing.T) {
	cases := map[string]string{
		"广东": "华南", "广东省": "华南",
		"北京": "华北", "天津": "华北", "河北": "华北",
		"上海": "华东", "浙江": "华东", "江苏": "华东",
		"湖北": "华中", "河南": "华中",
		"四川": "西南", "重庆": "西南",
		"陕西": "西北", "新疆": "西北",
		"辽宁": "东北", "黑龙江": "东北",
		"香港": "港澳台",
		"":   "",
		"火星": "",
	}
	for in, want := range cases {
		if got := AreaForProvince(in); got != want {
			t.Errorf("AreaForProvince(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestProvincesOfArea(t *testing.T) {
	got := ProvincesOfArea(AreaSouth)
	want := map[string]bool{"广东": true, "广西": true, "海南": true}
	if len(got) != len(want) {
		t.Fatalf("华南应包含 %d 个省份, got %v", len(want), got)
	}
	for _, p := range got {
		if !want[p] {
			t.Errorf("华南包含意外省份 %q", p)
		}
	}
	if ProvincesOfArea("不存在") != nil {
		t.Error("未知大区应返回 nil")
	}
}

func TestAreaOfNode(t *testing.T) {
	if got := AreaOfNode("华南", ""); got != "华南" {
		t.Errorf("显式 area 应优先, got %q", got)
	}
	if got := AreaOfNode("", "浙江"); got != "华东" {
		t.Errorf("area 为空应按省份推导, got %q", got)
	}
	// 「默认」= 不限大区, 原样返回, 不参与省份推导
	if got := AreaOfNode(AreaDefault, "浙江"); got != AreaDefault {
		t.Errorf("默认大区应原样返回, got %q", got)
	}
}

func TestIsAreaDefault(t *testing.T) {
	for _, v := range []string{"", " ", AreaDefault} {
		if !IsAreaDefault(v) {
			t.Errorf("%q 应视为默认大区", v)
		}
	}
	if IsAreaDefault("华南") {
		t.Error("具体大区不应视为默认")
	}
}

func TestAreaOptions(t *testing.T) {
	opts := AreaOptions()
	if len(opts) != len(AllAreas)+1 || opts[0] != AreaDefault {
		t.Fatalf("选项应为「默认」+ 九个大区: %v", opts)
	}
	// 返回副本, 修改不影响全局
	opts[1] = "被改坏"
	if AllAreas[0] == "被改坏" {
		t.Error("AreaOptions 不应泄露内部切片")
	}
}

// 英文省名 (本地 mmdb / 英文接口返回) 也要能归一化并推导大区
func TestNormalizeProvinceEnglish(t *testing.T) {
	cases := map[string]string{
		"Guangdong":      "广东",
		"guangdong":      "广东",
		"Zhejiang":       "浙江",
		"Inner Mongolia": "内蒙古",
		"Hong Kong":      "香港",
		"Shaanxi":        "陕西",
		"Shanxi":         "山西",
	}
	for in, want := range cases {
		if got := NormalizeProvince(in); got != want {
			t.Errorf("NormalizeProvince(%q) = %q, want %q", in, got, want)
		}
		if a := AreaForProvince(in); a == "" {
			t.Errorf("AreaForProvince(%q) 不应为空", in)
		}
	}
}

func TestSplitByRole(t *testing.T) {
	nodes := []Node{
		{ID: 1, NodeRole: "primary"},
		{ID: 2, NodeRole: "default"},
		{ID: 3, NodeRole: "backup"},
		{ID: 4, NodeRole: "", IsDefault: true},
		{ID: 5, NodeRole: ""},
		{ID: 6, NodeRole: "primary", Area: AreaDefault}, // 默认大区即使标 primary 也只能兜底
	}
	primary, defaults, backup := splitByRole(nodes)
	if len(primary) != 2 || primary[0].ID != 1 || primary[1].ID != 5 {
		t.Errorf("primary = %v", ids(primary))
	}
	if len(defaults) != 3 || defaults[0].ID != 2 || defaults[1].ID != 4 || defaults[2].ID != 6 {
		t.Errorf("defaults = %v", ids(defaults))
	}
	if len(backup) != 1 || backup[0].ID != 3 {
		t.Errorf("backup = %v", ids(backup))
	}
}

func TestFilterArea(t *testing.T) {
	nodes := []Node{
		{ID: 1, Area: "华南"},
		{ID: 2, Area: "", Province: "浙江"},
		{ID: 3, Area: "华北"},
		{ID: 4, Area: AreaDefault}, // 不限大区, 不应被任何具体大区命中
	}
	got := filterArea(nodes, "华东")
	if len(got) != 1 || got[0].ID != 2 {
		t.Errorf("按省份推导大区失败: %v", ids(got))
	}
	if len(filterArea(nodes, "")) != 4 {
		t.Error("空大区应返回全部")
	}
	for _, n := range filterArea(nodes, "华南") {
		if n.ID == 4 {
			t.Error("默认大区节点不应被具体大区命中")
		}
	}
}

func ids(nodes []Node) []int64 {
	out := make([]int64, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.ID)
	}
	return out
}
