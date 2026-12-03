package store

// 中国大区 (地理分区) 定义与省份归属。
//
// 调度链路: 来源 IP -> geoip 城市 -> 省份 -> 大区 -> 该大区节点 -> 默认节点 -> 备用节点。
// 大区名称同时作为节点 area 字段与控制台展示的规范值, 不要随意改名。

import "strings"

// 大区常量。
const (
	AreaNorth     = "华北"
	AreaNortheast = "东北"
	AreaEast      = "华东"
	AreaCentral   = "华中"
	AreaSouth     = "华南"
	AreaSouthwest = "西南"
	AreaNorthwest = "西北"
	AreaHMT       = "港澳台"
	AreaOverseas  = "海外"

	// AreaDefault 不限大区: 该节点/入口对任意来源大区都可用,
	// 仅在来源大区没有任何专属节点时作为兜底被选中。
	// 控制台「覆盖大区」下拉的第一项即此值。
	AreaDefault = "默认"
)

// AllAreas 全部大区 (按常见排布顺序, 控制台下拉使用)。
var AllAreas = []string{
	AreaNorth, AreaNortheast, AreaEast, AreaCentral,
	AreaSouth, AreaSouthwest, AreaNorthwest, AreaHMT, AreaOverseas,
}

// AreaOptions 控制台下拉选项: 「默认」在前, 其后是九个大区。
func AreaOptions() []string {
	out := make([]string, 0, len(AllAreas)+1)
	out = append(out, AreaDefault)
	return append(out, AllAreas...)
}

// IsAreaDefault 判断是否为「不限大区」的兜底配置 (空值同样视为默认)。
func IsAreaDefault(area string) bool {
	a := strings.TrimSpace(area)
	return a == "" || a == AreaDefault
}

// areaProvinces 大区 -> 覆盖省份 (标准七大地理分区)。
var areaProvinces = map[string][]string{
	AreaNorth:     {"北京", "天津", "河北", "山西", "内蒙古"},
	AreaNortheast: {"辽宁", "吉林", "黑龙江"},
	AreaEast:      {"上海", "江苏", "浙江", "安徽", "福建", "江西", "山东"},
	AreaCentral:   {"河南", "湖北", "湖南"},
	AreaSouth:     {"广东", "广西", "海南"},
	AreaSouthwest: {"重庆", "四川", "贵州", "云南", "西藏"},
	AreaNorthwest: {"陕西", "甘肃", "青海", "宁夏", "新疆"},
	AreaHMT:       {"香港", "澳门", "台湾"},
}

// provinceArea 省份 -> 大区 (由 areaProvinces 反向生成)。
var provinceArea = func() map[string]string {
	m := make(map[string]string, 40)
	for area, provinces := range areaProvinces {
		for _, p := range provinces {
			m[p] = area
		}
	}
	return m
}()

// provinceAliases 省份全称/别称 -> 规范简称。
var provinceAliases = map[string]string{
	"内蒙古自治区": "内蒙古", "广西壮族自治区": "广西", "宁夏回族自治区": "宁夏",
	"新疆维吾尔自治区": "新疆", "西藏自治区": "西藏",
	"香港特别行政区": "香港", "澳门特别行政区": "澳门",
	"北京市": "北京", "天津市": "天津", "上海市": "上海", "重庆市": "重庆",
	"黑龙江省": "黑龙江", "内蒙古省": "内蒙古",
}

// provinceEN 英文省名 (小写) -> 规范简称。
// 本地 mmdb (ip2location LITE / GeoLite2 英文档) 与英文 geoip 接口返回的是英文省名,
// 归一化后仍可命中大区映射。
var provinceEN = map[string]string{
	"beijing": "北京", "tianjin": "天津", "hebei": "河北", "shanxi": "山西",
	"inner mongolia": "内蒙古", "nei mongol": "内蒙古",
	"liaoning": "辽宁", "jilin": "吉林", "heilongjiang": "黑龙江",
	"shanghai": "上海", "jiangsu": "江苏", "zhejiang": "浙江", "anhui": "安徽",
	"fujian": "福建", "jiangxi": "江西", "shandong": "山东",
	"henan": "河南", "hubei": "湖北", "hunan": "湖南",
	"guangdong": "广东", "guangxi": "广西", "hainan": "海南",
	"chongqing": "重庆", "sichuan": "四川", "guizhou": "贵州", "yunnan": "云南",
	"tibet": "西藏", "xizang": "西藏",
	"shaanxi": "陕西", "gansu": "甘肃", "qinghai": "青海", "ningxia": "宁夏",
	"xinjiang": "新疆", "hong kong": "香港", "macau": "澳门", "macao": "澳门",
	"taiwan": "台湾",
}

// NormalizeProvince 归一化省份名: 去空白, 去「省/市」后缀, 映射自治区全称与英文省名。
// 输入 "广东省" / "广东" / " 广东 " / "Guangdong" 均返回 "广东"; 无法识别时返回去空白后的原值。
func NormalizeProvince(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if v, ok := provinceAliases[p]; ok {
		return v
	}
	// 英文省名 (本地 mmdb / 英文 geoip 接口)
	if v, ok := provinceEN[strings.ToLower(p)]; ok {
		return v
	}
	// 常见后缀剥离 (自治区类已在 aliases 中处理, 这里处理 省/市)
	for _, suffix := range []string{"特别行政区", "自治区", "省", "市"} {
		if strings.HasSuffix(p, suffix) {
			trimmed := strings.TrimSuffix(p, suffix)
			if trimmed == "" {
				break
			}
			if v, ok := provinceAliases[trimmed]; ok {
				return v
			}
			return trimmed
		}
	}
	return p
}

// AreaForProvince 省份 -> 大区; 未识别返回空串 (调用方回退默认节点)。
func AreaForProvince(province string) string {
	p := NormalizeProvince(province)
	if p == "" {
		return ""
	}
	if area, ok := provinceArea[p]; ok {
		return area
	}
	// 容错: 输入可能是 "广东深圳" 这类拼接值, 做包含匹配
	for name, area := range provinceArea {
		if strings.Contains(p, name) {
			return area
		}
	}
	return ""
}

// ProvincesOfArea 返回大区覆盖的省份列表 (副本, 防止调用方改写)。
func ProvincesOfArea(area string) []string {
	src, ok := areaProvinces[area]
	if !ok {
		return nil
	}
	out := make([]string, len(src))
	copy(out, src)
	return out
}

// AreaOfNode 推导节点所属大区: 优先显式 area, 否则按 province 反查。
// 显式填「默认」表示不限大区 (全大区兜底), 原样返回 AreaDefault。
func AreaOfNode(area, province string) string {
	a := strings.TrimSpace(area)
	if a == AreaDefault {
		return AreaDefault
	}
	if a != "" {
		return a
	}
	return AreaForProvince(province)
}

// IsChinaProvince 判断省份是否属于中国大陆/港澳台 (用于海外流量区分)。
func IsChinaProvince(province string) bool {
	_, ok := provinceArea[NormalizeProvince(province)]
	return ok
}
