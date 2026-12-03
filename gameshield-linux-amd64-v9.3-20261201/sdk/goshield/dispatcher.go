package goshield

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

// refreshNodes 多源加密调度种子:
//
//	源1: HTTPDNS / 调度 API (主) —— 响应经服务端 Ed25519 签名
//	源2: 多云 OSS 静态签名 JSON (兜底)
//	源3: 编译内置 Anycast IP (最后兜底)
func (c *Client) refreshNodes() error {
	var nodes []Node
	var meta *scheduleMeta
	var err error
	if urls := c.schedulerList(); len(urls) > 0 {
		nodes, meta, err = c.fetchFromSchedulers(urls)
	}
	if len(nodes) == 0 && c.opts.OSSSeedURL != "" {
		log.Printf("[goshield] 调度未拿到节点 (%s), 回退 OSS 种子", describeNoNode(err, meta))
		nodes, err = c.fetchOSSSeed()
	}
	if len(nodes) == 0 && len(c.opts.AnycastIPs) > 0 {
		log.Printf("[goshield] OSS 种子未拿到节点 (%v), 回退内置 Anycast", err)
		nodes = make([]Node, 0, len(c.opts.AnycastIPs))
		for _, ip := range c.opts.AnycastIPs {
			nodes = append(nodes, Node{IP: ip, TCPPort: 9001, UDPPort: 9002})
		}
	}
	if len(nodes) == 0 {
		return noNodeError(err, meta)
	}
	// 过滤熔断节点
	live := make([]Node, 0, len(nodes))
	for _, n := range nodes {
		if !c.isBanned(n.IP) {
			live = append(live, n)
		}
	}
	if len(live) == 0 {
		return ErrNoNode
	}
	c.mu.Lock()
	c.nodes = live
	c.mu.Unlock()
	return nil
}

// fetchFromSchedulers 依次尝试多个调度中心, 实现主备/多活。
//
// 从「上次成功的那个」开始轮转, 这样正常情况下永远只打一个地址 (省一次超时),
// 只有它挂了才顺延到下一个。任何一个返回了非空节点就立刻采用并记住下标。
func (c *Client) fetchFromSchedulers(urls []string) ([]Node, *scheduleMeta, error) {
	start := c.schedIndex()
	if start < 0 || start >= len(urls) {
		start = 0
	}
	var firstErr error
	var emptyMeta *scheduleMeta
	for i := 0; i < len(urls); i++ {
		idx := (start + i) % len(urls)
		nodes, meta, err := c.fetchSchedulerAt(urls[idx])
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", urls[idx], err)
			}
			if len(urls) > 1 {
				log.Printf("[goshield] 调度中心 %s 不可用, 尝试下一个: %v", urls[idx], err)
			}
			continue
		}
		if len(nodes) == 0 {
			// 请求成功但没节点: 记下原因继续试其他调度中心 (数据可能还没同步)
			emptyMeta = meta
			if len(urls) > 1 {
				log.Printf("[goshield] 调度中心 %s 返回 0 个节点, 尝试下一个", urls[idx])
			}
			continue
		}
		if idx != start {
			log.Printf("[goshield] 已切换到调度中心 %s", urls[idx])
		}
		c.setSchedIndex(idx)
		return nodes, meta, nil
	}
	// 有调度中心正常应答过 (只是没节点) 时, 优先透出它的原因, 比超时错误有用得多
	if emptyMeta != nil {
		return nil, emptyMeta, nil
	}
	return nil, nil, firstErr
}

// scheduleMeta 调度响应里的排障信息 (不含节点)。
// 控制台在 nodes 为空时会填 Reason, 客户端原样透出, 免去抓包排查。
type scheduleMeta struct {
	Strategy string `json:"strategy"`
	Area     string `json:"area"`
	Group    string `json:"group"`
	Reason   string `json:"reason"`
}

// describeNoNode 生成「为什么没拿到节点」的一句话说明。
func describeNoNode(err error, meta *scheduleMeta) string {
	if err != nil {
		return err.Error()
	}
	if meta != nil && meta.Reason != "" {
		return meta.Reason
	}
	return "调度返回 0 个节点"
}

// noNodeError 区分「请求失败」与「请求成功但空列表」两种情况。
// 旧实现直接 fmt.Errorf("...: %w", err) 在 err==nil 时打印成 %!w(<nil>),
// 完全看不出原因, 因此这里拆开处理。
func noNodeError(err error, meta *scheduleMeta) error {
	if err != nil {
		return fmt.Errorf("goshield: 调度失败: %w", err)
	}
	if meta != nil && meta.Reason != "" {
		return fmt.Errorf("goshield: 调度成功但下发 0 个节点 — %s", meta.Reason)
	}
	detail := "该 APP 未绑定线路组, 或线路组内节点全部离线"
	if meta != nil {
		if meta.Group != "" {
			detail = fmt.Sprintf("线路组「%s」内没有在线节点 (大区=%q)", meta.Group, meta.Area)
		} else {
			detail = "该 APP 未绑定线路组, 且全集群没有在线节点"
		}
	}
	return fmt.Errorf("goshield: 调度成功但下发 0 个节点 — %s", detail)
}

