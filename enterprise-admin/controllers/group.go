// Package controllers — 组管理（CRUD + 批量操作 + 导出 + Telegram 告警绑定）
//
// 安全约定：Bot Token 明文只存数据库、只在服务端发送给 Telegram；
// 所有列表 / 导出接口只返回脱敏后的 tg_token_mask，前端编辑时留空表示「保持原值」。
package controllers

import (
	"net/http"
	"os"
	"strings"

	"enterprise-admin/dao/db"
	"enterprise-admin/models"
	"enterprise-admin/services"
	"enterprise-admin/utils"

	"github.com/gin-gonic/gin"
)

// GroupController
type GroupController struct{}

// groupInput 新建/编辑入参
//   - TGToken 为空且 TGClearToken=false → 保持数据库原值（列表接口不下发明文）
//   - TGClearToken=true → 清空绑定
//   - Status / SortOrder / TGNotifyEnabled 用指针区分「未传」与「显式传 0」
type groupInput struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	Status          *int   `json:"status"`
	SortOrder       *int   `json:"sort_order"`
	TGChatID        string `json:"tg_chat_id"`
	TGToken         string `json:"tg_token"`
	TGNotifyEnabled *int   `json:"tg_notify_enabled"`
	TGClearToken    bool   `json:"tg_clear_token"`
}

// 批量更新字段白名单：Bot Token 不允许批量下发，避免误操作与泄露
var groupBatchFields = map[string]bool{
	"name": true, "description": true, "status": true, "sort_order": true,
	"tg_chat_id": true, "tg_notify_enabled": true,
}

// Page GET /groups
func (gc *GroupController) Page(c *gin.Context) {
	c.HTML(http.StatusOK, "groups.html", gin.H{"username": getUsername(c)})
}

// List GET /api/groups
func (gc *GroupController) List(c *gin.Context) {
	q := utils.PageQueryFromGin(c)
	result, err := db.GroupDAOInst.PaginateWithDomains(q)
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	utils.Success(c, result)
}

// All GET /api/groups/all
func (gc *GroupController) All(c *gin.Context) {
	list, err := db.GroupDAOInst.All()
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}
	utils.Success(c, list)
}

// Create POST /api/groups
func (gc *GroupController) Create(c *gin.Context) {
	var in groupInput
	if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.Name) == "" {
		utils.Fail400(c, "名称不能为空")
		return
	}
	status, sortOrder, notify := 1, 0, 1
	if in.Status != nil {
		status = *in.Status
	}
	if in.SortOrder != nil {
		sortOrder = *in.SortOrder
	}
	if in.TGNotifyEnabled != nil {
		notify = *in.TGNotifyEnabled
	}
	g := models.Group{
		Name:            strings.TrimSpace(in.Name),
		Description:     in.Description,
		Status:          status,
		SortOrder:       sortOrder,
		TGChatID:        strings.TrimSpace(in.TGChatID),
		TGToken:         strings.TrimSpace(in.TGToken),
		TGNotifyEnabled: notify,
	}
	if err := db.Create(&g); err != nil {
		utils.Fail500(c, "创建失败: "+err.Error())
		return
	}
	g.TGTokenMask = db.MaskTGToken(g.TGToken)
	utils.Success(c, g)
}

// BatchCreate POST /api/groups/batch
func (gc *GroupController) BatchCreate(c *gin.Context) {
	var req struct {
		Items []groupInput `json:"items"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Items) == 0 {
		utils.Fail400(c, "数据不能为空")
		return
	}
	list := make([]models.Group, 0, len(req.Items))
	for _, in := range req.Items {
		if strings.TrimSpace(in.Name) == "" {
			continue
		}
		status, sortOrder, notify := 1, 0, 1
		if in.Status != nil {
			status = *in.Status
		}
		if in.SortOrder != nil {
			sortOrder = *in.SortOrder
		}
		if in.TGNotifyEnabled != nil {
			notify = *in.TGNotifyEnabled
		}
		list = append(list, models.Group{
			Name:            strings.TrimSpace(in.Name),
			Description:     in.Description,
			Status:          status,
			SortOrder:       sortOrder,
			TGChatID:        strings.TrimSpace(in.TGChatID),
			TGToken:         strings.TrimSpace(in.TGToken),
			TGNotifyEnabled: notify,
		})
	}
	if len(list) == 0 {
		utils.Fail400(c, "没有有效数据")
		return
	}
	if err := db.BatchCreate(&list); err != nil {
		utils.Fail500(c, "批量创建失败: "+err.Error())
		return
	}
	utils.Success(c, gin.H{"created": len(list)})
}

// Update PUT /api/groups/:id
func (gc *GroupController) Update(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	var in groupInput
	if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.Name) == "" {
		utils.Fail400(c, "参数错误")
		return
	}
	fields := map[string]interface{}{
		"name":        strings.TrimSpace(in.Name),
		"description": in.Description,
		"tg_chat_id":  strings.TrimSpace(in.TGChatID),
	}
	if in.Status != nil {
		fields["status"] = *in.Status
	}
	if in.SortOrder != nil {
		fields["sort_order"] = *in.SortOrder
	}
	if in.TGNotifyEnabled != nil {
		fields["tg_notify_enabled"] = *in.TGNotifyEnabled
	}
	// Token：留空保持原值；显式清除或填写新值时才更新
	if in.TGClearToken {
		fields["tg_token"] = ""
	} else if v := strings.TrimSpace(in.TGToken); v != "" {
		fields["tg_token"] = v
	}
	if err := db.Update(&models.Group{}, id, fields); err != nil {
		utils.Fail500(c, "更新失败")
		return
	}
	utils.SuccessMsg(c, "更新成功")
}

// BatchUpdate PUT /api/groups/batch（带字段白名单，禁止批量改 Bot Token）
func (gc *GroupController) BatchUpdate(c *gin.Context) {
	var req struct {
		IDs    []int                  `json:"ids"`
		Fields map[string]interface{} `json:"fields"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.IDs) == 0 {
		utils.Fail400(c, "ids不能为空")
		return
	}
	fields := make(map[string]interface{})
	for k, v := range req.Fields {
		if groupBatchFields[k] {
			fields[k] = v
		}
	}
	if len(fields) == 0 {
		utils.Fail400(c, "没有可修改的字段")
		return
	}
	if err := db.BatchUpdate(&models.Group{}, req.IDs, fields); err != nil {
		utils.Fail500(c, "批量更新失败")
		return
	}
	utils.SuccessMsg(c, "批量更新成功")
}

