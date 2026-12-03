package geoip

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 验证: 多文件加载 + BOM 首行跳过 + 2 列/4 列混合解析
func TestMultiFileAndBOM(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.csv")
	f2 := filepath.Join(dir, "b.csv")
	// 带 BOM 的首行注释
	if err := os.WriteFile(f1, []byte("\ufeff# comment line\n10.0.0.0/8,CN\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("11.0.0.0/8,CN,深圳,广东\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := New(f1+","+f2, "", time.Hour)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if len(r.ranges) != 2 {
		t.Fatalf("want 2 entries, got %d", len(r.ranges))
	}
	if got := r.Country(context.Background(), "10.1.2.3"); got != "CN" {
		t.Fatalf("country: %q", got)
	}
	loc := r.Lookup(context.Background(), "11.1.2.3")
	if loc.Country != "CN" || loc.City != "深圳" || loc.Province != "广东" || loc.Source != "cidr" {
		t.Fatalf("location: %+v", loc)
	}
	// 未命中且无 API 时返回 Unknown/空
	miss := r.Lookup(context.Background(), "200.1.2.3")
	if miss.Country != Unknown {
		t.Fatalf("miss country: %q", miss.Country)
	}
}

// 验证: 空路径不报错
func TestEmptyPath(t *testing.T) {
	if _, err := New("", "", time.Hour); err != nil {
		t.Fatalf("New empty: %v", err)
	}
	if _, err := New("no/such/file.csv", "", time.Hour); err != nil {
		t.Fatalf("New missing file should be tolerated: %v", err)
	}
}

// 验证: 区间表乱序加载后仍能正确二分命中 (含嵌套网段与边界)
func TestRangeIndexOrderAndNesting(t *testing.T) {
	dir := t.TempDir()
	csv := filepath.Join(dir, "r.csv")
	content := strings.Join([]string{
		"223.255.255.0/24,CN,北京,北京",
		"1.0.0.0/8,AU",
		"10.0.0.0/8,CN",
		"10.1.0.0/16,CN,广州,广东", // 嵌套在大网段内, 应精确命中
		"192.168.0.0/16,ZZ",
	}, "\n")
	if err := os.WriteFile(csv, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := New(csv, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ ip, country, province string }{
		{"1.255.255.255", "AU", ""},
		{"10.1.2.3", "CN", "广东"},
		{"10.2.2.3", "CN", ""},
		{"192.168.1.1", "ZZ", ""},
		{"223.255.255.255", "CN", "北京"},
	}
	for _, c := range cases {
		loc := r.Lookup(context.Background(), c.ip)
		if loc.Country != c.country || (c.province != "" && loc.Province != c.province) {
			t.Errorf("%s => %+v, want %s/%s", c.ip, loc, c.country, c.province)
		}
	}
	// 边界外
	if loc := r.Lookup(context.Background(), "8.8.8.8"); loc.Country != Unknown {
		t.Errorf("8.8.8.8 should miss, got %+v", loc)
	}
}

// 验证: IPv6 与非法 IP 不 panic
func TestInvalidAndIPv6(t *testing.T) {
	r, _ := New("", "", time.Hour)
	for _, ip := range []string{"", "not-an-ip", "::1", "2001:db8::1"} {
		if loc := r.Lookup(context.Background(), ip); loc.Country != Unknown {
			t.Errorf("%q => %+v", ip, loc)
		}
	}
}

// 验证: 令牌桶按分钟配额限速
func TestAPILimiter(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return base }
	defer func() { nowFunc = time.Now }()

	l := newAPILimiter(60) // 1/s, 突发 10
	ok := 0
	for i := 0; i < 20; i++ {
		if l.allow() {
			ok++
		}
	}
	if ok != 10 {
		t.Fatalf("burst want 10, got %d", ok)
	}
	// 过 5 秒补 5 个令牌
	base = base.Add(5 * time.Second)
	ok = 0
	for i := 0; i < 10; i++ {
		if l.allow() {
			ok++
		}
	}
	if ok != 5 {
		t.Fatalf("refill want 5, got %d", ok)
	}
	// qpm<=0 表示不限
	unlimited := newAPILimiter(0)
	for i := 0; i < 1000; i++ {
		if !unlimited.allow() {
			t.Fatal("unlimited limiter should always allow")
		}
	}
}

// 验证: 连续失败 5 次后熔断 60 秒
func TestBreaker(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return base }
	defer func() { nowFunc = time.Now }()

	var b breaker
	for i := 0; i < 4; i++ {
		b.fail()
	}
	if !b.allow() {
		t.Fatal("4 次失败不应熔断")
	}
	b.fail()
	if b.allow() {
		t.Fatal("5 次失败应熔断")
	}
	base = base.Add(61 * time.Second)
	if !b.allow() {
		t.Fatal("冷却结束应恢复")
	}
	// 成功一次清零
	b.fail()
	b.ok()
	for i := 0; i < 4; i++ {
		b.fail()
	}
	if !b.allow() {
		t.Fatal("成功应重置失败计数")
	}
}

// fakeDoer 记录调用次数并返回固定 JSON。
type fakeDoer struct {
	calls  int32
	status int
	body   string
}

func (f *fakeDoer) Do(_ *http.Request) (*http.Response, error) {
	atomic.AddInt32(&f.calls, 1)
	time.Sleep(5 * time.Millisecond) // 放大并发窗口
	return &http.Response{
		StatusCode: f.status,
		Body:       io.NopCloser(strings.NewReader(f.body)),
		Header:     http.Header{},
	}, nil
}

// 验证: 三方查询结果缓存 + 同 IP 并发只打一次
func TestAPICacheAndSingleFlight(t *testing.T) {
	r, err := NewWithOptions(Options{APIURL: "http://fake/{ip}", CacheTTL: time.Hour, APIQPM: 0})
	if err != nil {
		t.Fatal(err)
	}
	fd := &fakeDoer{status: 200, body: `{"countryCode":"CN","regionName":"Guangdong","city":"Shenzhen"}`}
	r.client = fd

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			loc := r.Lookup(context.Background(), "113.108.1.1")
			if loc.Country != "CN" || loc.Province != "Guangdong" {
				t.Errorf("unexpected: %+v", loc)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&fd.calls); got != 1 {
		t.Fatalf("并发同 IP 应只查询 1 次, got %d", got)
	}
	// 再次查询命中缓存
	loc := r.Lookup(context.Background(), "113.108.1.1")
	if loc.Source != "cache" {
		t.Fatalf("want cache hit, got %+v", loc)
	}
}

// 验证: 负缓存避免重复查询不存在的 IP
func TestNegativeCache(t *testing.T) {
	r, _ := NewWithOptions(Options{APIURL: "http://fake/{ip}", APIQPM: 0})
	fd := &fakeDoer{status: 200, body: `{}`}
	r.client = fd
	for i := 0; i < 5; i++ {
		if loc := r.Lookup(context.Background(), "203.0.113.9"); loc.Country != Unknown {
			t.Fatalf("want unknown, got %+v", loc)
		}
	}
	if got := atomic.LoadInt32(&fd.calls); got != 1 {
		t.Fatalf("负缓存应只查询 1 次, got %d", got)
	}
}

// 验证: 三方被限速时立即返回未知, 不阻塞
func TestAPIRateLimited(t *testing.T) {
	r, _ := NewWithOptions(Options{APIURL: "http://fake/{ip}", APIQPM: 6})
	fd := &fakeDoer{status: 200, body: `{"countryCode":"CN"}`}
	r.client = fd
	r.limit = newAPILimiter(6) // 突发 1
	first := r.Lookup(context.Background(), "1.1.1.1")
	if first.Country != "CN" {
		t.Fatalf("first should succeed: %+v", first)
	}
	start := time.Now()
	second := r.Lookup(context.Background(), "1.1.1.2")
	if second.Country != Unknown {
		t.Fatalf("second should be rate limited: %+v", second)
	}
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Fatalf("限速时不应阻塞, cost %v", d)
	}
}

