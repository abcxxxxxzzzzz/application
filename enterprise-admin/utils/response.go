// Package utils — 通用工具函数
package utils

import (
	"fmt"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"enterprise-admin/dao/db"
)

// JSON 统一响应格式
// code: 0=成功, 非0=失败
type Response struct {
	Code int         `json:"code"`
	Msg  string      `json:"msg"`
	Data interface{} `json:"data,omitempty"`
}

// Success 成功响应
func Success(c *gin.Context, data interface{}) {
	c.JSON(200, Response{Code: 0, Msg: "success", Data: data})
}

// SuccessMsg 成功响应（仅消息）
func SuccessMsg(c *gin.Context, msg string) {
	c.JSON(200, Response{Code: 0, Msg: msg})
}

// Fail 失败响应
func Fail(c *gin.Context, code int, msg string) {
	c.JSON(200, Response{Code: code, Msg: msg})
}

// Fail500 服务器错误
func Fail500(c *gin.Context, msg string) {
	c.JSON(200, Response{Code: 500, Msg: msg})
}

// Fail400 参数错误
func Fail400(c *gin.Context, msg string) {
	c.JSON(200, Response{Code: 400, Msg: msg})
}

// Fail401 未授权
func Fail401(c *gin.Context, msg string) {
	c.JSON(200, Response{Code: 401, Msg: msg})
}

// Fail404 未找到
func Fail404(c *gin.Context, msg string) {
	c.JSON(200, Response{Code: 404, Msg: msg})
}

// ===== 参数解析 =====

// QueryInt 从 query string 获取 int 参数
func QueryInt(c *gin.Context, key string, def int) int {
	v := c.Query(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// ParamInt 从 URL 参数获取 int
func ParamInt(c *gin.Context, key string) int {
	v := c.Param(key)
	n, _ := strconv.Atoi(v)
	return n
}

// IDsFromBody 从 JSON body 中解析 ids 数组
func IDsFromBody(c *gin.Context) []int {
	var req struct {
		IDs []int `json:"ids"`
	}
	c.ShouldBindJSON(&req)
	return req.IDs
}

// PageQueryFromGin 从请求中构建分页参数
//
// 排序只接收 sort_by（列名）与 sort_dir（asc/desc）两个参数，
// 真正的 SQL 片段由各 DAO 用 db.SortColumns 白名单生成（见 PageQuery.ApplySort），
// 前端无法直接注入 ORDER BY 字符串。
func PageQueryFromGin(c *gin.Context) db.PageQuery {
	return db.PageQuery{
		Page:     QueryInt(c, "page", 1),
		PageSize: QueryInt(c, "page_size", 10),
		Keyword:  c.Query("keyword"),
		SortBy:   c.Query("sort_by"),
		SortDir:  c.Query("sort_dir"),
	}
}

// ===== 时间格式化 =====

func FmtTime(t *time.Time) string {
	if t == nil || t.IsZero() {
		return "-"
	}
	return t.Format("2006-01-02 15:04:05")
}

func FmtNow() string {
	return time.Now().Format("2006-01-02 15:04:05")
}

// FmtDuration 毫秒 → 可读字符串
func FmtDuration(ms int) string {
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.2fs", float64(ms)/1000)
}
