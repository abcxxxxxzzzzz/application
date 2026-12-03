# Enterprise Admin Panel

企业级高性能后台管理系统 — 前后端不分离架构，方便二次开发的模板项目。

## 技术栈

| 层 | 技术 |
|---|---|
| 后端 | Go + Gin + GORM |
| 数据库 | MySQL 5.7+ / 8.0+ |
| 缓存 | Redis 6+ |
| 前端 | Tailwind CSS + JavaScript (Gin 模板渲染) |
| 鉴权 | JWT + Cookie + MFA(TOTP) |
| 定时任务 | robfig/cron/v3（6位秒级表达式） |
| 密码加密 | bcrypt |
| MFA | pquerna/otp (Google Authenticator 兼容) |

## 功能清单

### 列表通用能力（组 / 域名 / 任务 / 检测结果 / 事件提醒 / 日志）

- **表头排序**：点击列标题切换升序 / 降序，当前排序列高亮并显示 `▲ / ▼`；再次点击同一列反向
- **每页条数可选**：分页条内置 `10 / 20 / 50 / 100 / 200` 下拉，切换后自动回到第 1 页
- **后端安全**：前端只传 `sort_by`（列名）+ `sort_dir`（asc/desc），各 DAO 用 `db.SortColumns`
  白名单翻译成真实列名，非法值回退默认排序 —— **前端无法注入 ORDER BY**
- 排序与筛选、分页可叠加；导出沿用筛选条件

### 认证系统
- 账户密码登录（bcrypt 加密）
- **MFA 二次认证（TOTP）** — 数据库字段 `mfa_enabled` 控制开关
- JWT 令牌 + Cookie 双重保障、登录防暴力破解（Redis 计数）
- **修改密码**（`/account` 页面）：必须先输入当前密码校验通过，再两次输入一致的新密码；
  新密码至少 8 位、不得超过 72 字节、不得与旧密码相同
- **侧边栏可收缩 / 展开**：右上角按钮切换，折叠后只显示图标（悬停显示菜单名），
  状态存 `localStorage`，全站页面保持一致

### 账户设置（修改密码）
入口：侧边栏底部「钥匙」图标，或直接访问 `/account`。

| 字段 | 校验 |
|---|---|
| 当前密码 | 必填，bcrypt 与数据库哈希比对，错误则拒绝 |
| 新密码 | 必填，≥8 位、≤72 字节、不能与当前密码相同 |
| 确认新密码 | 必填，必须与新密码完全一致 |

前端与后端做双重校验；修改成功后当前登录状态保持有效，下次登录使用新密码。
若忘记密码，可在服务器上直接更新 `admins.password`（bcrypt 哈希）后重新登录。

### 组管理（DB CRUD）
- **探测路径（path）**：HTTP/HTTPS 检测会请求 `协议://域名:端口 + 路径`，默认 `/`。
  可以直接粘贴完整 URL（`https://a.com:8443/api/health?x=1`），系统自动拆出
  **域名 / 端口 / 协议 / 路径**分别入库；路径大小写敏感、忽略查询串与锚点。
  老库里路径误写在 `domain` 字段的记录，启动时自动拆分到 `path` 列（幂等）。
- 增删改查 + 批量创建 / 批量更新 / 批量删除 / 导出 CSV & JSON
- **Telegram Bot 绑定**：每组可配置 `Chat ID` + `Bot Token` + `异常通知开关`，
  检测结果异常（`fail` / `error`）时按「域名所属组」推送企业化消息（详见下方「Telegram 异常告警」）
- Bot Token 明文 `json:"-"`，接口只返回脱敏值（如 `123456****wxyz`）；编辑时留空 = 保持原值，
  勾选「清除已保存的 Token」才清空；**批量修改禁止改 Token**（字段白名单）
- 组表单提供「发送测试消息」按钮，保存后可立即验证 Bot 配置是否可用

### 域名管理（检测目标：域名 或 IP）
- **检测目标全局唯一**：`domains.domain` 建唯一索引 `uk_domain`，入库前统一
  **去除首尾空格（含全角空格）并转小写**；单条新增/编辑会做唯一性校验并提示「该检测目标已存在」，
  批量添加自动跳过「列表内重复」与「已存在」的目标并在结果中列出
- 增删改查 + 批量创建 / 批量更新 / 批量删除 / 导出 CSV & JSON
- **批量添加域名**（弹出模态框，支持换行/逗号/空格分隔、完整 URL（含端口与路径）、`host:端口`、`#` 注释）
- **批量搜索域名**（弹出模态框，支持模糊匹配、未命中清单、应用到列表筛选）
- **批量修改分组**（弹出模态框）
- **批量修改检测开关**（状态检测 / SSL / WHOIS / ICP / GOOGLE，三态「不修改/启用/关闭」）
- **组合筛选（全部下拉框）**：11 个下拉条件 + 关键字 + 分组，可任意叠加；**列表与导出共用同一套筛选参数**
- 表格采用「**启用状态 | 检测结果**」合并单元格展示
- **不展示**域名 / IP 类型标记；**无**记录级「启用状态」列与「最后检查」列
- 侧边栏菜单按当前页面高亮；全站下拉框统一深色科技感样式

#### 域名组合筛选（下拉框）

