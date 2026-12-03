// Enterprise Admin Panel — 主入口
// 架构: Gin(模板渲染) + MySQL(GORM) + Redis + JWT + MFA(TOTP) + Cron定时任务
//
// 项目层次:
//
//	config/       — 配置加载
//	models/       — 数据模型定义
//	dao/db/       — MySQL DAO（通用CRUD + 业务DAO）
//	dao/redis/    — Redis DAO（通用KV + 批量操作）
//	services/     — 业务服务（JWT, MFA, 定时任务调度, 会话）
//	middleware/   — 中间件（请求日志, JWT鉴权, MFA验证）
//	controllers/  — 控制器（处理HTTP请求）
//	routes/       — 路由注册（含中间件注册）
//	utils/        — 工具函数
//	templates/    — HTML模板
//	static/       — 静态资源(CSS/JS)
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"

	"enterprise-admin/config"
	"enterprise-admin/controllers"
	"enterprise-admin/dao/db"
	"enterprise-admin/dao/redis"
	"enterprise-admin/models"
	"enterprise-admin/routes"
	"enterprise-admin/services"

	"github.com/gin-gonic/gin"
)

// version 编译期注入：go build -ldflags "-X main.version=v1.0.0"
var version = "dev"

// legacySeedHash 历史 schema.sql 里内置的占位管理员哈希。
// 该密码无法得知（bcrypt 不可逆），导致「文档写 admin123 却登录不上」。
// 启动时检测到这条记录会直接用 ADMIN_PASS 覆盖，避免用户被锁在门外。
const legacySeedHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

func main() {
	// 0. 命令行参数
	resetUser := flag.String("reset-user", "", "要重置密码的管理员用户名（默认取 ADMIN_USER）")
	resetPass := flag.String("reset-pass", "", "将该管理员密码重置为此值后退出（bcrypt 由程序生成）")
	showVersion := flag.Bool("version", false, "打印版本号后退出")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	// 1. 加载配置
	cfg := config.Load()

	// 2. 初始化 MySQL
	if err := db.Init(cfg.DSN()); err != nil {
		log.Fatalf("[FATAL] MySQL: %v", err)
	}
	defer db.Close()

	// 自动建表 / 自动加列（event_reminders 表、tasks.params 列、
	// check_results 的 WHOIS/ICP/GOOGLE 列、groups 的 TG 绑定列）
	if err := db.DB().AutoMigrate(
		&models.Admin{},
		&models.Group{},
		&models.Domain{},
		&models.CheckResult{},
		&models.EventReminder{},
		&models.Task{},
		&models.RequestLog{},
	).Error; err != nil {
		log.Fatalf("[FATAL] AutoMigrate: %v", err)
	}

	// 3. 初始化 Redis
	if err := redis.Init(cfg.RedisAddr(), cfg.Redis.Password, cfg.Redis.DB); err != nil {
		log.Printf("[WARN] Redis: %v (部分功能不可用)", err)
	}
	defer redis.Close()

	// 4. 老库升级：补齐检测开关默认值 + 识别 IP 类型（幂等）
	if n, err := db.EnsureDomainDefaults(); err != nil {
		log.Printf("[WARN] EnsureDomainDefaults: %v", err)
	} else if n > 0 {
		log.Printf("[INFO] Migrated %d domain(s) with default check switches", n)
	}

	// 4.1 老数据迁移：把误写在 domain 里的路径拆到 path 列（幂等）
	if n, conflicts, err := controllers.MigrateDomainPaths(); err != nil {
		log.Printf("[WARN] MigrateDomainPaths: %v", err)
	} else {
		if n > 0 {
			log.Printf("[INFO] 已把 %d 条目标里的路径拆分到 path 字段", n)
		}
		if conflicts > 0 {
			log.Printf("[WARN] 有 %d 条目标拆分后与已有域名重复，已跳过，请到「域名管理」手动处理", conflicts)
		}
	}

	// 5. 幂等播种 8 个内置定时任务（默认 stopped，到后台手动启动）
	if n, err := services.SeedDefaultTasks(); err != nil {
		log.Printf("[WARN] SeedDefaultTasks: %v", err)
	} else if n > 0 {
		log.Printf("[INFO] Seeded %d default task(s)", n)
	}

	// 5.5 密码重置模式：./enterprise-admin -reset-pass 新密码 [-reset-user admin]
	if *resetPass != "" {
		user := strings.TrimSpace(*resetUser)
		if user == "" {
			user = cfg.AdminUser
		}
		if err := resetAdminPassword(user, *resetPass); err != nil {
			log.Fatalf("[FATAL] 重置密码失败: %v", err)
		}
		log.Printf("[OK] 管理员 %s 的密码已重置，可直接用新密码登录", user)
		return
	}

	// 6. 初始化默认管理员（不存在则创建；历史占位哈希则自动修复）
	ensureDefaultAdmin(cfg)

	// 7. 恢复定时任务
	services.GetScheduler().RestoreAll()

	// 8. 创建 Gin 引擎并注册全局中间件
	gin.SetMode(gin.ReleaseMode)
	r := gin.Default()

	// 9. 初始化服务
	jwtSvc := services.NewJWTService(cfg.JWTKey)
	mfaSvc := services.NewMFAService("Enterprise Admin")

	// 10. 注册路由（含中间件注册；模板与静态资源来自 go:embed 内嵌，单文件部署）
	routes.Setup(r, jwtSvc, mfaSvc, templatesFS, staticFS)

	// 11. 启动
	assetMode := "内嵌（单文件）"
	if os.Getenv("ASSETS_FROM_DISK") == "1" {
		assetMode = "磁盘目录（开发模式）"
	}
	log.Printf("========================================")
	log.Printf("  Enterprise Admin Panel  %s", version)
	log.Printf("  HTTP:   http://localhost:%s", strconv.Itoa(cfg.HTTPPort))
	log.Printf("  Assets: %s", assetMode)
	log.Printf("  Admin:  %s（首次启动密码取 ADMIN_PASS，忘记可用 -reset-pass 重置）", cfg.AdminUser)
	log.Printf("========================================")
	if err := r.Run(":" + strconv.Itoa(cfg.HTTPPort)); err != nil {
		log.Fatalf("[FATAL] Server: %v", err)
	}
}

