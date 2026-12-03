// Package services — 事件提醒任务
//
// 任务类型 event_remind，默认每小时执行一次（0 0 * * * *）：
//   - 扫描 event_reminders 表中所有「未结束」的事件（排除已处理 / 已停用）；
//   - 用 db.EvaluateReminder 按「距提醒时间的远近」重算并回写
//     倒计时天数 / 提醒备注 / 提醒状态；
//   - 在「到点前 3 天内」「最后一天」「超时」这三个阶段推送 Telegram，
//     待处理与未处理都会按 interval_min（默认 60 分钟）持续提醒，
//     直到手动改为「已处理」或「已停用」才停止；
//   - 凭据取任务 JSON 参数（tasks.params）里的 tg_chat / tg_token，
//     未配置时回退到全局环境变量 TG_DEFAULT_CHAT_ID / TG_DEFAULT_TOKEN。
//
// 任务 JSON 参数示例：
//
//	{"tg_chat":"-1001234567890","tg_token":"123456:AAxxx","interval_min":60}
package services

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"time"

	"enterprise-admin/config"
	"enterprise-admin/dao/db"
	"enterprise-admin/models"
)

// eventRemindParams event_remind 任务的 JSON 参数
// 同时兼容 tg_chat / chat_id、tg_token / token 两种写法
type eventRemindParams struct {
	TGChat      string `json:"tg_chat"`
	ChatID      string `json:"chat_id"`
	TGToken     string `json:"tg_token"`
	Token       string `json:"token"`
	IntervalMin int    `json:"interval_min"`
}

// parseEventRemindParams 解析任务参数；空字符串视为「未配置」，不报错
func parseEventRemindParams(raw string) (eventRemindParams, error) {
	var p eventRemindParams
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return p, nil
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return p, fmt.Errorf("任务参数不是合法 JSON: %v", err)
	}
	return p, nil
}

func (p eventRemindParams) chat() string {
	if v := strings.TrimSpace(p.TGChat); v != "" {
		return v
	}
	return strings.TrimSpace(p.ChatID)
}

func (p eventRemindParams) token() string {
	if v := strings.TrimSpace(p.TGToken); v != "" {
		return v
	}
	return strings.TrimSpace(p.Token)
}

// interval 返回提醒冷却时长：任务参数 > 全局配置 > 默认 60 分钟
func (p eventRemindParams) interval(cfg *config.AppConfig) time.Duration {
	m := p.IntervalMin
	if m <= 0 {
		m = cfg.EventRemindIntervalMin
	}
	if m <= 0 {
		m = 60
	}
	return time.Duration(m) * time.Minute
}

// creds 解析最终使用的 Bot 凭据：任务参数优先，其次全局默认
func (p eventRemindParams) creds(cfg *config.AppConfig) (token, chatID string) {
	token, chatID = p.token(), p.chat()
	if token == "" || chatID == "" {
		token = strings.TrimSpace(cfg.TGDefaultToken)
		chatID = strings.TrimSpace(cfg.TGDefaultChatID)
	}
	return token, chatID
}

