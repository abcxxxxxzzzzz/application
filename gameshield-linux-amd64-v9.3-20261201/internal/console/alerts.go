package console

// 全局异常通知: 配置管理、日志查询、Telegram 投递。

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"gameshield/internal/store"
)

// AlertTypeDef 异常类型定义 (前端展示与订阅)。
type AlertTypeDef struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

// alertTypeDefs 支持的异常类型。types 字段留空表示订阅全部。
var alertTypeDefs = []AlertTypeDef{
	{"node_offline", "节点离线"},
	{"node_online", "节点恢复"},
	{"route_fallback", "线路降级（切换备用）"},
	{"upstream_failed", "回源失败"},
	{"signature", "签名错误 / 重放攻击"},
	{"cc_ban", "CC 攻击封禁"},
	{"country_deny", "国家 ACL 拦截"},
	{"tg_failed", "通知发送失败"},
	{"test", "测试通知"},
}

func alertTypeName(key string) string {
	for _, d := range alertTypeDefs {
		if d.Key == key {
			return d.Name
		}
	}
	return key
}

// levelRank 级别排序, 用于最低级别过滤。
func levelRank(level string) int {
	switch level {
	case "critical":
		return 3
	case "warning":
		return 2
	default:
		return 1
	}
}

func levelEmoji(level string) string {
	switch level {
	case "critical":
		return "🔴"
	case "warning":
		return "🟠"
	default:
		return "🔵"
	}
}

func levelCN(level string) string {
	switch level {
	case "critical":
		return "严重"
	case "warning":
		return "警告"
	default:
		return "提示"
	}
}

// alertSubscribed 判断该类型是否在订阅范围内 (空 types = 全部)。
func alertSubscribed(cfg *store.AlertSettings, typ string) bool {
	if typ == "test" {
		return true
	}
	raw := strings.TrimSpace(cfg.Types)
	if raw == "" {
		return true
	}
	for _, t := range strings.Split(raw, ",") {
		if strings.TrimSpace(t) == typ {
			return true
		}
	}
	return false
}

// alertGate 同类告警去重 (默认 5 分钟), 避免故障期间刷屏。
func (s *Server) alertGate(typ string) bool {
	if typ == "test" {
		return true
	}
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	now := time.Now()
	if t, ok := s.alertLast[typ]; ok && now.Sub(t) < 5*time.Minute {
		return false
	}
	s.alertLast[typ] = now
	return true
}

// alert 记录异常并按配置推送 Telegram (异步, 不阻塞业务请求)。
func (s *Server) alert(level, typ, title, detail string, appID, nodeID int64) {
	if !s.alertGate(typ) {
		return
	}
	go s.deliverAlert(level, typ, title, detail, appID, nodeID)
}

// deliverAlert 落库 + 投递。
func (s *Server) deliverAlert(level, typ, title, detail string, appID, nodeID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	cfg, err := s.st.GetAlertSettings(ctx)
	if err != nil {
		s.logger.Warn("alert: 读取通知配置失败", "err", err)
		return
	}
	l := &store.AlertLog{
		Level: level, Type: typ, Title: title, Detail: detail,
		AppID: appID, NodeID: nodeID, TGStatus: "skipped",
	}
	// 未开启、未订阅该类型、级别低于阈值时仅落库不推送
	if cfg.Enabled && alertSubscribed(cfg, typ) && levelRank(level) >= levelRank(cfg.MinLevel) {
		l.TGStatus = "pending"
	}
	id, err := s.st.InsertAlertLog(ctx, l)
	if err != nil {
		s.logger.Warn("alert: 写通知日志失败", "err", err)
		return
	}
	if l.TGStatus != "pending" {
		return
	}
	text := formatAlertMessage(level, typ, title, detail, appID, nodeID)
	if err := s.tg.Send(ctx, cfg.BotToken, cfg.ChatID, text); err != nil {
		_ = s.st.UpdateAlertStatus(ctx, id, "failed", err.Error())
		s.logger.Warn("alert: telegram 发送失败", "err", err)
		return
	}
	_ = s.st.UpdateAlertStatus(ctx, id, "sent", "")
}

// formatAlertMessage 组装 Telegram HTML 消息。
func formatAlertMessage(level, typ, title, detail string, appID, nodeID int64) string {
	var b strings.Builder
	b.WriteString(levelEmoji(level))
	b.WriteString(" <b>[")
	b.WriteString(levelCN(level))
	b.WriteString("] ")
	b.WriteString(escapeHTML(title))
	b.WriteString("</b>\n")
	if detail != "" {
		b.WriteString(escapeHTML(detail))
		b.WriteString("\n")
	}
	if appID > 0 {
		fmt.Fprintf(&b, "APP: #%d\n", appID)
	}
	if nodeID > 0 {
		fmt.Fprintf(&b, "节点: #%d\n", nodeID)
	}
	b.WriteString("类型: ")
	b.WriteString(escapeHTML(alertTypeName(typ)))
	b.WriteString("\n时间: ")
	b.WriteString(time.Now().Format("2006-01-02 15:04:05"))
	return b.String()
}

