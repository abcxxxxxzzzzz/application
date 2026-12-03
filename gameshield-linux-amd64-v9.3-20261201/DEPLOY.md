# GameShield 部署与集成手册

## 0. 先理清三种角色

| 角色 | 实际是什么 | 部署位置 | 对外端口 | 依赖 |
|------|-----------|---------|---------|------|
| **控制中心（主控节点）** | `console.exe` 一个进程，前端已 embed 进二进制 | 1 台服务器（生产建议双机 + VIP） | `:8080` HTTP | MySQL 8 |
| **边缘节点** | `edge-gateway.exe` 一个进程，**每台节点服务器各部署一份** | 任意云 / IDC，多台 | `:9001` TCP、`:9002` UDP | 能访问 console:8080 和游戏源站 |
| **调度中心** | **不是独立进程**，就是 `console` 进程里的 `Scheduler` 模块（`internal/console/schedule.go`） | 随控制中心一起部署 | `GET /api/schedule` | MySQL（读节点心跳） |
| 客户端 | Go SDK 库；Java = jar + sidecar 子进程 | 游戏客户端 / APP | 仅监听 `127.0.0.1` 本地端口 | 能访问 console 和节点 |

一句话总结：**整个系统只有两个服务端二进制要部署**——`console.exe`（同时扮演主控 + 调度中心 + 控制台）和 `edge-gateway.exe`（每个节点一份）。

GA 是**可选的外层线路**：把 GA 加速区域登记为"逻辑节点"绑定到一个物理节点，单节点即可拥有多个就近接入入口。物理节点集群与 GA 可以并存，也可以只用其中一种。

## 1. 部署控制中心（主控 + 调度中心）

### 1.1 准备 MySQL

> **v6 升级用户**：已有数据库需按版本依次执行增量迁移（旧库从 v4 开始）：
>
> ```bash
> mysql -u root -p gameshield < deploy/migration_v4.sql   # TTFB 字段、终端与指标表
> mysql -u root -p gameshield < deploy/migration_v5.sql   # 线路组独占、节点省份/默认标记、城市→省份表
> mysql -u root -p gameshield < deploy/migration_v6.sql   # 大区调度、节点角色、GA 多端口映射、线路组主用/备用
> ```
>
> 全新安装直接用 `deploy/schema.sql`（已包含 v4 + v5 + v6 结构）。迁移脚本均可重复执行。

Schema 自带 `CREATE DATABASE`，直接导入：

```bash
mysql -u root -p < deploy/schema.sql
```

创建应用账号（默认 DSN 用的是 `gameshield/gameshield`）：

```sql
CREATE USER IF NOT EXISTS 'gameshield'@'%' IDENTIFIED BY '换成强密码';
GRANT ALL PRIVILEGES ON gameshield.* TO 'gameshield'@'%';
FLUSH PRIVILEGES;
```

### 1.2 生成固定调度私钥（重要）

编辑 `deploy/console.yaml`：

```yaml
listen_addr: ":8080"
node_token: "同一个随机串，所有节点必须一致"
mysql:
  dsn: "gameshield:密码@tcp(127.0.0.1:3306)/gameshield?parseTime=true&charset=utf8mb4"
scheduler_private_key: "openssl rand -hex 32 生成的 64 字符"
node_offline_after: "30s"
cors_origins:
  - "http://你的控制台域名:8080"
```

生成命令：

```bash
openssl rand -hex 32
```

> **注意**：`scheduler_private_key` 留空时服务每次启动都会自动生成新密钥。如果客户端固定了验签公钥，重启后全部调度响应都会验签失败。生产环境必须填固定值。公钥可通过 `GET /api/schedule/pubkey` 获取。

### 1.3 启动

```bash
ADMIN_PASSWORD='换成强密码' ./start-console.sh
# 等价: ./bin/console -c deploy/console.yaml
```

`start-console.sh` 会先做一次启动前检查，**检查不通过会直接中止并说明原因**：

```
==> 启动前检查
  [OK]   bin/console 可执行
  [OK]   配置 deploy/console.yaml 存在
  [FAIL] MySQL 连不上 127.0.0.1:3306
         排查: systemctl status mysql | docker ps | grep mysql
         首次部署: mysql -u root -p -e 'CREATE DATABASE gameshield DEFAULT CHARSET utf8mb4'
                   mysql -u root -p gameshield < deploy/schema.sql
  [WARN] node_token 还是默认值，节点接入前请改成随机串
  [WARN] scheduler_private_key 为空：每次重启都会重新生成，客户端固定公钥会失效
```

`[FAIL]` 必须修（否则起不来）；`[WARN]` 只提示，不影响启动。看到 `console started` 即成功。管理员账号在启动时自动创建（默认 `admin / admin@2026`，用 `ADMIN_PASSWORD` 覆盖；已存在则不会修改）。

### 1.4 验证

```bash
curl http://127.0.0.1:8080/health
curl http://127.0.0.1:8080/api/schedule/pubkey
```

浏览器打开 `http://服务器IP:8080` 登录控制台。

**网络安全**：8080 是管理端口，不要直接暴露公网。只放行管理员 IP 和所有边缘节点到 8080 的访问。

## 2. 部署边缘节点（每台服务器重复）

### 2.1 先在控制台登记节点

登录后进入「节点集群」→ 新增，或调用接口（需先登录拿 token）：

```bash
curl -X POST http://console:8080/api/nodes \
  -H "Authorization: Bearer <token>" -H "Content-Type: application/json" \
  -d '{"name":"node-sh-01","public_ip":"1.2.3.4","tcp_port":9001,"udp_port":9002,"country":"CN","region":"CN-East","isp":"BGP","node_group":"default","weight":100}'
```

返回里的 `id` 就是下一步要填的 `node_id`。

### 2.2 放置文件

把这三个文件放到节点服务器同一目录：

```
bin/edge-gateway.exe
deploy/edge.yaml
deploy/geoip_cidr.csv
```

### 2.3 配置 `deploy/edge.yaml`

```yaml
node_id: 1                          # 上一步返回的 ID，每个节点不同
node_token: "与 console 完全一致"    # ← 来自 console.yaml 的 node_token
console_url: "http://console内网IP:8080"
tcp_listen: ":9001"
udp_listen: ":9002"
kcp_key: "随机串，所有节点与客户端 SDK 必须一致"   # ← 只在 edge.yaml，console 不管这个
geoip_cidr_file: "deploy/geoip_cidr.csv"
heartbeat_interval: "5s"
```

#### 关于 `kcp_key`（最容易搞混的一项）

**它不在 `console.yaml` 里**，控制中心完全不知道这个值。它是「节点 ↔ 客户端」之间 UDP 隧道的 AES 密钥，所以只出现在两个地方：

| 位置 | 怎么配 |
|---|---|
| 节点 `deploy/edge.yaml` | `kcp_key: "<值>"`，**所有节点填同一个** |
| 客户端 SDK | Go：`goshield.WithKCPKey("<值>")`；Java：`Options().kcpKey("<值>")`；sidecar：`-kcp-key <值>` |

生成：`openssl rand -hex 16`（任意字符串都行，两边派生方式相同即可）。

- 只在 **UDP** 隧道使用；只用 TCP 的话见下面的 `enable_udp`
- 两边不一致的表现：TCP 正常，UDP 握手无响应/数据解不开（`UDP 不通` 那条 FAQ）
- 客户端不传 `KCPKey` 时会退化成用 `appSecret` 派生，**和节点的 kcp_key 必然不同**，所以走 UDP 一定要显式传

#### 纯 TCP 部署：关掉 `enable_udp`

如果客户端只用 TCP 隧道（不跑 UDP 业务），把节点配置改成：

```yaml
# deploy/edge.yaml
enable_udp: false     # 不监听 udp_listen(:9002)，省一个 UDP 端口
kcp_key: ""           # 关闭 UDP 后不再校验，可以留空
```

此时：

- 节点启动日志只出现 `gateway: tcp listening`，不会再有 `udp listening`
- `./start-edge.sh` 会跳过 `kcp_key` 检查，提示「仅 TCP 隧道」
- 客户端要同步设 `Options.enableUDP(false)`，并且**不要再调 `startLocalUDP()`**（会抛 `UDP acceleration disabled`）
- 防火墙只需放行 `9001/tcp`，不用开 `9002/udp`

### 2.4 网络策略

