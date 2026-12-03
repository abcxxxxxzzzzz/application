// Package services — Telegram 异常告警
//
// 触发链路：定时检测任务完成一轮后，把本轮结果中 fail / error 的目标挑出来，
// 按「域名所属组」聚合，读取该组绑定的 Bot Token / Chat ID 发送企业化 HTML 消息。
//
// 关键设计：
//   - 组级绑定：Bot Token 与 Chat ID 存 groups 表，明文只在本文件内使用，接口永不下发
//   - 冷却去重：同一「任务类型 + 目标 + 结果」在 TG_ALERT_COOLDOWN_MIN 分钟内只推一次，
//     避免 15s / 30s 高频任务持续刷屏
//   - 全局总闸：TG_ENABLED=0 一键关闭所有推送
//   - 失败隔离：通知在独立 goroutine 中执行，自带 recover，发送失败只写日志，
//     绝不影响检测结果落库与域名回写
package services

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"enterprise-admin/config"
	"enterprise-admin/dao/db"
	"enterprise-admin/models"
)

const (
	// 单条消息最多列出多少个异常目标（超出则分批发送）
	tgMaxItemsPerMessage = 15
	// Telegram sendMessage 上限 4096 字符，留一点余量
	tgMaxMessageRunes = 3800
)

var (
	alertMu   sync.Mutex
	alertSent = make(map[string]time.Time) // key → 上次推送时间（进程内冷却表）
)

// AlertEvent 一条待推送的异常
type AlertEvent struct {
	Target     string
	GroupName  string
	GroupID    int
	TaskType   string
	Result     string
	StatusCode int
	DaysLeft   int
	Message    string
}

var taskTypeLabels = map[string]string{
	"tcp_check":    "TCP 端口可用性检测",
	"http_check":   "HTTP | HTTPS 状态码检测",
	"ssl_check":    "SSL 证书有效期检测",
	"whois_check":  "WHOIS 域名到期检测",
	"icp_check":    "ICP 备案检测",
	"google_check": "GOOGLE 爆红检测",
}

func taskTypeLabel(t string) string {
	if v, ok := taskTypeLabels[t]; ok {
		return v
	}
	return t
}

func resultLabel(r string) string {
	switch r {
	case "fail":
		return "🔴 异常（fail）"
	case "error":
		return "🟠 检测出错（error）"
	case "success":
		return "🟢 正常（success）"
	default:
		return "⚪ " + r
	}
}

