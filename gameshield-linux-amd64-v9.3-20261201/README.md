# GameShield 游戏盾（多节点自管集群版 · v9 移动端 SDK / 多调度中心 / 纯 TCP 部署）

源站 IP 100% 隐藏 + **多节点自管集群** + 节点心跳 + 国家 ACL / IP 黑名单 / CC 策略全网下发 + **请求全链路日志（含回源连接耗时与首字节 TTFB）** + **APP 租户实时监控（最长近 7 天）** + **线路组独占（一个 APP 一条线路）** + **主用阿里云 GA 多端口汇聚到单个 SDK 节点** + **备用自购云服务器节点（仅主线路异常时切换）** + **按中国七大区调度** + **Telegram 全局异常通知（类型可选、后台可查）** + **SDK 支持 WebSocket / TCP 长连接** + **桌面/移动双端 SDK**。

## 文档导航

| 你是谁 | 看这份 |
|---|---|
| 部署与运维 | **[`OPS.md`](OPS.md)** —— 部署拓扑、日常巡检、监控告警、扩容升级、故障处理 |
| 完整部署细节 | [`DEPLOY.md`](DEPLOY.md) —— 逐步骤安装、验证、排障 FAQ |
| 桌面端接入（Java） | [`sdk/java/INTEGRATION.md`](sdk/java/INTEGRATION.md) —— sidecar 模式、后台与重连、WS 长连 |
| 移动端接入（Android/iOS） | [`sdk/mobile/INTEGRATION-MOBILE.md`](sdk/mobile/INTEGRATION-MOBILE.md) —— aar / xcframework |
| 做 SDK 交付包 | `./package-sdk.sh`（桌面）、`./package-mobile.sh`（移动） |

## 线路模型（v6 核心）

每个 APP 租户独占一条线路组，组内由三部分组成：

```
                     ┌──────────────── 主用 ────────────────┐
玩家 ──> 调度API ──> │ 阿里云 GA 入口（多端口 → 同一 SDK 节点）│ ──> SDK 节点 A（大区主节点）
         (按大区)    └───────────────────────────────────────┘
                     ┌──────────────── 兜底 ────────────────┐
                     │ 默认节点（该大区无节点时使用）          │
                     └───────────────────────────────────────┘
                     ┌──────────────── 备用 ────────────────┐
                     │ 自购云服务器 SDK 节点（主线路全挂才切） │
                     └───────────────────────────────────────┘
```

调度决策顺序（来源 IP → 城市 → 省份 → 大区）：

| 优先级 | 命中条件 | 角色 |
|---|---|---|
| 1 | 该大区的 GA 入口，且回源节点心跳正常 | `ga` |
| 2 | 该大区主节点（GA 故障时同节点直连） | `primary` |
| 3 | 该大区默认节点 | `default` |
| 4 | 组内默认节点（该大区无任何节点） | `default` |
| 5 | 组内主节点（任意大区） | `primary` |
| 6 | 备用节点（**仅当前 1~5 全部不可用**） | `backup`，`fallback=true` |
| 7 | 全集群健康节点（最后兜底） | `primary` |

大区归属：华北（京津冀晋蒙）、东北（辽吉黑）、华东（沪苏浙皖闽赣鲁）、华中（豫鄂湘）、华南（粤桂琼）、西南（渝川黔滇藏）、西北（陕甘青宁新）、港澳台、海外。

## 架构

```
玩家 SDK ── 调度API(Ed25519签名) ──> 控制中心 console (:8080)
   │                                   │  ① 路由/密钥/策略包下发 (10s)
   │  ② 主用: 阿里云 GA 多端口          │  ② 心跳(5s)/统计(30s)/链路日志(5s)/违规上报
   │      → 汇聚到 SDK 节点 A           │
   │  ③ 备用: 自购云服务器节点 B        │
   ▼                                   ▼
SDK 节点集群 (任意云/IDC, edge-gateway TCP/UDP 端口自定义)
   │  首包HMAC鉴权 → Nonce防重放 → 国家ACL → IP黑名单 → CC限流
   │  → smux多路复用 / KCP+AES+FEC → 回源(PP v1/v2 / TOA / none)
   ▼
客户游戏源站 (防火墙仅允许节点出口 IP)
```

