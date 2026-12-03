package goshield

// 终端活跃上报: 让控制台能统计每个 APP 的活跃终端数与终端类型来源。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"time"

	"gameshield/internal/protocol"
)

func (c *Client) terminalLoop() {
	urls := c.schedulerList()
	if len(urls) == 0 {
		return
	}
	terminalID := c.opts.TerminalID
	if terminalID == "" {
		host, _ := os.Hostname()
		terminalID = protocol.RandomHex(16) + "-" + host
	}
	clientType := c.opts.ClientType
	if clientType == "" {
		clientType = "go"
	}
	payload, _ := json.Marshal(map[string]string{
		"app_key":     c.appKey,
		"terminal_id": terminalID,
		"client_type": clientType,
		"version":     c.opts.ClientVersion,
		"ip":          "", // 控制台用 r.RemoteAddr 兜底
	})
	client := &http.Client{Timeout: 5 * time.Second}
	// 依次尝试各调度中心, 第一个成功的就用它上报 (多调度中心部署下不会重复计数)
	send := func() {
		for _, base := range urls {
			url := base + "/internal/terminal"
			req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
			if err != nil {
				continue
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				continue
			}
			resp.Body.Close()
			if resp.StatusCode < 400 {
				return
			}
		}
	}
	send()
	tick := time.NewTicker(60 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-tick.C:
			send()
		}
	}
}
