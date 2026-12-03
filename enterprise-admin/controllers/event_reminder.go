// Package controllers — 事件提醒
//
// 事件提醒 = 提醒事件 + 提醒时间 + 事件状态，由「事件提醒」定时任务（event_remind）执行：
// 到期后按任务 JSON 参数里的 tg_chat / tg_token 发送 Telegram 提醒，未处理则按间隔重复提醒。
//
// 关键交互：把事件状态改为「已处理(done)」时，自动把提醒时间滚动到下个月同一天
// （月末钳制，如 1-31 → 2-28），状态重置为待处理，进入下一个提醒周期。
package controllers

import (
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"enterprise-admin/dao/db"
	"enterprise-admin/models"
	"enterprise-admin/services"
	"enterprise-admin/utils"

	"github.com/gin-gonic/gin"
)

// EventReminderController
type EventReminderController struct{}

// reminderInput 新建 / 编辑入参
type reminderInput struct {
	Title      string `json:"title"`
	Content    string `json:"content"`
	RemindAt   string `json:"remind_at"` // 支持 datetime-local / "2006-01-02 15:04:05" / RFC3339
	Status     string `json:"status"`
	RepeatType string `json:"repeat_type"`
}

// reminderStatusText 提醒状态中文
func reminderStatusText(s string) string {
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

// eventRemindTaskParams 取「事件提醒」任务的 JSON 参数（用于手动处理后发通知）
func eventRemindTaskParams() string {
	t, err := db.TaskDAOInst.FindByTargetType("event_remind")
	if err != nil {
		return ""
	}
	return t.Params
}

// repeatText 重复方式中文
func repeatText(s string) string {
	if s == "none" {
		return "不重复"
	}
	return "每月重复"
}

// parseRemindAt 兼容多种时间格式，统一按本地时区解析
func parseRemindAt(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, errEmptyTime
	}
	layouts := []string{
		"2006-01-02T15:04",    // datetime-local
		"2006-01-02T15:04:05", // datetime-local（带秒）
		"2006-01-02 15:04:05", // MySQL DATETIME
		"2006-01-02 15:04",    // 无秒
		"2006-01-02",          // 仅日期（默认 09:00）
		time.RFC3339,          // 2027-11-20T09:00:00+07:00
	}
	for _, l := range layouts {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			if l == "2006-01-02" {
				// 仅日期时补一个默认时刻，避免午夜提醒
				t = time.Date(t.Year(), t.Month(), t.Day(), 9, 0, 0, 0, time.Local)
			}
			return t, nil
		}
	}
	return time.Time{}, errBadTime
}

var (
	errEmptyTime = &timeError{"提醒时间不能为空"}
	errBadTime   = &timeError{"提醒时间格式不正确"}
)

type timeError struct{ msg string }

func (e *timeError) Error() string { return e.msg }

// Page GET /event-reminders
func (erc *EventReminderController) Page(c *gin.Context) {
	c.HTML(http.StatusOK, "event_reminders.html", gin.H{
		"username": getUsername(c), "activePage": "event_reminders",
	})
}

// List GET /api/event-reminders
func (erc *EventReminderController) List(c *gin.Context) {
	q := utils.PageQueryFromGin(c)
	result, err := db.EventReminderDAOInst.Paginate(q, db.EventReminderFilter{
		Keyword: c.Query("keyword"),
		Status:  c.Query("status"),
	})
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	utils.Success(c, result)
}

// Stats GET /api/event-reminders/stats
func (erc *EventReminderController) Stats(c *gin.Context) {
	stats, err := db.EventReminderDAOInst.Stats()
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	utils.Success(c, stats)
}

// Create POST /api/event-reminders
func (erc *EventReminderController) Create(c *gin.Context) {
	var in reminderInput
	if err := c.ShouldBindJSON(&in); err != nil {
		utils.Fail400(c, "参数错误")
		return
	}
	if strings.TrimSpace(in.Title) == "" {
		utils.Fail400(c, "提醒事件不能为空")
		return
	}
	at, err := parseRemindAt(in.RemindAt)
	if err != nil {
		utils.Fail400(c, err.Error())
		return
	}
	repeat, err := db.ValidRepeatType(orDefault(in.RepeatType, "monthly"))
	if err != nil {
		utils.Fail400(c, err.Error())
		return
	}

	// 倒计时天数 / 提醒备注 / 提醒状态由「距提醒时间」自动判定
	days, note, status := db.EvaluateReminder(at, time.Now())
	// 仅允许在创建时显式指定「已停用」，其余状态一律按时间自动判定
	if v := strings.TrimSpace(in.Status); v != "" {
		s, err := db.ValidReminderStatus(v)
		if err != nil {
			utils.Fail400(c, err.Error())
			return
		}
		if s == db.ReminderDisabled {
			status = db.ReminderDisabled
		}
	}

	r := models.EventReminder{
		Title:      strings.TrimSpace(in.Title),
		Content:    in.Content,
		RemindAt:   at,
		DaysLeft:   days,
		Note:       note,
		Status:     status,
		RepeatType: repeat,
	}
	if err := db.Create(&r); err != nil {
		utils.Fail500(c, "创建失败: "+err.Error())
		return
	}
	utils.Success(c, r)
}