| 分组 | 筛选项 | 可选值 |
|---|---|---|
| 开关 | 状态检测 / SSL / WHOIS / ICP / GOOGLE 是否开启 | 全部 / 启用(1) / 关闭(0) |
| 结果 | 状态检测结果 | 全部 / 正常(1) / 异常(0) / 未检测(-1) |
| 结果 | ICP 结果 | 全部 / 已备案(1) / 未备案(0) / 未检测(-1) |
| 结果 | GOOGLE 爆红结果 | 全部 / 安全(1) / 爆红(0) / 未检测(-1) |
| 范围 | SSL 证书倒计时 / WHOIS 到期天数 | 未检测 / 已过期 / ≤7 天(临期) / 8~30 天 / 30 天以上 |
| 类型 | 状态检测类型 | 全部 / TCP / HTTP / HTTPS |

> 天数范围为**预先定义的枚举**（`unknown` / `expired` / `le7` / `d30` / `gt30`），不是手填数字；
> 实现见 `dao/db/group_domain.go → domainConditions()`：下拉值按**白名单**翻译成参数化 SQL，
> 非法值直接忽略（不拼进 SQL），分页与导出复用同一组 `domainScopes()`。

### 检测项模型（domains 表）

| 检测项 | 开关字段 | 默认值 | 最新结果字段 | 实现状态 |
|---|---|---|---|---|
| 状态检测 TCP | `check_enabled` + `protocol='tcp'` | 启用 | `check_status` / `http_response_ms` | **已实现**：`net.DialTimeout` 探测端口 |
| 状态检测 HTTP(S) | `check_enabled` + `protocol='http'/'https'` | 启用 | `check_status` / `http_status_code` / `http_response_ms` | **已实现**：GET 请求，`200~399` 正常 |
| SSL 证书 | `ssl_enabled` | 启用 | `ssl_not_before` / `ssl_not_after` / `ssl_days_left` | **已实现**：TLS 握手读取证书倒计天数 |
| WHOIS 到期 | `whois_enabled` | 启用 | `whois_days_left` / `domain_expire_at` | 占位（结果 `pending`），待二开 |
| ICP 备案 | `icp_enabled` | 关闭 | `icp_filed` / `icp_number` | 占位（结果 `pending`），待二开 |
| GOOGLE 爆红 | `google_enabled` | 关闭 | `google_safe` | 占位（结果 `pending`），待二开 |

其它字段：`domain`(域名或IP)、`target_kind`(domain/ip，自动识别，**仅用于业务筛选、页面不展示**)、`protocol`、`port`、`remark`。

> **没有记录级 `status` 启用状态，也没有 `last_check_at` 字段。**
> 定时任务**完全按各检测项的 `xxx_enabled` 开关筛选目标**：关掉某项，对应任务就不再检测它。
> 开关默认值统一在 `controllers/domain.go` 的 `applyDefaults()` 中设置，改一处即可全局调整。

### 定时检测结果（check_results 表）

每个检测任务每次执行，会为「对应开关已开启」的每个目标写一条记录，可筛选查询：

| 字段 | 说明 |
|---|---|
| `task_id` / `task_type` | 来源任务、`tcp_check`/`http_check`/`ssl_check`/`whois_check`/`icp_check`/`google_check` |
| `domain_id` / `target` / `group_name` | 目标记录 ID、域名或 IP、所属组（冗余便于历史查询） |
| `result` | `pending`=占位待检测 / `success`=正常 / `fail`=异常 / `error`=检测出错 |
| `status_code` / `days_left` / `message` | HTTP 状态码、证书或域名剩余天数、结果说明 |
| `whois_days_left` / `domain_expire_at` | **WHOIS 专属**：域名到期倒计天数、过期时间 |
| `icp_filed` / `icp_number` | **ICP 专属**：是否备案（-1 未知 / 0 未备案 / 1 已备案）、备案号 |
| `google_safe` | **GOOGLE 专属**：-1 未知 / 0 爆红 / 1 安全 |
| `created_at` | 检测时间 |

「检测结果」页支持按**任务类型 / 检测目标 / 结果 / 开始日期 / 结束日期**筛选查询、概览统计、导出 CSV & JSON、批量删除、清空；
表格与导出均已补齐 **WHOIS天数 / 域名到期日 / ICP结果 / 备案号 / GOOGLE结果** 五列（占位阶段显示「未检测」）。

`tcp_check` / `http_check` / `ssl_check` 每轮写入真实的 `success`（正常）、`fail`（异常）、`error`（检测出错），
并带上 HTTP 状态码、证书剩余天数与结果说明；`whois_check` / `icp_check` / `google_check` 写入 `pending`。
每次执行同时把最新值回写 `domains` 表对应结果字段，`domains` 表只存最新值、历史全在本表。

### 定时任务（8 个内置任务）
- 创建 / 编辑 / 删除 / 启动 / 暂停 / 停止 / 立即执行
- Cron 表达式：**秒 分 时 日 月 周**（6位，兼容旧5位）
- 执行结果记录、服务重启自动恢复运行中的任务
- 启动时**幂等播种** 8 个内置任务（默认 `stopped`，到后台手动启动）
- **不绑定目标 ID**：每次执行自动扫描 `domains` 表，按「任务类型 + 检测开关」取出全部已开启目标；
  在域名管理里关掉某个开关，下一次任务起该目标就不再被检测，无需改任务配置
