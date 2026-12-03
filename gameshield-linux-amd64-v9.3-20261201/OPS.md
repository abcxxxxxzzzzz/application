# GameShield 运维手册

面向**部署与运维**。开发方接入见 `sdk/java/INTEGRATION.md`（桌面）与
`sdk/mobile/INTEGRATION-MOBILE.md`（移动端），完整部署细节见 `DEPLOY.md`。

本文只讲三件事：**怎么部署、日常怎么维护、出问题怎么处理**。

---

## 1. 部署拓扑

### 1.1 最小可用（验证 / 小规模）

```
玩家 → 节点(edge-gateway) → 游戏源站
         ↑ 心跳/拉路由
      console（控制台+调度+MySQL）
```

一台机器全装。适合先跑通，不适合上生产（单点）。

### 1.2 标准生产（推荐）

```
                    ┌─ console-1 ─┐
玩家 → LB ──────────┤             ├── MySQL(主从)
                    └─ console-2 ─┘
                            ↑ 心跳 / 拉路由
玩家 → 节点1 / 节点2 / 节点3 ... → 游戏源站
```

- **console 至少 2 台**，共用一个 MySQL，前面挂 LB
- **节点至少 2 台**，分布在不同可用区/机房
- 客户端只配 LB 域名，或直接配 2~3 个 console 地址（见 `DEPLOY.md` 第 17 章）

### 1.3 多地域

每个地域一组 console + 节点，客户端把所有地域的调度地址都配上，按顺序尝试。
就近接入、单地域故障可切。

---

## 2. 首次部署（按顺序做）

### 2.1 准备

| 项 | 要求 |
|---|---|
| 操作系统 | Linux x86_64（发行包是 linux/amd64 静态二进制） |
| MySQL | 5.7+ / 8.0，字符集 `utf8mb4` |
| 端口 | console `8080`；节点 `9001/tcp`（+ `9002/udp` 如果开 UDP） |
| 客户端调度地址 | 必须是**玩家能访问到的公网地址** |

### 2.2 console

```bash
tar xzf gameshield-linux-amd64-v8.x-*.tar.gz
cd gameshield-linux-amd64-v8.x-*

# 1) 建库导表
mysql -u root -p -e "CREATE DATABASE gameshield DEFAULT CHARSET utf8mb4;"
mysql -u root -p gameshield < deploy/schema.sql
# 已有库升级时按需执行 deploy/migration_v*.sql（幂等，可重复跑）

# 2) 改配置
vi deploy/console.yaml
#   mysql.dsn / node_token / scheduler_private_key / geoip 路径

# 3) 起
export ADMIN_PASSWORD='改成强密码'
./start-console.sh
```

`start-console.sh` 会先做启动前检查（二进制、配置、MySQL 连通、占位值、端口占用），
`[FAIL]` 会中止并给出修复命令。

验证：

```bash
curl -s http://127.0.0.1:8080/health      # {"status":"ok"}
curl -s http://127.0.0.1:8080/api/schedule/pubkey
```

### 2.3 节点

每台节点机器各做一次：

```bash
vi deploy/edge.yaml
#   node_id       ← 控制台「节点集群」新增节点后返回的 ID
#   node_token    ← 与 console.yaml 完全一致
#   console_url   ← 指向 console（或 LB）
#   kcp_key       ← 开 UDP 时必填，所有节点一致；纯 TCP 设 enable_udp: false 后可不填
#   enable_udp    ← 纯 TCP 游戏设 false

./start-edge.sh
```

验证：

```bash
# 节点日志应出现
#   gateway: tcp listening :9001
#   （开 UDP 时）gateway: udp listening :9002

# 控制台「节点集群」该节点 Alive 应为绿色（30 秒内有过心跳）
```

### 2.4 业务配置（控制台里做）

顺序很重要，漏一步就会「绑定成功但下发 0 个节点」：

1. **「APP 租户」新建租户** → 拿到 AppKey / AppSecret（Secret 只显示一次）
2. **「转发规则」新增规则** → `ServiceID` + 协议 + **源站 IP:端口**（见第 5 章）
3. **「线路组」新建线路组** → 把节点「归组」进去
4. **「APP 租户」给 APP 绑定线路组**
5. **（可选）「GA 入口」** 配阿里云 GA 加速入口