// Update PUT /api/event-reminders/:id
//
// 若把 status 改为 done，则触发「标记已处理」：自动滚动提醒时间到下个月同一天。
func (erc *EventReminderController) Update(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	var in reminderInput
	if err := c.ShouldBindJSON(&in); err != nil {
		utils.Fail400(c, "参数错误")
		return
	}
	old, err := db.EventReminderDAOInst.FindByID(id)
	if err != nil {
		utils.Fail404(c, "事件不存在")
		return
	}

	now := time.Now()

	// 状态改为「已处理」→ 滚动下次提醒时间 + 重算状态 + 推送确认
	if in.Status == db.ReminderDone {
		updated, next, err := db.EventReminderDAOInst.MarkHandled(id, now)
		if err != nil {
			utils.Fail500(c, "更新失败")
			return
		}
		notifyHandledAsync(updated, next)
		msg := "已标记为已处理"
		if updated.RepeatType == "monthly" {
			msg += "，下次提醒时间已更新为 " + next.Format("2006-01-02 15:04")
		}
		utils.Success(c, gin.H{"msg": msg, "remind_at": next, "item": updated})
		return
	}

	if strings.TrimSpace(in.Title) == "" {
		utils.Fail400(c, "提醒事件不能为空")
		return
	}
	fields := map[string]interface{}{
		"title":   strings.TrimSpace(in.Title),
		"content": in.Content,
	}

	// 提醒时间变更则按新时间重算倒计时
	at := old.RemindAt
	if v := strings.TrimSpace(in.RemindAt); v != "" {
		parsed, err := parseRemindAt(v)
		if err != nil {
			utils.Fail400(c, err.Error())
			return
		}
		at = parsed
		fields["remind_at"] = at
	}
	days, note, autoStatus := db.EvaluateReminder(at, now)
	fields["days_left"] = days
	fields["note"] = note

	// 状态：显式传 disabled 则停用；其余情况按时间自动判定（保留原 disabled）
	target := autoStatus
	if v := strings.TrimSpace(in.Status); v != "" {
		s, err := db.ValidReminderStatus(v)
		if err != nil {
			utils.Fail400(c, err.Error())
			return
		}
		if s == db.ReminderDisabled {
			target = db.ReminderDisabled
		}
	} else if old.Status == db.ReminderDisabled {
		target = db.ReminderDisabled
	}
	fields["status"] = target

	if v := strings.TrimSpace(in.RepeatType); v != "" {
		rp, err := db.ValidRepeatType(v)
		if err != nil {
			utils.Fail400(c, err.Error())
			return
		}
		fields["repeat_type"] = rp
	}
	if err := db.Update(&models.EventReminder{}, id, fields); err != nil {
		utils.Fail500(c, "更新失败")
		return
	}
	utils.SuccessMsg(c, "更新成功")
}

// notifyHandledAsync 手动标记已处理后异步推送确认消息（失败只写日志，不影响接口返回）
func notifyHandledAsync(r *models.EventReminder, next time.Time) {
	if r == nil {
		return
	}
	params := eventRemindTaskParams()
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[WARN] 事件已处理通知异常（已隔离）: %v", rec)
			}
		}()
		if err := services.SendHandledNotice(params, r, next); err != nil {
			log.Printf("[WARN] 事件已处理通知发送失败: %v", err)
		}
	}()
}

// Handle POST /api/event-reminders/:id/handle
// 一键「标记已处理」：monthly 事件自动滚动到下个月同一天并回到待处理
func (erc *EventReminderController) Handle(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	updated, next, err := db.EventReminderDAOInst.MarkHandled(id, time.Now())
	if err != nil {
		utils.Fail400(c, "操作失败："+err.Error())
		return
	}
	notifyHandledAsync(updated, next)
	msg := "已标记为已处理"
	if updated.RepeatType == "monthly" {
		msg = "已处理，下次提醒时间已更新为 " + next.Format("2006-01-02 15:04") +
			"（" + reminderStatusText(updated.Status) + "，倒计时 " + strconv.Itoa(updated.DaysLeft) + " 天）"
	}
	utils.Success(c, gin.H{"msg": msg, "remind_at": next, "item": updated})
}