- 执行链路：自动取目标 → 并发检测 → 结果落 `check_results` → 最新值回写 `domains` → 写 `logs/<type>.log`

| 任务类型 | 周期 | Cron | 自动筛选的目标 | 实现状态 |
|---|---|---|---|---|
| `tcp_check` | 每 15 秒 | `*/15 * * * * *` | `check_enabled=1 AND protocol='tcp'` | **真实检测** |
| `http_check` | 每 30 秒 | `*/30 * * * * *` | `check_enabled=1 AND protocol IN ('http','https')` | **真实检测** |
| `ssl_check` | 每 1 小时 | `0 0 * * * *` | `ssl_enabled=1` | **真实检测** |
| `whois_check` | 每天 03:00 | `0 0 3 * * *` | `whois_enabled=1 AND target_kind='domain'` | 占位 `pending` |
| `icp_check` | 每 1 小时 | `0 30 * * * *` | `icp_enabled=1` | 占位 `pending` |
| `google_check` | 每 10 分钟 | `0 */10 * * * *` | `google_enabled=1` | 占位 `pending` |
| `event_remind` | 每 1 小时 | `0 0 * * * *` | `event_reminders` 中 `status NOT IN ('done','disabled')`，每小时重算倒计时/备注/状态 | **真实逻辑** |
| `log_cleanup` | 每天 03:30 | `0 30 3 * * *` | 不需要目标，按时间清理日志（见下） | **真实逻辑** |

检测行为细节：
- **TCP**：`net.DialTimeout("tcp", host:port)`，连通 = `success`，拒绝/超时 = `fail`
- **HTTP(S)**：GET `scheme://host:port/`，**状态码 `200~399` = `success`**，其余 = `fail`；不跟随重定向（保留 3xx），
  不做证书校验（证书有效性由 SSL 任务负责）；记录状态码与耗时(ms)。协议为 `https` 而端口仍是默认 80 时自动改用 443
- **SSL**：TLS 握手读取 `PeerCertificates[0]`，记录生效/到期时间与剩余天数；已过期 = `fail`，剩余 ≤30 天在说明中提示续期；
  默认探测 443，域名记录显式设置了非 80 自定义端口时使用该端口
- 单次检测超时 `CHECK_TIMEOUT`（默认 5 秒），单任务并发数 `CHECK_CONCURRENCY`（默认 10），均在 `.env` 配置
- 日志目录 `TASK_LOG_DIR`（默认 `./logs`），行格式 `2026-11-10 23:02:25 | example.com`；
  详细结果（含说明、状态码、天数）请到「检测结果」页查看

> 15s / 30s 的高频任务会按目标数持续写入结果记录，目标较多时建议调大周期或调小 `LOG_RETENTION_DAYS`。

### 事件提醒（event_reminders 表 + event_remind 任务）

后台「事件提醒」页维护 **提醒事件 / 提醒时间 / 提醒倒计时天数 / 提醒备注 / 提醒状态**，
由 `event_remind` 定时任务每小时自动重算：

| 字段 | 说明 |
|---|---|
| `title` | 提醒事件（如「域名续费」「合同到期」） |
| `content` | 事件内容 / 备注 |
| `remind_at` | 提醒时间（下次提醒时刻） |
| `days_left` | **提醒倒计时天数**：`>0` 剩余 N 天，`0` 今天到期，`<0` 已超时 N 天 |
| `note` | **提醒备注**：时间还早 / 记得处理 / 加急处理 / 未处理 / 已处理 |
| `status` | **提醒状态**：`not_yet` 还未到 / `pending` 待处理 / `done` 已处理 / `unhandled` 未处理 / `disabled` 已停用 |
| `repeat_type` | `monthly` 每月重复 / `none` 不重复 |
| `last_reminded_at` / `remind_count` | 上次提醒时间（冷却去重）、本周期已提醒次数 |
| `last_handled_at` | 上次标记已处理时间 |

**自动判定规则**（`dao/db/event_reminder.go → EvaluateReminder`，纯函数、可单测）：

| 距提醒时间 | 倒计时天数 | 提醒备注 | 提醒状态 | TG 通知 |
|---|---|---|---|---|
| **> 3 天** | 4 及以上 | 时间还早 | 还未到 | 不推送 |
| **≤ 3 天** | 2 ~ 3 | 记得处理 | 待处理 | ✅ 推送 |
| **最后一天**（≤24h） | 1（或 0=今天） | 加急处理 | 待处理 | ✅ 推送 |
| **已超时** | 负数 | 未处理 | 未处理 | ✅ 每小时提醒 |

> 天数向上取整（不足一天按一天算）；超时取负值（不足一天按 -1 算）。
> **未处理期间会每小时继续提醒**（与待处理一致），直到手动改为「已处理」或「已停用」才停止。
> 去重按「自然小时」判定，任务正好整点执行时不会因为 3599 秒 < 3600 秒而被跳过。

**执行逻辑**（`services/event_reminder.go`）：

1. 每小时（`0 0 * * * *`）扫描所有**未结束**事件（排除 `done` / `disabled`）；
2. 逐个重算并回写 `days_left` / `note` / `status`（状态有变化才写库）；
3. 待处理与未处理事件都会按 `interval_min`（默认 60 分钟）**每小时持续提醒**，直到改为已处理/已停用；
   去重按自然小时判定，并带 5 分钟防抖，避免连点「立即执行」重复刷屏；