- **入站**：对玩家放行 `9001/tcp` 和 `9002/udp`（`enable_udp: false` 时只需 `9001/tcp`）
- **出站**：允许访问 `console:8080`、客户游戏源站的回源端口
- **客户源站防火墙**：只放行这些节点服务器的出口 IP 访问游戏端口，其他公网 IP 全部拒绝——这是防绕过打源站的必要一步
- 若节点前有自建 LB 注入 Proxy Protocol 头，设 `enable_proxy_protocol: true`；直连玩家时保持 `false`

### 2.5 启动与验证

```bash
./start-edge.sh
# 等价: ./bin/edge-gateway -c deploy/edge.yaml
```

启动前会检查 `node_id` / `node_token` / `kcp_key` 是否还是占位值（`enable_udp: false` 时跳过 `kcp_key`），以及 `console_url` 的 TCP 连通性（连不上直接报错，不用再猜"节点为什么一直离线"）。

看到 `gateway: tcp listening` / `gateway: udp listening` 即启动成功。回到控制台「节点集群」页，该节点应显示 **Alive = true**、心跳时间持续更新。超过 `node_offline_after`（默认 30 秒）无心跳会自动标记离线，调度中心不再向客户端下发该节点。

## 3. 调度中心具体是怎么工作的

它是 `console` 进程的一部分，两个公开接口：

| 接口 | 作用 |
|------|------|
| `GET /api/schedule` | 客户端拉取节点列表 |
| `GET /api/schedule/pubkey` | 获取响应验签公钥（Ed25519） |

**客户端请求参数**（Go SDK 已自动实现）：

```
GET /api/schedule?app_key=<AppKey>&ts=<秒级时间戳>&nonce=<随机hex>&sig=<HMAC>&ip=<可选>
sig = HMAC-SHA256(appSecret, "appKey|ts|nonce") 的 hex
```

时间戳偏差超过 ±60 秒拒绝。

**响应**：body 是节点列表 JSON，签名放在响应头 `X-Schedule-Signature` 和 `X-Schedule-Pubkey`（注意：这两个头在早期版本因写入顺序问题未生效，已修复）。