### 2.5 端到端验证

```bash
# 控制台「调度预览」：选 APP + 填玩家 IP，应能看到候选节点和 strategy
# 或命令行
curl -s "http://127.0.0.1:8080/api/schedule/preview?app_id=1&ip=113.108.1.1" -b "<cookie>"

# 客户端侧
./sdk/java/run.sh <AppKey> <AppSecret> http://<console>:8080
```

---

## 3. 日常维护

### 3.1 每天看什么（5 分钟）

| 检查项 | 怎么看 | 异常信号 |
|---|---|---|
| console 存活 | `curl -s http://<console>:8080/health` | 非 `{"status":"ok"}` |
| 节点在线数 | 控制台「节点集群」 | 有节点变灰、Alive=false |
| 调度成功率 | 控制台「接口调用日志」筛 `/api/schedule` | 403/500 增多 |
| 回源失败 | 「链路日志」筛 `upstream_failed` | 占比上升 |
| 异常告警 | 控制台「异常通知」页 | 有未读 critical |
| 磁盘 | `df -h` | 日志/MySQL 分区 >80% |

### 3.2 每周

- **MySQL 备份验证**：不只是备份成功，要**实际恢复一次**到临时库
- **清理历史数据**：`traffic_stats` / `request_logs` / `api_call_logs` 会持续增长
  ```sql
  -- 保留 30 天，按需调整
  DELETE FROM request_logs  WHERE created_at < NOW() - INTERVAL 30 DAY;
  DELETE FROM api_call_logs WHERE created_at < NOW() - INTERVAL 30 DAY;
  DELETE FROM traffic_stats WHERE created_at < NOW() - INTERVAL 90 DAY;
  ```
  > 大表删除建议分批（`LIMIT 5000` 循环），避免长时间锁表。
- **证书/域名**：调度域名证书到期时间
- **密钥巡检**：是否有离职人员知道 `ADMIN_PASSWORD` / AppSecret

### 3.3 每月

- 演练一次「单台 console 挂掉」和「单节点挂掉」，确认客户端能自动切换
- 复核封禁名单（`IP 黑名单`），清理误封
- 复核线路组分配，回收闲置租户占用的组

---

## 4. 监控与告警

### 4.1 必监控项

| 指标 | 采集方式 | 告警阈值建议 |
|---|---|---|
| console 存活 | `GET /health` 每 30s | 连续 2 次失败 |
| console 存活（备用地址） | 每个实例都探 | 同上 |
| 节点在线数 | 控制台 API / MySQL | 低于预期值 -1 |
| 调度接口 P99 | 反代/LB 日志 | > 500ms |
| 调度 5xx 比例 | 同上 | > 1% |
| MySQL 连接数 | MySQL 自身指标 | > 80% max_connections |
| 节点回源失败率 | 链路日志 | > 5% |

### 4.2 内置告警（Telegram）

控制台「异常通知」支持把这些推到 TG（`deploy/console.yaml` 配 Bot Token / ChatID）：

| 类型 | 触发点 |
|---|---|
| `route_fallback` | 某 APP 在某大区无主线路，已降级到备用节点（**最该关注**） |
| `upstream_failed` | 节点回源失败 |
| `signature` | 签名异常请求（可能是伪造客户端在试探） |
| `cc_ban` | CC 攻击触发封禁 |
| `country_deny` | 国家 ACL 拦截 |

`route_fallback` 是核心指标：它意味着**某个大区的玩家正在走备用线路**，通常代表主线路节点挂了。

### 4.3 不要只看进程存活

`systemctl status` 绿不代表服务可用。console 的 `/health` 会实际 `Ping` 数据库，
节点要看**控制台里的 Alive**（心跳），而不是 `ps aux`。

---

## 5. 转发规则到底是干什么的（重要）

很多人以为上了 GA / 多节点之后「转发规则没用了」，**恰恰相反，它是必需的**。

### 5.1 它是什么

转发规则 = **`ServiceID` → 源站地址** 的映射表。

```
客户端 addTCP("login", 7777)
        ↓ 隧道里带一个 ServiceID 标签 "login"
节点收到流，查路由表：login → 203.0.113.10:8080
        ↓
节点把这条流转发到你的游戏源站 203.0.113.10:8080
```

### 5.2 没有它会怎样

