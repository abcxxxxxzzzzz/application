package store

import (
	"context"
	"database/sql"
	"math"
	"sort"
)

// AppMetrics 单个 APP 的实时监控全景。
type AppMetrics struct {
	AppID           int64            `json:"app_id"`
	WindowMinutes   int              `json:"window_minutes"`
	Realtime        RealtimeMetrics  `json:"realtime"`
	Series          []MetricPoint    `json:"series"`          // 每分钟时序
	TerminalTypes   []NameValue      `json:"terminal_types"`  // 来源终端分布
	StatusDist      []NameValue      `json:"status_dist"`     // 状态码分布
	LatencyBuckets  []NameValue      `json:"latency_buckets"` // 耗时分布
	SlowURLs        []URLMetric      `json:"slow_urls"`       // 耗时 URL 排行
	UpstreamStatus  []NameValue      `json:"upstream_status"` // 回源状态码分布
	ErrorRateSeries []ErrorRatePoint `json:"error_rate_series"`
}

type RealtimeMetrics struct {
	BandwidthBPS    int64   `json:"bandwidth_bps"`    // 当前每分钟折算 bps
	PeakBPS         int64   `json:"peak_bps"`         // 窗口内峰值 bps
	Connections     int64   `json:"connections"`      // 当前活跃连接
	ActiveTerminals int64   `json:"active_terminals"` // 终端活跃数
	RequestTotal    int64   `json:"request_total"`
	ErrorRate       float64 `json:"error_rate"` // 0~100
	P50MS           int     `json:"p50_ms"`
	P95MS           int     `json:"p95_ms"`
	P99MS           int     `json:"p99_ms"`
	TTFBAvgMS       int     `json:"ttfb_avg_ms"`
}

type MetricPoint struct {
	Time         string `json:"time"`
	BandwidthIn  int64  `json:"bytes_in"`
	BandwidthOut int64  `json:"bytes_out"`
	BPS          int64  `json:"bps"`
	Connections  int64  `json:"connections"`
	Requests     int64  `json:"requests"`
	Errors       int64  `json:"errors"`
	P95MS        int    `json:"p95_ms"`
	P99MS        int    `json:"p99_ms"`
}

type NameValue struct {
	Name  string `json:"name"`
	Value int64  `json:"value"`
}

type URLMetric struct {
	ServiceID string  `json:"service_id"`
	Count     int64   `json:"count"`
	AvgMS     int     `json:"avg_ms"`
	P95MS     int     `json:"p95_ms"`
	P99MS     int     `json:"p99_ms"`
	ErrorRate float64 `json:"error_rate"`
}

type ErrorRatePoint struct {
	Time      string  `json:"time"`
	ErrorRate float64 `json:"error_rate"`
}

// bucketFormat 按窗口自适应时间粒度:
//   - <=60 分钟  按分钟 (最多 60 点)
//   - 更长窗口   按小时 (7 天最多 168 点, 避免 10080 个点压垮前端)
func bucketFormat(minutes int) (string, int) {
	if minutes <= 60 {
		return "%m-%d %H:%i", 60
	}
	return "%m-%d %H:00", 3600
}