// TestTG POST /api/event-reminders/tg-test
// 用「事件提醒」任务的 JSON 参数（或全局默认）发一条测试消息
func (erc *EventReminderController) TestTG(c *gin.Context) {
	t, err := db.TaskDAOInst.FindByTargetType("event_remind")
	if err != nil {
		utils.Fail400(c, "未找到「事件提醒」任务，请先在定时任务页确认已播种")
		return
	}
	if err := services.SendReminderTest(t.Params); err != nil {
		utils.Fail400(c, "发送失败："+err.Error())
		return
	}
	utils.SuccessMsg(c, "测试消息已发送，请在 Telegram 中确认")
}

// Delete DELETE /api/event-reminders/:id
func (erc *EventReminderController) Delete(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	if err := db.Delete(&models.EventReminder{}, id); err != nil {
		utils.Fail500(c, "删除失败")
		return
	}
	utils.SuccessMsg(c, "删除成功")
}

// BatchDelete DELETE /api/event-reminders/batch
func (erc *EventReminderController) BatchDelete(c *gin.Context) {
	ids := utils.IDsFromBody(c)
	if len(ids) == 0 {
		utils.Fail400(c, "ids不能为空")
		return
	}
	if err := db.BatchDelete(&models.EventReminder{}, ids); err != nil {
		utils.Fail500(c, "批量删除失败")
		return
	}
	utils.SuccessMsg(c, "批量删除成功")
}

// BatchUpdate PUT /api/event-reminders/batch
// 只允许批量改 status；若改为 done，则逐个走滚动逻辑
func (erc *EventReminderController) BatchUpdate(c *gin.Context) {
	var req struct {
		IDs    []int  `json:"ids"`
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		utils.Fail400(c, "ids不能为空")
		return
	}
	status, err := db.ValidReminderStatus(strings.TrimSpace(req.Status))
	if err != nil {
		utils.Fail400(c, err.Error())
		return
	}

	now := time.Now()

	if status == db.ReminderDone {
		n := 0
		for _, id := range req.IDs {
			if updated, next, err := db.EventReminderDAOInst.MarkHandled(id, now); err == nil {
				notifyHandledAsync(updated, next)
				n++
			}
		}
		utils.SuccessMsg(c, "已处理 "+strconv.Itoa(n)+" 个事件，每月重复的事件已自动滚动到下个月")
		return
	}

	// 非「已处理」：逐个按当前时间重算天数/备注，再写入目标状态
	n := 0
	for _, id := range req.IDs {
		r, err := db.EventReminderDAOInst.FindByID(id)
		if err != nil {
			continue
		}
		days, note, autoStatus := db.EvaluateReminder(r.RemindAt, now)
		target := autoStatus
		if status == db.ReminderDisabled {
			target = db.ReminderDisabled
		}
		if err := db.EventReminderDAOInst.UpdateProgress(id, days, note, target); err == nil {
			n++
		}
	}
	utils.SuccessMsg(c, "批量更新成功（"+strconv.Itoa(n)+" 个）")
}

// Export GET /api/event-reminders/export?format=csv|json
func (erc *EventReminderController) Export(c *gin.Context) {
	list, err := db.EventReminderDAOInst.AllForExport(db.EventReminderFilter{
		Keyword: c.Query("keyword"),
		Status:  c.Query("status"),
	})
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}

	rows := make([]map[string]interface{}, 0, len(list))
	for _, r := range list {
		rows = append(rows, map[string]interface{}{
			"id":               r.ID,
			"title":            r.Title,
			"content":          r.Content,
			"remind_at":        r.RemindAt.Format("2006-01-02 15:04:05"),
			"days_left":        r.DaysLeft,
			"note":             r.Note,
			"status":           reminderStatusText(r.Status),
			"repeat_type":      repeatText(r.RepeatType),
			"remind_count":     r.RemindCount,
			"last_reminded_at": utils.FmtTime(r.LastRemindedAt),
			"last_handled_at":  utils.FmtTime(r.LastHandledAt),
			"created_at":       r.CreatedAt.Format("2006-01-02 15:04:05"),
		})
	}

	format := c.DefaultQuery("format", "csv")
	if format == "json" {
		file, err := db.ExportJSON(rows)
		if err != nil {
			utils.Fail500(c, "导出失败")
			return
		}
		defer os.Remove(file)
		c.FileAttachment(file, "event_reminders.json")
		return
	}

	headers := []string{"ID", "提醒事件", "事件内容", "提醒时间", "倒计时天数", "提醒备注",
		"提醒状态", "重复方式", "已提醒次数", "上次提醒", "上次处理", "创建时间"}
	fields := []string{"id", "title", "content", "remind_at", "days_left", "note",
		"status", "repeat_type", "remind_count", "last_reminded_at", "last_handled_at", "created_at"}
	file, err := db.ExportCSV(rows, headers, fields)
	if err != nil {
		utils.Fail500(c, "导出失败")
		return
	}
	defer os.Remove(file)
	c.FileAttachment(file, "event_reminders.csv")
}

// ===== helpers =====

func orDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return strings.TrimSpace(v)
}
