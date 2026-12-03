# GameShield Java SDK 集成手册

面向 **APP 开发方**。看完这一份就能接完，不需要了解游戏盾内部协议。

- [1. 你要拿到的包](#1-你要拿到的包)
- [2. 怎么给开发方](#2-怎么给开发方)
- [3. 集成步骤（5 分钟）](#3-集成步骤5-分钟)
- [4. 切后台会不会断？](#4-切后台会不会断)- [5. 断了怎么重连（三层机制）](#5-断了怎么重连三层机制)
- [6. WebSocket 长连接能不能一直保持](#6-websocket-长连接能不能一直保持)
- [7. 上线检查清单](#7-上线检查清单)
- [8. 排障](#8-排障)
---

## 1. 你要拿到的包

`gameshield-sdk-java-1.0.0.zip`，解压后：

```
gameshield-sdk-java-1.0.0/
├── lib/
│   └── gameshield-java-1.0.0.jar      ← Java SDK，零第三方依赖，Java 8+
├── bin/
│   ├── linux-amd64/shield-sidecar
│   ├── linux-arm64/shield-sidecar
│   ├── windows-amd64/shield-sidecar.exe
│   ├── darwin-amd64/shield-sidecar
│   └── darwin-arm64/shield-sidecar
├── examples/
│   ├── GameShieldDemo.java            ← 照抄这个就行
│   └── run-demo.sh
├── INTEGRATION.md                     ← 本文件
└── README.txt
```

只有 **两样东西** 需要进你的 APP：`lib/*.jar` 和对应平台的 `shield-sidecar`。

### 为什么有个 sidecar 进程

协议栈（调度验签、HMAC 握手、smux 多路复用、KCP+AES+FEC）用 Go 实现，编译成独立小进程。
Java 侧只负责启动它、通过 stdin/stdout 下命令。好处：

- 协议永远和 Go/其他语言 SDK 一致，不会出现 Java 侧帧格式对不齐
- 协议升级只换 sidecar 二进制，Java 代码不用动
- sidecar 只监听 `127.0.0.1`，不占公网端口，也不暴露节点 IP

**代价**：目标平台必须允许启动子进程。所以 **Android / iOS 用不了这个方案**（见 4.3）。

---

## 2. 怎么给开发方

### 2.1 打包

在服务端项目根目录执行：

```bash
./package-sdk.sh 1.0.0
# 产物: dist/gameshield-sdk-java-1.0.0.zip
```

脚本会交叉编译 5 个平台的 sidecar，并编译 Java SDK（`--release 8`，Java 8/11/17/21 都能跑）。

### 2.2 交付

把 zip 发给 APP 开发方即可，**不需要给控制台账号，也不需要给节点 IP**。

开发方只需要两样信息，从控制台「APP 租户」里取：

| 信息 | 从哪来 | 说明 |
|------|--------|------|
| `AppKey` | 控制台「APP 租户」列表 | 可公开写在客户端里 |
| `AppSecret` | 创建租户时显示一次 | **敏感**，建议做混淆/从服务端下发 |
| 调度地址 | 你的 console 公网地址 | 如 `https://shield.yourgame.com` |

> AppSecret 一旦泄露，别人可以伪造你的客户端接入。建议：
> 客户端里只放混淆后的值，或启动时从你自己的游戏登录服下发（推荐）。

---

## 3. 集成步骤（5 分钟）

### 3.1 放文件

```
你的APP安装目录/
├── 你的APP.jar
├── gameshield-java-1.0.0.jar
└── bin/
    └── shield-sidecar            (Windows: shield-sidecar.exe)
```

`bin/` 必须和你的 APP 一起分发，安装包要带上。

### 3.2 写代码

```java
import com.gameshield.GameShieldClient;

public class GameMain {
    private GameShieldClient gs;

    public void onAppStart() {
        GameShieldClient.Options opts = new GameShieldClient.Options()
                .sidecar("bin/shield-sidecar")        // Windows 加 .exe
                .scheduler("https://shield.yourgame.com")
                .kcpKey("<节点 edge.yaml 的 kcp_key>");  // 只用 TCP 可省略

        gs = GameShieldClient.init(appKey, appSecret, opts);

        // ServiceID 必须与控制台「转发规则」里配的一致
        gs.startLocalPort("login", 7777);    // TCP
        gs.startLocalUDP("battle", 7778);    // UDP（KCP 加速）
    }

    public void connectGameServer() throws IOException {
        // 唯一要改的地方：原来连游戏服务器域名，现在连本地端口
        Socket s = new Socket("127.0.0.1", 7777);
        // 之后读写协议完全不变
    }

    public void onAppExit() {
        if (gs != null) gs.close();
    }
}
```

**改动量**：业务代码里只把「服务器地址」换成 `127.0.0.1:本地端口`，协议、封包、心跳都不用动。

### 3.3 验证

```bash
# 在开发机上跑通
./examples/run-demo.sh <AppKey> <AppSecret> http://127.0.0.1:8080
```

成功输出：

```
[sidecar] [goshield] tunnel established via 43.163.238.95 (rtt 0ms)
[sidecar] [goshield] service "login" (tcp) -> 127.0.0.1:7777
[demo] 本地端口已连通: 127.0.0.1/127.0.0.1:7777
```

`init` 到可用约 **200ms**，建议放在启动画面期间做。

### 3.4 调度中心：可以配多个，也不用写死

**调度中心不只能填一个。** 支持主备/多活，按顺序尝试，前一个不可用自动切下一个：

```java
// 写法一：逗号分隔
.scheduler("https://shield-a.yourgame.com,https://shield-b.yourgame.com")

// 写法二：链式传参
.schedulers("https://shield-a.yourgame.com", "https://shield-b.yourgame.com")
```

行为细节：

- 客户端会**粘在最近一次成功的那个**上，正常情况下永远只打一个地址，不会每次都从故障地址开始试
- 某个地址超时/5xx 时，顺延到下一个，并在日志里打印 `已切换到调度中心 <url>`
- 全部不可用时，才回退 OSS 静态种子 → 回退内置 Anycast IP
- 每 60 秒的种子刷新会重新尝试，故障恢复后自动切回去

**地址也不必写死在代码里。** 按下面的优先级解析，改任何一项都不用重新打包 APP：

| 优先级 | 方式 | 示例 |
|---|---|---|
| 1 | 代码里显式设置 | `.scheduler("https://...")` |
| 2 | JVM 系统属性 | `java -Dgs.scheduler=https://a.com,https://b.com -jar app.jar` |
| 3 | 环境变量 | `GS_SCHEDULER=https://a.com,https://b.com` |
| 4 | 配置文件 | 工作目录下 `gameshield.properties` |
| 5 | 内置默认 | `http://127.0.0.1:8080`（仅本机调试用） |

`gameshield.properties` 放在 APP 可执行文件同目录，UTF-8 编码：

```properties
# 多个用逗号分隔
scheduler=https://shield-a.yourgame.com,https://shield-b.yourgame.com
# sidecar 路径同样可覆盖
sidecar=bin/shield-sidecar
```

> **推荐做法**：代码里什么都不写，把地址放 `gameshield.properties`。
> 这样换调度中心、加机器，运维改一行配置重启 APP 就行，不需要重新发版。

### 3.5 服务端要怎么部署「多个调度中心」

多个调度中心 = 多台 console 实例，**共用同一个 MySQL**。三种常见形态：

| 形态 | 做法 | 适用 |
|---|---|---|
| 客户端直连多地址 | 客户端配 2~3 个 console 公网地址 | 最简单，无需额外组件 |
| 前面挂负载均衡 | 客户端只配 LB 域名，LB 后挂多台 console | 推荐，客户端无感 |
| 多地域多活 | 每个地域一台 console + 各自公网地址，客户端全配上 | 就近接入 |

无论哪种，**这几项在所有 console 实例上必须完全一致**，否则会出现「换一个实例就验签失败 / 节点掉线」：

- `scheduler_private_key`（调度响应签名私钥）
- `node_token`（节点接入令牌）
- 数据库连接（指向同一个库）
- `kcp_key` 不在这里，它在各节点的 `edge.yaml` 里，但所有节点必须一致

`node_token` 尤其容易踩：edge 节点的 `console_url` 指向哪台实例，就必须和那台的 `node_token` 对得上。用 LB 时天然一致；客户端直连多地址时，要让所有实例用同一个值。

### 3.6 只用 TCP，还要不要 sidecar？

**要。** 这一点最容易误会——sidecar 不是因为 UDP 才存在的，它承载的是**整条隧道的协议栈**。
TCP 隧道本身就需要这些，全都跑在 sidecar 里：

| sidecar 做的事 | 和 UDP 有关吗 |
|---|---|
| 拉调度、验签、选节点、弱网重连 | 无关 |
| 32 字节动态握手头（HMAC-SHA256 + 时间戳 + nonce，防重放） | 无关 |
| smux 多路复用（一条 TCP 连接里跑多条业务流） | 无关 |
| 监听 `127.0.0.1:7777` → 建 stream → 双向桥接 | 无关 |
| KCP + AES + FEC（UDP 加速） | **只有这一项有关** |

Java 侧要想不用独立进程，只有两条路：

| 方案 | 独立进程 | 工作量 | 说明 |
|---|---|---|---|
| **A. sidecar（现状）** | 是 | 已完成 | 6MB 单文件、5 平台现成、协议升级只换二进制 |
| B. Go 编成 `.so`/`.dll`（`-buildmode=c-shared`）+ JNA | 否，进程内加载 | 中 | 需要各平台 cgo 工具链；多一个 JNA 依赖；Go→Java 的日志回调要自己做 |
| C. 纯 Java 重写协议栈 | 否 | 大 | 要逐字节对齐 smux 帧格式与 AES 块加密，风险高、后续协议升级要维护两套，**不建议** |

**推荐还是 A。** 代价其实很小：

- 一个 6MB 的静态二进制，随 APP 一起装
- 常驻内存十几 MB 量级，每个 APP 进程一个
- **不占任何公网端口**，只监听 `127.0.0.1` 的本地端口
- 随 APP 退出自动结束（stdin EOF + shutdown hook 双保险），不会留孤儿进程

如果你们确实想彻底去掉这个进程，走 B 方案我可以单独做一版，但需要先确认目标平台的 cgo 工具链（尤其 Windows 要 mingw）。

#### 纯 TCP 时顺手能做的简化

虽然 sidecar 省不掉，但**只用 TCP 可以把 UDP 那条链路关掉**，省一个 socket、一次节点竞速，也不再需要 `kcp_key`：

客户端：

```java
new GameShieldClient.Options()
    .enableUDP(false)      // 不建 KCP 隧道，startLocalUDP 会报错，别调它
```

节点侧（`deploy/edge.yaml`）：

```yaml
enable_udp: false     # 不监听 udp_listen:9002，kcp_key 可以不填
kcp_key: ""           # 关闭 UDP 后这一项不再校验
```

`./start-edge.sh` 会跳过 `kcp_key` 检查，直接提示「仅 TCP 隧道」。

> 注意：关掉 UDP 后 `startLocalUDP()` 会抛 `UDP acceleration disabled`。
> 纯 TCP 业务不要再调这个 API，只调 `startLocalPort()`。

---

## 4. 切后台会不会断？

分三种情况，结论不一样：

### 4.1 PC / 服务端 Java（进程不退出）

**不会断。** 只要进程还在跑：

- sidecar 子进程还在
- 隧道还在，`mbbLoop` 每 3 秒探测一次链路质量
- 本地端口 `127.0.0.1:7777` 一直在监听

窗口最小化、失去焦点、锁屏都不影响。

### 4.2 进程被系统挂起 / 冻结（移动端、笔记本休眠）

**连接会断，但 SDK 会自动恢复。**

进程被冻结时 socket 被系统回收，隧道随之断开。恢复后：

- sidecar 内部的 `mbbLoop` 发现隧道已死，自动重建（**3 秒内**）
- 本地端口 `127.0.0.1:7777` 依然存在（sidecar 进程没死的前提下）
- **已建立的业务连接不会自动复活** —— 它是绑在旧隧道上的一条流，游戏侧需要重连本地端口

所以「回前台」的正确写法是：

```java
public void onAppForeground() {
    if (gs == null) { onAppStart(); return; }
    if (!gs.isHealthy()) gs.restartIfDead();   // sidecar 进程被杀过就重启并重放端口
    reconnectGameSocket();                     // 游戏长连接重连本地端口
}
```

### 4.3 进程被系统杀掉（内存回收、用户强杀）

**断。** 需要重新 `init()`。

- 如果是**正常退出**（JVM 走完）：`close()` 或 shutdown hook 会收掉 sidecar，不留孤儿进程
- 如果是**异常退出**（强杀）：sidecar 会因 stdin 管道关闭读到 EOF 自行退出，同样不留孤儿
- 重启后重新 `init()` 即可，约 200ms

> **Android / iOS 注意**：这两个平台**不能启动外部可执行文件**，sidecar 方案不可用。
> 需要改用 gomobile 把 Go SDK 编成 `.aar`（Android）或 `.framework`（iOS），
> 对外 API 与 Java 版一一对应。这部分不在本 SDK 范围内，需要单独构建。

### 4.4 一句话总结

| 场景 | 连接状态 | 要不要写代码 |
|------|---------|------------|
| PC 切后台 / 最小化 | 保持 | 不用 |
| 系统休眠唤醒 | 隧道自动重建（3s 内），业务连接要重连 | `onAppForeground` 重连本地端口 |
| 进程被杀后重启 | 全新连接 | 重新 `init()` |
| Android / iOS | sidecar 方案不可用 | 改用 gomobile |

---

## 5. 断了怎么重连（三层机制）

游戏盾在 **三个层次** 上分别处理，绝大多数情况业务侧不用管。

### 第 1 层：隧道重连 —— sidecar 内部，全自动

`mbbLoop` 每 3 秒探测一次到节点的 TCP 握手 RTT：

| 情况 | 动作 |
|------|------|
| RTT ≤ 300ms | 健康，什么都不做 |
| 连续 2 次探测失败（约 6 秒） | 熔断该节点 30s，后台建新隧道 |
| 建新隧道成功 | **原子替换**（make-before-break），新连接走新隧道 |
| 所有节点都熔断 | 重新拉调度种子，换一批节点再试 |
| 调度也失败 | 回退 OSS 静态种子 → 回退内置 Anycast IP |

**关键改进**：隧道切换时，旧隧道上还有活跃长连接的话，不会立刻关闭，而是等这些连接自然结束（最长 5 分钟）。所以高延迟抖动触发的切换，**不会把玩家正在进行的战斗连接掐断**。

业务侧完全无感，不需要写任何代码。

### 第 2 层：sidecar 进程重连 —— Java 侧，默认开启

如果 sidecar 进程本身崩了（被 OOM killer 干掉、被安全软件杀掉）：

- **看门狗**每 2 秒检查一次进程状态
- 发现退出 → 自动重启 → 等 READY → **按序重放之前下发的所有 `ADD` 端口分配命令**
- 业务侧 `GameShieldClient` 对象继续可用，不需要重新 `init()`

日志里能看到：

```
[sidecar] [watchdog] shield-sidecar 进程已退出 (exit=137)，自动重启…
[sidecar] [watchdog] shield-sidecar 已恢复，端口分配已重放
```

默认开启，可以用 `Options.autoRestart(false)` 关掉。关掉后需要自己调 `gs.restartIfDead()`。

### 第 3 层：业务连接重连 —— 需要业务侧配合

前两层保证「隧道通、本地端口在」，但 **已经建立的那条业务连接** 在断网/切隧道时是会断的
（它是隧道上的一条流，流跟着隧道走）。

这层必须在业务侧做，标准写法：

```java
/** 连接本地端口，带指数退避重试。 */
public Socket connect(int retries) throws IOException {
    IOException last = null;
    for (int i = 0; i < retries; i++) {
        Socket s = new Socket();
        try {
            s.connect(new InetSocketAddress("127.0.0.1", 7777), 3000);
            return s;
        } catch (IOException e) {
            last = e;
            s.close();
            try { Thread.sleep(200L * (i + 1)); } catch (InterruptedException ie) { break; }
        }
    }
    throw last != null ? last : new IOException("connect failed");
}
```

要点：

1. **重连的是 `127.0.0.1:7777`，不是游戏服务器地址** —— 本地端口一直在，重连是瞬时的（通常 <10ms）
2. **加退避重试** —— 隧道刚重建的瞬间（约 6 秒窗口）首次建流可能失败
3. **不要因为连不上就重新 `init()`** —— 重连本地端口就够了，`init()` 是重量级操作
4. **业务层心跳** —— 长连接必须有应用层心跳（建议 5~15 秒），这是发现「假死连接」的唯一可靠手段

---

## 6. WebSocket 长连接能不能一直保持

### 结论

**能，但有前提。**

### 6.1 空闲不会断

本地 WS 网关（`gs.startLocalWS(...)`）对空闲连接 **没有读超时**：

- 不设 `SetReadDeadline`，空闲多久都不会被 SDK 主动关闭
- 客户端发 ping 会自动回 pong
- 只要隧道活着、sidecar 活着，这条 WS 就能一直挂着

所以「挂着不动的长连接」是可以长期保持的。

### 6.2 什么情况下会断

| 触发 | 现象 | 恢复方式 |
|------|------|---------|
| 隧道切换（节点故障 / 高延迟熔断） | 旧隧道退役时，上面的 WS 流被关闭 | 客户端重连 `ws://127.0.0.1:port/path` |
| 网络中断超过 6 秒 | 同上 | 同上 |
| sidecar 进程被杀 | 全部 WS 断开 | 看门狗重启 sidecar 后，客户端重连 |
| 客户端主动断开 / 网络切换 | WS 收到 close | 同上 |

**注意**：隧道切换时，如果有活跃 WS 连接，旧隧道会等它自然结束（最长 5 分钟）才关闭。
也就是说 **WS 在切换瞬间不会断**，只有当这条 WS 自己要关、或者超过 5 分钟才被强制回收。

### 6.3 做不到「协议级续传」

SDK 不提供「断线后从上次位置继续」的能力，因为：

- WS 会话是隧道上的一条字节流，流断了服务端那边的业务会话也就结束了
- 中间人式的透明重连会导致协议状态错乱（半包、序号错位）

如果业务需要「永远不断线」的体验，必须在业务协议里做：

```java
// 1. 应用层心跳（必须）
scheduler.scheduleAtFixedRate(() -> {
    if (ws != null && ws.isOpen()) ws.sendPing();
}, 10, 10, TimeUnit.SECONDS);

// 2. 断线自动重连 + 业务状态补拉
void onWsClose() {
    for (int i = 0; i < 10; i++) {
        try {
            ws = new WebSocketClient("ws://127.0.0.1:7777/game");
            ws.connect();
            resyncState();   // 重连后向服务端拉一次完整状态
            return;
        } catch (Exception e) {
            sleep(200L * (i + 1));
        }
    }
}
```

这样组合起来的效果是：**玩家看到的是「网络抖动了一下」，而不是「掉线了」**。

### 6.4 三个建议

1. **心跳间隔 10 秒左右** —— 太短浪费流量，太长发现不了假死
2. **重连后必须 resync** —— 不要假设断线期间的消息还能补发
3. **重连目标写 `127.0.0.1`** —— 不要写节点 IP，SDK 会自己选最优节点

---

## 7. 上线检查清单

- [ ] `lib/gameshield-java-1.0.0.jar` 已进安装包
- [ ] 对应平台的 `shield-sidecar` 已进安装包，且有可执行权限（Linux/macOS）
- [ ] `Options.sidecar()` 路径用的是**相对安装目录**的路径，不是开发机绝对路径
- [ ] `AppSecret` 做了混淆，或从服务端下发
- [ ] 每个 `startLocalPort` 的 ServiceID 都在控制台「转发规则」里存在，协议类型一致
- [ ] 业务连接写了**退避重试**
- [ ] 长连接写了**应用层心跳**
- [ ] `onAppExit` 调了 `gs.close()`（不调也不会留孤儿进程，但推荐显式调）
- [ ] 上线前用 `run-demo.sh` 在目标平台实机跑过一遍
- [ ] Android/iOS 已确认不走 sidecar 方案

---

## 8. 排障

| 现象 | 原因 | 处理 |
|------|------|------|
| `cannot start shield-sidecar` | 路径不对 / 没有执行权限 / 架构不匹配 | `chmod +x`；`file bin/shield-sidecar` 确认架构 |
| `shield-sidecar exited before READY (exit=1)` | 启动即失败 | 看异常里附带的 `[sidecar]` 日志，通常会直接说明原因 |
| `调度成功但下发 0 个节点` | 该 APP 没绑线路组，或组内没在线节点 | 控制台「APP 租户」绑线路组；「线路组」里点「归组」 |
| `调度失败: scheduler 403` | AppKey/AppSecret 不匹配或 APP 已停用 | 核对密钥；重置后旧密钥立即失效 |
| `本地端口连不上` | ServiceID 与控制台规则不一致，或协议类型不匹配 | 核对「转发规则」的 ServiceID 与 tcp/udp |
| `UDP acceleration disabled` | `init` 时没开 UDP | `Options.enableUDP(true)`（默认已开） |
| 连接 30 秒左右必断 | 业务层心跳缺失，被中间设备回收 | 加应用层心跳 |
| `[watchdog] 自动重启失败` | sidecar 二进制被删/被安全软件拦截 | 检查安装目录完整性、加白名单 |
| `Address already in use` | 上次的 sidecar 没退干净 | 正常情况下不会发生（stdin EOF 会自动退出）；检查是否有残留进程 |

需要更详细的服务端排障，看服务端发行包里的 `DEPLOY.md`。