**节点可用性**：每 5s 上报心跳（连接数/RPS/延迟/负载/拦截数），控制中心写入 `node_health_samples`；超过 30s 无心跳自动标记离线；调度 API **只下发心跳新鲜的在线节点**，备用节点不会出现在正常调度结果中。

## 仓库结构

```
cmd/console                控制中心 (多租户/节点/策略/调度/日志查询, 内嵌控制台)
cmd/edge-gateway           自管节点网关
cmd/shield-sidecar         本地代理进程 (供 Java/C#/Python 客户端集成, stdin/stdout 协议)
internal/protocol          32B 握手头/HMAC/Nonce/ServiceID 帧
internal/geoip             来源国家/城市/省份解析 (本地CIDR表可多文件 + HTTP API + TTL缓存)
internal/gateway           TCP/UDP 接入 + 策略执行(acl.go) + 链路日志(log.go) + 心跳
internal/console           控制台 API / 策略 CRUD / 日志查询 / 内部节点接口
internal/store             MySQL Repository (线路组/大区路由决策/指标聚合)
internal/console/web       控制台前端 (10个页签，含租户监控/接口调用日志)
sdk/goshield               客户端 SDK (三级调度兜底/竞速/smux/KCP/MBB)
sdk/java                   Java 客户端 (jar + sidecar 进程, 零第三方依赖)
deploy/schema.sql          数据库 Schema (含节点/策略/链路日志/线路组/大区表)
deploy/migration_v4~v6.sql 增量迁移脚本 (可重复执行)
DEPLOY.md                  部署与集成手册 (主控/节点/调度中心/Go与Java集成)
```

## 快速开始

> 完整部署顺序、网络策略、调度中心说明与 Go/Java 集成代码见 **[DEPLOY.md](DEPLOY.md)**。

```bash
mysql -u root -p < deploy/schema.sql
# 修改 deploy/console.yaml 的 mysql.dsn 与 node_token
go run ./cmd/console -c deploy/console.yaml
# 控制台 http://127.0.0.1:8080 (默认 admin / admin@2026)

# 每个节点: 改 deploy/edge.yaml 的 node_id / node_token / console_url / kcp_key
go run ./cmd/edge-gateway -c deploy/edge.yaml
```

控制台顺序：**节点集群**新增节点（记下 ID 填进 edge.yaml，标注大区与角色）→ **APP 租户**创建并绑定线路组 → **线路组管理**配置主用 GA 与备用节点 → **转发规则**配置 → **ACL/CC 策略**配置 → **路由预览**验证来源 IP 命中节点。

## 打包与验证

```bash
./package.sh v6                # 生成 Linux 完整发行包到 dist/ (tar.gz + zip，含二进制/配置/Schema/SDK/文档)
./build.sh all                 # 一键打包四个二进制 (Linux/Windows/darwin-amd64/arm64)，Windows 用 build.bat
./smoke-test.sh                # 端到端验证：12 步详细日志，结果在控制台「接口调用日志」可查
javac --release 8 -d sdk/java/target/classes sdk/java/src/main/java/com/gameshield/*.java   # Java SDK (Java 8 兼容)
java -jar sdk/java/target/gameshield-java-1.0.0.jar <AppKey> <AppSecret> http://127.0.0.1:8080 bin/shield-sidecar
```

四个二进制：`console`（主控+调度+控制台）、`edge-gateway`（节点）、`goshield-demo`、`shield-sidecar`（供 Java 等非 Go 客户端）。完整步骤见 [DEPLOY.md](DEPLOY.md) 第 5~8 节。

## 控制台功能