节点**根本不知道往哪转发**，客户端会收到 `no route`，链路日志里也是 `no route`。

因为节点是通用网关，它不知道你的游戏服在哪个 IP 哪个端口——这个信息只能由你配。
节点本身不存储任何业务地址，每次都是向 console 拉 `/internal/routes` 拿的。

### 5.3 和 GA 的关系

| 配置 | 作用 |
|---|---|
| **GA 入口** | 决定**玩家从哪个入口进来**（加速入口 IP） |
| **转发规则** | 决定**进来之后转发到哪**（源站地址） |

两者是接力关系，不是替代关系。GA 只管「进」，源站地址还得靠转发规则。

### 5.4 什么时候需要新增一条

**每个要加速的端口/服务都要一条**。比如游戏有：

| ServiceID | 协议 | 源站 | 客户端调用 |
|---|---|---|---|
| `login` | tcp | `203.0.113.10:8080` | `addTCP("login", 7777)` |
| `battle` | udp | `203.0.113.10:9000` | `addUDP("battle", 7778)` |
| `chat` | tcp | `203.0.113.11:7000` | `addTCP("chat", 7779)` |

ServiceID 是**自定义名字**，但客户端调用的名字必须和这里**完全一致**（区分大小写）。

---

## 6. 多节点：客户端会自动切换吗

**会，而且是全自动的，业务侧不用写任何代码。**

### 6.1 三道机制

**① 初始选节点：并发竞速**

调度会下发最多 8 个候选节点（按优先级排：GA → 本大区主节点 → 默认节点 → 备用）。
客户端对**所有候选同时发起 TCP 握手**，谁先握手成功用谁。

```go
// sdk/goshield/dispatcher.go pickNode()
for _, n := range candidates {
    go func(n Node) {
        conn, err := net.DialTimeout("tcp", n.IP:n.TCPPort, 3*time.Second)
        ...
    }(n)
}
// 取 RTT 最小的
```

所以节点越多，玩家越可能命中离他最近的。

**② 运行中探测：每 3 秒一次**

```go
// sdk/goshield/mbb.go mbbLoop()
tick := time.NewTicker(3 * time.Second)
// 连续 2 次探测失败（约 6 秒）→ 熔断该节点 30s → 后台建新隧道
```

**③ 切换方式：先建后断（make-before-break）**

新隧道建好之后才原子替换，旧隧道**不会立刻关**——它上面还有活跃长连接的话，
会等这些连接自然结束（最长 5 分钟）再关。

效果：高延迟抖动触发的切换，玩家正在打的这一局不会掉线。

### 6.2 熔断与恢复

- 握手失败/探测失败 → 该节点进 30 秒黑名单，期间不再选它
- 30 秒后自动放行，重新参与竞速
- 每 60 秒重新拉一次调度，节点池自动更新（新扩容的节点无需客户端升级）

### 6.3 全部节点都不可用

回退链：

```
调度中心1 → 调度中心2 → OSS 静态种子 → 内置 Anycast IP
```

最后两级是可选的，配了就多两层保险。

### 6.4 运维视角：怎么知道切换发生了

| 现象 | 含义 |
|---|---|
| 控制台「异常通知」出现 `route_fallback` | 某大区主线路全挂，已在用备用节点 → **立刻查节点** |
| 「链路日志」某节点流量突然归零 | 该节点被大量客户端熔断 → 查节点负载/网络 |
| 客户端日志 `tunnel swapped` | 发生了切换，属正常 |

---

## 7. 扩容

### 7.1 加节点

```bash
# 1) 控制台「节点集群」新增 → 拿到 node_id
# 2) 新机器解包、改 edge.yaml（node_id 用新的，node_token/kcp_key 与其他节点一致）
# 3) 启动
./start-edge.sh
# 4) 控制台「线路组」详情 → 「归组」把新节点加进去
```

客户端**无需升级**，60 秒内会自动拉到新节点。

### 7.2 加 console

```bash
# 新机器解包，console.yaml 里必须与其他实例完全一致：
#   scheduler_private_key  ← 不一致会导致固定公钥的客户端验签失败
#   node_token             ← 不一致会导致节点在实例间来回掉线
#   mysql.dsn              ← 必须指向同一个库
./start-console.sh

# 然后把它加进 LB，或加进客户端的调度地址列表
```