**选节点逻辑**（v5）：先确定该 APP 的**独占线路组** → 由来源 IP 解析**省份** → 组内优先「本省节点 + 默认节点」，其次「仅默认节点」，最后「组内全部健康节点」/全集群 → 按负载水位、权重排序 → 最多返回 8 个。详见 [第 12 节](#12-v5-线路组独占与按省份调度)。

**三级防失联兜底**：调度 API → 多云 OSS 静态签名 JSON（配置 `oss_push_url`）→ 客户端内置 Anycast IP。SDK 对候选节点并发握手竞速，失败节点进 30 秒熔断黑名单。

### 集成 GA 线路：一个物理节点变成多个入口

当只有一台节点服务器时，可用阿里云 GA 把它扩展成多个就近接入入口：

```
玩家 → GA 加速 IP（Anycast，多区域）→ GA 回源 → 唯一物理节点 → 游戏源站
```

调度中心把每个 GA 加速区域当作一个**逻辑节点**下发（响应字段 `via_ga=true`），**客户端协议完全不用改**。

#### GA 控制台配置

1. 在 GA 控制台添加需要覆盖的加速区域，记下每个区域分配的加速 IP
2. 为监听设置**你自己的端口**（系统不假定任何固定值，9001/9002 只是示例），后端终端节点组指向物理节点的 **GA 回源专用端口**
3. TCP 终端节点组开启 **Proxy Protocol**，节点才能还原玩家真实 IP；UDP 源 IP 默认透传

> 系统不调用任何阿里云接口：加速 IP、区域、实例 ID、**监听端口**都由你在控制台手动录入，也不需要配置 AccessKey。每个 GA 入口的端口可以不同。

#### 节点配置

在 `edge.yaml` 启用 GA 回源专用监听：

```yaml
tcp_listen: ":9001"             # 直连入口，无 Proxy Protocol (按你的实际部署改)
ga_backend_tcp_listen: ":9101,:9102"  # GA 回源入口，可配多个端口，强制解析 Proxy Protocol
```

`ga_backend_tcp_listen` 支持**逗号分隔多个端口**，适配不同 GA 入口回源到不同端口的场景。重启后每个端口各出现一行 `gateway: tcp listening`。**GA 回源端口必须与直连端口分开**：GA 回源带 PP 头而直连流量没有，共用端口会让直连握手失败。

#### 控制台登记

「GA 线路」→ 新增入口，**手动填写**入口名称、GA 加速 IP、加速区域、国家、**TCP/UDP 监听端口**（必填 1-65535，按 GA 控制台实际配置填写，各入口可不同），并选择回源节点（那个唯一节点）、节点组、权重。GA 实例 ID 只是备注，可留空。只有后端节点心跳新鲜且入口启用时，该入口才进入调度列表。

违规 IP 仍按现有机制写入本地 IP 黑名单并在全网节点同步，不依赖任何云厂商接口。

## 4. 客户端集成

### 4.1 控制台先配置业务

1. 「APP 租户」创建 APP → 记下 **AppKey / AppSecret**（AppSecret 只在创建和轮换时显示）
2. 「转发规则」按业务添加：`service_id`（如 `login`）、`protocol`（tcp/udp）、`origin_ip`、`origin_port`、`passthrough_mode`（`toa` / `proxy_protocol_v1` / `proxy_protocol_v2`）
3. 「ACL / CC 策略」按需配置国家白/黑名单、IP 黑名单、CC 限流

`ServiceID` 是客户端和控制台之间的业务标识，必须两边一致。

### 4.2 Go 版 APP（直接用 SDK）

```go
import "gameshield/sdk/goshield"

gs := goshield.New(appKey, appSecret,
    goshield.WithSchedulerURL("http://console:8080"),
    goshield.WithAnycastIPs("1.2.3.4"),   // 最后兜底
    goshield.WithKCPKey("与节点一致"),
    goshield.WithUDP(),                    // 启用 KCP 加速
    func(o *goshield.Options) { o.SchedulePubKey = "从 /api/schedule/pubkey 获取的 hex" },
)
if err := gs.Start(); err != nil { /* 调度/建隧道失败 */ }
defer gs.Close()

gs.StartLocalPort("login", 7777)   // TCP 业务
gs.StartLocalUDP("battle", 7778)   // UDP 业务

// 游戏原本连接服务器域名的代码，改为连接 127.0.0.1:7777
```

可直接运行现成 demo 验证：

```bash
./bin/goshield-demo.exe -key <AppKey> -secret <AppSecret> \
  -scheduler http://console:8080 \
  -tcp login -tcp-port 7777 -udp battle -udp-port 7778
```

### 4.3 Java 版 APP（jar + sidecar）

Java 侧不重复实现私有协议，用 Go 编译的 sidecar 承载协议栈。

**构建与部署**：

```bash
go build -o bin/shield-sidecar.exe ./cmd/shield-sidecar    # 生成 sidecar
cd sdk/java && mvn clean package                           # 或 javac -d target/classes src/main/java/com/gameshield/*.java
```

把 `shield-sidecar.exe` 和 `gameshield-java-1.0.0.jar` 一起放进游戏安装目录。

**集成代码**：

```java
GameShieldClient.Options opts = new GameShieldClient.Options()
        .sidecar("bin/shield-sidecar.exe")
        .scheduler("http://console:8080")
        .kcpKey("与节点一致");

try (GameShieldClient gs = GameShieldClient.init(appKey, appSecret, opts)) {
    gs.startLocalPort("login", 7777);
    gs.startLocalUDP("battle", 7778);
    // 游戏代码改为连接 127.0.0.1:7777
}
```

`sidecar` 启动后向 stdout 输出 `READY`，Java 侧按行读取；SDK 自身日志走 stderr，不会干扰协议。Java SDK 源码、完整选项和排错说明见 `sdk/java/README.md`。

> 如果目标是 Android 这类无法附带独立进程的平台，需要用 gomobile 把 Go SDK 打成 `.aar`，或另行用 Netty + kcp-java 实现纯 Java 协议栈（需逐帧对齐 smux 格式，成本较高）。

## 5. 二进制打包

项目提供一键打包脚本，把 `console`、`edge-gateway`、`goshield-demo`、`shield-sidecar` 四个程序编译成可独立运行的二进制，并自动复制配置文件。

**Git Bash / Linux / macOS**：

```bash
./build.sh              # 默认 all，构建 linux / windows / darwin-amd64 / darwin-arm64
./build.sh linux        # 只构建 linux-amd64
./build.sh windows      # 只构建 windows-amd64
```

**Windows CMD**：

```bat
build.bat               # 默认 windows，构建四个 .exe
build.bat all
```

输出目录：

```
bin/linux-amd64/        console, edge-gateway, goshield-demo, shield-sidecar + deploy 配置
bin/windows-amd64/      console.exe, edge-gateway.exe, goshield-demo.exe, shield-sidecar.exe + deploy 配置
bin/darwin-amd64/       ...
bin/darwin-arm64/       ...
```

脚本优先使用环境变量 `GO_BIN` 指定 Go；未找到 `go` 命令时会自动使用本机便携版 Go（`C:\Users\Administrator\WorkBuddy AI\tools_clean_tmp\go\bin\go.exe`）。交叉编译时不需要在目标机器安装 Go——把对应目录整包拷到目标服务器即可按第 1、2 节启动。

> 生产发布建议加 `-ldflags="-s -w"` 去符号，进一步用 `garble` 混淆客户端 SDK；服务端二进制不需要混淆。

### 5.1 制作 Linux 完整发行包（推荐）

```bash
./package.sh v7        # 版本号可自定义；产物在 dist/
```

生成的 `dist/gameshield-linux-amd64-v7-<日期>.tar.gz`（同时有 `.zip`）是一键部署包，解压即用：

```bash
tar -xzf gameshield-linux-amd64-v7-20261130.tar.gz
cd gameshield-linux-amd64-v7-20261130
./start-console.sh     # 启动主控/调度/控制台，或 ./bin/console -c deploy/console.yaml
# 节点服务器上：./start-edge.sh
```

包内包含：

- `bin/`：五个 Linux/amd64 静态二进制（`console`、`edge-gateway`、`goshield-demo`、`shield-sidecar`、`geoip-check`，均为 755 可执行）+ 运行配置（`console.yaml`、`edge.yaml`、`geoip_cidr.csv`、`geoip_city.csv`）
- `deploy/`：`schema.sql`、`migration_v4.sql`、`migration_v5.sql`、`migration_v6.sql`、`migration_v7.sql`、配置模板与 GeoIP 表
- `sdk/`：Go SDK 源码、Java SDK 源码及预编译的 `gameshield-java-1.0.0.jar`
- `cmd/`、`internal/`、`go.mod`、`go.sum`：完整源码，便于二次开发或自行重编译（控制台前端含本地内置的 `web/vendor/tailwind.js`，**无需外网 CDN**）
- `README.md`、`DEPLOY.md`、`VERSION.txt`、`build.sh`、`smoke-test.sh`、`package.sh`

上传后先按第 1.1 节导入 Schema、修改 `deploy/console.yaml`，再执行 `./start-console.sh`；节点服务器只需 `bin/edge-gateway` 和 `deploy/edge.yaml`，也可直接用整包。

## 6. 端到端验证（每一步都有详细日志）

`smoke-test.sh` 会依次调用真实 HTTP 接口，逐步输出 `[STEP]` / `[OK]` / `[FAIL]` 日志，并在结束时汇总成功/失败数。**所有调用都会自动写入 `api_call_logs`，可在控制台「接口调用日志」页核对**。

前置条件：MySQL 已导入 `deploy/schema.sql`，`console` 已按第 1 节启动。

```bash
CONSOLE=http://127.0.0.1:8080 ADMIN=admin PASS='admin@2026' ./smoke-test.sh
```

验证步骤：

1. 健康检查 `/health`
2. 管理员登录 `/api/auth/login`
3. 查询 APP 列表
4. 创建一个测试 APP
5. 创建一个测试节点
6. 创建一条转发规则
7. 创建一个 GA 入口
8. 调用调度 API `/api/schedule`
9. 查询链路日志 `/api/logs/requests`
10. 查询接口调用日志 `/api/logs/api`
11. 查询接口统计 `/api/logs/api/stats`
12. 汇总通过/失败数量，失败时以非零码退出

输出示例：

```text
[STEP  1] 健康检查
[ OK  ] HTTP 200
[STEP  4] 创建测试 APP
[ OK  ] app_id=3  app_key=gs_xxxx
...
========== 汇总: 11 通过 / 0 失败 ==========
```

脚本会打印每个请求的 Method、URL、状态码和响应摘要，排障时不用再手工拼 curl。若某步失败，先看终端该步的响应体，再到控制台「接口调用日志」按路径过滤查看同一条调用记录的完整摘要。

## 7. Java APP 完整集成验证

`sdk/java/src/main/java/com/gameshield/IntegrationExample.java` 是一个带逐步日志的验证程序，按 `[STEP n]` / `[OK]` / `[FAIL]` / `[INFO]` 输出，用来确认 sidecar 与隧道是否真正打通。

**运行**（发行包里已带编译好的 jar 与 classes，无需自己编译）：

```bash
cd gameshield-linux-amd64-v8-<日期>          # 必须在这个根目录下（能看到 bin/ 和 sdk/）

java -jar sdk/java/target/gameshield-java-1.0.0.jar \
  <AppKey> <AppSecret> http://127.0.0.1:8080 bin/shield-sidecar
```

更省事的封装脚本（自动切目录、自动选 jar/classes、自动补 sidecar 后缀）：

```bash
./sdk/java/run.sh <AppKey> <AppSecret> http://127.0.0.1:8080
```

等价的 classes 方式（包内同样提供 `classes/` 目录）：

```bash
java -cp sdk/java/target/classes com.gameshield.IntegrationExample \
  <AppKey> <AppSecret> http://127.0.0.1:8080 bin/shield-sidecar
```

参数说明：

| 位置 | 含义 | 默认 |
|---|---|---|
| 1 | AppKey | 环境变量 `GS_APP_KEY` |
| 2 | AppSecret | 环境变量 `GS_APP_SECRET` |
| 3 | 调度地址 | `http://127.0.0.1:8080` |
| 4 | sidecar 路径 | 自动探测 `bin/shield-sidecar`（Windows 为 `.exe`） |
| 5 | ServiceID | `login` |
| 6 | 本地端口 | `7777` |

也支持命名参数：`--pubkey=<公钥hex> --scheduler=<地址> --sidecar=<路径> --service=login --port=7777`。

> **第三个参数贴成公钥也没关系**：64 位十六进制会被自动识别为「调度验签公钥」并 `publicKey()` 固定，后面的调度地址/路径自动顺延。
>
> **Linux 上没有 `.exe`**：写 `bin/shield-sidecar`。示例会自动探测 `bin/` 下的实际文件名，探测不到会列出 `bin/` 内容。
>
> **`ClassNotFoundException`**：说明当前目录不是发行包根目录（`sdk/java/target/classes` 不存在），先 `cd` 到包根目录，或改用 `java -jar`。
>
> **`UnknownHostException: console`**：`http://console:8080` 里的 `console` 只是示例主机名，本机部署请用 `http://127.0.0.1:8080`。
>
> 若中文日志显示为乱码，加 `-Dfile.encoding=UTF-8`（或 `export LANG=C.UTF-8`）。

**初始化失败怎么看**：示例会把 sidecar 的原始输出原样打印成 `[sidecar] ...`，并附在异常信息里。常见三类：

| 输出关键字 | 含义 | 处理 |
|---|---|---|
| `no available node (all circuits open)` | 调度成功但没下发节点 | 给 APP 绑定线路组；确认组内节点在线（心跳 <30s） |
| `scheduler failed` / `403` / `signature` | 调度被拒 | AppKey/AppSecret 不匹配，或 APP 已停用（重置密钥后旧密钥立即失效） |
| `no route` / `serviceid` | 没有对应转发规则 | 控制台「转发规则」新增该 ServiceID，协议 tcp |

需要自己重新编译时（目标 Java 8 必须加 `--release 8`）：

```bash
javac --release 8 -encoding UTF-8 -d sdk/java/target/classes sdk/java/src/main/java/com/gameshield/*.java
```

验证流程：

1. 检查参数是否齐全
2. 检查 sidecar 文件是否存在、可执行
3. 初始化 `GameShieldClient`（内部拉调度、验签、启动 sidecar）
4. `ping` 探活 sidecar，确认 stdout 协议正常
5. 分配本地 TCP 端口（smux 隧道建立成功）
6. 用 Java Socket 连接 `127.0.0.1:<本地端口>`，验证数据能进出隧道
7. 输出完成提示，并自动 `close()` 释放 sidecar 子进程

任何一步失败都会打印 `[FAIL]` 及原因后退出，可直接对照 `sdk/java/README.md` 的排错表。若第 6 步连接成功但没有回源数据，检查控制台「转发规则」的 `service_id` 是否与 Java 代码一致、协议类型（tcp/udp）是否匹配，再到「链路日志」查看该条流的 `upstream_*` 字段。

## 8. 接口调用日志（控制台可查）

从本版本起，控制中心对**每一次 HTTP 请求**记录一条 `api_call_logs`，包括：

| 字段 | 说明 |
|------|------|
| trace_id / called_at | 请求链路 ID 与毫秒级时间 |
| method / path / query | 请求方法、路径、查询串（敏感参数脱敏） |
| status / duration_ms | 响应状态码、处理耗时 |
| client_ip / source | 来源 IP；来源分类 `admin`/`schedule`/`node`/`unknown` |
| req_body / resp_body | 请求与响应摘要（截断到 1KB / 2KB） |
| error | 处理异常信息 |

- 敏感字段自动脱敏：`password`、`app_secret`、`secret`、`token`、`sig`、`signature`、`private_key`、`authorization` 等
- 日志由独立 Sink 异步批量落库，不阻塞业务响应；队列满时丢弃并计数，不影响主流程
- 查询接口：

  ```bash
  # 按路径 / 方法 / 状态 / 来源 / 时间段过滤
  curl 'http://console:8080/api/logs/api?path=/api/auth/login&status=200&limit=50' \
    -H "Authorization: Bearer <token>"
  # 最近 N 分钟的请求量 / 错误率 / 平均耗时 / 按来源分布
  curl 'http://console:8080/api/logs/api/stats?minutes=10' -H "Authorization: Bearer <token>"
  ```

- 控制台：登录 → **「接口调用日志」** 页签，可按路径、方法、状态、来源、时间过滤，点行查看请求/响应摘要详情；顶部卡片显示请求量、错误率、平均耗时及各来源调用量
- 与「链路日志」的分工：**链路日志**记录每条玩家隧道流的鉴权/ACL/回源明细；**接口调用日志**记录控制台/调度/节点上报等所有 HTTP 接口调用，两者互补，覆盖排障全链路

> 日志表增长较快，建议按周分区并保留 7~14 天；`api_call_logs` 写库失败不会回滚业务请求。

## 9. 上线顺序 Checklist

1. 导入 schema，创建 DB 账号
2. 生成并固定调度私钥、node_token、管理员密码，启动 console
3. 控制台新增节点 → 部署 edge-gateway → 确认心跳 Alive
4. 创建 APP、转发规则、ACL/CC 策略
5. 客户源站防火墙只放行节点出口 IP
6. 客户端集成 Go SDK 或 Java jar+sidecar，确认本地端口可连通
7. 控制台「链路日志」查看每条请求的鉴权、国家判定、CC、回源 IP/端口/耗时
8. 控制台「接口调用日志」确认第 4~7 步的每次 HTTP 调用都有记录（含状态码、耗时、请求/响应摘要）
9. 灰度一个节点观察，再全量切换

## 10. 多节点扩容与隔离

- 每台新节点重复第 2 节，登记时拿到不同 `node_id`；`node_token` 和 `kcp_key` 全集群一致
- `node_group` 可实现租户隔离：大客户用独立节点组，中小客户共享 `default` 组
- 调度只下发心跳新鲜的节点；`weight` 控制灰度权重，`load_pct` 由心跳上报自动参与排序
- 节点故障：30 秒无心跳自动离线并从调度列表移除；客户端侧还有握手竞速 + 30 秒熔断做二次保护

## 11. v4 监控与长连接功能

### 11.1 线路组（v5 起改为独占绑定）

> v5 已把「分组」升级为**线路组独占**：一个线路组只能绑定一个 APP 租户，并且按用户来源省份下发节点。详见 [第 12 节](#12-v5-线路组独占与按省份调度)。

- 节点组由「国家-地域」自动推导（如 `CN-cn-east`），新增节点时不填 `node_group` 即可，同时自动建同名线路组
- 控制台「APP 租户」页可直接看到每个租户的独占线路组与节点数(在线数)，并绑定/解绑
- 调度优先从独占线路组选节点，组内无健康节点时自动回退全部健康节点，保证可用性
- 自动绑定只在**空闲**组里选（`POST /api/groups/bind?app_id=1`），没有空闲组就跳过，不会抢占他人线路

### 11.2 租户监控（控制台「租户监控」页签）

每 APP 实时指标：带宽 bps、峰值 bps、连接数、活跃终端数、P95/P99、回源首字节 TTFB、错误率。

图表（纯 SVG，无外部 CDN）：实时带宽趋势、并发连接趋势、错误率趋势、来源终端分布、状态码分布、耗时分布、回源状态码、慢 URL（ServiceID）排行。

时间窗口：10 分钟 / 30 分钟 / 1 小时 / 6 小时 / 24 小时 / **近 7 天**（`minutes=10080`）。粒度自适应：≤60 分钟按分钟聚合，更长窗口按小时聚合，7 天最多 168 个点。

API：`GET /api/monitor/app?app_id=&minutes=`、`GET /api/monitor/apps?minutes=`。

### 11.3 回源耗时埋点

链路日志新增两个字段：

- `upstream_connect_ms`：TCP 三次握手 / UDP 建连耗时（已有）
- `upstream_first_byte_ms`：**从开始拨号到源站返回首字节的耗时（TTFB）**，网关用包装连接记录首次 Read
- `upstream_status`：从首包嗅探的 HTTP 状态码（非 HTTP 协议为 0），用于回源状态码图

三项均写入 `request_logs`，控制台链路日志详情 JSON 中可见 `origin_connect_ms` / `origin_first_byte_ms` / `origin_http_status`。

### 11.4 WebSocket / TCP 长连接 SDK

**Go**：

```go
gs := goshield.New(appKey, appSecret,
    goshield.WithSchedulerURL("http://console:8080"),
    goshield.WithTerminal(terminalID, "go", "1.0.0"),
)
gs.Start()

// TCP socket 长连接: 返回 net.Conn, 业务侧持有并读写
conn, err := gs.Dial("login")
defer conn.Close()

// WebSocket 长连接网关: 浏览器连 ws://127.0.0.1:8081/game
gs.StartLocalWS("login", 8081, "/game")
```

**Java**（sidecar 模式）：

```java
try (GameShieldClient gs = GameShieldClient.init(appKey, appSecret, opts)) {
    gs.startTCPLongConnection("login", 7777);   // TCP 长连接
    gs.startLocalWS("login", 8081, "/game");    // WebSocket 长连接
}
```

sidecar 命令新增 `ADD ws <ServiceID> <port> [path]`；`ADD tcp` 保持兼容（长连接语义）。

### 11.5 终端活跃上报

SDK 每 60 秒向 `POST /internal/terminal` 上报 terminal_id / client_type / version，控制台据此统计「终端活跃数」和「来源终端分布」（go/java/ws/android/ios/web）。未配置 `WithTerminal` 时 Go SDK 自动生成随机 ID。

## 12. v5 线路组独占与按省份调度

### 12.1 概念

- **线路组**：一组节点的线路集合，名字默认由节点的「国家-地域」推导（如 `CN-广东`）。新增节点时自动建组并纳入。
- **独占**：`line_groups.app_id` 非空即被该 APP 独占。一个线路组只能属于一个租户，不允许共用。
- **默认节点**：节点上的 `is_default=1` 标记，作为「本省无节点」时的兜底，一般每个线路组放 1~2 个全国优质节点。

### 12.2 控制台操作

1. 「节点集群」新增节点时填 **省份 / 城市**，需要兜底的勾选 **默认节点**。
2. 「APP 租户」列表可见每个租户的 **独占线路组** 与 **节点数(在线数)**。
3. 点「绑定线路组」选一个空闲组提交；若该组已被其他租户占用，接口返回 `409`，控制台提示「线路组已被占用」。
4. 「线路组管理」表可查看全部组：组名、覆盖省份、节点数(在线)、绑定 APP、说明。
5. 「解绑」后组回到空闲状态，其他租户可再绑定；删除 APP 会自动释放其线路组。

自动分配（可选）：`POST /api/groups/bind?app_id=1` 或 `POST /api/groups/bind-all`，只在空闲组里挑健康节点最多的绑定，**不会抢占**已占用的组。控制台启动时不做自动分配，避免抢走管理员预留的组。

### 12.3 按来源省份调度

调度请求进入后：

1. 解析来源 IP → 城市 → 省份（本地 CIDR 表优先，未命中走 `geoip_url`，`lang=zh-CN` 返回中文省名；再未命中查 `geo_city_province` 表）
2. 在该 APP 独占线路组内按三段式选节点：

| 顺序 | 条件 | `strategy` |
|------|------|-----------|
| 1 | 本省节点 + 默认节点 | `province+广东` |
| 2 | 组内无本省节点 → 仅默认节点 | `default` |
| 3 | 都没有 → 组内全部健康节点 | `fallback`（再兜底全集群 `all`） |

3. 结果按负载水位 + 权重排序，最多下发 8 个节点，Ed25519 签名返回。

**排查命令**：

```bash
# 看某个省份 + 某个 APP 会命中哪些节点、用了哪级策略
curl -s "http://127.0.0.1:8080/api/schedule/preview?app_id=1&province=广东" -H "Authorization: Bearer $TOKEN" | python3 -m json.tool

# 城市 → 省份映射是否正确
curl -s "http://127.0.0.1:8080/api/geo/province?city=深圳" -H "Authorization: Bearer $TOKEN"
```

### 12.4 GeoIP 数据准备

- `deploy/geoip_cidr.csv`：`CIDR,国家代码`（国家级，节点侧使用）
- `deploy/geoip_city.csv`：`CIDR,国家代码,城市,省份`（城市级，控制台按省份调度使用）
- `console.yaml` 的 `geoip_cidr_file` 支持逗号分隔多文件，默认 `"deploy/geoip_cidr.csv,deploy/geoip_city.csv"`
- 两个文件都兼容 UTF-8 BOM / CRLF，`#` 开头为注释；生产环境建议导入完整中国 IP 库（ip2region / 纯真库导出）后按格式追加
- 城市级表为空也能工作：直接走 `geoip_url`（ip-api.com）解析，结果缓存 24h

## 13. v6 大区调度与 GA 主用线路

### 13.1 线路模型

一个 APP 租户独占一条线路组，组内分三类资源：

| 组成 | 数据来源 | 作用 |
|------|---------|------|
| **主用 GA** | `line_groups.ga_endpoint_id` → `ga_endpoints` + `ga_port_mappings` | 阿里云 GA 加速入口，多个监听端口全部汇聚到同一个 SDK 节点 |
| **大区节点** | `nodes.node_group = 线路组名` 且 `node_role='primary'` | 按来源大区就近接入 |
| **默认节点** | 组内 `node_role='default'` | 该大区没有节点时兜底 |
| **备用节点** | `line_groups.backup_node_id` 或组内 `node_role='backup'` | 自购云服务器，仅主线路全部不可用时切换 |

**租户之间不共用**：`line_groups.app_id` 非空即被独占，绑定他人组返回 409；备用节点同样归属某个组，不会被其他租户调度到。

### 13.2 推荐拓扑

```
                    ┌── 阿里云 GA（华南）── 多端口 7001/7002/7003 ──┐
玩家（华南） ───────┤                                                ├──> SDK 节点 A（广州，primary/华南）
                    └── 直连兜底（A 的 9001）───────────────────────┘
玩家（华东） ─────── 阿里云 GA（华东）── 端口 7001 ──────────────────> SDK 节点 B（杭州，primary/华东）
玩家（其他） ─────── 默认节点 C（上海，default）
主线路全挂 ─────── 备用节点 D（自购云服务器，backup）
```

- 每个大区一个 GA 入口 + 一个 primary 节点，`ga_endpoints.area` 填对应大区
- 默认节点建议放在网络质量最好的机房，`node_role=default`
- 备用节点单独一台云服务器，`node_role=backup`，平时不承载流量

### 13.3 控制台操作顺序

1. **节点集群 → 新增节点**：填大区（华南）、角色（主节点/默认/备用）、省份（广东）、城市（广州）、归属线路组（如 `app1-line`）。
   同一租户的所有大区节点填**同一个线路组名**，即可跨大区归属同一条线路。
2. **GA 线路 → 新增 GA 入口**：填加速 IP、覆盖大区、回源 SDK 节点，端口映射按行填写：

   ```
   login:7001/tcp
   battle:7002/udp
   7003/tcp
   ```

   格式 `[业务ServiceID:]端口[/协议]`，省略业务表示该端口对任意业务可用。多个端口全部回源到所选节点。
3. **线路组管理 → 配置线路**：选择主用 GA 入口与备用 SDK 节点。
4. **APP 租户 → 绑定线路组**：选中该租户专属线路组（已占用会返回 409）。
5. **线路组管理 → 路由预览**：输入来源 IP 或省份，确认命中大区、策略与节点。

### 13.4 调度决策顺序

```
来源 IP → geoip 城市 → 省份 → 大区（内置七大区映射）
  1) 该大区 GA 入口（后端节点健康）        role=ga,      priority=1
  2) 该大区 primary 节点直连               role=primary, priority=2
  3) 该大区 default 节点                   role=default, priority=3
  4) 组内 default 节点（任意大区）          role=default, priority=4
  5) 组内 primary 节点（任意大区）          role=primary, priority=5
  6) 备用节点（仅 1~5 全空）               role=backup,  priority=6, fallback=true
  7) 全集群健康节点（最后兜底）             role=primary, priority=7
```

结果按 `priority` 升序、同优先级按负载升序，最多下发 8 个。GA 节点附带 `ports` 数组，SDK 按业务 ServiceID 选端口。

**大区划分**（`cn_area_provinces` 表可扩充）：

| 大区 | 覆盖省份 |
|------|---------|
| 华北 | 北京 天津 河北 山西 内蒙古 |
| 东北 | 辽宁 吉林 黑龙江 |
| 华东 | 上海 江苏 浙江 安徽 福建 江西 山东 |
| 华中 | 河南 湖北 湖南 |
| 华南 | 广东 广西 海南 |
| 西南 | 重庆 四川 贵州 云南 西藏 |
| 西北 | 陕西 甘肃 青海 宁夏 新疆 |
| 港澳台 | 香港 澳门 台湾 |

### 13.5 迁移与验证

```bash
mysql -u root -p gameshield < deploy/migration_v6.sql

# 确认新结构
mysql -u root -p gameshield -e "SHOW COLUMNS FROM nodes LIKE 'area'; SHOW COLUMNS FROM nodes LIKE 'node_role'; \
  SHOW COLUMNS FROM line_groups LIKE 'ga_endpoint_id'; SELECT COUNT(*) FROM cn_area_provinces;"

# 路由决策预览（省份）
curl -s "http://127.0.0.1:8080/api/schedule/preview?app_id=1&province=广东" -H "Authorization: Bearer $TOKEN" | python3 -m json.tool

# 路由决策预览（真实 IP，走完整 geoip 链路）
curl -s "http://127.0.0.1:8080/api/schedule/preview?app_id=1&ip=113.108.1.1" -H "Authorization: Bearer $TOKEN"
```

返回示例：

```json
{"app_id":1,"group":"app1-line","province":"广东","area":"华南","strategy":"ga+华南","fallback":false,
 "nodes":[{"role":"ga","priority":1,"via_ga":true,"node":{"name":"广州-1","area":"华南"},"ga":{"public_ip":"GA-IP","ports":[...]}},
          {"role":"primary","priority":2,"node":{"name":"广州-1","area":"华南"}}]}
```

### 13.6 v6 排障

| 现象 | 原因 / 处理 |
|------|------------|
| `strategy=backup` 且 `fallback=true` | 主线路全挂：检查该大区 GA 是否 enabled、回源节点心跳是否 <30s、primary/default 节点是否在线 |
| 一直走 `default` 而不是大区节点 | 节点 `area` 未填且 `province` 与 GeoIP 返回值不一致（需「广东」不是「广东省」）；或节点未归入该租户线路组 |
| GA 入口未命中 | `ga_endpoints.area` 与来源大区不一致；或 `line_groups.ga_endpoint_id` 未绑定（此时自动从组内节点上的 GA 择优） |
| 多个端口只有一个生效 | `ga_port_mappings` 是否全部 enabled；SDK 是否支持 `ports` 数组（旧版 SDK 只用 `tcp_port`） |
| 备用节点被正常下发 | 检查该节点 `node_role` 是否为 `backup`；`node_role=primary` 的节点会正常参与调度 |

### 13.7 「默认」大区与海外/港澳台兜底

控制台「覆盖大区」下拉第一项是 **默认（不限大区）**，含义与用法：

| 配置位置 | 选「默认」的效果 |
|---|---|
| 节点集群 → 所属大区 | 该节点不属于任何大区，**只有**在用户所在大区没有专属节点时才被选中；角色自动切为 `default` |
| GA 线路 → 覆盖大区 | 任意来源大区都可以走这个入口（「继承回源节点大区」则跟随回源节点） |
| 线路组 → 覆盖大区 | 仅作说明用途，不影响调度 |

典型的一条租户线路：

```
华南 primary(广州) ─┐
华东 primary(杭州) ─┼─ 同一线路组 app1-line
默认 default(香港) ─┤  ← 其他大区/无法识别省份的兜底
备用 backup(自购云) ─┘  ← 仅上面全挂时启用
```

省份无法识别时按国家代码归类（避免海外用户永远落到默认节点）：

| 来源 | 大区 |
|---|---|
| `HK` / `MO` / `TW` | 港澳台 |
| 其他非 CN 国家 | 海外 |
| `CN` / `ZZ`(未知) / 空 | 走「默认」兜底 |

验证：

```bash
# 海外 IP → 应命中 area=海外（若该大区有节点），否则落默认节点
curl -s "http://127.0.0.1:8080/api/schedule/preview?app_id=1&ip=8.8.8.8" -H "Authorization: Bearer $TOKEN"
# 显式指定国家
curl -s "http://127.0.0.1:8080/api/schedule/preview?app_id=1&province=&country=US" -H "Authorization: Bearer $TOKEN"
```

## 14. v7 全局异常通知与控制台改造

### 14.1 迁移

```bash
mysql -u root -p gameshield < deploy/migration_v7.sql

mysql -u root -p gameshield -e "SHOW TABLES LIKE 'alert%'; DESC alert_settings; DESC alert_logs;"
```

新增两张表：`alert_settings`（单行 `id=1`，保存 Bot Token / ChatID / 通知类型 / 总开关）与 `alert_logs`（异常明细、TG 投递状态、重试次数）。脚本幂等。

### 14.2 配置 Telegram 通知

1. Telegram 里找 `@BotFather` → `/newbot` → 拿到 Bot Token（形如 `1234567890:AAE...`）
2. 把 Bot 拉进目标群/频道，或先私聊 Bot 发一句话
3. 取 ChatID：`curl -s "https://api.telegram.org/bot<TOKEN>/getUpdates" | grep -o '"chat":{"id":-\?[0-9]*'`
   （群组 ID 为负数，如 `-1001234567890`）
4. 控制台「异常通知」页填入 Token 与 ChatID → 保存 → 点「发送测试通知」

对应的接口调用：

```bash
# 保存配置（token 留空表示不修改）
curl -s -X PUT http://127.0.0.1:8080/api/alerts/settings \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"enabled":true,"tg_token":"1234567890:AAE...","tg_chat_id":"-1001234567890","types":[]}'

# 立即测试
curl -s -X POST http://127.0.0.1:8080/api/alerts/test -H "Authorization: Bearer $TOKEN"

# 查最近日志
curl -s "http://127.0.0.1:8080/api/alerts/logs?level=critical&limit=20" -H "Authorization: Bearer $TOKEN"
```

### 14.3 异常类型与触发点

| 类型 | 默认级别 | 触发点 | 相关配置 |
|---|---|---|---|
| `node_offline` | critical | 后台心跳扫描（30s 周期）判定离线 | 节点心跳超时 |
| `node_online` | info | 离线节点恢复心跳 | — |
| `route_fallback` | critical | 调度降级到 default/backup（`fallback=true`） | 主线路 GA/节点健康 |
| `upstream_failed` | warning | 节点上报日志中回源失败 | 源站与节点网络 |
| `signature` | warning | 握手 HMAC 校验失败 / Nonce 重放 | `node_token`、时钟同步 |
| `cc_ban` | warning | CC 滑动窗口触发封禁 | APP 的 CC 阈值 |
| `country_deny` | info | 国家 ACL 拦截 | 国家 ACL 配置 |
| `tg_failed` | warning | Telegram 投递失败（自身告警） | Bot Token / ChatID / 网络 |
| `test` | info | 控制台手动测试 | — |

`types` 留空 = 通知**全部**异常，新增类型自动纳入；勾选后只推送选中类型。同一类型 **5 分钟内只发一条**，去重键为 `类型+APP+节点`，故障期不会刷屏。

### 14.4 Token 掩码规则

`GET /api/alerts/settings` 返回的 `tg_token` 形如 `1234567890:AAE***xyz`（保留头 10 位与尾 3 位）。前端提交时若该字段仍是掩码或为空，后端**保留原 Token**；只有提交一个不含 `***` 的新值才会覆盖。因此页面刷新后直接点保存不会把 Token 清空。

### 14.5 控制台界面改造（v7）

- **全宽布局**：`.content` 去掉 `max-width`，卡片网格 `auto-fit minmax(210px,1fr)`，大屏不再两侧留白
- **Tailwind CSS 本地内置**：`web/vendor/tailwind.js`（3.4.16，441KB）随二进制 embed，关闭 preflight 以免影响既有样式，**内网/离线环境可用**
- **节点表单精简**：只需选「大区 + 角色 + 线路组」，省份/城市/地域/国家/运营商全部由后端按大区推导；线路组不填自动归入 `默认-<大区>`
- **线路组独立管理**：卡片式列表，支持新增 / 修改（大区、说明）/ 删除（仅空闲组）/ 绑定节点 / 配置 GA 与备用节点 / 路由预览
- **国家 ACL 中文多选**：内置国家中文名表，支持搜索、全选、清空，提交仍为 ISO 代码
- **SDK 请求全量日志**：`/internal/terminal` 上报归类为 `sdk` 来源，「接口调用日志」可按来源筛选

### 14.6 v7 排障

| 现象 | 原因 / 处理 |
|---|---|
| 保存配置后 Token 变空 | 前端提交了 `***` 掩码值；确认 `types` 与 token 字段同时提交，或直接用 PUT 接口传真实 Token |
| 测试通知返回 400 | `tg_chat_id` 未填 / Bot 未与目标会话建立对话；群组 ID 必须是负数 |
| TG 一直投递失败 | 服务器无法访问 `api.telegram.org`（需出网或代理）；`alert_logs` 里会有 `tg_failed` 记录 |
| 通知太吵 | 在「通知类型」里取消勾选低优先级类型（如 `country_deny`、`node_online`），或直接关闭总开关 |
| 某类异常从不通知 | 该类型未勾选；或去重窗口内已发过（5 分钟） |
| 页面样式错乱 | 确认 `web/vendor/tailwind.js` 已随包打入；浏览器强制刷新清缓存 |

### 14.7 GA 端口映射表单（结构化输入）

端口映射不再手填文本，改为逐行配置：

| 列 | 规则 |
|---|---|
| 业务ID | 可留空 = 该端口对任意业务可用；最长 64 字符 |
| 端口 | 纯数字，1-65535（输入框只接受数字，前端 `inputmode=numeric`） |
| 协议 | 下拉二选一：**TCP** / **UDP**，不接受其他值 |

- 同一协议下端口不可重复（`7001/tcp` + `7001/tcp` 会被拒绝）；不同协议可同端口（`7001/tcp` + `7001/udp` 合法）
- 前端与后端双重校验，后端返回 422 并给出具体是第几行出错
- 「国家代码」字段已从表单移除（GA 入口国家固定 CN，由后端默认值处理，不再需要人工填写）
- 保存后仍会回填 `tcp_port`/`udp_port`，兼容只认这两个字段的旧版 SDK

## 15. 本地 IP 库（离线 GeoIP）

三方 IP 接口（ip-api 等）免费额度只有 45 次/分钟，真实上量后必然被限速，还会给调度链路增加 100~800ms 延迟。**生产环境建议完全本地化**。

### 15.1 解析优先级

```
本地 CIDR 覆盖表 (geoip_cidr_file)   ← 自定义修正, 排序后二分查找
        ↓ 未命中
本地 mmdb 库 (geoip_mmdb_file)       ← 整库离线, 无任何网络请求
        ↓ 未命中
内存缓存 (正缓存 24h / 负缓存 10min)
        ↓ 未命中
三方接口 (geoip_url)                 ← 限速 + 熔断 + 并发合并; 留空则完全禁用
```

### 15.2 下载本地库

任意 **MaxMind DB (.mmdb)** 格式都可以直接使用：

| 库 | 覆盖 | 获取方式 | 备注 |
|---|---|---|---|
| GeoLite2-City | 全球城市/省份 | maxmind.com 免费注册后下载 | 含中文名（`zh-CN`），推荐 |
| GeoLite2-Country | 全球国家 | 同上 | 只做国家 ACL 时够用 |
| ip2location LITE DB11 | 全球城市 | ip2location.com 免费注册 | 省名为英文，会自动归一化为中文 |
| DB-IP Lite City | 全球城市 | db-ip.com（CC-BY） | 免费可商用 |

放到 `deploy/` 下并配置：

```yaml
geoip_mmdb_file: "deploy/GeoLite2-City.mmdb"
geoip_url: ""            # 关掉三方, 完全不依赖外网
geoip_api_qpm: 40        # 若保留三方, 每分钟上限
geoip_api_timeout: "800ms"
```

> GeoLite2-City 约 60MB，随包发布会撑大体积，所以**不打进发行包**，请单独上传到服务器。

### 15.3 验证

```bash
# 1) 库概况 (是否加载成功 / 是否还依赖三方)
./bin/geoip-check -mmdb deploy/GeoLite2-City.mmdb

# 2) 指定 IP 验证 (国家 / 省份 / 城市 / 大区 / 命中来源 / 耗时)
./bin/geoip-check -mmdb deploy/GeoLite2-City.mmdb -ip 113.108.1.1 -ip 8.8.8.8

# 3) 对比三方结果 (仅核对用)
./bin/geoip-check -mmdb deploy/GeoLite2-City.mmdb -url "http://ip-api.com/json/{ip}?lang=zh-CN" -ip 113.108.1.1

# 4) 控制台在线验证
curl -s "http://127.0.0.1:8080/api/geo/stats" -H "Authorization: Bearer $TOKEN"
curl -s "http://127.0.0.1:8080/api/geo/lookup?ip=113.108.1.1" -H "Authorization: Bearer $TOKEN"
```

`/api/geo/lookup` 返回示例：

```json
{"ip":"113.108.1.1","country":"CN","province":"广东","city":"广州","area":"华南","source":"mmdb"}
```

`source=mmdb` 表示完全本地命中；若大量出现 `api`，说明本地库没加载成功（检查路径与权限）。

### 15.4 性能与容量

- CIDR 表加载时排序成「有序区间 + 前缀最大 end」，查询走二分 + 少量回溯
- 实测：**20 万行加载 ~150ms，单次查询 ~0.25µs**（`go test ./internal/geoip -run TestLargeTable -v` 可复现）
- mmdb 查询为纯内存二分树，单次 1~3µs，无锁可并发
- 缓存上限 20 万条，超出自动清空重建，避免长期运行内存膨胀

### 15.5 三方兜底的安全网

即使保留 `geoip_url`，上量后也不会拖垮调度：

| 机制 | 行为 |
|---|---|
| 令牌桶限速 | `geoip_api_qpm`（默认 40/分钟，突发 ≤10）；超限**立即**按未知返回，不阻塞请求 |
| 熔断 | 连续 5 次失败后 60 秒内不再请求，避免接口挂掉时每次调度都等超时 |
| 并发合并 | 同一 IP 的并发调度只发一次请求，其余共享结果 |
| 负缓存 | 未识别结果缓存 10 分钟，防止异常 IP 反复触发查询 |
| 短超时 | 默认 800ms，可通过 `geoip_api_timeout` 调整 |

## 16. 常见问题

| 现象 | 排查方向 |
|------|---------|
| console 启动失败 | DSN 是否正确、MySQL 是否可达、`node_token` 是否为空 |
| 节点一直离线 | `node_id` 是否存在于控制台、`node_token` 是否一致、节点能否访问 `console:8080` |
| 客户端报 `scheduler failed` | AppKey/AppSecret 错误、时间戳偏差 > 60s、无健康节点、网络不通 |
| 客户端报 `调度成功但下发 0 个节点` | 请求本身通了，是「没节点可给」。看报错里带出的线路组名，按 16.1 逐项核对 |
| 报错里出现 `%!w(<nil>)` | 旧版 SDK 的格式化缺陷（`err` 为 nil 却用 `%w` 打印）。升级到 v8 当前版本后，同样的场景会明确提示「下发 0 个节点」并带出线路组名 |
| 调度验签失败 | `scheduler_private_key` 变更后未同步公钥；用 `/api/schedule/pubkey` 重新获取 |
| 链路日志显示 `no route` | ServiceID 与控制台转发规则不一致，或规则协议类型（tcp/udp）不匹配 |
| 回源失败 | 节点到源站网络不通、源站防火墙未放行节点 IP、PP/TOA 模式与源站配置不匹配 |
| UDP 不通 | 节点与客户端 `kcp_key` 不一致、UDP 9002 被防火墙拦截、Java 侧未开启 `enableUDP` |
| 只用 TCP，能不能不装 sidecar | 不能。sidecar 承载整条隧道协议（握手/smux/本地端口桥接），不是只为 UDP 存在；但可以 `enable_udp: false` 关掉 UDP 链路，省端口和 `kcp_key`。详见 `sdk/java/INTEGRATION.md` 第 3.6 节 |
| 启动日志没有 `udp listening` | 正常：`deploy/edge.yaml` 里 `enable_udp: false`，只提供 TCP 隧道 |
| GA 入口不出现在调度结果 | 后端节点心跳是否新鲜、入口是否 enabled、TCP/UDP 监听端口是否已填、GA 回源端口是否在 `ga_backend_tcp_listen` 中监听 |
| 经 GA 的连接拿到的是节点 IP 而非玩家 IP | GA 终端节点组未开启 Proxy Protocol，或回源到了直连端口 9001 而非 GA 专用端口 |
| smoke-test 某步 `401` | `ADMIN` / `PASS` 参数与启动 console 时的 `ADMIN_PASSWORD` 不一致；登录接口在「接口调用日志」中可见失败摘要 |
| 绑定线路组返回 `409` | 该线路组已被其他 APP 独占；先在原租户「解绑」，或新建一个线路组 |
| APP 绑定后调度不到节点 | 组内节点是否在线（心跳 <30s）、节点 `node_group` 是否等于线路组名（控制台「归组」按钮）；用 `/api/schedule/preview` 看策略 |
| 大区调度一直走 `default` | 节点 `area` 未填且 `province` 与 GeoIP 返回值不一致（需「广东」不是「广东省」）；或该大区没有 primary 节点 |
| 备用节点被正常下发 | 检查节点 `node_role`，只有 `backup` 才会被限制为「仅主线路异常时下发」 |
| 控制台「接口调用日志」没有数据 | 确认 `cmd/console/main.go` 调用了 `srv.StartBackground(ctx)`；数据库已导入含 `api_call_logs` 的新 schema；日志队列每 2~5 秒批量落库，刚启动请稍等 |
| 接口调用日志中敏感值仍是明文 | 检查 `internal/console/api_log.go` 的 `sensitiveKeys`，新增自定义字段时把 key 加入脱敏表 |
| 保存端口映射返回 422 | 按提示看第几行：端口必须是 1-65535 的数字、协议只能 TCP/UDP、同协议端口不能重复 |
| GA 表单没有「国家代码」了 | 已移除，后端固定 `CN`；国家 ACL 仍按来源 IP 的实际国家生效 |
| 节点选「默认」后角色变灰 | 预期行为：默认大区节点只能做兜底，角色被强制为 `default` |
| 用户都落到默认节点 | 该大区没有 primary 节点，或 IP 库解析不出省份（用 `/api/geo/lookup` 看 `province`） |
| `/api/geo/stats` 显示 `cidr_ranges=0, mmdb_files=0` | 本地库路径不对或文件不存在；用 `./bin/geoip-check -mmdb <路径>` 单独验证 |
| 本地库已加载但仍大量 `source=api` | 该 IP 段不在库里（换更全的库），或 `geoip_cidr_file` 里的错误条目覆盖了 mmdb 结果 |

### 16.1 「调度成功但下发 0 个节点」怎么查

这条报错的意思是：**请求已经到达 console，密钥和签名都没问题，只是没有节点可以下发**。
所以不要再去改 `app_secret` 或 `scheduler_private_key`，按下面的顺序查。

**第 0 步：先看报错自带的线索**

v8 当前版本的报错长这样，括号里的内容就是答案：

```
goshield: 调度成功但下发 0 个节点 — 线路组「华南-游戏A」内没有在线节点。
请确认：1) 节点已「归组」到该线路组（控制台线路组详情的「归组」按钮，写入 nodes.node_group）；
2) 节点进程已启动且心跳正常（Alive=true，30s 内上报过）；3) 节点 status=online
```

- 报错里**没有组名** → 该 APP 未绑定线路组，走的是「全集群兜底」，说明整个集群都没有在线节点 → 跳到第 1 步
- 报错里**有组名** → APP 已绑定线路组，问题在这个组里 → 跳到第 2 步

**第 1 步：确认有节点在跑**

```bash
# 节点进程是否活着
ps aux | grep edge-gateway | grep -v grep

# 节点是否真的起来了（kcp_key / node_token 都过了才会到这一步）
./start-edge.sh
```

控制台「节点集群」页应能看到该节点，`Alive` 列为绿色（30 秒内有心跳）。
如果进程在跑但控制台一直显示离线，说明节点连不上 console：

```bash
curl -sS -m 3 http://127.0.0.1:8080/api/schedule/pubkey   # 从节点机器上执行
```

**第 2 步：确认节点「归」到了这个线路组**

线路组成员关系存在 `nodes.node_group` 字段，必须**完全等于**线路组名（区分大小写、不能有多余空格）。
最常见的错误是：节点建好了、线路组也建好了、APP 也绑定了，但**从来没有把节点归组**——组里是 0 个节点。

在控制台「线路组」详情里点「归组」选中该节点即可。或者直接查库确认：

```sql
-- 该 APP 绑的组名
SELECT a.id, a.name, g.name AS group_name
FROM apps a LEFT JOIN line_groups g ON g.app_id = a.id
WHERE a.app_key = '<你的 app_key>';

-- 组里到底有几个节点、几个在线
SELECT node_group, COUNT(*) AS total,
       SUM(status='online' AND last_seen > NOW() - INTERVAL 30 SECOND) AS alive
FROM nodes GROUP BY node_group;
```

如果 `group_name` 有值、但 `node_group` 里查不到同名分组 → 就是没归组，这是绝大多数情况。

> **v8 修复说明**：早期版本调度按 `CONCAT(country,'-',region)` 匹配组名（只对自动生成的「CN-华南」这类组名有效），
> 用户在控制台自建的组名（如「华南-游戏A」）永远匹配不到，表现就是「绑定成功但一个节点都不下发」。
> 现已改为按 `nodes.node_group` 精确匹配，未命中再回退旧口径兼容历史数据。

**第 3 步：用预览接口一次看全决策链路**

不用起 Java，直接用控制台的「调度预览」（或 curl）：

```bash
# 看某个 APP + 某个来源 IP 会怎么走
curl -sS "http://127.0.0.1:8080/api/schedule/preview?app_id=1&ip=113.108.1.1" \
  -H "Cookie: <登录后的 cookie>"
```

返回里的 `strategy` 为空、`nodes` 为空、`reason` 有值 → 就是本次要查的问题。
`group` 有值但 `nodes` 为空 → 组里没节点；`group` 为空且 `nodes` 为空 → 全集群没节点。

**第 4 步：节点在线、也归组了，还是空**

看节点的 `area` / `role` 是否和来源大区对不上。这种情况不会返回空列表（会退到默认节点或备用节点），
所以如果真返回空，只可能是「组内一个健康节点都没有」。再确认：

```sql
SELECT id, name, node_group, status, node_role, area, province, last_seen,
       last_seen > NOW() - INTERVAL 30 SECOND AS alive
FROM nodes WHERE node_group = '<线路组名>';
```

- `status` 不是 `online` → 节点被手动下线了
- `last_seen` 是很久以前 → 心跳没上来（节点到 console 的 `/internal/node/heartbeat` 不通）
- `alive = 0` → 同上，心跳超时

**一句话总结**：这条报错 = 「节点没起来」或「节点没归组」，与密钥无关。

## 17. 多调度中心（主备 / 多活）

调度中心**不是只能有一台**。客户端支持配置多个地址，按顺序尝试，前一个不可用自动切下一个。
同时客户端会「粘」在最近一次成功的那个上，正常情况下只打一个地址，不会每次都从故障地址开始试。

### 17.1 客户端怎么配

Java：

```java
// 逗号分隔
new GameShieldClient.Options()
    .scheduler("https://shield-a.yourgame.com,https://shield-b.yourgame.com");

// 或链式
new GameShieldClient.Options()
    .schedulers("https://shield-a.yourgame.com", "https://shield-b.yourgame.com");
```

Go / sidecar：

```bash
# sidecar 命令行
./bin/shield-sidecar -key <k> -secret <s> \
  -scheduler "https://shield-a.yourgame.com,https://shield-b.yourgame.com"

# 或环境变量（不用改启动参数）
export GS_SCHEDULER="https://shield-a.yourgame.com,https://shield-b.yourgame.com"
```

```go
// Go SDK
goshield.New(key, secret,
    goshield.WithSchedulerURLs("https://a.example.com", "https://b.example.com"))
```

客户端地址也可以完全不写死：见 `sdk/java/INTEGRATION.md` 第 3.4 节的五级配置解析
（代码 → 系统属性 → 环境变量 → `gameshield.properties` → 默认值）。

### 17.2 服务端怎么部署

多个调度中心 = **多台 console 实例，共用同一个 MySQL**。三种形态：

| 形态 | 做法 | 优缺点 |
|------|------|--------|
| 客户端直连多地址 | 客户端配 2~3 个 console 公网地址 | 最简单，无需额外组件；客户端需感知地址变更 |
| 前面挂负载均衡 | 客户端只配 LB 域名，LB 后挂多台 console | **推荐**，客户端无感，扩容只加机器 |
| 多地域多活 | 每个地域一台 console + 各自公网地址 | 就近接入，延迟最低；运维成本最高 |

### 17.3 多实例必须一致的配置项

这一节最容易踩坑。以下配置在**所有 console 实例上必须完全相同**，否则会出现
「换一个实例就验签失败」「节点忽上忽下」这类诡异问题：

| 配置项 | 位置 | 不一致的后果 |
|--------|------|------------|
| `scheduler_private_key` | `deploy/console.yaml` | 调度响应签名不同，固定了公钥的客户端会验签失败 |
| `node_token` | `deploy/console.yaml` | edge 节点连到哪台，就必须和那台的 token 对得上，否则一直离线 |
| 数据库连接 | `deploy/console.yaml` | 必须指向同一个库，否则调度结果不一致 |
| `admin_password` | 环境变量 `ADMIN_PASSWORD` | 控制台登录态不通用，不影响调度 |

`kcp_key` 不在这里——它在各节点的 `deploy/edge.yaml`，但**所有节点必须填同一个值**，
且与客户端 `Options.kcpKey()` 一致。

`node_token` 的坑最隐蔽：如果客户端直连多地址、节点各自指向不同实例，而这些实例的
`node_token` 不同，节点就会轮流「上线—离线」。用 LB 时天然一致；直连多地址时务必统一。

### 17.4 验证

```bash
# 1) 每个实例都要能正常应答调度
for u in https://shield-a.yourgame.com https://shield-b.yourgame.com; do
  echo "== $u"
  curl -sS "$u/api/schedule/pubkey"
done

# 2) 公钥必须一致（固定了公钥的客户端才不会验签失败）
#    输出里的 public_key 各实例应完全相同

# 3) 客户端切一个地址下来，看是否自动切换
#    关掉 shield-a 后，客户端日志应出现：
#    [goshield] 调度中心 https://shield-a.yourgame.com 不可用, 尝试下一个: ...
#    [goshield] 已切换到调度中心 https://shield-b.yourgame.com
```

### 17.5 客户端侧的回退链

调度中心全部不可用时，客户端不会立刻失败，而是按下面的顺序继续找节点：

```
调度中心 1 → 调度中心 2 → … → OSS 静态种子（ossSeed）→ 内置 Anycast IP（anycast）
```

后两级是可选的，配了就多两层保险。纯客户端部署（无 OSS）时，建议至少配 2 个调度地址。
