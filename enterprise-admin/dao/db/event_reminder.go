// Package db — 事件提醒 DAO
//
// 与「事件提醒」定时任务（target_type=event_remind）配合：任务每小时扫描未结束的事件，
// 用 EvaluateReminder 按「距提醒时间的远近」自动重算倒计时天数 / 提醒备注 / 提醒状态，
// 并在到点前 3 天内、最后一天、超时这几个节点推送 Telegram。
package db

import (
	"fmt"
	"math"
	"strings"
	"time"

	"enterprise-admin/models"

	"github.com/jinzhu/gorm"
)

type EventReminderDAO struct{}

var EventReminderDAOInst = EventReminderDAO{}

// 事件提醒状态（提醒状态）
const (
	ReminderNotYet    = "not_yet"   // 还未到（距提醒 > 3 天）
	ReminderPending   = "pending"   // 待处理（距提醒 ≤ 3 天，含最后一天）
	ReminderDone      = "done"      // 已处理（手动标记）
	ReminderUnhandled = "unhandled" // 未处理（已超时）
	ReminderDisabled  = "disabled"  // 已停用（手动关闭，不再提醒）
)

// 提醒备注文案（固定枚举，前端可直接展示）
const (
	NoteTooEarly  = "时间还早"
	NoteRemember  = "记得处理"
	NoteUrgent    = "加急处理"
	NoteUnhandled = "未处理"
	NoteHandled   = "已处理"
)

// ReminderStatuses 全部合法状态
var ReminderStatuses = []string{
	ReminderNotYet, ReminderPending, ReminderDone, ReminderUnhandled, ReminderDisabled,
}

// EventReminderSortColumns 事件提醒表头可排序列白名单
var EventReminderSortColumns = SortColumns{
	"id": "id", "title": "title", "remind_at": "remind_at", "days_left": "days_left",
	"note": "note", "status": "status", "repeat_type": "repeat_type",
	"remind_count": "remind_count", "last_reminded_at": "last_reminded_at",
	"last_handled_at": "last_handled_at", "created_at": "created_at",
}

// EventReminderFilter 事件提醒筛选条件
type EventReminderFilter struct {
	Keyword string
	Status  string
}

func eventReminderScopes(f EventReminderFilter) []func(*gorm.DB) *gorm.DB {
	scopes := []func(*gorm.DB) *gorm.DB{}
	if kw := strings.TrimSpace(f.Keyword); kw != "" {
		v := "%" + kw + "%"
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB {
			return d.Where("title LIKE ? OR content LIKE ?", v, v)
		})
	}
	switch f.Status {
	case ReminderNotYet, ReminderPending, ReminderDone, ReminderUnhandled, ReminderDisabled:
		v := f.Status
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB { return d.Where("status = ?", v) })
	}
	return scopes
}

// Paginate 事件提醒分页（默认按提醒时间升序：最近要提醒的排前面）
func (EventReminderDAO) Paginate(q PageQuery, f EventReminderFilter) (*PageResult, error) {
	q.ApplySort(EventReminderSortColumns, "remind_at asc, id asc")
	var list []models.EventReminder
	return Paginate(&list, models.EventReminder{}, q, eventReminderScopes(f)...)
}

// AllForExport 导出全部（沿用筛选条件，上限 5 万条）
func (EventReminderDAO) AllForExport(f EventReminderFilter) ([]models.EventReminder, error) {
	var list []models.EventReminder
	q := DB().Model(&models.EventReminder{})
	for _, s := range eventReminderScopes(f) {
		q = s(q)
	}
	err := q.Order("remind_at ASC, id ASC").Limit(50000).Find(&list).Error
	return list, err
}

// FindByID 按主键查询
func (EventReminderDAO) FindByID(id int) (*models.EventReminder, error) {
	var r models.EventReminder
	if err := DB().First(&r, id).Error; err != nil {
		return nil, err
	}
	return &r, nil
}

// ActiveReminders 取出所有「未结束」的事件（排除已处理 / 已停用），
// 供定时任务每小时重算倒计时天数、提醒备注与提醒状态。
func (EventReminderDAO) ActiveReminders() ([]models.EventReminder, error) {
	var list []models.EventReminder
	err := DB().Model(&models.EventReminder{}).
		Where("status NOT IN (?)", []string{ReminderDone, ReminderDisabled}).
		Order("remind_at ASC, id ASC").Limit(5000).Find(&list).Error
	return list, err
}

// UpdateProgress 定时任务回写倒计时天数 / 提醒备注 / 提醒状态
func (EventReminderDAO) UpdateProgress(id int, daysLeft int, note, status string) error {
	if id <= 0 {
		return nil
	}
	return DB().Model(&models.EventReminder{}).Where("id = ?", id).Updates(map[string]interface{}{
		"days_left": daysLeft,
		"note":      note,
		"status":    status,
	}).Error
}

// MarkReminded 记录一次成功提醒（累加次数 + 更新上次提醒时间）
func (EventReminderDAO) MarkReminded(id int, now time.Time) error {
	if id <= 0 {
		return nil
	}
	r, err := EventReminderDAOInst.FindByID(id)
	if err != nil {
		return err
	}
	return DB().Model(&models.EventReminder{}).Where("id = ?", id).Updates(map[string]interface{}{
		"last_reminded_at": now,
		"remind_count":     r.RemindCount + 1,
	}).Error
}