// fetchSchedulerAt 调用某个调度中心的调度 API 并验签。
// 返回节点列表与排障信息; 节点为空但请求成功时 err 为 nil, meta 里带原因。
func (c *Client) fetchSchedulerAt(base string) ([]Node, *scheduleMeta, error) {
	ts := time.Now().Unix()
	nonce := hex.EncodeToString(randomBytes(8))
	sig := hmacSign(c.appSecret, fmt.Sprintf("%s|%d|%s", c.appKey, ts, nonce))

	u := fmt.Sprintf("%s/api/schedule?app_key=%s&ts=%d&nonce=%s&sig=%s",
		strings.TrimRight(base, "/"), c.appKey, ts, nonce, sig)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, nil, fmt.Errorf("scheduler %d: %s", resp.StatusCode, body)
	}
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return nil, nil, err
	}
	// 若提供公钥则校验响应头中的签名
	if c.opts.SchedulePubKey != "" {
		if s := resp.Header.Get("X-Schedule-Signature"); s != "" {
			if !verifyScheduleSign(bodyBytes, s, c.opts.SchedulePubKey) {
				return nil, nil, fmt.Errorf("schedule signature mismatch")
			}
		}
	}
	var payload struct {
		Nodes    []Node `json:"nodes"`
		Strategy string `json:"strategy"`
		Area     string `json:"area"`
		Group    string `json:"group"`
		Reason   string `json:"reason"`
	}
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		return nil, nil, err
	}
	meta := &scheduleMeta{
		Strategy: payload.Strategy,
		Area:     payload.Area,
		Group:    payload.Group,
		Reason:   payload.Reason,
	}
	return payload.Nodes, meta, nil
}

// fetchOSSSeed 拉取多云 OSS 边缘缓存的调度快照。
func (c *Client) fetchOSSSeed() ([]Node, error) {
	resp, err := http.Get(c.opts.OSSSeedURL) //nolint: 静态签名URL
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var payload struct {
		Nodes []Node `json:"nodes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, err
	}
	return payload.Nodes, nil
}

// seedLoop 每 60 秒刷新一次调度。
func (c *Client) seedLoop() {
	tick := time.NewTicker(60 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-tick.C:
			if err := c.refreshNodes(); err != nil {
				log.Printf("[goshield] seed refresh: %v", err)
			}
		}
	}
}

// pickNode Happy Eyeballs: 对候选节点并发 TCP 握手竞速, 返回最快可用节点。
// 竞速失败/超时节点进入临时熔断黑名单。
func (c *Client) pickNode() (*Node, time.Duration, error) {
	c.mu.RLock()
	candidates := append([]Node{}, c.nodes...)
	c.mu.RUnlock()
	if len(candidates) == 0 {
		return nil, 0, ErrNoNode
	}
	type result struct {
		node Node
		rtt  time.Duration
	}
	ch := make(chan result, len(candidates))
	for _, n := range candidates {
		go func(n Node) {
			start := time.Now()
			conn, err := net.DialTimeout("tcp",
				fmt.Sprintf("%s:%d", n.IP, n.TCPPort), 3*time.Second)
			if err != nil {
				c.ban(n.IP, 30*time.Second)
				ch <- result{}
				return
			}
			conn.Close()
			ch <- result{node: n, rtt: time.Since(start)}
		}(n)
	}
	var best *result
	for range candidates {
		r := <-ch
		if r.node.IP == "" {
			continue
		}
		if best == nil || r.rtt < best.rtt {
			best = &r
		}
	}
	if best == nil {
		return nil, 0, ErrNoNode
	}
	return &best.node, best.rtt, nil
}

// randomBytes 随机字节。
func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = cryptoRandRead(b)
	return b
}

// deriveKey 从 KCPKey 或 appSecret 派生 32 字节 AES key。
func deriveKey(secret string) []byte {
	sum := sha256.Sum256([]byte("gameshield-kcp|" + secret))
	return sum[:]
}

// kcpKey 返回生效的 KCP 密钥。
func (c *Client) kcpKey() []byte {
	if c.opts.KCPKey != "" {
		return deriveKey(c.opts.KCPKey)
	}
	return deriveKey(c.appSecret)
}