### 7.3 容量估算

| 维度 | 参考值 |
|---|---|
| 单节点 TCP 连接数 | 受 `ulimit -n` 限制，先调到 65535+ |
| 单节点带宽 | 按游戏平均带宽 × 同时在线上限，留 30% 余量 |
| console 调度 QPS | 单实例数百 QPS 量级；客户端每 60 秒才拉一次，压力很小 |

---

## 8. 升级

### 8.1 节点滚动升级（业务无感）

```bash
# 一次只升一台，升完确认 Alive 再升下一台
# 1) 控制台先把该节点「下线」（或直接停进程，客户端会自动切走）
# 2) 停旧进程 → 换新二进制 → 起
./start-edge.sh
# 3) 确认 Alive=true，再升下一台
```

因为客户端有多节点竞速 + 熔断，单台重启对玩家影响是「一次 3 秒内的重连」。

### 8.2 console 升级

```bash
# 1) 先在一个实例上升（LB 里摘掉它）
# 2) 执行 migration（幂等）
mysql -u root -p gameshield < deploy/migration_vX.sql
# 3) 观察 5 分钟，没问题再升另一台
```

> **先执行 migration 再启动新版本**。老版本代码遇到新表/新字段一般不影响（多数字段有默认值），
> 但新版本遇到旧表会启动失败。

### 8.3 客户端 SDK 升级

- **桌面**：只换 `shield-sidecar` 二进制即可，Java jar 通常不用动
- **移动端**：重新集成新的 `.aar` / `.xcframework`，需要发版

---

## 9. 故障处理

| 现象 | 最可能的原因 | 处理 |
|---|---|---|
| 玩家大面积连不上 | 节点全挂 / 调度全挂 | 先看 `/health`，再看「节点集群」Alive 数 |
| 报「下发 0 个节点」 | APP 没绑线路组 / 节点没归组 | 见 `DEPLOY.md` 16.1 |
| 报 `no route` | 转发规则缺 ServiceID 或协议不匹配 | 补规则，注意 tcp/udp |
| 节点一直离线 | `node_token` 不一致 / 连不上 console | 核对 `node_token`，`curl console_url/health` |
| 接口调用日志里 `POST /internal/node/heartbeat` 返回 **404** | 节点上报的 `node_id` 在控制台里不存在 | 见下方 9.2 |
| 节点明明在跑，控制台「节点集群」却一直离线 | 心跳被拒但节点没告警（v9.2 起已在节点日志里打 ERROR） | 看节点日志有没有 `heartbeat rejected` |
| 心跳时间是新的，但节点显示离线、线路组在线数 0 | v9.3 前的 bug：`status` 掉线后没人改回 `online` | 升级到 v9.3，见下方 9.3 |
| 某大区玩家特别卡 | 该大区无主节点，走了默认节点 | 「节点集群」给该大区加节点并归组 |
| 出现 `route_fallback` 告警 | 主线路（GA/主节点）挂了 | 查 GA 健康状态、主节点存活 |
| 调度 403 | AppKey/Secret 不匹配 / APP 停用 | 核对租户状态 |
| 调度验签失败 | `scheduler_private_key` 被改过 | 客户端重新取 `/api/schedule/pubkey` |
| MySQL 连接打满 | 慢查询 / 连接泄漏 | 看 `SHOW PROCESSLIST`，加索引或调连接池 |
| 节点回源失败 | 源站防火墙没放行节点 IP | 源站只放行节点出口 IP |

### 9.2 心跳 404 怎么定位

`node_id` 是**控制台分配**的，不是自己随便填的。心跳 404 的意思很单一：
「你报的这个 ID，我库里没有」。

按顺序排查：

```bash
# 1) 节点侧的 ID 是多少
grep node_id deploy/edge.yaml

# 2) 控制台里有没有这个 ID（需要管理员令牌）
curl -s -H "Authorization: Bearer $TOKEN" http://console:8080/api/nodes \
  | grep -o '"id":[0-9]*,"name":"[^"]*"'

# 3) 直接手工发一次心跳, 看返回码
curl -i -X POST http://console:8080/internal/node/heartbeat \
  -H "X-Node-Token: <node_token>" -H "Content-Type: application/json" \
  -d '{"node_id":<你的ID>}'
```

