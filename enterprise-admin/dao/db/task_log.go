// Package db — 定时任务 DAO + 请求日志 DAO
package db

import (
	"time"

	"enterprise-admin/models"

	"github.com/jinzhu/gorm"
)

// ===== Task =====

type TaskDAO struct{}

var TaskDAOInst = TaskDAO{}

// TaskSortColumns 定时任务表头可排序列白名单
var TaskSortColumns = SortColumns{
	"id": "id", "name": "name", "cron_spec": "cron_spec", "target_type": "target_type",
	"status": "status", "last_run": "last_run", "next_run": "next_run", "created_at": "created_at",
}

// Paginate 任务分页
func (TaskDAO) Paginate(q PageQuery) (*PageResult, error) {
	q.ApplySort(TaskSortColumns, "id desc")
	var list []models.Task
	scopes := []func(*gorm.DB) *gorm.DB{}
	if q.Keyword != "" {
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB {
			return d.Where("name LIKE ?", "%"+q.Keyword+"%")
		})
	}
	return Paginate(&list, models.Task{}, q, scopes...)
}

// FindByID
func (TaskDAO) FindByID(id int) (*models.Task, error) {
	var t models.Task
	err := DB().First(&t, id).Error
	return &t, err
}

// FindByTargetType 按任务类型取第一条（事件提醒测试通知读取任务 JSON 参数用）
func (TaskDAO) FindByTargetType(targetType string) (*models.Task, error) {
	var t models.Task
	err := DB().Where("target_type = ?", targetType).Order("id ASC").First(&t).Error
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// FindRunning 获取所有运行中的任务（重启恢复用）
func (TaskDAO) FindRunning() ([]models.Task, error) {
	var list []models.Task
	err := DB().Where("status = ?", "running").Find(&list).Error
	return list, err
}

// UpdateStatus 更新任务状态
func (TaskDAO) UpdateStatus(id int, status string) error {
	return DB().Model(&models.Task{}).Where("id = ?", id).
		Update("status", status).Error
}

// UpdateRunInfo 更新执行信息（上次执行、下次执行、结果）
func (TaskDAO) UpdateRunInfo(id int, fields map[string]interface{}) error {
	return DB().Model(&models.Task{}).Where("id = ?", id).Updates(fields).Error
}

// ===== RequestLog =====

type LogDAO struct{}

var LogDAOInst = LogDAO{}

// LogSortColumns 请求日志表头可排序列白名单
var LogSortColumns = SortColumns{
	"id": "id", "method": "method", "path": "path", "status_code": "status_code",
	"ip": "ip", "duration": "duration", "created_at": "created_at",
}

// Paginate 日志分页
func (LogDAO) Paginate(q PageQuery, method string) (*PageResult, error) {
	q.ApplySort(LogSortColumns, "id desc")
	var list []models.RequestLog
	scopes := []func(*gorm.DB) *gorm.DB{}
	if q.Keyword != "" {
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB {
			return d.Where("path LIKE ?", "%"+q.Keyword+"%")
		})
	}
	if method != "" {
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB {
			return d.Where("method = ?", method)
		})
	}
	return Paginate(&list, models.RequestLog{}, q, scopes...)
}

// Create 写入一条日志
func (LogDAO) Create(log *models.RequestLog) error {
	return DB().Create(log).Error
}

// ClearAll 清空日志
func (LogDAO) ClearAll() error {
	return DB().Where("1 = 1").Delete(&models.RequestLog{}).Error
}

// DeleteBefore 清理 cutoff 之前的请求日志，返回删除条数（供 log_cleanup 任务调用）
func (LogDAO) DeleteBefore(cutoff time.Time) (int, error) {
	var count int
	if err := DB().Model(&models.RequestLog{}).Where("created_at < ?", cutoff).Count(&count).Error; err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, nil
	}
	if err := DB().Where("created_at < ?", cutoff).Delete(&models.RequestLog{}).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// HourlyStats 最近24小时按小时统计
func (LogDAO) HourlyStats() ([]map[string]interface{}, error) {
	var result []map[string]interface{}
	rows, err := DB().Raw(`
		SELECT DATE_FORMAT(created_at, '%H:00') as hour, COUNT(*) as count
		FROM request_logs
		WHERE created_at > DATE_SUB(NOW(), INTERVAL 24 HOUR)
		GROUP BY DATE_FORMAT(created_at, '%H:00')
		ORDER BY hour
	`).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hour string
		var count int
		rows.Scan(&hour, &count)
		result = append(result, map[string]interface{}{"hour": hour, "count": count})
	}
	return result, nil
}

// RecentLogs 最近N条日志
func (LogDAO) RecentLogs(n int) ([]models.RequestLog, error) {
	var list []models.RequestLog
	err := DB().Order("id DESC").Limit(n).Find(&list).Error
	return list, err
}

// Stats 统计信息
func (LogDAO) Stats() (map[string]interface{}, error) {
	type Row struct {
		StatusCode int `json:"status_code"`
		Count      int `json:"count"`
	}
	var codeStats []Row
	DB().Raw(`SELECT status_code, COUNT(*) as count FROM request_logs GROUP BY status_code ORDER BY count DESC`).Scan(&codeStats)

	type MRow struct {
		Method string `json:"method"`
		Count  int    `json:"count"`
	}
	var methodStats []MRow
	DB().Raw(`SELECT method, COUNT(*) as count FROM request_logs GROUP BY method ORDER BY count DESC`).Scan(&methodStats)

	type AvgRow struct {
		AvgDuration float64 `json:"avg_duration"`
		MaxDuration int     `json:"max_duration"`
		Total       int     `json:"total"`
	}
	var avg AvgRow
	DB().Raw(`SELECT AVG(duration) as avg_duration, MAX(duration) as max_duration, COUNT(*) as total FROM request_logs`).Scan(&avg)

	return map[string]interface{}{
		"code_stats":   codeStats,
		"method_stats": methodStats,
		"avg":          avg,
	}, nil
}