// ensureDefaultAdmin 保证有一个可用管理员：
//   - 管理员表为空 → 用 ADMIN_USER / ADMIN_PASS 创建；
//   - 已存在但密码是历史 schema.sql 的占位哈希（密码未知）→ 用 ADMIN_PASS 覆盖。
func ensureDefaultAdmin(cfg *config.AppConfig) {
	if !db.AdminDAOInst.AdminExists() {
		if err := db.AdminDAOInst.CreateAdmin(cfg.AdminUser, cfg.AdminPass, ""); err != nil {
			log.Fatalf("[FATAL] 创建默认管理员失败: %v", err)
		}
		log.Printf("[INFO] 已创建默认管理员: %s（密码取自 ADMIN_PASS）", cfg.AdminUser)
		return
	}

	admin, err := db.AdminDAOInst.FindByUsername(cfg.AdminUser)
	if err != nil {
		return
	}
	if admin.Password == legacySeedHash {
		if err := db.AdminDAOInst.UpdatePassword(admin.ID, cfg.AdminPass); err != nil {
			log.Printf("[WARN] 修复占位管理员密码失败: %v", err)
			return
		}
		log.Printf("[WARN] 检测到历史占位管理员 %s（原密码未知），已重置为 ADMIN_PASS 的值", cfg.AdminUser)
	}
}

// resetAdminPassword 重置指定管理员的密码（bcrypt 由程序生成）
func resetAdminPassword(username, newPass string) error {
	if strings.TrimSpace(username) == "" {
		return fmt.Errorf("用户名不能为空")
	}
	if n := len([]rune(newPass)); n < 6 {
		return fmt.Errorf("新密码至少 6 位")
	}
	admin, err := db.AdminDAOInst.FindByUsername(username)
	if err != nil {
		return fmt.Errorf("管理员 %q 不存在，请用 -reset-user 指定正确用户名", username)
	}
	return db.AdminDAOInst.UpdatePassword(admin.ID, newPass)
}