| 页签 | 能力 |
|------|------|
| 租户监控 | 每 APP 实时带宽/峰值 bps、连接数、活跃终端数；带宽趋势、连接趋势、错误率趋势、来源终端分布、状态码分布、耗时分布、回源状态码、慢 URL(P95) 排行、P95/P99/TTFB；时间窗口 10 分钟 ~ **近 7 天**（自适应粒度：≤1h 按分钟，更长按小时） |
| 安全大盘 | APP/规则/在线节点/拦截数、10min 链路请求/策略拒绝/国家拦截/CC拦截、流量排行 |
| APP 租户 | 创建、双密钥轮换、启停、删除（级联策略）；列表直接展示**独占线路组**与该组**节点数(在线数)**，可绑定/解绑线路组 |
| 线路组管理 | 卡片式列表（组名/大区/节点数(在线)/主用 GA/备用节点/绑定 APP），支持**新建、编辑、删除**（仅空闲组可删）；「配置线路」指定主用 GA 与备用节点；「路由预览」模拟任意来源 IP 的完整决策链路 |
| 转发规则 | ServiceID/TCP·UDP/源站/透传模式 CRUD |
| 节点集群 | 节点新增**只需选择大区**（省份/城市/运营商/地域全部自动推导，无需填写）；新增时直接选择归属线路组（也可留空自动归入「默认-大区」）；角色为主节点/默认/备用 |
| GA 线路 | 登记阿里云 GA 加速入口（加速IP/大区/回源节点/权重）与**多端口映射**（业务ID + 端口 + TCP/UDP 下拉，端口只能填 1-65535 数字，全部回源到同一 SDK 节点） |
| ACL / CC 策略 | 国家 ACL 使用**中文多选面板**（可搜索、可多选，无需手填国家代码）；IP/CIDR 黑名单；CC 滑动窗口限流 |
| 链路日志 | 按 Trace ID / IP / ServiceID / 国家 / 状态 / APP / 时间段过滤，查看**每条请求的完整链路与回源明细** |
| 接口调用日志 | 每次 HTTP 请求一条（含 **SDK 调度 / SDK 终端上报** / 节点上报 / 管理端），敏感字段自动脱敏 |
| 安全事件 | 签名错误/重放/刷流/CC/国家违规/封禁事件流 |
| 异常通知 | Telegram 告警配置（Bot Token / Chat ID / 最低级别 / **通知类型多选，默认全部**）+ 通知日志（级别/类型/内容/TG 投递状态），支持一键发送测试 |

## API 速查

