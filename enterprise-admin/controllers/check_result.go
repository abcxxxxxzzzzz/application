// Package controllers — 定时检测结果
// 支持按任务类型 / 检测目标 / 结果 / 时间范围筛选查询、统计、导出、批量删除
package controllers

import (
	"os"
	"time"

	"enterprise-admin/dao/db"
	"enterprise-admin/utils"

	"github.com/gin-gonic/gin"
)

type CheckResultController struct{}

// validDate 只接受 YYYY-MM-DD，非法值直接忽略，避免拼接进 SQL
func validDate(s string) string {
	if s == "" {
		return ""
	}
	if _, err := time.Parse("2006-01-02", s); err != nil {
		return ""
	}
	return s
}

// resultFilter 从 query 构造筛选条件
func resultFilter(c *gin.Context) db.CheckResultFilter {
	return db.CheckResultFilter{
		TaskType: c.Query("task_type"),
		Target:   c.Query("target"),
		Result:   c.Query("result"),
		Start:    validDate(c.Query("start")),
		End:      validDate(c.Query("end")),
	}
}

// List GET /api/check-results
func (crc *CheckResultController) List(c *gin.Context) {
	q := utils.PageQueryFromGin(c)
	result, err := db.CheckResultDAOInst.Paginate(q, resultFilter(c))
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	utils.Success(c, result)
}

// Stats GET /api/check-results/stats
func (crc *CheckResultController) Stats(c *gin.Context) {
	stats, err := db.CheckResultDAOInst.Stats()
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	utils.Success(c, stats)
}

// Export GET /api/check-results/export?format=csv|json
// 导出沿用列表页的筛选条件
func (crc *CheckResultController) Export(c *gin.Context) {
	list, err := db.CheckResultDAOInst.AllForExport(resultFilter(c))
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	rows := make([]map[string]interface{}, 0, len(list))
	for _, r := range list {
		rows = append(rows, map[string]interface{}{
			"id":               r.ID,
			"task_type":        r.TaskType,
			"target":           r.Target,
			"group_name":       r.GroupName,
			"result":           r.Result,
			"status_code":      r.StatusCode,
			"days_left":        r.DaysLeft,
			"whois_days_left":  r.WhoisDaysLeft,
			"domain_expire_at": utils.FmtTime(r.DomainExpireAt),
			"icp_filed":        icpResultText(r.ICPFiled),
			"icp_number":       r.ICPNumber,
			"google_safe":      googleResultText(r.GoogleSafe),
			"message":          r.Message,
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
		c.FileAttachment(file, "check_results.json")
		return
	}

	headers := []string{"ID", "任务类型", "检测目标", "所属组", "结果", "状态码", "剩余天数",
		"WHOIS天数", "域名到期日", "ICP结果", "备案号", "GOOGLE结果", "说明", "检测时间"}
	fields := []string{"id", "task_type", "target", "group_name", "result", "status_code", "days_left",
		"whois_days_left", "domain_expire_at", "icp_filed", "icp_number", "google_safe", "message", "created_at"}
	file, err := db.ExportCSV(rows, headers, fields)
	if err != nil {
		utils.Fail500(c, "导出失败")
		return
	}
	defer os.Remove(file)
	c.FileAttachment(file, "check_results.csv")
}

// BatchDelete DELETE /api/check-results/batch
func (crc *CheckResultController) BatchDelete(c *gin.Context) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		utils.Fail400(c, "ids不能为空")
		return
	}
	if err := db.CheckResultDAOInst.BatchDelete(req.IDs); err != nil {
		utils.Fail500(c, "批量删除失败")
		return
	}
	utils.SuccessMsg(c, "批量删除成功")
}

// Clear DELETE /api/check-results
func (crc *CheckResultController) Clear(c *gin.Context) {
	if err := db.CheckResultDAOInst.ClearAll(); err != nil {
		utils.Fail500(c, "清空失败")
		return
	}
	utils.SuccessMsg(c, "检测结果已清空")
}

// ===== helpers =====

func icpResultText(v int) string {
	switch v {
	case 1:
		return "已备案"
	case 0:
		return "未备案"
	default:
		return "未检测"
	}
}

func googleResultText(v int) string {
	switch v {
	case 1:
		return "安全"
	case 0:
		return "爆红"
	default:
		return "未检测"
	}
}