// AppRealtime 从 traffic_stats 取最近的带宽/连接时序。
func (s *Store) AppRealtime(ctx context.Context, appID int64, minutes int) ([]MetricPoint, error) {
	if minutes <= 0 {
		minutes = 10
	}
	fmtStr, bucketSec := bucketFormat(minutes)
	// 先在内层算好分桶别名, 外层只按别名分组:
	// MySQL 8 的 only_full_group_by 会把 SELECT 与 GROUP BY 中的占位符视为不同表达式而报 1055。
	rows, err := s.db.QueryContext(ctx, `
		SELECT bucket, SUM(bytes_in), SUM(bytes_out), MAX(connections), COUNT(*)
		FROM (
			SELECT DATE_FORMAT(ts,?) AS bucket, ts, bytes_in, bytes_out, connections
			FROM traffic_stats
			WHERE app_id=? AND ts > NOW() - INTERVAL ? MINUTE
		) t
		GROUP BY bucket ORDER BY MIN(ts)`, fmtStr, appID, minutes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MetricPoint
	for rows.Next() {
		var p MetricPoint
		var in, outBytes, samples int64
		if err := rows.Scan(&p.Time, &in, &outBytes, &p.Connections, &samples); err != nil {
			return nil, err
		}
		p.BandwidthIn = in
		p.BandwidthOut = outBytes
		// 按采样次数折算每秒字节, 再乘 8 得 bps
		b := (in + outBytes) / int64(bucketSec)
		if samples > 0 {
			b = (in + outBytes) / samples / 30
		}
		p.BPS = b * 8
		out = append(out, p)
	}
	return out, rows.Err()
}

// QueryTerminals 统计窗口内活跃终端数及终端类型分布。
func (s *Store) QueryTerminals(ctx context.Context, appID int64, minutes int) (int64, []NameValue, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT client_type, COUNT(DISTINCT terminal_id)
		FROM app_terminals
		WHERE app_id=? AND last_seen > NOW() - INTERVAL ? MINUTE
		GROUP BY client_type ORDER BY 2 DESC`, appID, minutes)
	if err != nil {
		return 0, nil, err // 兼容未迁移的库
	}
	defer rows.Close()
	var total int64
	out := []NameValue{}
	for rows.Next() {
		var v NameValue
		if err := rows.Scan(&v.Name, &v.Value); err != nil {
			return 0, nil, err
		}
		total += v.Value
		out = append(out, v)
	}
	return total, out, rows.Err()
}

type latencyRow struct {
	Duration int
	Status   string
	Service  string
	UpStatus int
}

// CollectLatencyRows 取窗口内链路日志的耗时/状态/服务/回源状态码用于分布与分位数计算。
func (s *Store) CollectLatencyRows(ctx context.Context, appID int64, minutes int, limit int) ([]latencyRow, error) {
	if limit <= 0 {
		limit = 5000
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT duration_ms, status, service_id, IFNULL(upstream_status,0)
		FROM request_logs
		WHERE app_id=? AND connected_at > NOW() - INTERVAL ? MINUTE
		ORDER BY connected_at DESC LIMIT ?`, appID, minutes, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []latencyRow
	for rows.Next() {
		var r latencyRow
		if err := rows.Scan(&r.Duration, &r.Status, &r.Service, &r.UpStatus); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ErrorRateSeries 按自适应时间粒度统计请求错误率。
func (s *Store) ErrorRateSeries(ctx context.Context, appID int64, minutes int) ([]ErrorRatePoint, error) {
	fmtStr, _ := bucketFormat(minutes)
	rows, err := s.db.QueryContext(ctx, `
		SELECT bucket, COUNT(*), SUM(status IN ('rejected','upstream_failed','timeout'))
		FROM (
			SELECT DATE_FORMAT(connected_at,?) AS bucket, connected_at, status
			FROM request_logs
			WHERE app_id=? AND connected_at > NOW() - INTERVAL ? MINUTE
		) t
		GROUP BY bucket ORDER BY MIN(connected_at)`, fmtStr, appID, minutes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ErrorRatePoint
	for rows.Next() {
		var timeKey string
		var total, failed int64
		if err := rows.Scan(&timeKey, &total, &failed); err != nil {
			return nil, err
		}
		rate := 0.0
		if total > 0 {
			rate = float64(failed) / float64(total) * 100
		}
		out = append(out, ErrorRatePoint{Time: timeKey, ErrorRate: math.Round(rate*100) / 100})
	}
	return out, rows.Err()
}

// TTFBAvg 计算窗口内平均回源首字节耗时。
func (s *Store) TTFBAvg(ctx context.Context, appID int64, minutes int) (int, error) {
	var v sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT AVG(upstream_first_byte_ms) FROM request_logs
		WHERE app_id=? AND connected_at > NOW() - INTERVAL ? MINUTE
			AND upstream_first_byte_ms > 0`, appID, minutes).Scan(&v)
	if err != nil {
		return 0, err
	}
	if !v.Valid {
		return 0, nil
	}
	return int(v.Int64), nil
}

// GetAppMetrics 组装完整监控数据。
func (s *Store) GetAppMetrics(ctx context.Context, appID int64, minutes int) (*AppMetrics, error) {
	if minutes <= 0 {
		minutes = 10
	}
	m := &AppMetrics{AppID: appID, WindowMinutes: minutes}
	var err error
	if m.Series, err = s.AppRealtime(ctx, appID, minutes); err != nil {
		return nil, err
	}
	activeTerms, terminalTypes, _ := s.QueryTerminals(ctx, appID, minutes)
	m.Realtime.ActiveTerminals = activeTerms
	m.TerminalTypes = terminalTypes
	m.ErrorRateSeries, _ = s.ErrorRateSeries(ctx, appID, minutes)
	m.Realtime.TTFBAvgMS, _ = s.TTFBAvg(ctx, appID, minutes)

	// 当前值来自最后一个采样点
	if len(m.Series) > 0 {
		last := m.Series[len(m.Series)-1]
		m.Realtime.BandwidthBPS = last.BPS
		m.Realtime.Connections = last.Connections
	}
	for _, p := range m.Series {
		if p.BPS > m.Realtime.PeakBPS {
			m.Realtime.PeakBPS = p.BPS
		}
		m.Realtime.RequestTotal += p.Requests
	}

	limit := 5000
	if minutes > 1440 {
		limit = 20000
	}
	rows, err := s.CollectLatencyRows(ctx, appID, minutes, limit)
	if err != nil {
		return nil, err
	}
	durations := make([]int, 0, len(rows))
	statusMap := map[string]int64{}
	upMap := map[string]int64{}
	bucketMap := map[string]int64{}
	svcMap := map[string][]int{}
	svcErrors := map[string]int{}
	var failed int64
	for _, r := range rows {
		durations = append(durations, r.Duration)
		statusMap[r.Status]++
		if r.Status == "rejected" || r.Status == "upstream_failed" || r.Status == "timeout" {
			failed++
			svcErrors[r.Service]++
		}
		if r.UpStatus > 0 {
			upMap[httpStatusBucket(r.UpStatus)]++
		}
		bucketMap[latencyBucket(r.Duration)]++
		svcMap[r.Service] = append(svcMap[r.Service], r.Duration)
	}
	m.Realtime.P50MS = percentile(durations, 50)
	m.Realtime.P95MS = percentile(durations, 95)
	m.Realtime.P99MS = percentile(durations, 99)
	if len(rows) > 0 {
		m.Realtime.ErrorRate = math.Round(float64(failed)/float64(len(rows))*10000) / 100
	}
	m.StatusDist = sortedNameValues(statusMap)
	m.UpstreamStatus = sortedNameValues(upMap)
	for _, b := range []string{"0-50ms", "50-100ms", "100-300ms", "300-1000ms", ">1s"} {
		m.LatencyBuckets = append(m.LatencyBuckets, NameValue{Name: b, Value: bucketMap[b]})
	}
	for svc, ds := range svcMap {
		sum := 0
		for _, d := range ds {
			sum += d
		}
		avg := 0
		if len(ds) > 0 {
			avg = sum / len(ds)
		}
		er := 0.0
		if len(ds) > 0 {
			er = math.Round(float64(svcErrors[svc])/float64(len(ds))*10000) / 100
		}
		m.SlowURLs = append(m.SlowURLs, URLMetric{
			ServiceID: svc, Count: int64(len(ds)), AvgMS: avg,
			P95MS: percentile(ds, 95), P99MS: percentile(ds, 99), ErrorRate: er,
		})
	}
	sort.Slice(m.SlowURLs, func(i, j int) bool { return m.SlowURLs[i].P95MS > m.SlowURLs[j].P95MS })
	if len(m.SlowURLs) > 10 {
		m.SlowURLs = m.SlowURLs[:10]
	}
	return m, nil
}

func percentile(sorted []int, p int) int {
	if len(sorted) == 0 {
		return 0
	}
	cp := append([]int(nil), sorted...)
	sort.Ints(cp)
	idx := int(math.Ceil(float64(p)/100*float64(len(cp)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func latencyBucket(ms int) string {
	switch {
	case ms <= 50:
		return "0-50ms"
	case ms <= 100:
		return "50-100ms"
	case ms <= 300:
		return "100-300ms"
	case ms <= 1000:
		return "300-1000ms"
	default:
		return ">1s"
	}
}

func httpStatusBucket(code int) string {
	switch {
	case code < 300:
		return "2xx"
	case code < 400:
		return "3xx"
	case code < 500:
		return "4xx"
	default:
		return "5xx"
	}
}

func sortedNameValues(m map[string]int64) []NameValue {
	out := make([]NameValue, 0, len(m))
	for k, v := range m {
		if k == "" {
			k = "unknown"
		}
		out = append(out, NameValue{Name: k, Value: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Value > out[j].Value })
	return out
}

// RegisterTerminal 终端注册/心跳 (SDK 上报)。
func (s *Store) RegisterTerminal(ctx context.Context, appID int64, terminalID, clientType, ip, country, version string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO app_terminals (app_id,terminal_id,client_type,client_ip,country,version,first_seen,last_seen)
		VALUES (?,?,?,?,?,?,NOW(),NOW())
		ON DUPLICATE KEY UPDATE client_type=VALUES(client_type), client_ip=VALUES(client_ip),
			country=VALUES(country), version=VALUES(version), last_seen=NOW()`,
		appID, terminalID, clientType, ip, country, version)
	return err
}

// AppIDByKey 根据 AppKey 取 APP ID (调度/终端上报用)。
func (s *Store) AppIDByKey(ctx context.Context, appKey string) (int64, string, error) {
	var id int64
	var group string
	err := s.db.QueryRowContext(ctx, `SELECT id, IFNULL(node_group,'default') FROM apps WHERE app_key=?`, appKey).
		Scan(&id, &group)
	return id, group, err
}