| 方法 | 路径 | 说明 |
|------|------|------|
| POST | `/api/auth/login` | 管理员登录 |
| GET/POST | `/api/apps` `/api/rules` `/api/nodes` | 租户/规则/节点管理 |
| GET/POST/DELETE | `/api/ga/endpoints` | GA 加速入口管理（含 `area` 覆盖大区与 `ports` 端口映射） |
| GET/PUT | `/api/ga/endpoints/{id}/ports` | **GA 多端口映射**：多个监听端口 → 同一回源 SDK 节点 |
| POST | `/api/nodes/{id}/group` | 把节点归入指定线路组（body `{"node_group":"组名"}`） |
| GET/POST/DELETE | `/api/policies/country` `/blacklist` `/cc` | 策略 CRUD |
| GET | `/api/logs/requests?trace_id=&ip=&country=&start=&end=&limit=` | **链路日志查询** |
| GET | `/api/logs/stats?minutes=10` | 链路统计 |
| GET | `/api/monitor/app?app_id=&minutes=` | **租户监控全景**（带宽/连接/终端/状态码/耗时分位/慢URL/错误率），`minutes` 上限 10080（7 天） |
| GET | `/api/monitor/apps?minutes=` | 所有 APP 监控概览 |
| GET/POST | `/api/line-groups` | 线路组列表（含节点数/在线数/主用 GA/备用节点）/ 新建线路组 |
| PUT/DELETE | `/api/line-groups/{id}` | 修改线路组（大区/说明）/ 删除（仅空闲组，已绑定返回 409） |
| POST | `/api/line-groups/{id}/route` | **设置线路组主用 GA 与备用节点**（body `{"ga_endpoint_id":1,"backup_node_id":5}`，0=清除） |
| GET | `/api/apps/{id}/group` | 查询 APP 独占的线路组 |
| POST | `/api/apps/{id}/group` | **独占绑定线路组**（body `{"group_id":1}`，被他人占用返回 409） |
| POST | `/api/apps/{id}/unbind-group` | 释放线路组（解绑后其他租户可用） |
| GET | `/api/geo/province?city=` | 城市 → 省份映射（调试用） |
| GET | `/api/geo/stats` | **本地 IP 库概况**（CIDR 区间数 / mmdb 文件与类型 / 三方是否启用） |
| GET | `/api/geo/lookup?ip=` | **IP 解析验证**：国家/省份/城市/大区 + 命中来源（cidr/mmdb/cache/api） |
| GET | `/api/areas` | 大区及其覆盖省份 |
| GET | `/api/schedule/preview?app_id=&province=` 或 `&ip=` | **路由决策预览**：返回 `area`/`group`/`strategy`/`fallback` 与每个候选节点的 `role`/`priority`/GA 入口 |
| GET | `/api/groups` | 自动聚合的节点分组（健康数/负载/建议） |
| POST | `/api/groups/bind?app_id=` `/api/groups/bind-all` | 从**空闲**线路组中自动选健康节点最多的组独占绑定 |
| POST | `/internal/terminal` | SDK 终端活跃上报 |
| GET | `/api/logs/api?path=&method=&status=&source=&start=&end=&limit=` | **接口调用日志查询**（每次 HTTP 请求一条，敏感字段脱敏） |
| GET | `/api/logs/api/stats?minutes=10` | 接口调用统计（请求量/错误率/平均耗时/来源分布） |
| GET | `/api/schedule` | SDK 调度（仅返回健康节点，签名） |
| GET | `/api/schedule/pubkey` | 获取调度响应验签公钥（Ed25519） |
| GET/PUT | `/api/alerts/settings` | **异常通知配置**（Token 只回传掩码，留空提交表示不修改） |
| GET | `/api/alerts/logs?type=&level=` | **异常通知日志**（含 TG 投递状态） |
| POST | `/api/alerts/test` | 立即发送一条 Telegram 测试通知 |
| GET | `/api/alerts/types` | 支持的异常类型清单 |
| GET | `/internal/routes` | 节点拉取路由+密钥+策略包 |
| POST | `/internal/node/heartbeat` | **节点可用性上报** |
| POST | `/internal/logs` | **链路日志批量上报** |
| POST | `/internal/violations` | 违规上报（自动写黑名单） |
| POST | `/internal/report` | 流量统计上报 |

## 链路日志字段说明

每条 TCP smux 业务流 / UDP KCP 会话生成一条 `request_logs` 记录，包含：

- 标识：trace_id、node_id、app_id、service_id、protocol、客户端 IP/端口、来源国家
- 安全判定：auth_result（pass/bad_signature/replay/timeout/banned）、country_result、cc_result
- **回源明细**：upstream_ip/port、upstream_mode（PPv1/v2/TOA/none）、upstream_connected、**upstream_connect_ms（连接源站耗时）**、**upstream_first_byte_ms（连接源站到首字节返回耗时 TTFB）**、upstream_status（回源 HTTP 状态码，非 HTTP 为 0）、bytes_in/out
- 结果：status（success/rejected/upstream_failed/timeout）、close_reason、duration_ms
- `detail` JSON：握手/国家ACL/CC/回源时间线

日志由节点批量缓冲（5s）上报控制中心入库；上报失败自动回放不丢日志。

## 线路组独占、大区调度与 GA 主用

**线路组 = 一个 APP 独占的完整线路，一个线路组只能被一个 APP 租户绑定，租户之间不共用任何节点或 GA 入口。**

- **独占**：`line_groups.app_id` 非空即被该 APP 独占。绑定他人已占用的组返回 `409 Conflict`；APP 改绑其他组时自动释放旧组；解绑/删除 APP 会释放组，其他租户可再绑定。
- **可见节点数**：APP 租户列表直接显示「独占线路组 + 节点数(在线数)」，无需进二级页面。
- **组内构成**：`nodes.node_group = 线路组名`。同一租户的节点可分布在不同大区，全部归入同一个线路组；组内再通过 `ga_endpoint_id` 指定主用 GA 入口、`backup_node_id` 指定备用节点。