// eventReminderTask 事件提醒任务主体，由 TaskScheduler.execute 调用
//
// 每小时：重算所有未结束事件的 倒计时天数 / 提醒备注 / 提醒状态，
// 并把需要提醒的事件（待处理 + 刚超时）汇总成一条 Telegram 消息推送。
func (s *TaskScheduler) eventReminderTask(task *models.Task) string {
	cfg := config.Load()
	now := time.Now()

	params, err := parseEventRemindParams(task.Params)
	if err != nil {
		return fmt.Sprintf("[ERROR] %v（请在任务的「JSON 参数」中填写合法 JSON）", err)
	}

	list, err := db.EventReminderDAOInst.ActiveReminders()
	if err != nil {
		return fmt.Sprintf("[ERROR] 查询事件失败: %v", err)
	}
	if len(list) == 0 {
		return fmt.Sprintf("[%s] 无未结束的事件", now.Format("15:04:05"))
	}

	interval := params.interval(cfg)
	changed := 0
	skipped := 0
	toNotify := make([]models.EventReminder, 0, len(list))
	counts := map[string]int{}

	for i := range list {
		r := &list[i]

		days, note, status := db.EvaluateReminder(r.RemindAt, now)
		if days != r.DaysLeft || note != r.Note || status != r.Status {
			if err := db.EventReminderDAOInst.UpdateProgress(r.ID, days, note, status); err == nil {
				changed++
			}
		}
		r.DaysLeft, r.Note, r.Status = days, note, status
		counts[status]++

		// 待处理与未处理都会「每个小时继续提醒」，直到手动改为已处理 / 已停用。
		// 去重见 shouldRemind：按自然小时判定，避免任务正好整点执行时被 59:59 抖动卡掉。
		switch status {
		case db.ReminderPending, db.ReminderUnhandled:
			if shouldRemind(r.LastRemindedAt, now, interval) {
				toNotify = append(toNotify, *r)
			} else {
				skipped++
			}
		}
	}

	// 发送汇总消息
	sent := 0
	sendErr := ""
	if len(toNotify) > 0 {
		if !cfg.TGEnabled {
			sendErr = "全局通知已关闭（TG_ENABLED=0）"
		} else {
			token, chatID := params.creds(cfg)
			if token == "" || chatID == "" {
				sendErr = "未配置 Telegram（任务 JSON 参数填 tg_chat / tg_token，或设置 TG_DEFAULT_*）"
			} else {
				text := buildReminderMessage(cfg, toNotify, now, interval)
				if runes := []rune(text); len(runes) > tgMaxMessageRunes {
					text = string(runes[:tgMaxMessageRunes]) + "\n…（消息过长已截断）"
				}
				if err := sendTelegram(cfg, token, chatID, text); err != nil {
					sendErr = "Telegram 发送失败: " + err.Error()
				} else {
					for _, r := range toNotify {
						if err := db.EventReminderDAOInst.MarkReminded(r.ID, now); err == nil {
							sent++
						}
					}
				}
			}
		}
	}

	// 任务日志
	titles := make([]string, 0, len(toNotify))
	for _, r := range toNotify {
		titles = append(titles, fmt.Sprintf("#%d %s（%d 天 / %s / %s）",
			r.ID, r.Title, r.DaysLeft, r.Note, reminderStatusLabel(r.Status)))
	}
	if len(titles) > 0 {
		_ = WriteTaskLog("event_remind", titles)
	}

	summary := fmt.Sprintf("[%s] 扫描 %d 个事件（状态有变化 %d 个）：还未到 %d / 待处理 %d / 未处理 %d",
		now.Format("15:04:05"), len(list), changed,
		counts[db.ReminderNotYet], counts[db.ReminderPending], counts[db.ReminderUnhandled])
	if len(toNotify) > 0 {
		summary += fmt.Sprintf("；本次提醒 %d 个（已发送 %d）", len(toNotify), sent)
	} else {
		summary += "；本次无需提醒"
	}
	if skipped > 0 {
		summary += fmt.Sprintf("；冷却中跳过 %d 个", skipped)
	}
	if sendErr != "" {
		summary += "；" + sendErr
	}
	return summary
}

// shouldRemind 判断本轮是否推送。
//
// 修复点：原实现用「时间差 >= interval」判断，任务正好每小时执行时，
// 上一次提醒时间会被 DATETIME 截断/四舍五入，差值是 3599.x 秒 < 3600 秒而被跳过，
// 表现为「提醒一次后就不再提醒」。
//
// 现在：
//   - interval >= 1 小时 → 按「自然小时」去重，只要跨了小时就一定提醒，不受秒级抖动影响；
//   - interval < 1 小时  → 仍按时间差判断（支持更密集的提醒配置）；
//   - 统一加一个防抖下限（interval/2，最多 5 分钟），避免连点「立即执行」重复刷屏。
func shouldRemind(last *time.Time, now time.Time, interval time.Duration) bool {
	if last == nil {
		return true
	}
	// 时钟回拨等异常情况：上次提醒时间在未来，按未提醒处理
	if last.After(now) {
		return true
	}

	floor := interval / 2
	if floor > 5*time.Minute {
		floor = 5 * time.Minute
	}
	if floor > 0 && now.Sub(*last) < floor {
		return false
	}

	if interval >= time.Hour {
		return last.Truncate(time.Hour) != now.Truncate(time.Hour)
	}
	return now.Sub(*last) >= interval
}

// buildReminderMessage 企业化 HTML 提醒消息（parse_mode=HTML）
func buildReminderMessage(cfg *config.AppConfig, list []models.EventReminder, now time.Time, interval time.Duration) string {
	esc := html.EscapeString
	var b strings.Builder

	b.WriteString("🔔 <b>Enterprise Admin · 事件提醒</b>\n")
	b.WriteString("━━━━━━━━━━━━━━━━━━\n")
	b.WriteString("🏢 <b>系统</b>：Enterprise Admin 管理平台\n")
	b.WriteString("🌐 <b>环境</b>：" + esc(cfg.AppEnv) + "\n")
	b.WriteString("🕒 <b>触发时间</b>：" + now.Format("2006-01-02 15:04:05") + "\n")
	b.WriteString(fmt.Sprintf("🔢 <b>本次提醒</b>：<b>%d</b> 个事件\n", len(list)))
	b.WriteString("━━━━━━━━━━━━━━━━━━\n")

	for i, r := range list {
		b.WriteString(fmt.Sprintf("\n<b>%d.</b> %s\n", i+1, esc(r.Title)))
		b.WriteString("　 提醒时间：" + r.RemindAt.Format("2006-01-02 15:04") + "\n")
		b.WriteString("　 倒计时：" + countdownText(r.DaysLeft) + "\n")
		b.WriteString("　 提醒备注：" + esc(r.Note) + "\n")
		b.WriteString("　 提醒状态：" + reminderStatusLabel(r.Status) + "\n")
		if r.RemindCount > 0 {
			b.WriteString(fmt.Sprintf("　 已提醒：<code>%d</code> 次\n", r.RemindCount))
		}
		if c := strings.TrimSpace(r.Content); c != "" {
			b.WriteString("　 事件内容：" + esc(truncateRunes(c, 200)) + "\n")
		}
	}

	b.WriteString("\n━━━━━━━━━━━━━━━━━━\n")
	b.WriteString("📌 处理完成后，请到后台「事件提醒」把<b>提醒状态</b>改为<b>已处理</b>，\n")
	b.WriteString("　 系统会自动把下次提醒时间滚动到下个月同一天。\n")
	if interval > 0 {
		b.WriteString(fmt.Sprintf("🔁 未处理前每 <b>%d</b> 分钟提醒一次；改为「已处理」或「已停用」即停止。\n", int(interval.Minutes())))
	}
	return b.String()
}