// TestTG POST /api/groups/:id/tg-test
// 用该组已保存的 Bot 配置发一条测试消息，便于上线前验证 Chat ID / Token / 网络连通性
func (gc *GroupController) TestTG(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	g, err := db.GroupDAOInst.FindTGConfig(id)
	if err != nil {
		utils.Fail400(c, "分组不存在")
		return
	}
	if err := services.SendTestNotification(g); err != nil {
		utils.Fail400(c, "发送失败："+err.Error())
		return
	}
	utils.SuccessMsg(c, "测试消息已发送，请在 Telegram 中确认")
}

// Delete DELETE /api/groups/:id
func (gc *GroupController) Delete(c *gin.Context) {
	id := utils.ParamInt(c, "id")
	if db.GroupDAOInst.HasDomains(id) {
		utils.Fail400(c, "该组下还有域名，无法删除")
		return
	}
	if err := db.Delete(&models.Group{}, id); err != nil {
		utils.Fail500(c, "删除失败")
		return
	}
	utils.SuccessMsg(c, "删除成功")
}

// BatchDelete DELETE /api/groups/batch
func (gc *GroupController) BatchDelete(c *gin.Context) {
	ids := utils.IDsFromBody(c)
	if len(ids) == 0 {
		utils.Fail400(c, "ids不能为空")
		return
	}
	for _, id := range ids {
		if db.GroupDAOInst.HasDomains(id) {
			utils.Fail400(c, "部分组下有域名，无法删除")
			return
		}
	}
	if err := db.BatchDelete(&models.Group{}, ids); err != nil {
		utils.Fail500(c, "批量删除失败")
		return
	}
	utils.SuccessMsg(c, "批量删除成功")
}

// Export GET /api/groups/export
// Bot Token 只导出脱敏值，绝不导出明文
func (gc *GroupController) Export(c *gin.Context) {
	// 走独立导出查询：不走分页（分页会把 page_size 钳制到 MaxPageSize）
	list, err := db.GroupDAOInst.AllForExport(c.Query("keyword"))
	if err != nil {
		utils.Fail500(c, "查询失败")
		return
	}

	rows := make([]map[string]interface{}, 0, len(list))
	for _, g := range list {
		rows = append(rows, map[string]interface{}{
			"id":                g.ID,
			"name":              g.Name,
			"description":       g.Description,
			"status":            onoff(g.Status),
			"sort_order":        g.SortOrder,
			"domains":           len(g.Domains),
			"tg_chat_id":        g.TGChatID,
			"tg_notify_enabled": onoff(g.TGNotifyEnabled),
			"tg_token_mask":     db.MaskTGToken(g.TGToken),
			"created_at":        g.CreatedAt.Format("2006-01-02 15:04:05"),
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
		c.FileAttachment(file, "groups.json")
		return
	}

	headers := []string{"ID", "名称", "描述", "状态", "排序", "域名数", "TG Chat ID", "异常通知", "Bot Token(脱敏)", "创建时间"}
	fields := []string{"id", "name", "description", "status", "sort_order", "domains", "tg_chat_id", "tg_notify_enabled", "tg_token_mask", "created_at"}
	file, err := db.ExportCSV(rows, headers, fields)
	if err != nil {
		utils.Fail500(c, "导出失败")
		return
	}
	defer os.Remove(file)
	c.FileAttachment(file, "groups.csv")
}

// ===== helpers =====

func getUsername(c *gin.Context) string {
	if v, ok := c.Get("username"); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return "admin"
}