### 节点角色

| 角色 | 含义 | 何时下发 |
|---|---|---|
| `primary` | 大区主节点（GA 回源 / 直连） | 正常流量，按来源大区匹配 |
| `default` | 默认节点 | 该大区无任何节点时兜底 |
| `backup` | 备用节点（自购云服务器） | **仅当前 5 级全部不可用**，`fallback=true` |

### 阿里云 GA 主用线路（多端口 → 一个 SDK 节点）

一个 GA 入口可配置多个监听端口（`ga_port_mappings`），全部回源到同一个 SDK 节点，形成该租户的主用加速线路。调度下发时 GA 节点会带上完整端口映射：

```json
{"id": 3, "ip": "GA加速IP", "via_ga": true, "role": "ga", "priority": 1,
 "ports": [{"service_id":"login","protocol":"tcp","port":7001},
           {"service_id":"battle","protocol":"udp","port":7002},
           {"protocol":"tcp","port":7003}]}
```

`service_id` 留空表示该端口对任意业务可用；SDK 按业务 ServiceID 选择端口，取不到则回退首个同协议端口。

### 按大区调度

1. 来源 IP → 城市 → 省份（本地 mmdb / CIDR 表优先，未命中才走 `geoip_url`）
2. 省份 → 大区（内置七大区映射，`cn_area_provinces` 可扩充）
3. 按上表优先级选节点；GA 入口按 `ga_endpoints.area` 匹配来源大区
4. 省份识别不出时：`HK/MO/TW` → 港澳台，其他境外 → 海外，中国大陆/未知 → 默认节点兜底

### 「默认」大区（不限大区兜底）

节点与 GA 入口的「覆盖大区」下拉第一项是 **默认（不限大区）**：

- 节点选「默认」= 该节点不属于任何大区，任何来源大区没有专属节点时它才被选中（角色自动切为 `default`）
- GA 入口选「默认」= 任意来源大区都可以走这个入口（选「继承回源节点大区」则跟随回源节点）
- 一个线路组里典型配置：华南 primary + 华东 primary + **默认** default（兜底）+ backup（自购云）

**排查**：`GET /api/schedule/preview?app_id=1&province=广东`（或 `&ip=113.108.1.1`、`&ip=8.8.8.8&country=US`）返回完整决策链路 —— `area`、`group`、`strategy`、`fallback` 与每个候选节点的 `role`/`priority`。控制台「线路组管理 → 路由预览」提供同款界面。

## 本地 IP 库（离线 GeoIP）

三方 IP 接口在上量后必然限速（ip-api 免费 45 次/分钟），生产环境建议**完全本地化**：

```yaml
geoip_mmdb_file: "deploy/GeoLite2-City.mmdb"   # 本地整库, 无网络请求
geoip_cidr_file: "deploy/geoip_city.csv"       # 自定义覆盖/修正
geoip_url: ""                                  # 留空 = 关闭三方兜底
```

支持任意 **MaxMind DB (.mmdb)** 格式：GeoLite2-City / GeoLite2-Country（免费注册下载）、ip2location LITE DB11、DB-IP Lite。多个文件用逗号分隔，按顺序查找。

解析优先级：**本地 CIDR 覆盖表 → 本地 mmdb → 内存缓存 → 三方接口**。

- **性能**：CIDR 表加载时排序成有序区间 + 前缀最大 end，查询走二分；20 万行实测加载 150ms、单次查询 **0.25µs**
- **三方兜底安全网**：令牌桶限速（`geoip_api_qpm`，默认 40/分钟）+ 连续 5 次失败熔断 60s + 同 IP 并发请求合并 + 负缓存 10 分钟；被限速时立即按未知返回，**绝不阻塞调度**
- **自检工具**：`./bin/geoip-check -mmdb deploy/GeoLite2-City.mmdb -ip 113.108.1.1 -ip 8.8.8.8`
- **在线核对**：`GET /api/geo/stats`（库概况）、`GET /api/geo/lookup?ip=113.108.1.1`（解析结果 + 命中来源）