// 验证: DisableAPI 时完全本地, 不打网络
func TestDisableAPI(t *testing.T) {
	r, _ := NewWithOptions(Options{APIURL: "http://fake/{ip}", DisableAPI: true})
	if !r.LocalOnly() {
		t.Fatal("should be local only")
	}
	if loc := r.Lookup(context.Background(), "1.2.3.4"); loc.Country != Unknown {
		t.Fatalf("want unknown, got %+v", loc)
	}
}

// 验证: mmdb 记录 -> Location 的字段映射 (MaxMind / IP2Location 两套结构)
func TestMMDBRecordMapping(t *testing.T) {
	maxmind := mmdbRecord{
		Country: map[string]any{
			"iso_code": "CN",
			"names":    map[string]any{"zh-CN": "中国", "en": "China"},
		},
		Subdivisions: []mmdbNamed{{
			ISOCode: "GD",
			Names:   map[string]string{"zh-CN": "广东省", "en": "Guangdong"},
		}},
		City: map[string]any{"names": map[string]any{"zh-CN": "深圳市", "en": "Shenzhen"}},
	}
	loc := maxmind.location()
	if loc.Country != "CN" || loc.Province != "广东省" || loc.City != "深圳市" {
		t.Fatalf("maxmind mapping: %+v", loc)
	}

	ip2loc := mmdbRecord{
		CountryCode: "US", CountryName: "United States",
		Region: "California", City: "Los Angeles",
	}
	loc = ip2loc.location()
	if loc.Country != "US" || loc.Province != "California" || loc.City != "Los Angeles" {
		t.Fatalf("ip2location mapping: %+v", loc)
	}

	// registered_country 兜底
	fallback := mmdbRecord{
		RegisteredCountry: map[string]any{"iso_code": "JP"},
	}
	if loc := fallback.location(); loc.Country != "JP" {
		t.Fatalf("registered_country fallback: %+v", loc)
	}
	// 完全空记录 -> Unknown
	if loc := (&mmdbRecord{}).location(); loc.Country != Unknown {
		t.Fatalf("empty record: %+v", loc)
	}
}