4. 手动改为**已处理**：
   - `monthly` → `remind_at` 滚动到**下个月同一天**（月末钳制，如 `1-31 → 2-28`），
     按新时间重算天数/备注/状态，提醒次数清零，并**推送一条已处理确认**；
   - `none` → 状态置 `done`、备注「已处理」，不再提醒。
5. 若处理时间远晚于原计划，会连续滚动到**下一个未来周期**，不会处理后立刻又触发；且始终以原始「日」为准，不会发生日期漂移（`1-31 → 2-28 → 3-31`）。

**TG 凭据通过任务 JSON 参数传递**（不绑在事件上，所有事件共用）：

```json
{"tg_chat":"-1001234567890","tg_token":"123456:AAxxx","interval_min":60}
```

在「定时任务」页编辑「事件提醒（每小时）」任务即可填写；也兼容 `chat_id` / `token` 两个别名。
未配置时回退到全局环境变量 `TG_DEFAULT_CHAT_ID` / `TG_DEFAULT_TOKEN`。
事件提醒页右上角有「测试通知」按钮，直接用该任务参数发一条测试消息。

### 日志清理（log_cleanup）
每天 03:30 清理 `LOG_RETENTION_DAYS`（默认 **3**）天之前的：
1. `request_logs` 表（接口请求日志）
2. `check_results` 表（检测结果历史）
3. `logs/*.log` 中时间戳过期的旧行（保留无法解析的行，避免误删）

执行结果会写回任务的「执行结果」列，可随时在任务页点「执行」手动触发。
> 15s / 30s 的高频检测任务会持续产生结果记录，建议保持清理任务处于启动状态。

### Telegram 异常告警（按组绑定 Bot）

检测任务完成一轮后，`services/task.go → detectionTask()` 在结果落库成功后异步调用
`services.NotifyAnomalies()`，把本轮 `fail` / `error` 的目标挑出来，**按域名所属组聚合**推送：

- **组级绑定**：`groups.tg_chat_id` / `tg_token` / `tg_notify_enabled`，一个组可配一个独立 Bot；
  未绑定或关闭通知的组自动跳过，`success` / `pending` **不推送**
- **企业化消息**：`parse_mode=HTML`，含环境标识（`APP_ENV`）、任务类型、组名、异常总数、
  每个目标的结果/状态码/剩余天数/说明，以及检测时间与分批序号（单条最多 15 条，超出自动分批）
- **冷却去重**：同一「任务类型 + 目标 + 结果」在 `TG_ALERT_COOLDOWN_MIN`（默认 10）分钟内只推一次，
  避免 15s / 30s 高频任务刷屏；填 0 表示不去重
- **全局总闸**：`TG_ENABLED=0` 一键关闭所有推送（组级配置保留）
- **失败隔离**：通知在独立 goroutine 中执行，自带 `recover()`，发送失败只写日志，
  **绝不影响检测结果落库与域名最新值回写**
- **可测试**：组表单点「发送测试消息」→ `POST /api/groups/:id/tg-test`

全部实现在 `services/notify.go`；国内无法直连时可用 `TG_API_BASE` 指向自建反向代理。

### 请求日志
- 自动记录所有 API 请求（方法/路径/状态码/IP/耗时/参数）
- 搜索 / 筛选 / 统计 / 清空

### Redis 管理
- CRUD / 批量设置(MSET) / 批量获取(MGET) / 批量更新 / 批量删除 / SCAN / 过期时间 / 服务信息

## 项目结构

```
enterprise-admin/
├── main.go                  # 入口（AutoMigrate 自动建表/加列、老数据迁移、8 个默认任务播种）
├── embed.go                 # go:embed 内嵌 templates/ 与 static/（单文件二进制关键）
├── Makefile                 # 一键构建：make build / linux / windows / darwin / all
├── Dockerfile               # 多阶段构建（从源码编译，推荐）
├── Dockerfile.prebuilt      # 直接用预编译二进制做镜像
├── docker-compose.yml       # MySQL + Redis + App 一键启动
├── .dockerignore
├── go.mod
├── schema.sql               # 建表脚本 + 8 个幂等默认任务（含旧库升级 ALTER 注释）
├── .env.example             # 全部环境变量（见下方「环境变量」）
│
├── config/config.go         # 配置层
├── models/models.go         # Admin/Group/Domain/CheckResult/EventReminder/Task/RequestLog
├── dao/
│   ├── db/
│   │   ├── conn.go          # GORM 连接
│   │   ├── generic.go       # 通用 CRUD + 批量 + 导出
│   │   ├── admin.go
│   │   ├── group_domain.go  # 组 & 域名（组合筛选/批量搜索/按任务取目标/TG 配置读取/迁移）
│   │   ├── check_result.go  # 检测结果（筛选/导出/统计/按时间清理）
│   │   ├── event_reminder.go# 事件提醒（到期查询/月度滚动/标记已处理）
│   │   ├── task_log.go      # 任务 & 请求日志 DAO
│   │   └── util.go
│   └── redis/
│       ├── conn.go
│       └── kv.go
├── services/
│   ├── jwt.go / mfa.go / session.go
│   ├── task.go              # 调度器 + 检测任务编排(落库/回写/触发告警) + 日志清理 + 默认任务播种
│   ├── checkers.go          # 检测执行器：TCP / HTTP(S) / SSL 真实实现 + WHOIS/ICP/GOOGLE 占位
│   ├── notify.go            # Telegram 异常告警（按组聚合/企业化 HTML/冷却去重/失败隔离）
│   ├── event_reminder.go    # 事件提醒任务（JSON 参数取 TG 凭据 / 到期推送 / 冷却）
│   └── tasklog.go           # 日志写入 & 旧行清理
├── middleware/middleware.go # 请求日志 + JWT + MFA
├── controllers/             # auth/group/domain/check_result/event_reminder/task/log/redis
├── routes/routes.go         # 全部路由注册
├── utils/                   # 统一响应 + 工具
├── templates/               # 页面（domains/groups/check_results/tasks/event_reminders/account/...）+ sidebar 组件
└── static/                  # css/admin.css + js/app.js
```