// escapeHTML 转义 Telegram HTML 模式下的特殊字符。
func escapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	return r.Replace(s)
}

// NotifyNodeOffline 节点离线告警 (供后台心跳扫描任务调用)。
func (s *Server) NotifyNodeOffline(count int) {
	if count <= 0 {
		return
	}
	s.alert("critical", "node_offline", "节点离线",
		fmt.Sprintf("%d 个节点超过心跳超时未上报，已标记为离线，请检查节点进程与网络", count), 0, 0)
}

// ---------------- HTTP handlers ----------------

// maskToken 掩码显示 Bot Token, 避免前端拿到明文。
func maskToken(t string) string {
	if len(t) <= 8 {
		if t == "" {
			return ""
		}
		return "****"
	}
	return t[:6] + "****" + t[len(t)-4:]
}

// handleAlertSettings GET /api/alerts/settings
func (s *Server) handleAlertSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.st.GetAlertSettings(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, map[string]any{
		"enabled":        cfg.Enabled,
		"bot_token_mask": maskToken(cfg.BotToken),
		"has_token":      cfg.BotToken != "",
		"chat_id":        cfg.ChatID,
		"min_level":      cfg.MinLevel,
		"types":          cfg.Types,
		"updated_at":     cfg.UpdatedAt,
		"types_def":      alertTypeDefs,
	})
}

// handleSaveAlertSettings PUT /api/alerts/settings
// bot_token 留空表示不修改 (前端只拿得到掩码)。
func (s *Server) handleSaveAlertSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled  bool   `json:"enabled"`
		BotToken string `json:"bot_token"`
		ChatID   string `json:"chat_id"`
		MinLevel string `json:"min_level"`
		Types    string `json:"types"`
	}
	if err := readBody(r, &req); err != nil {
		writeErr(w, http.StatusUnprocessableEntity, ErrBadRequest)
		return
	}
	switch req.MinLevel {
	case "info", "warning", "critical":
	default:
		req.MinLevel = "info"
	}
	cfg := &store.AlertSettings{
		Enabled: req.Enabled, BotToken: strings.TrimSpace(req.BotToken),
		ChatID: strings.TrimSpace(req.ChatID), MinLevel: req.MinLevel, Types: req.Types,
	}
	// 前端回填的掩码 (含 ***) 绝不能写库, 否则真实 Token 会被覆盖。
	if strings.Contains(cfg.BotToken, "***") {
		cfg.BotToken = ""
	}
	if err := s.st.SaveAlertSettings(r.Context(), cfg); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, nil)
}

// handleAlertLogs GET /api/alerts/logs?type=&level=&limit=
func (s *Server) handleAlertLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	logs, err := s.st.ListAlertLogs(r.Context(), q.Get("type"), q.Get("level"), 200)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeOK(w, logs)
}

// handleAlertTest POST /api/alerts/test — 立即发送一条测试通知。
func (s *Server) handleAlertTest(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.st.GetAlertSettings(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if cfg.BotToken == "" || cfg.ChatID == "" {
		writeErr(w, http.StatusUnprocessableEntity,
			fmt.Errorf("请先填写 Bot Token 与 Chat ID"))
		return
	}
	text := formatAlertMessage("info", "test", "GameShield 测试通知",
		"如果你收到这条消息，说明 Telegram 通知已配置成功。", 0, 0)
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if err := s.tg.Send(ctx, cfg.BotToken, cfg.ChatID, text); err != nil {
		_, _ = s.st.InsertAlertLog(ctx, &store.AlertLog{
			Level: "info", Type: "test", Title: "测试通知",
			Detail: "发送失败: " + err.Error(), TGStatus: "failed", TGError: err.Error(),
		})
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	_, _ = s.st.InsertAlertLog(ctx, &store.AlertLog{
		Level: "info", Type: "test", Title: "测试通知",
		Detail: "测试消息发送成功", TGStatus: "sent",
	})
	writeOK(w, nil)
}

// handleAlertTypes GET /api/alerts/types
func (s *Server) handleAlertTypes(w http.ResponseWriter, _ *http.Request) {
	writeOK(w, alertTypeDefs)
}