// countdownText 倒计时文案
func countdownText(days int) string {
	switch {
	case days > 0:
		return fmt.Sprintf("<code>%d</code> 天", days)
	case days == 0:
		return "<b>今天到期</b>"
	default:
		return fmt.Sprintf("已超时 <code>%d</code> 天", -days)
	}
}

// reminderStatusLabel 提醒状态中文标签
func reminderStatusLabel(s string) string {
	switch s {
	case db.ReminderNotYet:
		return "还未到"
	case db.ReminderPending:
		return "待处理"
	case db.ReminderDone:
		return "已处理"
	case db.ReminderUnhandled:
		return "未处理"
	case db.ReminderDisabled:
		return "已停用"
	default:
		return s
	}
}

// SendHandledNotice 手动标记「已处理」后推送一条确认消息（尽力而为，失败只返回错误）
func SendHandledNotice(taskParams string, r *models.EventReminder, next time.Time) error {
	cfg := config.Load()
	if !cfg.TGEnabled || r == nil {
		return nil
	}
	params, err := parseEventRemindParams(taskParams)
	if err != nil {
		return err
	}
	token, chatID := params.creds(cfg)
	if token == "" || chatID == "" {
		return nil // 未配置通道时静默跳过，不影响标记操作
	}

	esc := html.EscapeString
	var b strings.Builder
	b.WriteString("✅ <b>Enterprise Admin · 事件已处理</b>\n")
	b.WriteString("━━━━━━━━━━━━━━━━━━\n")
	b.WriteString("🏢 <b>系统</b>：Enterprise Admin 管理平台\n")
	b.WriteString("🌐 <b>环境</b>：" + esc(cfg.AppEnv) + "\n")
	b.WriteString("📋 <b>事件</b>：" + esc(r.Title) + "\n")
	b.WriteString("🕒 <b>处理时间</b>：" + time.Now().Format("2006-01-02 15:04:05") + "\n")
	b.WriteString("━━━━━━━━━━━━━━━━━━\n")
	if r.RepeatType == "monthly" {
		b.WriteString("🔁 <b>下次提醒</b>：" + next.Format("2006-01-02 15:04") + "\n")
		b.WriteString("　 提醒状态已重置为：<b>" + reminderStatusLabel(r.Status) + "</b>\n")
		b.WriteString("　 倒计时：" + countdownText(r.DaysLeft) + "\n")
	} else {
		b.WriteString("📌 该事件为「不重复」，已置为<b>已处理</b>，不再提醒。\n")
	}
	return sendTelegram(cfg, token, chatID, b.String())
}

// SendReminderTest 用任务参数或全局配置发一条测试消息（事件提醒页「测试通知」用）
func SendReminderTest(taskParams string) error {
	cfg := config.Load()
	if !cfg.TGEnabled {
		return fmt.Errorf("全局通知已关闭（TG_ENABLED=0）")
	}
	p, err := parseEventRemindParams(taskParams)
	if err != nil {
		return err
	}
	token, chatID := p.creds(cfg)
	if token == "" || chatID == "" {
		return fmt.Errorf("未配置 Telegram：请在「定时任务 → 事件提醒」的 JSON 参数里填 tg_chat / tg_token")
	}

	esc := html.EscapeString
	text := "✅ <b>Enterprise Admin · 事件提醒通道测试</b>\n" +
		"━━━━━━━━━━━━━━━━━━\n" +
		"🏢 <b>系统</b>：Enterprise Admin 管理平台\n" +
		"🌐 <b>环境</b>：" + esc(cfg.AppEnv) + "\n" +
		"🕒 <b>时间</b>：" + time.Now().Format("2006-01-02 15:04:05") + "\n" +
		"━━━━━━━━━━━━━━━━━━\n" +
		"通道连通正常。事件进入「待处理 / 最后一天 / 超时」时会按此格式推送提醒。"
	return sendTelegram(cfg, token, chatID, text)
}