### 环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `APP_PORT` / `JWT_KEY` | 8080 / — | 应用端口、JWT 密钥 |
| `ADMIN_USER` / `ADMIN_PASS` | admin / admin123 | 首次启动（管理员表为空时）创建的默认管理员 |
| `DB_*` / `REDIS_*` | — | MySQL / Redis 连接 |
| `TASK_LOG_DIR` | `./logs` | 检测任务日志目录（每个任务类型一个 `.log`） |
| `LOG_RETENTION_DAYS` | 3 | `log_cleanup` 清理 N 天前的日志/结果 |
| `CHECK_TIMEOUT` | 5 | 单次 TCP/HTTP/SSL 检测超时（秒），范围 1~60 |
| `CHECK_CONCURRENCY` | 10 | 单任务内并发检测目标数，范围 1~100 |
| `APP_ENV` | `production` | 环境标识，仅用于 Telegram 告警消息展示 |
| `TG_ENABLED` | 1 | 全局告警总闸，`0` 关闭所有推送 |
| `TG_API_BASE` | `https://api.telegram.org` | Bot API 地址，可换自建反向代理 |
| `TG_ALERT_COOLDOWN_MIN` | 10 | 同一目标+任务类型+结果的告警冷却分钟数，`0`=不去重 |
| `TG_TIMEOUT_SEC` | 10 | 单次发送超时（秒） |
| `TG_DEFAULT_CHAT_ID` / `TG_DEFAULT_TOKEN` | 空 | **事件提醒**的全局默认 Bot（任务 JSON 参数未配置时回退） |
| `EVENT_REMIND_INTERVAL_MIN` | 60 | 事件提醒默认冷却分钟数（任务参数 `interval_min` 优先） |

## 快速开始

```bash
# 1. 建库建表（含 8 个默认任务）
mysql -u root -p < schema.sql

# 2. 配置
cp .env.example .env

# 3. 启动
go mod tidy
go run main.go
```

浏览器打开 `http://localhost:8080`，默认账号 `admin` / `admin123`。

> 默认管理员**只会在管理员表为空时创建一次**（用 `ADMIN_USER` / `ADMIN_PASS`）。
> 之后修改 `.env` 里的 `ADMIN_PASS` **不会**改变已有账号的密码。

### 忘记密码 / 重置密码

程序内置了重置命令（bcrypt 由程序生成，不需要手工算哈希）：

```bash
# 把 admin 的密码重置为 NewPass@123
./enterprise-admin -reset-pass 'NewPass@123'

# 指定其他用户名
./enterprise-admin -reset-pass 'NewPass@123' -reset-user someuser

# 查看版本
./enterprise-admin -version
```

重置成功后程序直接退出，重新启动即可用新密码登录。

> 历史版本 `schema.sql` 里曾内置一个**密码未知**的占位管理员（bcrypt 哈希写死），
> 会导致「文档说 admin123 却提示用户名或密码错误」。当前版本已移除该 INSERT；
> 旧库若仍存在这条占位记录（哈希 `$2a$10$N9qo8uLOickgx2ZMRZoMye...`），
> 程序启动时会自动重置为 `ADMIN_PASS` 并在日志打印一条 `[WARN]`。

## 单文件二进制打包

模板（`templates/*.html`）与静态资源（`static/`）已通过 `go:embed` **内嵌进二进制**
（见 `embed.go`），编译产物是**一个可执行文件**，部署时不需要再带模板和静态目录。

```bash
# 当前平台
make build            # → bin/enterprise-admin

# 指定平台（在任意系统上都能交叉编译，无需目标机器）
make linux            # → bin/enterprise-admin-linux-amd64 / -arm64
make windows          # → bin/enterprise-admin-windows-amd64.exe
make darwin           # → bin/enterprise-admin-darwin-arm64 / -amd64
make all              # 全平台

# 不想用 make，等价命令：
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags "-s -w -X main.version=v1.0.0" -o enterprise-admin .
```

构建参数说明：

| 参数 | 作用 |
|---|---|
| `CGO_ENABLED=0` | 产出**完全静态**的二进制，不依赖 glibc，任何 Linux 发行版都能跑 |
| `-trimpath` | 去掉本机路径，便于复现构建 |
| `-s -w` | 去掉符号表与调试信息，体积从 ~20M 降到 ~14M |
| `-X main.version=...` | 注入版本号，启动日志会打印 |

