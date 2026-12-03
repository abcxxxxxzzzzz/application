// Package services — 定时任务调度
// 基于 robfig/cron/v3，支持启动/暂停/停止/删除/立即执行，服务重启自动恢复
//
// 检测类任务不绑定目标 ID：执行时自动扫描 domains 表，按「任务类型 + 对应检测开关」
// 取出全部已开启的目标，交给 services/checkers.go 中的检测函数逐个执行，
// 结果写入 check_results 表（可在「检测结果」页筛选查询），域名打印到 logs/<type>.log，
// 并把最新值回写 domains 表；出现 fail / error 时异步推送 Telegram 告警到目标所属组。
//
// 已实现真实检测：tcp_check / http_check / ssl_check
// 占位待二开：checkWHOIS / checkICP / checkGoogle（结果 pending）
package services

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"enterprise-admin/config"
	"enterprise-admin/dao/db"
	"enterprise-admin/models"

	"github.com/robfig/cron/v3"
)

// cronParser 支持 6 位（秒 分 时 日 月 周）表达式
var cronParser = cron.NewParser(
	cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor,
)

// DefaultTasks 8 个内置任务（启动时幂等播种，默认 stopped）
// 前 3 个为已实现检测，中间 3 个为占位，事件提醒 + 日志清理各一个
var DefaultTasks = []struct {
	Name       string
	CronSpec   string
	TargetType string
	Params     string // 仅 event_remind 用：默认给个间隔模板，TG 凭据由用户填
}{
	{"TCP端口检测（每15秒）", "*/15 * * * * *", "tcp_check", ""},
	{"HTTP|HTTPS状态码检测（每30秒）", "*/30 * * * * *", "http_check", ""},
	{"SSL证书检测（每小时）", "0 0 * * * *", "ssl_check", ""},
	{"WHOIS到期检测（每天03:00）", "0 0 3 * * *", "whois_check", ""},
	{"ICP备案检测（每小时）", "0 30 * * * *", "icp_check", ""},
	{"GOOGLE爆红检测（每10分钟）", "0 */10 * * * *", "google_check", ""},
	{"事件提醒（每小时）", "0 0 * * * *", "event_remind", `{"interval_min":60}`},
	{"日志清理（每天03:30，保留3天）", "0 30 3 * * *", "log_cleanup", ""},
}

// SeedDefaultTasks 幂等创建默认任务；已存在同 target_type 的任务则跳过
func SeedDefaultTasks() (int, error) {
	created := 0
	for _, dt := range DefaultTasks {
		var count int
		db.DB().Model(&models.Task{}).Where("target_type = ?", dt.TargetType).Count(&count)
		if count > 0 {
			continue
		}
		t := models.Task{
			Name:       dt.Name,
			CronSpec:   dt.CronSpec,
			TargetType: dt.TargetType,
			Params:     dt.Params,
			Status:     "stopped",
		}
		if err := db.Create(&t); err != nil {
			return created, err
		}
		created++
	}
	return created, nil
}

// TaskScheduler 定时任务调度器
type TaskScheduler struct {
	cron    *cron.Cron
	entries map[int]cron.EntryID // taskID → cron EntryID
	active  map[int]bool         // 防止同一任务重叠执行
	mu      sync.RWMutex
}

var (
	scheduler *TaskScheduler
	once      sync.Once
)

// GetScheduler 单例
func GetScheduler() *TaskScheduler {
	once.Do(func() {
		scheduler = &TaskScheduler{
			cron:    cron.New(cron.WithSeconds()),
			entries: make(map[int]cron.EntryID),
			active:  make(map[int]bool),
		}
		scheduler.cron.Start()
	})
	return scheduler
}

// normalizeCronSpec 兼容旧的 5 位表达式（自动补秒位 0）
func normalizeCronSpec(spec string) string {
	s := strings.TrimSpace(spec)
	if len(strings.Fields(s)) == 5 {
		return "0 " + s
	}
	return s
}

// parseNext 计算下次执行时间（6 位优先，失败时回退 5 位标准解析）
func parseNext(spec string, from time.Time) *time.Time {
	sch, err := cronParser.Parse(normalizeCronSpec(spec))
	if err != nil {
		sch, err = cron.ParseStandard(spec)
		if err != nil {
			return nil
		}
	}
	next := sch.Next(from)
	return &next
}

