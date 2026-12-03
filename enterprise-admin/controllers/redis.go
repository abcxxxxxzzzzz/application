// Package controllers — Redis 管理
// 提供完整的 Redis KV CRUD + 批量操作 + 管理功能
package controllers

import (
	"net/http"
	"strconv"

	"enterprise-admin/dao/redis"
	"enterprise-admin/utils"

	"github.com/gin-gonic/gin"
)

// RedisController
type RedisController struct{}

// Page GET /redis
func (rc *RedisController) Page(c *gin.Context) {
	c.HTML(http.StatusOK, "redis.html", gin.H{"username": getUsername(c)})
}

// Info GET /api/redis/info
func (rc *RedisController) Info(c *gin.Context) {
	info, err := redis.Info()
	if err != nil {
		utils.Fail500(c, "获取信息失败")
		return
	}
	size, _ := redis.DBSize()
	utils.Success(c, gin.H{"info": info, "key_count": size})
}

// Keys GET /api/redis/keys
func (rc *RedisController) Keys(c *gin.Context) {
	pattern := c.DefaultQuery("pattern", "*")
	keys, err := redis.ScanKeys(pattern)
	if err != nil {
		utils.Fail500(c, "扫描失败")
		return
	}
	utils.Success(c, gin.H{"keys": keys, "count": len(keys)})
}

// Get GET /api/redis/:key
func (rc *RedisController) Get(c *gin.Context) {
	key := c.Param("key")
	val, err := redis.Get(key)
	if err != nil {
		utils.Fail404(c, "key不存在")
		return
	}
	exists, _ := redis.Exists(key)
	ttl, _ := redis.TTL(key)
	typ, _ := redis.Type(key)
	utils.Success(c, gin.H{
		"key":    key,
		"value":  val,
		"exists": exists,
		"ttl":    ttl,
		"type":   typ,
	})
}

// Set POST /api/redis
func (rc *RedisController) Set(c *gin.Context) {
	var req struct {
		Key   string `json:"key" binding:"required"`
		Value string `json:"value" binding:"required"`
		TTL   int    `json:"ttl"` // 秒，0=永不过期
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.Fail400(c, "参数错误")
		return
	}
	if err := redis.Set(req.Key, req.Value, req.TTL); err != nil {
		utils.Fail500(c, "设置失败")
		return
	}
	utils.SuccessMsg(c, "设置成功")
}

// Update PUT /api/redis/:key
func (rc *RedisController) Update(c *gin.Context) {
	key := c.Param("key")
	var req struct {
		Value string `json:"value" binding:"required"`
		TTL   int    `json:"ttl"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.Fail400(c, "参数错误")
		return
	}
	if err := redis.Set(key, req.Value, req.TTL); err != nil {
		utils.Fail500(c, "更新失败")
		return
	}
	utils.SuccessMsg(c, "更新成功")
}

// Delete DELETE /api/redis/:key
func (rc *RedisController) Delete(c *gin.Context) {
	key := c.Param("key")
	if err := redis.Del(key); err != nil {
		utils.Fail500(c, "删除失败")
		return
	}
	utils.SuccessMsg(c, "删除成功")
}

// MSet POST /api/redis/batch
func (rc *RedisController) MSet(c *gin.Context) {
	var req struct {
		Pairs map[string]string `json:"pairs"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Pairs) == 0 {
		utils.Fail400(c, "数据不能为空")
		return
	}
	if err := redis.MSet(req.Pairs); err != nil {
		utils.Fail500(c, "批量设置失败")
		return
	}
	utils.SuccessMsg(c, "批量设置成功")
}

// MGet POST /api/redis/mget
func (rc *RedisController) MGet(c *gin.Context) {
	var req struct {
		Keys []string `json:"keys"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Keys) == 0 {
		utils.Fail400(c, "keys不能为空")
		return
	}
	result, err := redis.MGet(req.Keys)
	if err != nil {
		utils.Fail500(c, "批量获取失败")
		return
	}
	utils.Success(c, result)
}

// BatchUpdate PUT /api/redis/batch
func (rc *RedisController) BatchUpdate(c *gin.Context) {
	var req struct {
		Pairs map[string]string `json:"pairs"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Pairs) == 0 {
		utils.Fail400(c, "数据不能为空")
		return
	}
	if err := redis.UpdateMany(req.Pairs); err != nil {
		utils.Fail500(c, "批量更新失败")
		return
	}
	utils.SuccessMsg(c, "批量更新成功")
}

// BatchDelete DELETE /api/redis/batch
func (rc *RedisController) BatchDelete(c *gin.Context) {
	var req struct {
		Keys []string `json:"keys"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Keys) == 0 {
		utils.Fail400(c, "keys不能为空")
		return
	}
	n, err := redis.DelMany(req.Keys)
	if err != nil {
		utils.Fail500(c, "批量删除失败")
		return
	}
	utils.Success(c, gin.H{"deleted": n})
}

// Expire POST /api/redis/:key/expire
func (rc *RedisController) Expire(c *gin.Context) {
	key := c.Param("key")
	seconds, _ := strconv.Atoi(c.Query("seconds"))
	if seconds <= 0 {
		utils.Fail400(c, "seconds参数无效")
		return
	}
	if err := redis.Expire(key, seconds); err != nil {
		utils.Fail500(c, "设置失败")
		return
	}
	utils.SuccessMsg(c, "过期时间已设置")
}

// FlushDB POST /api/redis/flush (危险操作)
func (rc *RedisController) FlushDB(c *gin.Context) {
	if c.Query("confirm") != "yes" {
		utils.Fail400(c, "请确认操作: ?confirm=yes")
		return
	}
	if err := redis.FlushDB(); err != nil {
		utils.Fail500(c, "清空失败")
		return
	}
	utils.SuccessMsg(c, "Redis已清空")
}