### 服务器部署（只需 2 个文件）

```bash
# 1. 上传二进制
scp enterprise-admin-linux-amd64 root@server:/opt/enterprise-admin/enterprise-admin

# 2. 加执行权限（Windows 拷过去会丢 x 位）
chmod +x /opt/enterprise-admin/enterprise-admin

# 3. 准备配置（.env 与二进制同目录，启动时自动加载）
cd /opt/enterprise-admin
vi .env

# 4. 启动
./enterprise-admin
```

> `.env` 已支持自动加载（无第三方依赖）：KEY=VALUE、`#` 注释、成对引号都能解析；
> **已存在的环境变量优先级更高**，所以 systemd `EnvironmentFile=` / docker `-e` 依然生效。
> 运行时只会额外生成 `logs/` 目录（可用 `TASK_LOG_DIR` 改路径），其余全部在二进制内。

### systemd 示例

```ini
[Unit]
Description=Enterprise Admin
After=network.target mysql.service redis.service

[Service]
Type=simple
WorkingDirectory=/opt/enterprise-admin
ExecStart=/opt/enterprise-admin/enterprise-admin
Restart=always
RestartSec=5
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
```

### 开发模式

改模板不想每次重新编译时，设置 `ASSETS_FROM_DISK=1` 让程序优先读磁盘：

```bash
make dev        # 等价于 ASSETS_FROM_DISK=1 go run .
```

此时会读取当前目录的 `templates/` 与 `static/`；生产环境不设置该变量即使用内嵌资源。
启动日志会显示当前资源来源（`Assets: 内嵌（单文件）` / `磁盘目录（开发模式）`）。

## Docker Compose 部署

`docker-compose.yml` 会一并拉起 **MySQL 8 + Redis 7 + 应用**，首次启动自动导入 `schema.sql`。

```bash
cd enterprise-admin

# 1) 可选：准备变量（不建也能跑，全部走默认值）
cp .env.example .env
vi .env          # 至少改 JWT_KEY；DB_* 不用管，compose 里有独立变量

# 2) 构建并启动
docker compose up -d --build

# 3) 看状态与日志
docker compose ps
docker compose logs -f app
```

浏览器打开 `http://服务器IP:8080`，默认账号 `admin` / `admin123`。

### 服务与端口

| 服务 | 镜像 | 说明 |
|---|---|---|
| `mysql` | `mysql:8.0` | 数据存 `mysql-data` 卷；首次启动执行 `schema.sql` |
| `redis` | `redis:7-alpine` | 开启 AOF，数据存 `redis-data` 卷 |
| `app` | 本地构建 | 端口 `${APP_PORT:-8080}`，日志存 `app-logs` 卷 |

`app` 会等 `mysql` / `redis` 健康检查通过后再启动（`depends_on: condition: service_healthy`），
避免「数据库还没起来应用就崩」的经典问题。

### 常用命令

```bash
docker compose ps                      # 查看状态（app 应为 healthy）
docker compose logs -f app             # 应用日志
docker compose exec app ls /app/logs   # 查看检测任务日志文件
docker compose restart app             # 只重启应用
docker compose down                    # 停止（保留数据卷）
docker compose down -v                 # 停止并删除数据（清库重来）
docker compose up -d --build           # 改代码后重建
```

### 容器内重置管理员密码

```bash
docker compose exec app /app/enterprise-admin -reset-pass 'admin123'
docker compose restart app
```

### 数据库连接信息

| 项 | 值 |
|---|---|
| 宿主机 | `127.0.0.1:3306`（如需外部访问，给 mysql 服务加 `ports: ["3306:3306"]`） |
| 容器内 | `mysql:3306` |
| 库名 | `${MYSQL_APP_DB:-enterprise_admin}` |
| 应用账号 | `${MYSQL_APP_USER:-ea}` / `${MYSQL_APP_PASSWORD:-ea123456}` |
| root 密码 | `${MYSQL_ROOT_PASSWORD:-root123456}` |

> 这三个 `MYSQL_APP_*` 变量是**独立**的，刻意不复用 `.env` 里的 `DB_USER=root`
> —— MySQL 镜像不允许 `MYSQL_USER=root`，复用会直接启动失败。
> 库名在 `schema.sql` 里写死为 `enterprise_admin`，要改库名需同时改 `schema.sql`。

### 用预编译二进制构建（不装 Go，更快）

```bash
# 把二进制放到 compose 同目录
cp ../enterprise-admin-linux-amd64 ./enterprise-admin-linux-amd64

# 然后把 docker-compose.yml 里 app.build 的 dockerfile 改成 Dockerfile.prebuilt
docker compose up -d --build
```

`Dockerfile.prebuilt` 只是把二进制塞进 `alpine` 并装好 CA 证书与时区数据，
构建只需几秒。注意二进制架构必须与服务器一致（x86_64 用 `amd64`）。

### 镜像说明

- 运行阶段基于 `alpine:3.20`，安装 `ca-certificates`（Telegram / SSL 检测要出站 HTTPS）
  与 `tzdata`（`TZ=Asia/Shanghai` 生效，事件提醒倒计时依赖本地时区）