三种结果对应三种原因：

| 返回 | 原因 | 处理 |
|---|---|---|
| 404 | 库里没这个 ID | 控制台「节点集群」新增节点，用返回的 ID 覆盖 `edge.yaml` 的 `node_id`，重启节点 |
| 401 | `node_token` 不一致 | 让 `edge.yaml` 与 `console.yaml` 的 `node_token` 完全相同 |
| 422 | `node_id` 为 0 或请求体空 | 检查 `edge.yaml` 是否漏填 `node_id` |

**最常见的坑**：先启动了节点，后去控制台建节点。节点建完后必须回填 ID **并重启节点**，
因为 ID 是启动时读进内存的。

> v9.2 起节点侧会自己告警：一旦心跳被拒，日志出现
> `gateway: heartbeat rejected status=404 node_id=1 hint=...`，恢复后打
> `heartbeat recovered`。只在状态变化时打，不会刷屏。

另外 v9.2 修了一个更隐蔽的问题：MySQL 的 `UPDATE` 默认返回「实际变更行数」，
负载值没变化时是 0，代码会误判成「节点不存在」→ 同样返回 404。

### 9.3 节点在跑、心跳也通，但控制台显示离线 / 线路组在线数是 0

**这是 v9.3 修的一个真 bug，不是配置问题。**

`nodes.status` 有两处写入口：心跳和离线清扫（`SweepOffline`）。清扫把超时节点改成
`offline` 之后，**旧版本没有任何代码把它改回 `online`** —— 心跳只更新 `last_seen`。
于是节点只要掉线一次（重启、网络抖动、控制台重启），`status` 就永久停在 `offline`。

后果不止是颜色不对，而是**两个真实故障**：

| 影响面 | 表现 |
|---|---|
| 控制台展示 | 「节点集群」徽标一直是灰的离线，但心跳时间是新的 |
| 线路组列表 | 「在线节点数」恒为 0 |
| 调度下发 | `NodesByProvince` / `NodesInGroup` 都带 `status='online'` 过滤 → **节点永远不会下发给客户端** |

判断方法（一条 SQL 就能确认）：

```sql
SELECT id, name, status,
       TIMESTAMPDIFF(SECOND, last_seen, NOW()) AS seen_ago_sec
FROM nodes;
```

若某行 `status='offline'` 但 `seen_ago_sec` 只有几十秒 → 就是这个 bug。

v9.3 起心跳会自己恢复状态：

```sql
UPDATE nodes SET last_seen=NOW(), load_pct=?,
  status=IF(status='drain','drain','online')   -- 保留管理员手动的 drain
WHERE id=?
```

**升级后不需要手工修数据**，节点下一次心跳（默认 10s 内）就自动变回在线。
如果节点已经下线、暂时不打算启动，可以提前刷一次：

```sql
-- 仅修复「心跳其实新鲜但状态是 offline」的行, 不要把真离线节点刷成在线
UPDATE nodes SET status='online'
WHERE status='offline' AND last_seen > NOW() - INTERVAL 60 SECOND;
```

> 注意 `last_seen` 是**数据库服务器时间**，控制台展示的也是这个值。
> 如果控制台界面上的时间和你的本地时间差了几个小时，那是 MySQL 时区（`time_zone`）
> 与运维机器时区不一致，属显示差异，不影响离线判定 —— 判定完全在 DB 侧比较
> （`last_seen > NOW() - INTERVAL ? SECOND`），两边同一时区，逻辑自洽。
> 控制台「最近心跳」列已改为同时显示相对时间（`x 秒前`），以它为准即可。

前端也做了区分，避免运维误判：

| 徽标 | 含义 |
|---|---|
| 在线（绿） | `alive && status='online'`，正常 |
| 状态异常 (drain)（黄） | 心跳正常但被管理员置为排空中，不会参与调度 |
| 离线 | 心跳超时，需要检查节点进程与到 console 的连通性 |

现在 DSN 强制带上 `clientFoundRows=true`，这类假 404 不会再出现。

### 9.1 应急：快速止血

**情况一：被 DDoS，节点扛不住**

1. 控制台把被打节点「下线」→ 客户端 3 秒内切走
2. 上阿里云 GA / 高防，把 GA 入口配进线路组
3. 必要时在「国家 ACL」「IP 黑名单」先挡一批

