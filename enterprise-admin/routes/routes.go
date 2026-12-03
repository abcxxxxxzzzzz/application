// Package routes — 路由注册
// 所有路由集中在此文件，方便二开时快速添加新路由
package routes

import (
	"html/template"
	"io/fs"
	"net/http"
	"os"

	"enterprise-admin/controllers"
	"enterprise-admin/middleware"
	"enterprise-admin/services"

	"github.com/gin-gonic/gin"
)

// Setup 注册全部路由。
//
// tmplFS / staticFS 由 main 传入 go:embed 内嵌的资源，
// 编译后二进制自带模板与静态文件，部署不需要 templates/ 与 static/ 目录。
//
// 开发期设置 ASSETS_FROM_DISK=1 可改为读取磁盘文件，改模板无需重新编译。
func Setup(
	r *gin.Engine,
	jwtSvc *services.JWTService,
	mfaSvc *services.MFAService,
	tmplFS fs.FS,
	staticFS fs.FS,
) {
	// ===== 全局中间件 =====
	r.Use(middleware.RequestLogger())

	// ===== 静态资源 + 模板渲染 =====
	if useDiskAssets() {
		// 开发模式：直接读磁盘，改完刷新即可生效
		r.Static("/static", "./static")
		r.LoadHTMLGlob("templates/*")
	} else {
		// 生产模式：使用内嵌资源（单文件二进制）
		tmpl := template.Must(template.New("").ParseFS(tmplFS, "templates/*.html"))
		r.SetHTMLTemplate(tmpl)

		if sub, err := fs.Sub(staticFS, "static"); err == nil {
			r.StaticFS("/static", http.FS(sub))
		}
	}

	// ===== 公开路由（无需鉴权） =====
	auth := controllers.NewAuthController(jwtSvc, mfaSvc)
	r.GET("/login", auth.LoginPage)
	r.GET("/", func(c *gin.Context) {
		c.Redirect(302, "/dashboard")
	})

	// 公开 API
	apiPublic := r.Group("/api")
	{
		apiPublic.POST("/login", auth.Login)
		apiPublic.POST("/mfa/verify", auth.MFAVerify)
	}

	// 事件提醒控制器（页面与 API 共用同一实例）
	erc := &controllers.EventReminderController{}

	// ===== 鉴权路由组 =====
	authed := r.Group("/", middleware.AuthRequired(jwtSvc), middleware.MFARequired())
	{
		// 页面 — 每个 page 都传 activePage 用于侧边栏高亮
		authed.GET("/dashboard", func(c *gin.Context) {
			c.HTML(200, "dashboard.html", gin.H{"username": getUsername(c), "activePage": "dashboard"})
		})
		authed.GET("/mfa", auth.MFAPage)
		authed.GET("/account", auth.AccountPage)
		authed.GET("/groups", func(c *gin.Context) {
			c.HTML(200, "groups.html", gin.H{"username": getUsername(c), "activePage": "groups"})
		})
		authed.GET("/domains", func(c *gin.Context) {
			c.HTML(200, "domains.html", gin.H{"username": getUsername(c), "activePage": "domains"})
		})
		authed.GET("/tasks", func(c *gin.Context) {
			c.HTML(200, "tasks.html", gin.H{"username": getUsername(c), "activePage": "tasks"})
		})
		authed.GET("/event-reminders", erc.Page)
		authed.GET("/check-results", func(c *gin.Context) {
			c.HTML(200, "check_results.html", gin.H{"username": getUsername(c), "activePage": "check_results"})
		})
		authed.GET("/logs", func(c *gin.Context) {
			c.HTML(200, "logs.html", gin.H{"username": getUsername(c), "activePage": "logs"})
		})
		authed.GET("/redis", func(c *gin.Context) {
			c.HTML(200, "redis.html", gin.H{"username": getUsername(c), "activePage": "redis"})
		})
	}

	// 鉴权 API
	apiAuth := r.Group("/api", middleware.AuthRequired(jwtSvc), middleware.MFARequired())
	{
		// 认证
		apiAuth.POST("/logout", auth.Logout)
		apiAuth.POST("/account/password", auth.ChangePassword)
		apiAuth.GET("/dashboard", auth.DashboardData)
		apiAuth.POST("/mfa/setup", auth.MFASetup)
		apiAuth.POST("/mfa/enable", auth.MFAEnable)
		apiAuth.POST("/mfa/disable", auth.MFADisable)

		// 组管理
		gc := &controllers.GroupController{}
		apiAuth.GET("/groups", gc.List)
		apiAuth.GET("/groups/all", gc.All)
		apiAuth.GET("/groups/export", gc.Export)
		apiAuth.POST("/groups", gc.Create)
		apiAuth.POST("/groups/batch", gc.BatchCreate)
		apiAuth.PUT("/groups/:id", gc.Update)
		apiAuth.POST("/groups/:id/tg-test", gc.TestTG)
		apiAuth.PUT("/groups/batch", gc.BatchUpdate)
		apiAuth.DELETE("/groups/:id", gc.Delete)
		apiAuth.DELETE("/groups/batch", gc.BatchDelete)

		// 域名管理
		dc := &controllers.DomainController{}
		apiAuth.GET("/domains", dc.List)
		apiAuth.GET("/domains/export", dc.Export)
		apiAuth.POST("/domains", dc.Create)
		apiAuth.POST("/domains/batch", dc.BatchCreate)
		apiAuth.POST("/domains/batch-text", dc.BatchCreateText)
		apiAuth.POST("/domains/batch-search", dc.BatchSearch)
		apiAuth.PUT("/domains/:id", dc.Update)
		apiAuth.PUT("/domains/batch", dc.BatchUpdate)
		apiAuth.PUT("/domains/batch-group", dc.BatchUpdateGroup)
		apiAuth.PUT("/domains/batch-checks", dc.BatchUpdateChecks)
		apiAuth.DELETE("/domains/:id", dc.Delete)
		apiAuth.DELETE("/domains/batch", dc.BatchDelete)

		// 定时任务
		tc := &controllers.TaskController{}
		apiAuth.GET("/tasks", tc.List)
		apiAuth.POST("/tasks", tc.Create)
		apiAuth.PUT("/tasks/:id", tc.Update)
		apiAuth.DELETE("/tasks/:id", tc.Delete)
		apiAuth.DELETE("/tasks/batch", tc.BatchDelete)
		apiAuth.POST("/tasks/:id/start", tc.Start)
		apiAuth.POST("/tasks/:id/pause", tc.Pause)
		apiAuth.POST("/tasks/:id/stop", tc.Stop)
		apiAuth.POST("/tasks/:id/run", tc.RunNow)

		// 事件提醒
		apiAuth.GET("/event-reminders", erc.List)
		apiAuth.GET("/event-reminders/stats", erc.Stats)
		apiAuth.GET("/event-reminders/export", erc.Export)
		apiAuth.POST("/event-reminders", erc.Create)
		apiAuth.POST("/event-reminders/tg-test", erc.TestTG)
		apiAuth.PUT("/event-reminders/batch", erc.BatchUpdate)
		apiAuth.DELETE("/event-reminders/batch", erc.BatchDelete)
		apiAuth.PUT("/event-reminders/:id", erc.Update)
		apiAuth.POST("/event-reminders/:id/handle", erc.Handle)
		apiAuth.DELETE("/event-reminders/:id", erc.Delete)

		// 定时检测结果
		crc := &controllers.CheckResultController{}
		apiAuth.GET("/check-results", crc.List)
		apiAuth.GET("/check-results/stats", crc.Stats)
		apiAuth.GET("/check-results/export", crc.Export)
		apiAuth.DELETE("/check-results/batch", crc.BatchDelete)
		apiAuth.DELETE("/check-results", crc.Clear)

		// 请求日志
		lc := &controllers.LogController{}
		apiAuth.GET("/logs", lc.List)
		apiAuth.GET("/logs/stats", lc.Stats)
		apiAuth.DELETE("/logs", lc.Clear)

		// Redis 管理
		rc := &controllers.RedisController{}
		apiAuth.GET("/redis/info", rc.Info)
		apiAuth.GET("/redis/keys", rc.Keys)
		apiAuth.GET("/redis/:key", rc.Get)
		apiAuth.POST("/redis", rc.Set)
		apiAuth.PUT("/redis/:key", rc.Update)
		apiAuth.DELETE("/redis/:key", rc.Delete)
		apiAuth.POST("/redis/batch", rc.MSet)
		apiAuth.POST("/redis/mget", rc.MGet)
		apiAuth.PUT("/redis/batch", rc.BatchUpdate)
		apiAuth.DELETE("/redis/batch", rc.BatchDelete)
		apiAuth.POST("/redis/:key/expire", rc.Expire)
		apiAuth.POST("/redis/flush", rc.FlushDB)
	}
}

// useDiskAssets 是否从磁盘读取模板/静态资源（开发模式）。
// 需要同时满足：ASSETS_FROM_DISK=1 且当前目录确实存在 templates/。
func useDiskAssets() bool {
	if os.Getenv("ASSETS_FROM_DISK") != "1" {
		return false
	}
	info, err := os.Stat("./templates")
	return err == nil && info.IsDir()
}

func getUsername(c *gin.Context) string {
	if v, ok := c.Get("username"); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return "admin"
}
