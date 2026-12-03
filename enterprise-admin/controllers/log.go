// Package controllers — 请求日志
package controllers

import (
	"net/http"

	"enterprise-admin/dao/db"
	"enterprise-admin/utils"

	"github.com/gin-gonic/gin"
)

// LogController
type LogController struct{}

// Page GET /logs
func (lc *LogController) Page(c *gin.Context) {
	c.HTML(http.StatusOK, "logs.html", gin.H{"username": getUsername(c)})
}

// List GET /api/logs
func (lc *LogController) List(c *gin.Context) {
	q := utils.PageQueryFromGin(c)
	method := c.Query("method")
	result, err := db.LogDAOInst.Paginate(q, method)
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	utils.Success(c, result)
}

// Stats GET /api/logs/stats
func (lc *LogController) Stats(c *gin.Context) {
	stats, err := db.LogDAOInst.Stats()
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	utils.Success(c, stats)
}

// Clear DELETE /api/logs
func (lc *LogController) Clear(c *gin.Context) {
	if err := db.LogDAOInst.ClearAll(); err != nil {
		utils.Fail500(c, "清空失败")
		return
	}
	utils.SuccessMsg(c, "日志已清空")
}
