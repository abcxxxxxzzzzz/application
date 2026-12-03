// Package controllers — 定时任务管理
package controllers

import (
	"encoding/json"
	"net/http"
	"strings"

	"enterprise-admin/dao/db"
	"enterprise-admin/models"
	"enterprise-admin/services"
	"enterprise-admin/utils"

	"github.com/gin-gonic/gin"
)

// normalizeTaskParams 校验并规整任务 JSON 参数；空字符串表示不传参
func normalizeTaskParams(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	var v interface{}
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return "", err
	}
	// 统一压缩成紧凑 JSON，避免存储里带多余空白
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// TaskController
type TaskController struct{}

// Page GET /tasks
func (tc *TaskController) Page(c *gin.Context) {
	c.HTML(http.StatusOK, "tasks.html", gin.H{"username": getUsername(c)})
}

// List GET /api/tasks
func (tc *TaskController) List(c *gin.Context) {
	q := utils.PageQueryFromGin(c)
	result, err := db.TaskDAOInst.Paginate(q)
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	utils.Success(c, result)
}

// Create POST /api/tasks
func (tc *TaskController) Create(c *gin.Context) {
	var t models.Task
	if err := c.ShouldBindJSON(&t); err != nil || t.Name == "" || t.CronSpec == "" {
		utils.Fail400(c, "参数错误：名称和cron表达式不能为空")
		return
	}
	params, err := normalizeTaskParams(t.Params)
	if err != nil {
		utils.Fail400(c, "JSON 参数格式不正确："+err.Error())
		return
	}
	t.Params = params
	t.Status = "stopped"
	if err := db.Create(&t); err != nil {
		utils.Fail500(c, "创建失败")
		return
	}
	utils.Success(c, t)
}

// Update PUT /api/tasks/:id
func (tc *TaskController) Update(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	var req struct {
		Name       string `json:"name"`
		CronSpec   string `json:"cron_spec"`
		TargetType string `json:"target_type"`
		Params     string `json:"params"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Name == "" {
		utils.Fail400(c, "参数错误")
		return
	}

	task, err := db.TaskDAOInst.FindByID(id)
	if err != nil {
		utils.Fail404(c, "任务不存在")
		return
	}

	params, err := normalizeTaskParams(req.Params)
	if err != nil {
		utils.Fail400(c, "JSON 参数格式不正确："+err.Error())
		return
	}

	wasRunning := task.Status == "running"
	db.Update(&models.Task{}, id, map[string]interface{}{
		"name": req.Name, "cron_spec": req.CronSpec,
		"target_type": req.TargetType, "params": params,
	})

	if wasRunning {
		svc := services.GetScheduler()
		svc.Stop(id)
		svc.Start(id)
	}
	utils.SuccessMsg(c, "更新成功")
}

// Delete DELETE /api/tasks/:id
func (tc *TaskController) Delete(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	if err := services.GetScheduler().Delete(id); err != nil {
		utils.Fail500(c, "删除失败")
		return
	}
	utils.SuccessMsg(c, "删除成功")
}

// BatchDelete DELETE /api/tasks/batch
func (tc *TaskController) BatchDelete(c *gin.Context) {
	ids := utils.IDsFromBody(c)
	if len(ids) == 0 {
		utils.Fail400(c, "ids不能为空")
		return
	}
	for _, id := range ids {
		services.GetScheduler().Delete(id)
	}
	utils.SuccessMsg(c, "批量删除成功")
}

// Start POST /api/tasks/:id/start
func (tc *TaskController) Start(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	if err := services.GetScheduler().Start(id); err != nil {
		utils.Fail500(c, err.Error())
		return
	}
	utils.SuccessMsg(c, "任务已启动")
}

// Pause POST /api/tasks/:id/pause
func (tc *TaskController) Pause(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	if err := services.GetScheduler().Pause(id); err != nil {
		utils.Fail500(c, err.Error())
		return
	}
	utils.SuccessMsg(c, "任务已暂停")
}

// Stop POST /api/tasks/:id/stop
func (tc *TaskController) Stop(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	if err := services.GetScheduler().Stop(id); err != nil {
		utils.Fail500(c, err.Error())
		return
	}
	utils.SuccessMsg(c, "任务已停止")
}

// RunNow POST /api/tasks/:id/run
func (tc *TaskController) RunNow(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	if err := services.GetScheduler().RunNow(id); err != nil {
		utils.Fail500(c, err.Error())
		return
	}
	utils.SuccessMsg(c, "任务已触发执行")
}