// Start 启动任务
func (s *TaskScheduler) Start(taskID int) error {
	task, err := db.TaskDAOInst.FindByID(taskID)
	if err != nil {
		return fmt.Errorf("任务不存在")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if entryID, ok := s.entries[taskID]; ok {
		s.cron.Remove(entryID)
		delete(s.entries, taskID)
	}

	tid := taskID
	entryID, err := s.cron.AddFunc(normalizeCronSpec(task.CronSpec), func() {
		s.execute(tid)
	})
	if err != nil {
		return fmt.Errorf("cron表达式无效(需6位: 秒 分 时 日 月 周): %v", err)
	}

	s.entries[taskID] = entryID
	db.TaskDAOInst.UpdateStatus(taskID, "running")

	if next := parseNext(task.CronSpec, time.Now()); next != nil {
		db.TaskDAOInst.UpdateRunInfo(taskID, map[string]interface{}{"next_run": next})
	}
	return nil
}

// Pause 暂停
func (s *TaskScheduler) Pause(taskID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entryID, ok := s.entries[taskID]; ok {
		s.cron.Remove(entryID)
		delete(s.entries, taskID)
	}
	return db.TaskDAOInst.UpdateStatus(taskID, "paused")
}

// Stop 停止
func (s *TaskScheduler) Stop(taskID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entryID, ok := s.entries[taskID]; ok {
		s.cron.Remove(entryID)
		delete(s.entries, taskID)
	}
	return db.TaskDAOInst.UpdateStatus(taskID, "stopped")
}

// Delete 删除
func (s *TaskScheduler) Delete(taskID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entryID, ok := s.entries[taskID]; ok {
		s.cron.Remove(entryID)
		delete(s.entries, taskID)
	}
	return db.DB().Delete(&models.Task{}, taskID).Error
}

// RunNow 立即执行一次
func (s *TaskScheduler) RunNow(taskID int) error {
	if _, err := db.TaskDAOInst.FindByID(taskID); err != nil {
		return fmt.Errorf("任务不存在")
	}
	go s.execute(taskID)
	return nil
}

// RestoreAll 启动时恢复运行中的任务
func (s *TaskScheduler) RestoreAll() {
	tasks, err := db.TaskDAOInst.FindRunning()
	if err != nil || len(tasks) == 0 {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, t := range tasks {
		tid := t.ID
		spec := normalizeCronSpec(t.CronSpec)
		entryID, err := s.cron.AddFunc(spec, func() {
			s.execute(tid)
		})
		if err == nil {
			s.entries[t.ID] = entryID
		}
	}
}

// execute 执行任务核心逻辑
func (s *TaskScheduler) execute(taskID int) {
	// 防重入：15s / 30s 的高频任务避免重复写日志与结果
	s.mu.Lock()
	if s.active[taskID] {
		s.mu.Unlock()
		return
	}
	s.active[taskID] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.active, taskID)
		s.mu.Unlock()
	}()

	task, err := db.TaskDAOInst.FindByID(taskID)
	if err != nil {
		return
	}

	now := time.Now()
	result := ""
	switch task.TargetType {
	case "tcp_check", "http_check", "ssl_check", "whois_check", "icp_check", "google_check":
		result = s.detectionTask(taskID, task.TargetType)
	case "event_remind":
		result = s.eventReminderTask(task)
	case "log_cleanup":
		result = s.logCleanup()
	case "domain_stats":
		result = s.domainStats()
	case "custom":
		result = fmt.Sprintf("[%s] 自定义任务执行完成（占位）", now.Format("15:04:05"))
	default:
		result = fmt.Sprintf("未知任务类型: %s", task.TargetType)
	}

	fields := map[string]interface{}{"last_run": &now, "result": result}
	if next := parseNext(task.CronSpec, now); next != nil {
		fields["next_run"] = next
	}
	db.TaskDAOInst.UpdateRunInfo(taskID, fields)
}

