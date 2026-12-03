// Package models — 数据结构定义
// 所有 GORM 模型集中在此，方便二开时快速定位和扩展
package models

import "time"

// Admin 管理员
type Admin struct {
	ID         int        `json:"id" gorm:"primary_key"`
	Username   string     `json:"username" gorm:"size:64;unique_index;not null"`
	Password   string     `json:"-" gorm:"size:255;not null"`
	Email      string     `json:"email" gorm:"size:128"`
	MFAEnabled int        `json:"mfa_enabled" gorm:"default:0"` // 0=关闭 1=开启
	MFASecret  string     `json:"-" gorm:"size:64"`             // TOTP密钥(base32)
	LastLogin  *time.Time `json:"last_login"`
	Status     int        `json:"status" gorm:"default:1"` // 1=启用 0=禁用
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

func (Admin) TableName() string { return "admins" }

// Group 组
//
// Telegram 异常通知按组绑定：检测任务发现 fail / error 时，取目标所属组的
// TGChatID + TGToken 发送企业化告警消息。TGToken 用 json:"-" 保证明文永不下发到前端，
// 前端只看到由 DAO 填充的 TGTokenMask（脱敏展示）。
type Group struct {
	ID          int    `json:"id" gorm:"primary_key"`
	Name        string `json:"name" gorm:"size:128;not null"`
	Description string `json:"description" gorm:"type:text"`
	Status      int    `json:"status" gorm:"default:1"`
	SortOrder   int    `json:"sort_order" gorm:"default:0"`

	// Telegram Bot 绑定
	TGChatID        string `json:"tg_chat_id" gorm:"size:64"`          // 如 -1001234567890
	TGToken         string `json:"-" gorm:"size:255"`                  // 明文 Token，仅服务端使用
	TGNotifyEnabled int    `json:"tg_notify_enabled" gorm:"default:1"` // 1=该组启用异常通知

	TGTokenMask string `json:"tg_token_mask" gorm:"-"` // 脱敏展示，由 GroupDAO 填充

	Domains   []Domain  `json:"domains,omitempty" gorm:"foreignKey:GroupID"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (Group) TableName() string { return "groups" }

// Domain 检测目标（域名 或 IP）
//
// 设计约定（方便二开）：
//   - Domain 字段既可存域名也可存 IP，TargetKind 用于区分（domain / ip）
//     该字段仅用于「WHOIS 检测跳过 IP」等业务逻辑，页面不展示类型标记
//   - Protocol 即「状态检测类型」：tcp=端口探测，http/https=状态码探测(200~399正常)
//   - 没有记录级「启用/禁用」字段：定时任务完全按各检测项的 xxx_enabled 开关筛选目标
//   - 每个检测项都有独立的 xxx_enabled 开关，由后台批量/单个修改
//     默认值: check/ssl/whois = 1(启用), icp/google = 0(关闭)
//     注意：开关字段刻意不写 gorm default tag，避免 GORM 把显式传入的 0 当成零值覆盖，
//     默认值统一在 controllers/domain.go 的 applyDefaults 中处理
//   - domains 表只保存「最新结果」；每次任务执行的历史明细存 check_results 表
//   - 结果字段带 default:-1，表示「-1 = 未检测」
type Domain struct {
	ID      int `json:"id" gorm:"primary_key"`
	GroupID int `json:"group_id" gorm:"not null;index"`
	// Group 仅用于 JSON 输出，由 DAO 的 attachGroups 手动填充；gorm:"-" 避免关联保存副作用
	Group  *Group `json:"group,omitempty" gorm:"-"`
	Domain string `json:"domain" gorm:"size:255;not null"` // 域名 或 IP（不含路径，全局唯一）
	// Path 探测路径：HTTP(S) 检测会请求 scheme://host:port + Path，默认 "/"。
	// 支持用户直接粘贴 https://example.com/api/health 这类带路径的目标，入库时自动拆分。
	Path string `json:"path" gorm:"size:255;default:'/'"`
	// 不加 default tag：让老库 AutoMigrate 后该列为 NULL，作为 EnsureDomainDefaults 的迁移哨兵
	TargetKind string `json:"target_kind" gorm:"size:16"`             // domain / ip
	Protocol   string `json:"protocol" gorm:"size:10;default:'http'"` // tcp / http / https（状态检测类型）
	Port       int    `json:"port" gorm:"default:80"`                 // 检测端口
	Remark     string `json:"remark" gorm:"type:text"`

	// ===== 状态检测（TCP 端口可用性 / HTTP(S) 状态码） =====
	CheckEnabled int `json:"check_enabled"`                  // 状态检测开关，默认 1
	CheckStatus  int `json:"check_status" gorm:"default:-1"` // -1=未检测 0=异常 1=正常

	// ===== SSL 证书检测 =====
	SSLEnabled   int        `json:"ssl_enabled"` // 默认 1
	SSLNotBefore *time.Time `json:"ssl_not_before"`
	SSLNotAfter  *time.Time `json:"ssl_not_after"`
	SSLDaysLeft  int        `json:"ssl_days_left" gorm:"default:-1"` // 证书倒计天数

	// ===== WHOIS 到期检测 =====
	WhoisEnabled   int        `json:"whois_enabled"` // 默认 1
	DomainExpireAt *time.Time `json:"domain_expire_at"`
	WhoisDaysLeft  int        `json:"whois_days_left" gorm:"default:-1"` // 域名到期倒计天数

	// ===== ICP 备案检测 =====
	ICPEnabled int    `json:"icp_enabled"`                 // 默认 0
	ICPFiled   int    `json:"icp_filed" gorm:"default:-1"` // -1=未知 0=未备案 1=已备案
	ICPNumber  string `json:"icp_number" gorm:"size:64"`

	// ===== GOOGLE 爆红检测 =====
	GoogleEnabled int `json:"google_enabled"`                // 默认 0
	GoogleSafe    int `json:"google_safe" gorm:"default:-1"` // -1=未知 0=爆红 1=安全

	// ===== 通用检测结果（最新值） =====
	HTTPStatusCode int `json:"http_status_code" gorm:"default:0"` // HTTP(S) 状态码；TCP 检测时为 0
	HTTPResponseMs int `json:"http_response_ms" gorm:"default:0"` // 响应耗时(ms)

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (Domain) TableName() string { return "domains" }

// CheckResult 定时检测结果（每次任务执行、每个目标一条历史记录，支持筛选查询）
//
// Result 取值：
//
//	success — 正常（TCP 端口通 / HTTP 200~399 / 证书未过期）
//	fail    — 异常（端口不通 / 状态码非 2xx3xx / 证书已过期）
//	error   — 检测过程出错（网络错误、TLS 握手失败等，Message 记录原因）
//	pending — 占位（WHOIS / ICP / GOOGLE，真实逻辑待二开）
//
// 真实检测在 services/checkers.go；补充占位类型时只需新增 checkXxx 并在 checkerFor 登记，
// 落库与回写由 services/task.go 的 detectionTask 统一完成。
//
// 通用列（status_code / days_left / message）主要服务 TCP / HTTP(S) / SSL；
// WHOIS / ICP / GOOGLE 三项各有专属列，占位检测阶段写 -1 / 空值，二开补上真实逻辑后
// 由 CheckOutcome 的对应字段自动填充，无需改表。
// 历史数据由 log_cleanup 任务按 LOG_RETENTION_DAYS 定期清理。
type CheckResult struct {
	ID         int64  `json:"id" gorm:"primary_key"`
	TaskID     int    `json:"task_id" gorm:"index"`
	TaskType   string `json:"task_type" gorm:"size:32;not null;index"`
	DomainID   int    `json:"domain_id" gorm:"index"`
	Target     string `json:"target" gorm:"size:255;not null;index"`
	GroupName  string `json:"group_name" gorm:"size:128"`
	Result     string `json:"result" gorm:"size:16;not null;index"` // pending/success/fail/error
	StatusCode int    `json:"status_code" gorm:"default:0"`         // HTTP(S) 状态码
	DaysLeft   int    `json:"days_left" gorm:"default:-1"`          // 通用剩余天数（证书 / 域名）
	Message    string `json:"message" gorm:"type:text"`

	// ===== WHOIS / ICP / GOOGLE 专属结果列 =====
	WhoisDaysLeft  int        `json:"whois_days_left" gorm:"default:-1"` // 域名到期倒计天数 -1=未检测
	DomainExpireAt *time.Time `json:"domain_expire_at"`                  // 域名过期时间
	ICPFiled       int        `json:"icp_filed" gorm:"default:-1"`       // -1=未知 0=未备案 1=已备案
	ICPNumber      string     `json:"icp_number" gorm:"size:64"`         // 备案号
	GoogleSafe     int        `json:"google_safe" gorm:"default:-1"`     // -1=未知 0=爆红 1=安全

	CreatedAt time.Time `json:"created_at"`
}

func (CheckResult) TableName() string { return "check_results" }

// Task 定时任务
// TargetType: tcp_check / http_check / ssl_check / whois_check / icp_check / google_check /
//
//	log_cleanup / domain_stats / custom
//
// 不绑定目标 ID：检测类任务执行时自动扫描 domains 表，按「任务类型 + 对应检测开关」
// 筛出全部已开启的目标，逐个检测后把结果落到 check_results 表，并打印到 logs/<type>.log
// Params 任务级 JSON 参数（原样存字符串，由各任务类型自行解析）。
// 例：event_remind 任务可传
//
//	{"tg_chat":"-1001234567890","tg_token":"123456:AAxxx","interval_min":60}
//
// 这样 Telegram 凭据可以跟着任务走，无需依赖分组绑定。
type Task struct {
	ID         int        `json:"id" gorm:"primary_key"`
	Name       string     `json:"name" gorm:"size:128;not null"`
	CronSpec   string     `json:"cron_spec" gorm:"size:64;not null"` // 秒 分 时 日 月 周（6位）
	TargetType string     `json:"target_type" gorm:"size:32;not null"`
	Params     string     `json:"params" gorm:"type:text"` // JSON 字符串，可为空
	Status     string     `json:"status" gorm:"size:16;default:'stopped'"`
	LastRun    *time.Time `json:"last_run"`
	NextRun    *time.Time `json:"next_run"`
	Result     string     `json:"result" gorm:"type:text"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

func (Task) TableName() string { return "tasks" }

// EventReminder 事件提醒
//
// 与「事件提醒」定时任务（target_type=event_remind）配合：任务每小时执行一次，
// 扫描所有未结束的事件，按「距提醒时间的远近」自动重算倒计时天数 / 提醒备注 / 提醒状态：
//
//	距提醒 > 3 天   → 天数 >3，备注「时间还早」，状态 not_yet  还未到（不推送）
//	距提醒 ≤ 3 天   → 天数 2~3，备注「记得处理」，状态 pending  待处理（推送 TG）
//	最后一天        → 天数 1，  备注「加急处理」，状态 pending  待处理（推送 TG）
//	已超时          → 天数 <0， 备注「未处理」，  状态 unhandled 未处理（推送一次后停止提醒）
//
// 手动标记「已处理」时：monthly 事件自动把 remind_at 滚动到下个月同一天（月末钳制，
// 如 1-31 → 2-28），并重算天数/备注/状态；none 事件置为 done 并停止提醒。
//
// Status: not_yet 还未到 / pending 待处理 / done 已处理 / unhandled 未处理 / disabled 已停用
// RepeatType: monthly 每月重复 / none 不重复（标记已处理后不再提醒）
type EventReminder struct {
	ID       int       `json:"id" gorm:"primary_key"`
	Title    string    `json:"title" gorm:"size:255;not null"`  // 提醒事件
	Content  string    `json:"content" gorm:"type:text"`        // 事件详情
	RemindAt time.Time `json:"remind_at" gorm:"not null;index"` // 提醒时间（下次提醒）
	// DaysLeft 提醒倒计时天数：由定时任务每小时重算
	//   >0 距提醒还有 N 天；0 正好到期；<0 已超时 N 天
	DaysLeft int `json:"days_left" gorm:"default:0;index"`
	// Note 提醒备注：时间还早 / 记得处理 / 加急处理 / 未处理 / 已处理
	Note string `json:"note" gorm:"size:32"`
	// Status 提醒状态：not_yet 还未到 / pending 待处理 / done 已处理 /
	// unhandled 未处理（超时）/ disabled 已停用
	Status         string     `json:"status" gorm:"size:16;default:'not_yet';index"`
	RepeatType     string     `json:"repeat_type" gorm:"size:16;default:'monthly'"`
	LastRemindedAt *time.Time `json:"last_reminded_at"`              // 上次成功提醒时间（用于冷却去重）
	LastHandledAt  *time.Time `json:"last_handled_at"`               // 上次标记已处理时间
	RemindCount    int        `json:"remind_count" gorm:"default:0"` // 本周期已提醒次数
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func (EventReminder) TableName() string { return "event_reminders" }

// RequestLog 接口请求日志
type RequestLog struct {
	ID         int64     `json:"id" gorm:"primary_key"`
	Method     string    `json:"method" gorm:"size:10;not null"`
	Path       string    `json:"path" gorm:"size:512;not null"`
	StatusCode int       `json:"status_code"`
	IP         string    `json:"ip" gorm:"size:64"`
	UserAgent  string    `json:"user_agent" gorm:"size:512"`
	Duration   int       `json:"duration"`
	Params     string    `json:"params" gorm:"type:text"`
	CreatedAt  time.Time `json:"created_at"`
}

func (RequestLog) TableName() string { return "request_logs" }