- 以非 root 用户 `app` 运行，只对 `/app/logs` 有写权限
- 模板与静态资源已在二进制内（`go:embed`），镜像里没有 `templates/`、`static/` 目录
- 内置 `HEALTHCHECK` 探测 `/login`

### 从旧版本升级

**无需手工执行 ALTER 加列**：启动时 `AutoMigrate` 自动创建 `check_results` / `event_reminders` 表并补齐新列
（`groups.tg_chat_id` / `tg_token` / `tg_notify_enabled`，`check_results.whois_days_left` /
`domain_expire_at` / `icp_filed` / `icp_number` / `google_safe`，`tasks.params`，
`event_reminders.days_left` / `note`）；
`db.EnsureDomainDefaults()` 把旧记录（`target_kind` 为空的行）补齐为「状态/SSL/WHOIS 启用、ICP/GOOGLE 关闭」并识别 IP 类型；
`services.SeedDefaultTasks()` 幂等创建 8 个默认任务（已有同类型任务则跳过，因此会补上新的 `event_remind` / `log_cleanup`）。

> **检测目标唯一索引不会由 AutoMigrate 自动添加**（旧库若已有重复数据，加索引会失败并阻止启动）。
> 需要数据库层强约束时，先清理重复行再加索引：
>
> ```sql
> DELETE d1 FROM domains d1 JOIN domains d2
>   ON d1.domain = d2.domain AND d1.id > d2.id;
> ALTER TABLE domains ADD UNIQUE KEY uk_domain (domain(191));
> ```
>
> 不执行也不影响使用：应用层已在新增/编辑/批量添加时做了唯一性校验。
>
> 如果是**纯手工执行 `schema.sql` 建表**的旧库，`schema.sql` 末尾也附了等价的可选 `ALTER` 语句。
> Telegram 告警默认开启但未绑定 Bot 的组会自动跳过，升级后不开箱也完全不影响原有功能。

**GORM AutoMigrate 不会删除旧列**。若旧库已有 `domains.status` / `domains.last_check_at` / `tasks.target_id`，
它们已不再被代码使用（任务不再绑定目标 ID），可选地手工清理（只执行一次）：

```sql
ALTER TABLE domains DROP COLUMN status;
ALTER TABLE domains DROP COLUMN last_check_at;
ALTER TABLE tasks DROP COLUMN target_id;
```

不删也不影响运行：旧 `target_id` 列有默认值 0，代码读写任务时都不涉及它。
默认任务创建后是「已停止」，请在「定时任务」页按需点击「启动」。

## MFA 开启方式

1. 登录后调用 `POST /api/mfa/setup` — 返回 TOTP secret 和 otpauth URL
2. 用 Google Authenticator 扫描二维码
3. 调用 `POST /api/mfa/enable` 验证验证码后开启
4. 数据库 `admins.mfa_enabled` 设为 1

## 二开指南

### 补充 WHOIS / ICP / GOOGLE 检测（最重要的扩展点）

TCP / HTTP(S) / SSL 已在 `services/checkers.go` 中真实实现，可直接作为参考模板。
剩余三类的**函数骨架已经写好并登记完毕**，当前统一由 `placeholderOutcome()` 返回 `pending`：

```go
func checkWHOIS(d models.Domain, timeout time.Duration) CheckOutcome  // whois_check
func checkICP(d models.Domain, timeout time.Duration) CheckOutcome    // icp_check
func checkGoogle(d models.Domain, timeout time.Duration) CheckOutcome // google_check
```

二开时**只需替换这三个函数的函数体**，改成真实查询即可；
`checkerFor()` 中的登记、调度、并发、日志、`check_results` 落库、`domains` 最新值回写、异常告警
**全部不用改**（统一由 `services/task.go → detectionTask()` 处理，
目标由 `DomainDAO.FindTargetRowsForTask(taskType)` 按各检测开关自动筛选）。

> 占位函数的 `Fields` 为空，因此不会回写 `domains` 表、不会覆盖真实值；
> 补上真实逻辑后把结果同时填进 `Fields` 与专属字段即可自动生效。

检测函数签名统一为纯函数，返回的 `CheckOutcome` 中：
- `Result` = `success` / `fail` / `error`
- `StatusCode` / `DaysLeft` / `Message` → 写入 `check_results` 历史记录
- `WhoisDaysLeft` / `DomainExpireAt` / `ICPFiled` / `ICPNumber` / `GoogleSafe` → 写入 `check_results` 专属列
- `Fields map[string]interface{}` → 回写 `domains` 表的最新值（不传则不回写）

| 类型 | 建议实现 | 回写字段 | 专属结果列 |
|---|---|---|---|
| `whois_check` | WHOIS / RDAP 查询 | `domain_expire_at` / `whois_days_left` | `whois_days_left` / `domain_expire_at` |
| `icp_check` | 工信部或第三方备案查询接口 | `icp_filed` / `icp_number` | `icp_filed` / `icp_number` |
| `google_check` | Google Safe Browsing API | `google_safe`（1安全 0爆红） | `google_safe` |

单个目标 panic 会被 `safeCheck()` 兜住并记为 `error`，不会影响整批任务。
> `domains` 表只存最新值，检测时间取 `check_results.created_at`，因此不需要 `last_check_at`。

### 新增业务模块