## 全局异常通知（Telegram）

异常统一写入 `alert_logs` 并异步推送 Telegram，控制台「异常通知」页可配置与回溯。同类告警 **5 分钟内去重**，避免故障期刷屏；投递失败自身也会产生一条 `tg_failed` 记录，不会静默丢失。

| 类型 | 默认级别 | 触发点 |
|---|---|---|
| `node_offline` | critical | 心跳扫描判定节点离线 |
| `node_online` | info | 节点恢复心跳 |
| `route_fallback` | critical | 调度降级到默认/备用节点 |
| `upstream_failed` | warning | 节点上报链路日志含回源失败 |
| `signature` | warning | 握手签名错误 / Nonce 重放 |
| `cc_ban` | warning | CC 滑动窗口触发封禁 |
| `country_deny` | info | 国家 ACL 拦截 |
| `tg_failed` | warning | Telegram 投递失败 |
| `test` | info | 控制台手动测试通知 |

- **通知范围**：`types` 勾选留空表示**通知所有异常**，后续新增类型自动纳入；勾选后只推送选中类型。
- **Token 安全**：Bot Token 接口只回传掩码（`1234567890:AAE***xyz`），提交时留空表示保留原值，不会被清空。
- **后台展示**：日志列表含类型、级别、标题、详情、关联 APP/节点、TG 投递状态与时间，支持按 `type`/`level` 过滤。
- **配置接口**：`GET|PUT /api/alerts/settings`、`GET /api/alerts/logs`、`POST /api/alerts/test`、`GET /api/alerts/types`。

## 长连接 SDK

- **Go SDK**：`gs.Dial(serviceID) (net.Conn, error)` 返回长连接 socket；`gs.StartLocalWS(serviceID, port, path)` 启动本地 WebSocket 网关（标准库实现 RFC6455，无第三方依赖）。终端上报：`goshield.WithTerminal(id, "go", version)`。
- **Java SDK**：`gs.startLocalPort(...)` / `gs.startTCPLongConnection(serviceID, port)` 为 TCP socket 长连接；`gs.startLocalWS(serviceID, port, path)` 启动 WS 网关。sidecar 支持 `ADD ws <ServiceID> <port> [path]`。

## v9 变更（无需数据库迁移）

- **移动端 SDK**：新增 `mobile/` 包，用 `gomobile bind` 产出 Android `.aar` / iOS `.xcframework`，进程内运行，不再依赖 sidecar 子进程；`./package-mobile.sh` 一键构建
- **多调度中心**：客户端支持逗号分隔的多个调度地址，主备/多活自动切换并粘在可用的那个上；`DEPLOY.md` 第 17 章
- **地址不写死**：调度地址与 sidecar 路径支持「代码 → `-Dgs.*` → 环境变量 → `gameshield.properties` → 默认值」五级解析
- **纯 TCP 部署**：`deploy/edge.yaml` 新增 `enable_udp`，设 false 后不监听 UDP、`kcp_key` 可留空
- **健康检查**：Go SDK 新增 `Healthy()` / `NodeIP()`，移动端与宿主语言可直接判断隧道状态
- **运维手册**：新增 `OPS.md`（部署拓扑 / 巡检 / 监控 / 扩容升级 / 故障处理 / 上线清单）

## v8 变更（无需数据库迁移）