// NotifyAnomalies 在检测任务落库之后异步调用（内部自带 recover）。
// 只有 fail / error 会告警；pending 占位与 success 正常结果不推送。
func NotifyAnomalies(taskType string, rows []models.Domain, outcomes []CheckOutcome) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[WARN] Telegram 告警协程异常（已隔离）: %v", r)
		}
	}()

	cfg := config.Load()
	if !cfg.TGEnabled || len(rows) == 0 {
		return
	}
	cooldown := time.Duration(cfg.TGAlertCooldownMin) * time.Minute
	if cfg.TGAlertCooldownMin < 0 {
		cooldown = 0
	}

	// 1. 挑出异常目标 + 冷却过滤
	events := make([]AlertEvent, 0)
	for i, d := range rows {
		if i >= len(outcomes) {
			break
		}
		o := outcomes[i]
		if o.Result != "fail" && o.Result != "error" {
			continue
		}
		key := taskType + "|" + targetLabel(d) + "|" + o.Result
		if !allowAlert(key, cooldown) {
			continue
		}
		gname := "未分组"
		if d.Group != nil && d.Group.Name != "" {
			gname = d.Group.Name
		}
		events = append(events, AlertEvent{
			Target:     targetLabel(d),
			GroupName:  gname,
			GroupID:    d.GroupID,
			TaskType:   taskType,
			Result:     o.Result,
			StatusCode: o.StatusCode,
			DaysLeft:   o.DaysLeft,
			Message:    o.Message,
		})
	}
	if len(events) == 0 {
		return
	}

	// 2. 按组聚合，一次 IN 查询取全部组配置（避免 N+1）
	byGroup := make(map[int][]AlertEvent)
	groupNames := make(map[int]string)
	ids := make([]int, 0)
	for _, e := range events {
		if _, ok := byGroup[e.GroupID]; !ok {
			ids = append(ids, e.GroupID)
		}
		byGroup[e.GroupID] = append(byGroup[e.GroupID], e)
		groupNames[e.GroupID] = e.GroupName
	}
	cfgs, err := db.GroupDAOInst.TGConfigsByIDs(ids)
	if err != nil {
		log.Printf("[WARN] Telegram 告警读取组配置失败: %v", err)
		return
	}

	// 3. 每组分批发送；未绑定 / 已关闭 / 发送失败都只记录日志，不中断其它组
	for gid, evts := range byGroup {
		g, ok := cfgs[gid]
		if !ok || g.TGNotifyEnabled != 1 ||
			strings.TrimSpace(g.TGChatID) == "" || strings.TrimSpace(g.TGToken) == "" {
			continue
		}
		chunks := chunkEvents(evts, tgMaxItemsPerMessage)
		for i, ch := range chunks {
			text := buildAlertMessage(cfg, taskType, groupNames[gid], ch, i+1, len(chunks))
			if runes := []rune(text); len(runes) > tgMaxMessageRunes {
				text = string(runes[:tgMaxMessageRunes]) + "\n…（消息过长已截断）"
			}
			if err := sendTelegram(cfg, g.TGToken, g.TGChatID, text); err != nil {
				log.Printf("[WARN] Telegram 告警发送失败 group=%s chat=%s: %v", g.Name, g.TGChatID, err)
			}
		}
	}
}

// allowAlert 进程内冷却表；cooldown<=0 表示不去重
func allowAlert(key string, cooldown time.Duration) bool {
	alertMu.Lock()
	defer alertMu.Unlock()
	now := time.Now()
	if cooldown > 0 {
		if t, ok := alertSent[key]; ok && now.Sub(t) < cooldown {
			return false
		}
	}
	alertSent[key] = now
	// 防止长期运行后 map 无限增长
	if len(alertSent) > 5000 {
		for k, t := range alertSent {
			if cooldown <= 0 || now.Sub(t) > cooldown*2 {
				delete(alertSent, k)
			}
		}
	}
	return true
}

func chunkEvents(in []AlertEvent, size int) [][]AlertEvent {
	if size < 1 {
		size = tgMaxItemsPerMessage
	}
	out := make([][]AlertEvent, 0, (len(in)+size-1)/size)
	for i := 0; i < len(in); i += size {
		end := i + size
		if end > len(in) {
			end = len(in)
		}
		out = append(out, in[i:end])
	}
	return out
}

// buildAlertMessage 企业化 HTML 消息模板（parse_mode=HTML）
func buildAlertMessage(cfg *config.AppConfig, taskType, groupName string, evts []AlertEvent, seq, total int) string {
	esc := html.EscapeString
	var b strings.Builder

	b.WriteString("🚨 <b>域名监控 · 异常告警</b>\n")
	b.WriteString("━━━━━━━━━━━━━━━━━━\n")
	b.WriteString("🏢 <b>系统</b>：Enterprise Admin 监控平台\n")
	b.WriteString("🌐 <b>环境</b>：" + esc(cfg.AppEnv) + "\n")
	b.WriteString("📋 <b>检测项</b>：" + esc(taskTypeLabel(taskType)) + "\n")
	b.WriteString("👥 <b>业务分组</b>：" + esc(groupName) + "\n")
	b.WriteString(fmt.Sprintf("🔴 <b>异常目标</b>：<b>%d</b> 个\n", len(evts)))
	b.WriteString("🕒 <b>触发时间</b>：" + time.Now().Format("2006-01-02 15:04:05") + "\n")
	if total > 1 {
		b.WriteString(fmt.Sprintf("📄 <b>消息分批</b>：第 %d / %d 批\n", seq, total))
	}
	b.WriteString("━━━━━━━━━━━━━━━━━━\n")

	for i, e := range evts {
		b.WriteString(fmt.Sprintf("\n<b>%d.</b> <code>%s</code>\n", i+1, esc(e.Target)))
		b.WriteString("　 结果：" + resultLabel(e.Result) + "\n")
		if e.StatusCode > 0 {
			b.WriteString(fmt.Sprintf("　 状态码：<code>%d</code>\n", e.StatusCode))
		}
		if e.DaysLeft >= 0 {
			b.WriteString(fmt.Sprintf("　 剩余天数：<code>%d</code> 天\n", e.DaysLeft))
		}
		if e.Message != "" {
			b.WriteString("　 说明：" + esc(truncateRunes(e.Message, 160)) + "\n")
		}
	}

	b.WriteString("\n━━━━━━━━━━━━━━━━━━\n")
	b.WriteString("📌 请登录控制台核查目标状态，或检查服务与网络链路。\n")
	if cfg.TGAlertCooldownMin > 0 {
		b.WriteString(fmt.Sprintf("🔕 相同目标 %d 分钟内不重复告警。\n", cfg.TGAlertCooldownMin))
	}
	return b.String()
}