1. `models/models.go` 添加结构体
2. `dao/db/xxx.go` 创建 DAO
3. `controllers/xxx.go` 创建控制器
4. `routes/routes.go` 注册路由
5. `templates/xxx.html` 创建页面 + `sidebar.html` 加导航

### 通用 DAO

```go
db.Create(&model)
db.FindByID(&model, id)
db.Update(&model, id, fields)
db.Delete(&model, id)
db.BatchCreate(&items)          // slice 逐条创建，兼容 gorm v1
db.BatchUpdate(&model, ids, fields)
db.BatchDelete(&model, ids)
db.Paginate(&list, model, query, scopes...)
db.DomainDAOInst.BatchSearch(keywords, fuzzy)
db.DomainDAOInst.FindTargetRowsForTask(taskType)
db.DomainDAOInst.UpdateCheckFields(id, fields)
db.CheckResultDAOInst.Paginate(query, filter)
db.CheckResultDAOInst.DeleteBefore(cutoff)
db.ExportCSV(rows, headers, fields)
db.ExportJSON(rows)
```

## API 总览

所有列表接口通用查询参数：`page`、`page_size`（≤200）、`keyword`、`sort_by`、`sort_dir`（asc/desc）。
`sort_by` 只能是该表白名单内的列名，非法值回退默认排序。

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | /api/login | 登录 |
| POST | /api/mfa/verify \| /setup \| /enable \| /disable | MFA |
| POST | /api/logout | 登出 |
| **GET** | **/account** | **账户设置页（修改密码）** |
| **POST** | **/api/account/password** | **修改密码（old_password + new_password + confirm_password）** |
| GET | /api/dashboard | 仪表盘数据 |
| GET/POST | /api/groups | 组列表(Token 脱敏)/创建 |
| POST/PUT/DELETE | /api/groups/batch | 批量创建/更新/删除（批量不允许改 Bot Token） |
| GET | /api/groups/export | 导出组（只导出脱敏 Token） |
| **POST** | **/api/groups/:id/tg-test** | **发送 Telegram 测试消息** |
| PUT/DELETE | /api/groups/:id | 更新/删除组（支持 tg_chat_id / tg_token / tg_notify_enabled / tg_clear_token） |
| GET/POST | /api/domains | 域名列表(**组合筛选**)/创建 |
| POST | /api/domains/batch | 通用批量创建(items) |
| **POST** | **/api/domains/batch-text** | **文本批量添加（模态框）** |
| **POST** | **/api/domains/batch-search** | **批量搜索（模态框）** |
| **PUT** | **/api/domains/batch-group** | **批量修改分组** |
| **PUT** | **/api/domains/batch-checks** | **批量修改 5 个检测开关** |
| PUT/DELETE | /api/domains/batch | 通用批量更新/删除 |
| GET | /api/domains/export | 导出域名（**沿用当前筛选条件**） |
| PUT/DELETE | /api/domains/:id | 更新/删除域名 |

**域名组合筛选参数**（`/api/domains`、`/api/domains/export` 通用，全部可叠加）：

```
keyword / group_id / targets
protocol=tcp|http|https
check_enabled / ssl_enabled / whois_enabled / icp_enabled / google_enabled = 0|1
check_status / icp_result / google_result = 0|1|-1
ssl_range / whois_range = unknown|expired|le7|d30|gt30
```

非法值直接忽略（白名单），不会拼进 SQL。
| GET/POST | /api/event-reminders | 事件提醒列表（keyword/status 筛选）/创建 |
| GET | /api/event-reminders/stats | 事件提醒概览（总数/还未到/待处理/未处理/已处理/已停用） |
| GET | /api/event-reminders/export | 导出事件提醒（沿用筛选） |
| **POST** | **/api/event-reminders/tg-test** | **用任务 JSON 参数发测试通知** |
| PUT/DELETE | /api/event-reminders/:id | 更新/删除（**status=done 时自动滚到下月**） |
| **POST** | **/api/event-reminders/:id/handle** | **一键标记已处理并滚动下次提醒** |
| PUT | /api/event-reminders/batch | 批量改状态（done 逐个滚动） |
| DELETE | /api/event-reminders/batch | 批量删除 |
| **GET** | **/api/check-results** | **检测结果列表（task_type/target/result/start/end 筛选）** |
| **GET** | **/api/check-results/stats** | **概览统计** |
| **GET** | **/api/check-results/export** | **导出检测结果（沿用筛选条件）** |
| **DELETE** | **/api/check-results/batch \| /api/check-results** | **批量删除 / 清空** |
| GET/POST | /api/tasks | 任务列表/创建（**支持 `params` JSON 参数**） |
| PUT/DELETE | /api/tasks/:id | 更新/删除任务（更新可改 `params`） |
| POST | /api/tasks/:id/start \| /pause \| /stop \| /run | 启动/暂停/停止/立即执行 |
| DELETE | /api/tasks/batch | 批量删除任务 |
| GET/DELETE | /api/logs | 日志列表/清空 |
| GET | /api/logs/stats | 日志统计 |
| GET | /api/redis/info \| /keys | Redis 信息/Key 扫描 |
| GET/POST/PUT/DELETE | /api/redis/:key | Redis CRUD |
| POST | /api/redis/batch \| /mget | 批量设置/获取 |
| PUT/DELETE | /api/redis/batch | 批量更新/删除 |