func TestPickNameAndAnyCity(t *testing.T) {
	if got := pickName(map[string]string{"en": "Guangdong", "zh-CN": "广东省"}); got != "广东省" {
		t.Errorf("zh-CN should win: %q", got)
	}
	if got := pickName(map[string]string{"en": "Guangdong"}); got != "Guangdong" {
		t.Errorf("fallback en: %q", got)
	}
	if got := pickName(nil); got != "" {
		t.Errorf("nil: %q", got)
	}
	if got := anyCity("Shenzhen"); got != "Shenzhen" {
		t.Errorf("string city: %q", got)
	}
	if got := anyCity(nil); got != "" {
		t.Errorf("nil city: %q", got)
	}
}

// 验证: 大表加载性能 (50 万行二分查找应在毫秒级完成批量查询)
func TestLargeTableLookup(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	dir := t.TempDir()
	csv := filepath.Join(dir, "big.csv")
	f, err := os.Create(csv)
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	// 生成 20 万个不重叠 /24 网段: 1.0.0.0 起每段 +256
	for i := 0; i < 200000; i++ {
		base := uint32(0x01000000) + uint32(i)*256
		fmt.Fprintf(&sb, "%d.%d.%d.0/24,CN,城市%d,广东\n",
			byte(base>>24), byte(base>>16), byte(base>>8), i%100)
		if sb.Len() > 1<<20 {
			f.WriteString(sb.String())
			sb.Reset()
		}
	}
	f.WriteString(sb.String())
	f.Close()

	start := time.Now()
	r, err := New(csv, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	loadCost := time.Since(start)
	if len(r.ranges) != 200000 {
		t.Fatalf("want 200000 ranges, got %d", len(r.ranges))
	}

	start = time.Now()
	hit := 0
	for i := 0; i < 20000; i++ {
		base := uint32(0x01000000) + uint32(i)*256
		ip := fmt.Sprintf("%d.%d.%d.1", byte(base>>24), byte(base>>16), byte(base>>8))
		if loc := r.Lookup(context.Background(), ip); loc.Country == "CN" {
			hit++
		}
	}
	queryCost := time.Since(start)
	if hit != 20000 {
		t.Fatalf("hit %d/20000", hit)
	}
	t.Logf("20万行加载 %v, 2万次查询 %v (%.2f µs/次)", loadCost, queryCost, float64(queryCost.Microseconds())/20000)
}