// SendTestNotification 组管理页「发送测试消息」按钮调用
func SendTestNotification(g *models.Group) error {
	cfg := config.Load()
	if !cfg.TGEnabled {
		return fmt.Errorf("全局告警已关闭（TG_ENABLED=0）")
	}
	if g.TGNotifyEnabled != 1 {
		return fmt.Errorf("该组的异常通知开关处于关闭状态")
	}
	if strings.TrimSpace(g.TGChatID) == "" || strings.TrimSpace(g.TGToken) == "" {
		return fmt.Errorf("请先填写 Telegram Chat ID 与 Bot Token 并保存")
	}

	esc := html.EscapeString
	text := "✅ <b>Enterprise Admin · 告警通道测试</b>\n" +
		"━━━━━━━━━━━━━━━━━━\n" +
		"🏢 <b>系统</b>：Enterprise Admin 监控平台\n" +
		"🌐 <b>环境</b>：" + esc(cfg.AppEnv) + "\n" +
		"👥 <b>业务分组</b>：" + esc(g.Name) + "\n" +
		"🕒 <b>时间</b>：" + time.Now().Format("2006-01-02 15:04:05") + "\n" +
		"━━━━━━━━━━━━━━━━━━\n" +
		"该组绑定的 Bot 通道连通正常。此后本组下域名出现 <b>异常 / 检测出错</b> 时，\n" +
		"将按此格式推送告警（带冷却去重，避免重复刷屏）。"
	return sendTelegram(cfg, g.TGToken, g.TGChatID, text)
}

// sendTelegram 调用 Bot API sendMessage；同时校验 HTTP 状态与响应体 ok 字段
func sendTelegram(cfg *config.AppConfig, token, chatID, text string) error {
	token = strings.TrimSpace(token)
	chatID = strings.TrimSpace(chatID)
	if token == "" {
		return fmt.Errorf("未配置 Bot Token")
	}
	if chatID == "" {
		return fmt.Errorf("未配置 Chat ID")
	}

	base := strings.TrimRight(strings.TrimSpace(cfg.TGAPIBase), "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	endpoint := base + "/bot" + token + "/sendMessage"

	payload := map[string]interface{}{
		"chat_id":                  chatID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	timeout := time.Duration(cfg.TGTimeoutSec) * time.Second
	if cfg.TGTimeoutSec < 1 || cfg.TGTimeoutSec > 60 {
		timeout = 10 * time.Second
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Post(endpoint, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var out struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode != 200 || !out.OK {
		desc := out.Description
		if desc == "" {
			desc = strings.TrimSpace(string(raw))
		}
		return fmt.Errorf("HTTP %d：%s", resp.StatusCode, truncateRunes(desc, 200))
	}
	return nil
}

// truncateRunes 按字符（而非字节）截断，避免中文被切出乱码
func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
