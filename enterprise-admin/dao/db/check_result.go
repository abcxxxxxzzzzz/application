// Package db — 定时检测结果 DAO
// 支持按任务类型 / 目标 / 结果 / 时间范围筛选查询，以及按时间清理
package db

import (
	"time"

	"enterprise-admin/models"

	"github.com/jinzhu/gorm"
)

type CheckResultDAO struct{}

var CheckResultDAOInst = CheckResultDAO{}

// CheckResultSortColumns 检测结果表头可排序列白名单
var CheckResultSortColumns = SortColumns{
	"id": "id", "task_type": "task_type", "target": "target", "group_name": "group_name",
	"result": "result", "status_code": "status_code", "days_left": "days_left",
	"whois_days_left": "whois_days_left", "domain_expire_at": "domain_expire_at",
	"icp_filed": "icp_filed", "google_safe": "google_safe", "created_at": "created_at",
}

// CheckResultFilter 检测结果筛选条件
// Start / End 为 YYYY-MM-DD，由 controller 校验后传入
type CheckResultFilter struct {
	TaskType string
	Target   string
	Result   string
	Start    string
	End      string
}

// checkResultScopes 统一构造筛选条件，供分页与导出复用
func checkResultScopes(f CheckResultFilter) []func(*gorm.DB) *gorm.DB {
	scopes := []func(*gorm.DB) *gorm.DB{}
	if f.TaskType != "" {
		v := f.TaskType
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB { return d.Where("task_type = ?", v) })
	}
	if f.Target != "" {
		v := "%" + f.Target + "%"
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB { return d.Where("target LIKE ?", v) })
	}
	if f.Result != "" {
		v := f.Result
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB { return d.Where("result = ?", v) })
	}
	if f.Start != "" {
		v := f.Start + " 00:00:00"
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB { return d.Where("created_at >= ?", v) })
	}
	if f.End != "" {
		v := f.End + " 23:59:59"
		scopes = append(scopes, func(d *gorm.DB) *gorm.DB { return d.Where("created_at <= ?", v) })
	}
	return scopes
}

// Paginate 分页查询（默认按 id 倒序）
func (CheckResultDAO) Paginate(q PageQuery, f CheckResultFilter) (*PageResult, error) {
	q.ApplySort(CheckResultSortColumns, "id desc")
	var list []models.CheckResult
	return Paginate(&list, models.CheckResult{}, q, checkResultScopes(f)...)
}

// AllForExport 按当前筛选条件导出（上限 5 万条，防止大表拖垮内存）
func (CheckResultDAO) AllForExport(f CheckResultFilter) ([]models.CheckResult, error) {
	var list []models.CheckResult
	q := DB().Model(&models.CheckResult{})
	for _, s := range checkResultScopes(f) {
		q = s(q)
	}
	err := q.Order("id DESC").Limit(50000).Find(&list).Error
	return list, err
}

// BatchCreate 批量写入检测结果（逐条 Create，兼容 gorm v1）
func (CheckResultDAO) BatchCreate(rows []models.CheckResult) error {
	if len(rows) == 0 {
		return nil
	}
	return BatchCreate(&rows)
}

// DeleteBefore 清理 cutoff 之前的记录，返回删除条数
func (CheckResultDAO) DeleteBefore(cutoff time.Time) (int, error) {
	var count int
	if err := DB().Model(&models.CheckResult{}).Where("created_at < ?", cutoff).Count(&count).Error; err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, nil
	}
	if err := DB().Where("created_at < ?", cutoff).Delete(&models.CheckResult{}).Error; err != nil {
		return 0, err
	}
	return count, nil
}

// BatchDelete 按 ID 批量删除
func (CheckResultDAO) BatchDelete(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return DB().Where("id IN (?)", ids).Delete(&models.CheckResult{}).Error
}

// ClearAll 清空全部结果
func (CheckResultDAO) ClearAll() error {
	return DB().Where("1 = 1").Delete(&models.CheckResult{}).Error
}

// Stats 概览：总数 / 今日 / 按结果分布
func (CheckResultDAO) Stats() (map[string]interface{}, error) {
	type Row struct {
		Result string `json:"result"`
		Count  int    `json:"count"`
	}
	var rows []Row
	DB().Raw(`SELECT result, COUNT(*) as count FROM check_results GROUP BY result`).Scan(&rows)

	var total int
	DB().Model(&models.CheckResult{}).Count(&total)

	var today int
	DB().Model(&models.CheckResult{}).
		Where("created_at >= ?", time.Now().Format("2006-01-02")+" 00:00:00").Count(&today)

	return map[string]interface{}{
		"total":     total,
		"today":     today,
		"by_result": rows,
	}, nil
}
