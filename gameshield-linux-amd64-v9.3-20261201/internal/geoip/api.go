package geoip

// 三方 GeoIP 接口兜底: 令牌桶限速 + 连续失败熔断 + 同 IP 并发合并 + 正负缓存。
// 上量后即使仍保留三方兜底, 也不会因为接口限速而拖慢调度 (被限速时直接按未知处理)。

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

type httpDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

func newHTTPClient(timeout time.Duration) httpDoer {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			MaxIdleConns:        64,
			MaxIdleConnsPerHost: 16,
			IdleConnTimeout:     90 * time.Second,
		},
	}
}

// ---------------- 令牌桶 ----------------

type apiLimiter struct {
	mu     sync.Mutex
	tokens float64
	burst  float64
	perSec float64
	last   time.Time
}

func newAPILimiter(qpm int) *apiLimiter {
	l := &apiLimiter{perSec: float64(qpm) / 60.0, last: nowFunc()}
	if qpm <= 0 {
		l.perSec = 0 // 0 表示不限
		return l
	}
	l.burst = float64(qpm) / 6.0 // 允许 10 秒的量突发
	if l.burst < 1 {
		l.burst = 1
	}
	if l.burst > 10 {
		l.burst = 10
	}
	l.tokens = l.burst
	return l
}

// allow 取一个令牌, 取不到立即返回 false (绝不阻塞调度链路)。
func (l *apiLimiter) allow() bool {
	if l.perSec <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := nowFunc()
	if d := now.Sub(l.last).Seconds(); d > 0 {
		l.tokens += d * l.perSec
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		l.last = now
	}
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

// ---------------- 熔断器 ----------------

type breaker struct {
	mu        sync.Mutex
	fails     int
	openUntil time.Time
}

const (
	breakerThreshold = 5
	breakerCooldown  = 60 * time.Second
)

func (b *breaker) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !nowFunc().Before(b.openUntil)
}

func (b *breaker) ok() {
	b.mu.Lock()
	b.fails = 0
	b.mu.Unlock()
}

func (b *breaker) fail() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails++
	if b.fails >= breakerThreshold {
		b.openUntil = nowFunc().Add(breakerCooldown)
		b.fails = 0
	}
}

// ---------------- 并发合并 ----------------

type flightGroup struct {
	mu sync.Mutex
	m  map[string]*flightCall
}

type flightCall struct {
	done chan struct{}
	loc  Location
}

func newFlightGroup() flightGroup { return flightGroup{m: map[string]*flightCall{}} }

// do 相同 key 的并发请求只真正执行一次。
func (g *flightGroup) do(ctx context.Context, key string, fn func() Location) Location {
	g.mu.Lock()
	if c, ok := g.m[key]; ok {
		g.mu.Unlock()
		select {
		case <-c.done:
			return c.loc
		case <-ctx.Done():
			return Location{Country: Unknown, Source: "none"}
		}
	}
	c := &flightCall{done: make(chan struct{})}
	g.m[key] = c
	g.mu.Unlock()

	c.loc = fn()

	g.mu.Lock()
	delete(g.m, key)
	g.mu.Unlock()
	close(c.done)
	return c.loc
}

// ---------------- 三方查询 ----------------

// lookupAPI 三方查询入口。
// 限速/熔断判断放在 flight 内部: 只有真正发起请求的那个 goroutine 消耗令牌,
// 同 IP 的并发请求合并后共享结果, 不会因为合并而白白吃掉配额。
func (r *Resolver) lookupAPI(ctx context.Context, key string) Location {
	return r.flight.do(ctx, key, func() Location {
		loc := Location{Country: Unknown, Source: "none"}

		// 并发期间可能已被其他请求写入缓存
		if l, ok := r.cacheGet(key); ok {
			l.Source = "cache"
			return l
		}
		if !r.brk.allow() {
			return loc // 熔断中: 直接按未知处理, 不缓存
		}
		if !r.limit.allow() {
			return loc // 触发限速: 直接按未知处理, 不缓存 (下次请求再试)
		}

		l := r.queryAPI(ctx, key)
		if l.Country == "" {
			l.Country = Unknown
		}
		if l.Country == Unknown {
			r.brk.fail()
		} else {
			r.brk.ok()
		}
		r.cachePut(key, l)
		l.Source = "api"
		return l
	})
}

// queryAPI 查询 HTTP GeoIP 服务, 兼容 ip-api / ipinfo / 自建服务字段命名。
func (r *Resolver) queryAPI(ctx context.Context, ip string) Location {
	loc := Location{Country: Unknown}
	url := strings.ReplaceAll(r.url, "{ip}", ip)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return loc
	}
	req.Header.Set("Accept", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return loc
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return loc
	}
	var data map[string]any
	if json.NewDecoder(resp.Body).Decode(&data) != nil {
		return loc
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := data[k].(string); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	loc.Country = strings.ToUpper(str("countryCode", "country_code", "country", "country_iso"))
	if loc.Country == "" {
		loc.Country = Unknown
	}
	loc.Province = str("regionName", "region", "province", "subdivision")
	loc.City = str("city", "cityName")
	return loc
}
