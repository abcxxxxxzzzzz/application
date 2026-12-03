// Package config — 全局配置加载
// 通过环境变量或 .env 文件注入，所有默认值面向本地开发
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
)

// DBConfig MySQL 连接参数
type DBConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	Name     string
}

// RedisConfig Redis 连接参数
type RedisConfig struct {
	Host     string
	Port     int
	Password string
	DB       int
}

// AppConfig 应用主配置
type AppConfig struct {
	HTTPPort int
	JWTKey   string

	// TaskLogDir 检测任务日志目录（每个任务类型一个 .log 文件）
	TaskLogDir string
	// LogRetentionDays 日志保留天数：log_cleanup 任务清理 N 天前的
	// 请求日志、检测结果、任务日志文件旧行；<=0 时按 3 天处理
	LogRetentionDays int

	// CheckTimeout 单次 TCP/HTTP/SSL 检测超时（秒），默认 5；范围 1~60
	CheckTimeout int
	// CheckConcurrency 单个任务内并行检测的目标数，默认 10；范围 1~100
	CheckConcurrency int

	// ===== Telegram 异常告警（按域名所属组绑定 Bot） =====
	// TGEnabled 全局告警总开关，0=关闭所有通知（组级开关仍保留）
	TGEnabled bool
	// TGAPIBase Telegram Bot API 地址，可换成自建反向代理
	TGAPIBase string
	// TGAlertCooldownMin 同一目标+同一任务类型+同一结果的告警冷却分钟数，默认 10
	// 避免 15s / 30s 高频任务重复刷屏
	TGAlertCooldownMin int
	// TGTimeoutSec 单次发送超时（秒），默认 10
	TGTimeoutSec int
	// AppEnv 环境标识，仅用于告警消息展示
	AppEnv string

	// TGDefaultChatID / TGDefaultToken 全局默认 Bot（可选）。
	// 事件提醒优先使用「任务 JSON 参数」里的 tg_chat / tg_token，
	// 任务未配置时才回退到这里，方便所有任务共用同一个 Bot。
	TGDefaultChatID string
	TGDefaultToken  string

	// EventRemindIntervalMin 事件提醒的默认冷却分钟数（默认 60）。
	// 任务 JSON 参数里的 interval_min 优先级更高。
	EventRemindIntervalMin int

	DB    DBConfig
	Redis RedisConfig

	// 默认管理员（首次启动自动创建）
	AdminUser string
	AdminPass string
}

// Load 读取环境变量，返回 *AppConfig
//
// 单文件部署时可直接把 .env 放在二进制同级目录，启动时自动加载；
// 已存在的环境变量优先级更高（systemd EnvironmentFile / docker -e 等不会被覆盖）。
func Load() *AppConfig {
	loadDotEnvOnce.Do(loadDotEnv)

	return &AppConfig{
		HTTPPort:         getEnvInt("APP_PORT", 8080),
		JWTKey:           getEnv("JWT_KEY", "enterprise-admin-jwt-secret-2024"),
		TaskLogDir:       getEnv("TASK_LOG_DIR", "./logs"),
		LogRetentionDays: getEnvInt("LOG_RETENTION_DAYS", 3),
		CheckTimeout:     getEnvInt("CHECK_TIMEOUT", 5),
		CheckConcurrency: getEnvInt("CHECK_CONCURRENCY", 10),

		TGEnabled:          getEnv("TG_ENABLED", "1") != "0",
		TGAPIBase:          getEnv("TG_API_BASE", "https://api.telegram.org"),
		TGAlertCooldownMin: getEnvInt("TG_ALERT_COOLDOWN_MIN", 10),
		TGTimeoutSec:       getEnvInt("TG_TIMEOUT_SEC", 10),
		AppEnv:             getEnv("APP_ENV", "production"),

		TGDefaultChatID:        getEnv("TG_DEFAULT_CHAT_ID", ""),
		TGDefaultToken:         getEnv("TG_DEFAULT_TOKEN", ""),
		EventRemindIntervalMin: getEnvInt("EVENT_REMIND_INTERVAL_MIN", 60),

		DB: DBConfig{
			Host:     getEnv("DB_HOST", "127.0.0.1"),
			Port:     getEnvInt("DB_PORT", 3306),
			User:     getEnv("DB_USER", "root"),
			Password: getEnv("DB_PASS", "root"),
			Name:     getEnv("DB_NAME", "enterprise_admin"),
		},
		Redis: RedisConfig{
			Host:     getEnv("REDIS_HOST", "127.0.0.1"),
			Port:     getEnvInt("REDIS_PORT", 6379),
			Password: getEnv("REDIS_PASS", ""),
			DB:       getEnvInt("REDIS_DB", 0),
		},
		AdminUser: getEnv("ADMIN_USER", "admin"),
		AdminPass: getEnv("ADMIN_PASS", "admin123"),
	}
}

// DSN 返回 MySQL DSN 字符串
func (c *AppConfig) DSN() string {
	return fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?charset=utf8mb4&parseTime=True&loc=Local",
		c.DB.User, c.DB.Password, c.DB.Host, c.DB.Port, c.DB.Name)
}

// RedisAddr 返回 Redis 地址 host:port
func (c *AppConfig) RedisAddr() string {
	return fmt.Sprintf("%s:%d", c.Redis.Host, c.Redis.Port)
}

// ===== .env 加载（无第三方依赖） =====

var loadDotEnvOnce sync.Once

// loadDotEnv 解析当前工作目录下的 .env（KEY=VALUE，# 开头为注释）。
// 已存在的环境变量不会被覆盖，方便用 systemd / docker / shell export 临时覆盖配置。
// 文件不存在时静默跳过。
func loadDotEnv() {
	data, err := os.ReadFile(".env")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// 兼容 "export KEY=VALUE"
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		v = strings.TrimSpace(v)
		// 去掉成对引号
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); exists {
			continue
		}
		_ = os.Setenv(k, v)
	}
}

// ===== helpers =====

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}