// detectionTask 检测类任务统一入口：
// 自动扫描域名表取出已开启对应检测的目标 → 并发执行检测 → 结果落 check_results
// → 最新值回写 domains → 目标名写入 logs/<type>.log。
//
// 二开扩展点：services/checkers.go 的 checkWHOIS / checkICP / checkGoogle。
// 已实现：TCP 端口探测、HTTP(S) 状态码、SSL 证书剩余天数；
// 占位（pending）：WHOIS 到期、ICP 备案、GOOGLE 爆红。
func (s *TaskScheduler) detectionTask(taskID int, taskType string) string {
	// 目标完全由「任务类型 + 检测开关」决定，任务不绑定任何目标 ID
	rows, err := db.DomainDAOInst.FindTargetRowsForTask(taskType)
	if err != nil {
		return fmt.Sprintf("[ERROR] %v", err)
	}
	if len(rows) == 0 {
		return fmt.Sprintf("[%s] 无待检测目标（请先在域名管理开启对应检测开关）", taskType)
	}

	cfg := config.Load()
	timeout := time.Duration(cfg.CheckTimeout) * time.Second
	if cfg.CheckTimeout < 1 || cfg.CheckTimeout > 60 {
		timeout = 5 * time.Second
	}
	concurrency := cfg.CheckConcurrency
	if concurrency < 1 || concurrency > 100 {
		concurrency = 10
	}

	fn := checkerFor(taskType, timeout)
	if fn == nil {
		return fmt.Sprintf("未知检测类型: %s", taskType)
	}
	outcomes := runChecks(rows, fn, concurrency)

	names := make([]string, 0, len(rows))
	results := make([]models.CheckResult, 0, len(rows))
	counts := map[string]int{}
	writeBackErrs := 0
	for i, d := range rows {
		o := outcomes[i]
		gname := "-"
		if d.Group != nil {
			gname = d.Group.Name
		}
		results = append(results, models.CheckResult{
			TaskID:     taskID,
			TaskType:   taskType,
			DomainID:   d.ID,
			Target:     targetLabel(d),
			GroupName:  gname,
			Result:     o.Result,
			StatusCode: o.StatusCode,
			DaysLeft:   o.DaysLeft,
			Message:    o.Message,
			// WHOIS / ICP / GOOGLE 专属列：占位阶段为 -1 / 空，二开补上真实逻辑后自动填充
			WhoisDaysLeft:  o.WhoisDaysLeft,
			DomainExpireAt: o.DomainExpireAt,
			ICPFiled:       o.ICPFiled,
			ICPNumber:      o.ICPNumber,
			GoogleSafe:     o.GoogleSafe,
		})
		names = append(names, targetLabel(d))
		counts[o.Result]++
		if err := db.DomainDAOInst.UpdateCheckFields(d.ID, o.Fields); err != nil {
			writeBackErrs++
		}
	}

	if err := WriteTaskLog(taskType, names); err != nil {
		return fmt.Sprintf("[ERROR] 写日志失败: %v", err)
	}
	if err := db.CheckResultDAOInst.BatchCreate(results); err != nil {
		return fmt.Sprintf("[WARN] 结果落库失败: %v（日志已写入 %s）", err, TaskLogFile(taskType))
	}

	// 异常告警：异步 + 自带 recover，按目标所属组推送；失败只写日志，不影响本轮结果
	go NotifyAnomalies(taskType, rows, outcomes)

	summary := fmt.Sprintf("[%s] %s 共 %d 个目标：正常 %d / 异常 %d / 出错 %d / 待检测 %d",
		time.Now().Format("15:04:05"), taskType, len(rows),
		counts["success"], counts["fail"], counts["error"], counts["pending"])
	if writeBackErrs > 0 {
		summary += fmt.Sprintf("（域名表回写失败 %d 条）", writeBackErrs)
	}
	return summary + fmt.Sprintf(" → 日志 %s，结果已写入 check_results（%d 条）",
		TaskLogFile(taskType), len(results))
}

// logCleanup 清理 N 天前的日志：请求日志表 + 检测结果表 + 任务日志文件旧行
func (s *TaskScheduler) logCleanup() string {
	days := config.Load().LogRetentionDays
	if days <= 0 {
		days = 3
	}
	cutoff := time.Now().AddDate(0, 0, -days)

	reqN, errReq := db.LogDAOInst.DeleteBefore(cutoff)
	resN, errRes := db.CheckResultDAOInst.DeleteBefore(cutoff)
	files, lines, errFiles := CleanTaskLogFiles(cutoff)

	parts := []string{
		fmt.Sprintf("保留 %d 天（截止 %s）", days, cutoff.Format("2006-01-02 15:04:05")),
		fmt.Sprintf("请求日志 %d 条", reqN),
		fmt.Sprintf("检测结果 %d 条", resN),
		fmt.Sprintf("任务日志 %d 个文件 / %d 行", files, lines),
	}
	if errReq != nil {
		parts = append(parts, "请求日志清理失败: "+errReq.Error())
	}
	if errRes != nil {
		parts = append(parts, "检测结果清理失败: "+errRes.Error())
	}
	if errFiles != nil {
		parts = append(parts, "日志文件清理失败: "+errFiles.Error())
	}
	return fmt.Sprintf("[%s] 日志清理: %s", time.Now().Format("15:04:05"), strings.Join(parts, "，"))
}

// domainStats 域名统计（按各检测开关统计，不再有记录级启用状态）
func (s *TaskScheduler) domainStats() string {
	var total, status, ssl, whois, icp, google int
	db.DB().Model(&models.Domain{}).Count(&total)
	db.DB().Model(&models.Domain{}).Where("check_enabled = ?", 1).Count(&status)
	db.DB().Model(&models.Domain{}).Where("ssl_enabled = ?", 1).Count(&ssl)
	db.DB().Model(&models.Domain{}).Where("whois_enabled = ?", 1).Count(&whois)
	db.DB().Model(&models.Domain{}).Where("icp_enabled = ?", 1).Count(&icp)
	db.DB().Model(&models.Domain{}).Where("google_enabled = ?", 1).Count(&google)
	return fmt.Sprintf("目标总数: %d, 状态检测: %d, SSL: %d, WHOIS: %d, ICP: %d, GOOGLE: %d",
		total, status, ssl, whois, icp, google)
}