// MarkHandled 标记事件已处理：
//   - repeat_type=monthly：提醒时间滚动到「下一个晚于 now 的月度同一天」（月末钳制），
//     并按新的提醒时间重算倒计时天数 / 提醒备注 / 提醒状态，进入下一周期；
//   - 其它（none）：状态置 done，备注「已处理」，不再提醒。
//
// 返回更新后的记录与新的提醒时间。
func (EventReminderDAO) MarkHandled(id int, now time.Time) (*models.EventReminder, time.Time, error) {
	r, err := EventReminderDAOInst.FindByID(id)
	if err != nil {
		return nil, time.Time{}, err
	}

	fields := map[string]interface{}{
		"last_handled_at":  now,
		"last_reminded_at": nil,
		"remind_count":     0,
	}

	next := r.RemindAt
	if r.RepeatType == "monthly" {
		next = NextRemindAt(r.RemindAt, now)
		days, note, status := EvaluateReminder(next, now)
		fields["remind_at"] = next
		fields["days_left"] = days
		fields["note"] = note
		fields["status"] = status
	} else {
		days, _, _ := EvaluateReminder(r.RemindAt, now)
		fields["status"] = ReminderDone
		fields["note"] = NoteHandled
		fields["days_left"] = days
	}

	if err := DB().Model(&models.EventReminder{}).Where("id = ?", id).Updates(fields).Error; err != nil {
		return nil, time.Time{}, err
	}

	updated, err := EventReminderDAOInst.FindByID(id)
	if err != nil {
		return nil, time.Time{}, err
	}
	return updated, next, nil
}

// ===== 倒计时与状态机（纯函数，便于单测） =====

// EvaluateReminder 根据「提醒时间 - 当前时间」计算倒计时天数、提醒备注与提醒状态。
//
// 天数取整规则：向上取整（不足一天按一天算），已超时取负值（不足一天按 -1 算）。
//
//	> 3 天   → (N,  时间还早, not_yet)
//	2 ~ 3 天 → (N,  记得处理, pending)
//	0 ~ 1 天 → (N,  加急处理, pending)   // 最后一天
//	< 0      → (-N, 未处理,   unhandled) // 已超时
func EvaluateReminder(remindAt, now time.Time) (daysLeft int, note, status string) {
	hours := remindAt.Sub(now).Hours()

	switch {
	case hours > 0:
		daysLeft = int(math.Ceil(hours / 24))
	case hours == 0:
		daysLeft = 0
	default:
		// 已超时：-5h → -1 天，-30h → -2 天
		daysLeft = -int(math.Ceil(-hours / 24))
	}

	switch {
	case daysLeft > 3:
		return daysLeft, NoteTooEarly, ReminderNotYet
	case daysLeft > 1:
		return daysLeft, NoteRemember, ReminderPending
	case daysLeft >= 0:
		return daysLeft, NoteUrgent, ReminderPending
	default:
		return daysLeft, NoteUnhandled, ReminderUnhandled
	}
}

// ===== 月度滚动 =====

// NextMonthly 计算「下个月同一天」；目标月天数不足时钳制到该月最后一天。
//
//	2027-11-20 10:00 → 2027-12-20 10:00
//	2027-01-31 09:00 → 2027-02-28 09:00
//	2027-12-31 09:00 → 2028-01-31 09:00
func NextMonthly(t time.Time) time.Time {
	y, m, d := t.Date()
	h, mi, s := t.Clock()
	loc := t.Location()

	first := time.Date(y, m+1, 1, h, mi, s, 0, loc)
	lastDay := first.AddDate(0, 1, -1).Day()
	day := d
	if day > lastDay {
		day = lastDay
	}
	return time.Date(first.Year(), first.Month(), day, h, mi, s, 0, loc)
}

// NextRemindAt 从 anchor（原提醒时间）出发，按「每月同一天」连续滚动，
// 直到结果晚于 now。避免处理时间远晚于原计划时，下一次提醒仍落在过去而立刻再次触发。
//
// 始终以 anchor 的「日」为准，因此 1-31 → 2-28 → 3-31 不会发生日期漂移。
func NextRemindAt(anchor, now time.Time) time.Time {
	origDay := anchor.Day()
	h, mi, s := anchor.Clock()
	loc := anchor.Location()
	y, m, _ := anchor.Date()

	next := anchor
	for i := 0; i < 240; i++ {
		first := time.Date(y, m+time.Month(1+i), 1, h, mi, s, 0, loc)
		lastDay := first.AddDate(0, 1, -1).Day()
		day := origDay
		if day > lastDay {
			day = lastDay
		}
		next = time.Date(first.Year(), first.Month(), day, h, mi, s, 0, loc)
		if next.After(now) {
			break
		}
	}
	return next
}

// Stats 概览：总数 / 还未到 / 待处理 / 未处理 / 已处理 / 已停用
func (EventReminderDAO) Stats() (map[string]interface{}, error) {
	count := func(where string, args ...interface{}) int {
		var c int
		q := DB().Model(&models.EventReminder{})
		if where != "" {
			q = q.Where(where, args...)
		}
		q.Count(&c)
		return c
	}
	return map[string]interface{}{
		"total":     count(""),
		"not_yet":   count("status = ?", ReminderNotYet),
		"pending":   count("status = ?", ReminderPending),
		"unhandled": count("status = ?", ReminderUnhandled),
		"done":      count("status = ?", ReminderDone),
		"disabled":  count("status = ?", ReminderDisabled),
	}, nil
}

// ValidReminderStatus 校验状态值（白名单，避免脏值写库）
func ValidReminderStatus(s string) (string, error) {
	switch s {
	case ReminderNotYet, ReminderPending, ReminderDone, ReminderUnhandled, ReminderDisabled:
		return s, nil
	}
	return "", fmt.Errorf("非法的事件状态: %s", s)
}

// ValidRepeatType 校验重复方式
func ValidRepeatType(s string) (string, error) {
	switch s {
	case "monthly", "none":
		return s, nil
	}
	return "", fmt.Errorf("非法的重复方式: %s", s)
}