- **本地 IP 库**：支持任意 `.mmdb`（GeoLite2 / ip2location LITE / DB-IP），`geoip_url` 可留空完全离线；CIDR 表改二分索引，20 万行 0.25µs/次
- **三方限速安全网**：令牌桶 + 熔断 + 并发合并 + 负缓存，上量后不再被三方限流拖慢
- **GA 端口映射**：文本改为「业务ID + 端口(纯数字) + TCP/UDP 下拉」结构化输入，前后端双校验
- **去掉 GA 国家代码字段**（后端固定 CN）
- **大区新增「默认」选项**：不限大区，来源大区无专属节点时兜底；海外/港澳台自动归类
- 新增 `bin/geoip-check` 自检工具与 `/api/geo/stats`、`/api/geo/lookup` 接口
- **修复线路组成员匹配**：调度改为按 `nodes.node_group` 取组内节点（原来按 `country-region` 拼接，自建组名永远匹配不到，导致「绑定成功但一个节点都不下发」）
- **调度空节点可自我诊断**：`/api/schedule` 空列表时返回 `reason`，SDK 报错直接说明是「哪个线路组没节点、该怎么处理」，不再出现 `%!w(<nil>)`

## 升级到 v7（已有数据库）

```bash
mysql -u root -p gameshield < deploy/migration_v7.sql   # 全局异常通知
```

新增 `alert_settings`（单行 `id=1`，Bot Token / ChatID / 通知类型 / 开关）与 `alert_logs`（异常明细与 TG 投递状态）。脚本幂等，可重复执行。

## 升级到 v6（已有数据库）

```bash
mysql -u root -p gameshield < deploy/migration_v6.sql
```

新增 `nodes.area`（大区）、`nodes.node_role`（primary/default/backup）、`ga_endpoints.area`、`ga_port_mappings`（GA 多端口映射）、`line_groups.area/ga_endpoint_id/backup_node_id`、`cn_area_provinces`（大区-省份映射，内置七大区）。脚本幂等可重复执行；历史 `is_default=1` 的节点自动转为 `default` 角色，已有 GA 的 tcp/udp 端口自动迁移为端口映射。

> 从 v3/v4 升级请依次执行 `migration_v4.sql` → `migration_v5.sql` → `migration_v6.sql` → `migration_v7.sql`。

## GeoIP 数据文件

- `geoip_mmdb_file`：本地整库（推荐），任意 `.mmdb`（GeoLite2 / ip2location LITE / DB-IP）
- `deploy/geoip_cidr.csv`：每行 `CIDR,国家代码`（如 `1.0.1.0/24,CN`），国家级，节点侧使用
- `deploy/geoip_city.csv`：每行 `CIDR,国家代码,城市,省份`（如 `14.1.24.0/22,CN,广州,广东`），控制台按省份调度使用
- `geoip_cidr_file` 支持**逗号分隔多文件**：控制台默认 `"deploy/geoip_cidr.csv,deploy/geoip_city.csv"`，先国家后城市；作为 mmdb 的覆盖/修正层
- `geoip_url`（可选）：三方兜底，留空即完全离线；结果缓存 `geoip_cache_ttl`（默认 24h），未识别结果缓存 10 分钟
- `geoip_api_qpm` / `geoip_api_timeout`：三方限速与超时（默认 40/分钟、800ms）
- CSV 兼容 UTF-8 BOM 与 CRLF（Excel 导出可直接用），`#` 开头为注释；英文省名（`Guangdong`）也会自动归一化为中文省名
- 无法识别的来源国家记为 `ZZ`，可在国家 ACL 中显式拒绝

## 安全设计

- 32B 握手头 `Magic(4)+Timestamp(8)+Nonce(8)+HMAC(12)`，2s 首包超时，Nonce 30s 防重放
- 策略优先级：本地临时封禁 → IP/CIDR 黑名单 → 国家 ACL（APP 级覆盖全局）→ CC 滑动窗口
- 违规上报后控制中心自动写 `ip_blacklist`，10s 内同步到全部节点
- 调度响应 Ed25519 签名；OSS 边缘缓存兜底；Anycast IP 最后兜底
- MBB 弱网自愈：3s 探测，连续 >300ms 先建后断原子替换，旧隧道宽限 3s

## 已知边界

- 节点 CPU 指标默认 0（用户态无可靠数据），可由部署侧 agent 补充；负载综合取 CPU/内存/RPS 最大值
- TOA 模式需节点宿主机与目标源站的内核模块配合，用户态无法写 TCP Option
- 日志表建议按周分区/定时清理（保留 7 天）
