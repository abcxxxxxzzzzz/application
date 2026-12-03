package goshield

import (
	"log"
	"time"
)

// mbbLoop 弱网平滑切换 (Make-Before-Break):
//   - 每 3 秒通过 TCP 握手竞速探测当前链路质量
//   - 连续 2 次探测 RTT 超过阈值 (>300ms) 或当前隧道已断时,
//     后台静默建立新隧道并原子替换, 旧隧道延迟 3 秒关闭, 玩家零感知
func (c *Client) mbbLoop() {
	interval := c.opts.ProbeInterval
	if interval <= 0 {
		interval = 3 * time.Second
	}
	threshold := c.opts.RTTThreshold
	if threshold <= 0 {
		threshold = 300 * time.Millisecond
	}
	grace := c.opts.GracePeriod
	if grace <= 0 {
		grace = 3 * time.Second
	}

	highCount := 0
	tick := time.NewTicker(interval)
	defer tick.Stop()

	for {
		select {
		case <-c.stopCh:
			return
		case <-tick.C:
			t := c.currentTunnel()
			if t != nil && !t.isClosed() {
				// 探测: 与当前节点 TCP 握手测 RTT
				rtt, err := probeRTT(t.node)
				if err == nil && rtt <= threshold {
					highCount = 0
					continue
				}
				highCount++
				if err == nil {
					log.Printf("[goshield] probe high rtt %dms (%d/%d)",
						rtt.Milliseconds(), highCount, 2)
				} else {
					log.Printf("[goshield] probe failed: %v (%d/2)", err, highCount)
				}
				if highCount < 2 {
					continue
				}
				// 连续高延迟: 熔断该节点, 后台静默建新隧道
				c.ban(t.node.IP, 30*time.Second)
			}
			highCount = 0

			nt, err := c.buildTunnel()
			if err != nil {
				// 全部熔断时重置调度种子再试
				if refreshErr := c.refreshNodes(); refreshErr == nil {
					if nt2, err2 := c.buildTunnel(); err2 == nil {
						c.swapTunnel(nt2)
						continue
					}
				}
				log.Printf("[goshield] mbb rebuild failed: %v", err)
				continue
			}
			c.swapTunnel(nt) // 原子替换, 旧隧道宽限 3 秒后关闭
			log.Printf("[goshield] tunnel swapped (make-before-break, grace %s)", grace)
		}
	}
}

// probeRTT 测量到节点的 TCP 握手 RTT。
func probeRTT(n Node) (d time.Duration, err error) {
	start := time.Now()
	conn, err := dialTimeout("tcp", n.IP, n.TCPPort, 3*time.Second)
	if err != nil {
		return 0, err
	}
	_ = conn.Close()
	return time.Since(start), nil
}
