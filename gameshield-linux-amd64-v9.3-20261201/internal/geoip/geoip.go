// Package geoip 根据客户端 IP 解析来源国家 / 省份 / 城市。
//
// 解析优先级 (全部命中即返回, 越靠前越"本地"):
//  1. 本地 CIDR 表 (cidr,country[,city,province]) —— 自定义覆盖 / 小规模精确表, 排序后二分查找
//  2. 本地 mmdb 库 (GeoLite2-City / GeoLite2-Country / ip2location LITE / DB-IP) —— 整库离线, 无外部依赖
//  3. 内存缓存 (正/负缓存)
//  4. 三方 HTTP 接口 —— 带令牌桶限速 + 熔断 + 同 IP 请求合并, 避免上量后被限速
//
// 生产环境建议只配 1 + 2, 把 geoip_url 留空即可完全不依赖外部服务。
package geoip

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"
)

// Unknown 表示无法识别的国家代码, 策略可显式拦截 ZZ。
const Unknown = "ZZ"

// Options 解析器配置。
type Options struct {
	// CIDRFile 本地 CIDR 表, 支持逗号分隔多个文件。
	CIDRFile string
	// MMDBFile 本地 mmdb 库, 支持逗号分隔多个文件 (按顺序查找, 先命中先返回)。
	MMDBFile string
	// APIURL 三方查询地址, 支持 {ip} 占位符; 留空表示禁用三方查询。
	APIURL string
	// CacheTTL 三方查询结果缓存时长, 默认 24h。
	CacheTTL time.Duration
	// NegativeTTL 未识别结果的缓存时长, 默认 10min, 避免反复打三方。
	NegativeTTL time.Duration
	// APIQPM 三方接口每分钟请求上限, 默认 40 (ip-api 免费额度 45/min); <=0 表示不限。
	APIQPM int
	// APITimeout 单次三方请求超时, 默认 800ms。
	APITimeout time.Duration
	// DisableAPI 强制关闭三方查询 (仅本地库)。
	DisableAPI bool
}

// Resolver 地理位置解析器 (并发安全)。
type Resolver struct {
	ranges    []ipRange // 按 start 升序
	prefixMax []uint32  // prefixMax[i] = ranges[0..i] 的最大 end, 用于回溯剪枝
	mmdbs     []*mmdbReader

	url         string
	ttl         time.Duration
	negativeTTL time.Duration
	apiOff      bool

	mu    sync.RWMutex
	cache map[string]cacheEntry // ip -> 解析结果 (含负缓存)

	flight flightGroup
	limit  *apiLimiter
	brk    breaker
	client httpDoer
}

type cacheEntry struct {
	loc     Location
	expires time.Time
}

var nowFunc = time.Now

// New 兼容旧签名: cidrFile 可为空或逗号分隔多文件。
func New(cidrFile, url string, ttl time.Duration) (*Resolver, error) {
	return NewWithOptions(Options{CIDRFile: cidrFile, APIURL: url, CacheTTL: ttl})
}

// NewWithOptions 按配置构建解析器。
func NewWithOptions(o Options) (*Resolver, error) {
	if o.CacheTTL <= 0 {
		o.CacheTTL = 24 * time.Hour
	}
	if o.NegativeTTL <= 0 {
		o.NegativeTTL = 10 * time.Minute
	}
	if o.APIQPM == 0 {
		o.APIQPM = 40
	}
	if o.APITimeout <= 0 {
		o.APITimeout = 800 * time.Millisecond
	}
	r := &Resolver{
		url: o.APIURL, ttl: o.CacheTTL, negativeTTL: o.NegativeTTL,
		apiOff: o.DisableAPI || strings.TrimSpace(o.APIURL) == "",
		cache:  map[string]cacheEntry{},
		flight: newFlightGroup(),
		limit:  newAPILimiter(o.APIQPM),
		client: newHTTPClient(o.APITimeout),
	}
	if err := r.loadCIDRFiles(o.CIDRFile); err != nil {
		return nil, err
	}
	if err := r.loadMMDBFiles(o.MMDBFile); err != nil {
		return nil, err
	}
	return r, nil
}

// Close 释放本地库句柄。
func (r *Resolver) Close() error {
	var firstErr error
	for _, db := range r.mmdbs {
		if err := db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	r.mmdbs = nil
	return firstErr
}

// Stats 本地库概况 (控制台/健康检查展示)。
type Stats struct {
	CIDRRanges int    `json:"cidr_ranges"`
	MMDBFiles  int    `json:"mmdb_files"`
	MMDBType   string `json:"mmdb_type"`
	APIMode    string `json:"api_mode"` // disabled / enabled
}

// Stats 返回当前数据源概况。
func (r *Resolver) Stats() Stats {
	st := Stats{CIDRRanges: len(r.ranges), MMDBFiles: len(r.mmdbs), APIMode: "disabled"}
	if !r.apiOff {
		st.APIMode = "enabled"
	}
	for _, db := range r.mmdbs {
		if t := db.Type(); t != "" {
			st.MMDBType = t
			break
		}
	}
	return st
}

// LocalOnly 是否完全本地 (不依赖三方接口)。
func (r *Resolver) LocalOnly() bool { return r.apiOff }

// Country 返回 IP 所属国家代码 (本地库优先, 未命中才走三方)。
func (r *Resolver) Country(ctx context.Context, ip string) string {
	return r.Lookup(ctx, ip).Country
}

// Location IP 归属: 国家 / 城市 / 省份。
type Location struct {
	Country  string `json:"country"`
	City     string `json:"city"`
	Province string `json:"province"`
	// Source 命中来源: cidr / mmdb / cache / api / none (便于排障)
	Source string `json:"source,omitempty"`
}

// Lookup 解析 IP 完整地理位置。
func (r *Resolver) Lookup(ctx context.Context, ip string) Location {
	loc := Location{Country: Unknown, Source: "none"}
	addr := net.ParseIP(strings.TrimSpace(ip))
	if addr == nil {
		return loc
	}

	// 1. 本地 CIDR 表 (自定义覆盖优先)
	if v4 := addr.To4(); v4 != nil {
		if e, ok := r.lookupRange(ipToUint32(v4)); ok {
			return Location{Country: e.country, City: e.city, Province: e.province, Source: "cidr"}
		}
	}
	// 2. 本地 mmdb 库
	if l, ok := r.lookupMMDB(addr); ok {
		l.Source = "mmdb"
		return l
	}
	// 3. 缓存
	key := addr.String()
	if l, ok := r.cacheGet(key); ok {
		l.Source = "cache"
		return l
	}
	if r.apiOff {
		return loc
	}
	// 4. 三方 (合并同 IP 并发请求, 限速 + 熔断)
	return r.lookupAPI(ctx, key)
}

// cacheGet 读缓存 (含负缓存)。
func (r *Resolver) cacheGet(key string) (Location, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.cache[key]
	if !ok || !c.expires.After(nowFunc()) {
		return Location{}, false
	}
	return c.loc, true
}

func (r *Resolver) cachePut(key string, loc Location) {
	ttl := r.ttl
	if loc.Country == "" || loc.Country == Unknown {
		ttl = r.negativeTTL
	}
	r.mu.Lock()
	// 简单的容量保护: 超过 20 万条时清空重建, 避免内存无限增长
	if len(r.cache) > 200000 {
		r.cache = map[string]cacheEntry{}
	}
	r.cache[key] = cacheEntry{loc: loc, expires: nowFunc().Add(ttl)}
	r.mu.Unlock()
}
