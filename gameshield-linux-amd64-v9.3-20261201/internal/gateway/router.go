// Package gateway 边缘节点网关 (多节点自管集群, 无 GA 依赖)。
package gateway

import (
	"io"
	"strings"
	"sync"
)

// Route 路由表条目 (控制中心下发)。
type Route struct {
	AppID           int64  `json:"app_id"`
	AppKey          string `json:"app_key"`
	ServiceID       string `json:"service_id"`
	Protocol        string `json:"protocol"`
	OriginIP        string `json:"origin_ip"`
	OriginPort      int    `json:"origin_port"`
	PassthroughMode string `json:"passthrough_mode"`
}

// SecretEntry 密钥表条目。
type SecretEntry struct {
	AppID  int64  `json:"app_id"`
	AppKey string `json:"app_key"`
	Secret string `json:"secret"`
	Prev   string `json:"prev"`
}

// RoutesPayload /internal/routes 响应: 路由 + 密钥 + 策略。
type RoutesPayload struct {
	UpdatedAt string           `json:"updated_at"`
	Secrets   []SecretEntry    `json:"secrets"`
	Routes    map[string]Route `json:"routes"`
	Policies  PolicyPayload    `json:"policies"`
}

// Router 线程安全路由表, 周期性从控制中心同步。
type Router struct {
	mu      sync.RWMutex
	payload *RoutesPayload
}

// NewRouter 创建空路由表。
func NewRouter() *Router {
	return &Router{payload: &RoutesPayload{Routes: map[string]Route{}}}
}

// Update 原子替换路由与策略。
func (r *Router) Update(p *RoutesPayload) {
	if p.Routes == nil {
		p.Routes = map[string]Route{}
	}
	r.mu.Lock()
	r.payload = p
	r.mu.Unlock()
}

// Policies 返回当前策略包。
func (r *Router) Policies() PolicyPayload {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.payload.Policies
}

// Secrets 返回 AppKey->Secret 映射 (含上一代密钥)。
func (r *Router) Secrets() map[string]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	m := make(map[string]string, len(r.payload.Secrets))
	for _, s := range r.payload.Secrets {
		m[s.AppKey] = s.Secret
		if s.Prev != "" {
			m[s.AppKey+"#prev"] = s.Prev
		}
	}
	return m
}

// AppIDByKey 按 AppKey 查租户 ID (握手鉴权后日志用)。
func (r *Router) AppIDByKey(appKey string) int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, s := range r.payload.Secrets {
		if strings.TrimSuffix(s.AppKey, "#prev") == appKey {
			return s.AppID
		}
	}
	return 0
}

// Route 查询路由。
func (r *Router) Route(appKey, serviceID string) (Route, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rt, ok := r.payload.Routes[appKey+"/"+serviceID]
	return rt, ok
}

// StatsCounter 节点统计计数器。
type StatsCounter struct {
	mu          sync.Mutex
	connections map[int64]int64
	newConns    map[int64]int64
	bytesIn     map[int64]int64
	bytesOut    map[int64]int64
	blocked     map[int64]int64
}

// NewStatsCounter 创建计数器。
func NewStatsCounter() *StatsCounter {
	return &StatsCounter{
		connections: map[int64]int64{}, newConns: map[int64]int64{},
		bytesIn: map[int64]int64{}, bytesOut: map[int64]int64{},
		blocked: map[int64]int64{},
	}
}

func (c *StatsCounter) AddConn(appID int64) {
	c.mu.Lock()
	c.connections[appID]++
	c.newConns[appID]++
	c.mu.Unlock()
}
func (c *StatsCounter) DelConn(appID int64) {
	c.mu.Lock()
	c.connections[appID]--
	c.mu.Unlock()
}
func (c *StatsCounter) AddBytes(appID int64, in, out int64) {
	c.mu.Lock()
	c.bytesIn[appID] += in
	c.bytesOut[appID] += out
	c.mu.Unlock()
}
func (c *StatsCounter) AddBlocked(appID int64) {
	c.mu.Lock()
	c.blocked[appID]++
	c.mu.Unlock()
}

// StatDelta 一次快照的增量。
type StatDelta struct {
	Active   int64 `json:"active"`
	NewConns int64 `json:"new_conns"`
	BytesIn  int64 `json:"bytes_in"`
	BytesOut int64 `json:"bytes_out"`
	Blocked  int64 `json:"blocked"`
}

// Totals 返回全局汇总 (心跳用)。
func (c *StatsCounter) Totals() (active, newConns, blocked int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range c.connections {
		active += v
	}
	for _, v := range c.newConns {
		newConns += v
	}
	for _, v := range c.blocked {
		blocked += v
	}
	return
}

// Snapshot 取走增量并保留活跃连接数。
func (c *StatsCounter) Snapshot() map[int64]*StatDelta {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[int64]*StatDelta{}
	for id := range c.connections {
		out[id] = &StatDelta{}
	}
	for id, v := range c.newConns {
		d := out[id]
		if d == nil {
			d = &StatDelta{}
			out[id] = d
		}
		d.NewConns = v
		delete(c.newConns, id)
	}
	for id, v := range c.bytesIn {
		out[id].BytesIn = v
		delete(c.bytesIn, id)
	}
	for id, v := range c.bytesOut {
		out[id].BytesOut = v
		delete(c.bytesOut, id)
	}
	for id, v := range c.blocked {
		out[id].Blocked = v
		delete(c.blocked, id)
	}
	for id, v := range c.connections {
		out[id].Active = v
	}
	return out
}

// relay 双向搬运并记录字节统计。
func relay(appID int64, counter *StatsCounter, dst io.Writer, src io.Reader, inbound bool) {
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if inbound {
				counter.AddBytes(appID, int64(n), 0)
			} else {
				counter.AddBytes(appID, 0, int64(n))
			}
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