**情况二：源站被打**

1. 源站防火墙**只放行节点出口 IP**（这是防绕过的关键一步）
2. 确认 `enable_proxy_protocol` 配置与 GA 是否使用 PP 头一致
3. 看「链路日志」确认玩家真实 IP 是否正确还原

**情况三：console 挂了**

1. 已建立的隧道**不受影响**，玩家照常游戏（客户端已有节点列表）
2. 但**新启动的客户端**拉不到调度 → 会走 OSS 种子/Anycast 兜底
3. 尽快恢复 console；恢复后客户端 60 秒内自动恢复正常

---

## 10. 安全维护

### 10.1 控制台账号与改密

首次启动用 `ADMIN_PASSWORD`（默认 `admin@2026`）创建 `admin` 账号。**上线第一件事就是改掉它**，
两种方式任选：

| 方式 | 做法 | 适用 |
|---|---|---|
| 控制台自助改密 | 顶栏「修改密码」→ 填原密码 + 新密码 | **推荐**，无需重启 |
| 环境变量 | 改 `ADMIN_PASSWORD` 后重启 console | 忘记密码时的兜底 |

改密规则：8~64 位，**必须同时含字母和数字**。改成功后：

- 当前浏览器保持登录，**其他设备上的会话立即失效**（需重新登录）
- 数据库里只存 bcrypt 哈希，改完即时生效，无需重启进程

**忘了密码怎么办**：`ADMIN_PASSWORD` 只在「库里没有账号」时才生效，所以直接改环境变量不管用。
用 console 自带的离线改密命令（不用重启服务，改完直接登录）：

```bash
./bin/console -c deploy/console.yaml -reset-password admin -new-password 'YourNew2026'
# 或省略 -new-password, 交互式输入(不回显)
./bin/console -reset-password admin
```

它会先校验密码强度，再连库把 bcrypt 哈希写回去。数据库连不上时会明确提示检查 `mysql.dsn`，
不会留下半截状态。这个命令**只改指定账号的密码**，不启动 HTTP 服务，可以在运维机直接跑。

### 10.2 密钥轮换

| 项 | 频率 | 做法 |
|---|---|---|
| `ADMIN_PASSWORD` | 季度 / 人员变动时 | 控制台「修改密码」，或改环境变量重启 console |
| AppSecret 轮换 | 发现泄露时 | 控制台「重置密钥」→ **旧密钥立即失效**，需同步给客户端 |
| `scheduler_private_key` | 不建议随意改 | 改了必须让客户端重新取公钥，否则验签失败 |
| `kcp_key` | 开 UDP 时 | 全集群 + 所有客户端同时改，否则 UDP 全断 |
| 控制台访问控制 | 上线即做 | 只对内网/办公 IP 开放，或加一层 SSO |
| 数据库账号 | 上线即做 | 不要用 root，单独建库账号，只给必要权限 |

---

## 11. 上线检查清单

**服务端**

- [ ] MySQL 已备份，且**实际恢复验证过**
- [ ] `ADMIN_PASSWORD` 已改，不是默认值
- [ ] `node_token` / `scheduler_private_key` 已改，不是占位值
- [ ] console 至少 2 台，`/health` 都正常
- [ ] 节点至少 2 台，分布在不同可用区，控制台 Alive 全绿
- [ ] 每台节点的 `node_token` / `kcp_key` 完全一致
- [ ] 源站防火墙**只放行节点出口 IP**
- [ ] TG 告警已配，且发过测试消息
- [ ] 监控已接 `/health` 与节点在线数

**业务配置**

- [ ] APP 租户已建，Secret 已妥善保存
- [ ] 每个要加速的端口都有对应转发规则（ServiceID + 协议 + 源站）
- [ ] 线路组已建，节点已「归组」
- [ ] APP 已绑定线路组
- [ ] 「调度预览」能看到候选节点

**客户端**

- [ ] 桌面：jar + sidecar 都在安装包里
- [ ] 移动端：aar / xcframework 已集成，ABI 未裁错
- [ ] Android 已放行 127.0.0.1 明文流量
- [ ] 调度地址支持多个，且不写死在代码里
- [ ] 业务连接有退避重试 + 应用层心跳
- [ ] 实机跑通过一次完整链路
