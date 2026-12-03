# GameShield Java 客户端

> **给 APP 开发方**：先看 [`INTEGRATION.md`](INTEGRATION.md)，那份是完整的集成手册
> （要什么包、怎么给、切后台会不会断、WS 能不能长连）。本文件是 SDK 内部实现说明。

Java 版采用 **本地 sidecar 模式**：协议栈（调度签名校验、32B HMAC 握手、smux 多路复用、KCP+AES+FEC）由 Go 编写的 `shield-sidecar` 进程承载，Java 侧只负责进程管理与本地端口分配。这样避免跨语言复刻私有协议带来的兼容性风险，且协议升级只需替换 sidecar 二进制。

## 交付 SDK 包

```bash
./package-sdk.sh 1.0.0     # -> dist/gameshield-sdk-java-1.0.0.zip
```

含 5 个平台的 sidecar（linux/amd64+arm64、windows/amd64、darwin/amd64+arm64）、jar、示例源码、集成手册。

## 为什么不做纯 Java 协议栈

- 网关侧使用 `xtaci/smux` 与 `xtaci/kcp-go` 的帧格式和 AES 块加密，Java 侧要做到字节级兼容需要逐帧对齐实现，风险与维护成本都很高。
- sidecar 与 Go SDK 共用同一份代码，协议永远一致；Java 侧 API 与 Go 版一一对应。
- sidecar 仅监听 `127.0.0.1` 的本地端口，不暴露公网；Java 游戏进程只连接本地端口，无需感知节点 IP。

> 若目标平台无法附带独立进程（例如 Android APK），应改用 gomobile 把 Go SDK 编成 `.aar`，或用 Netty + kcp-java 做纯 Java 实现——后者需要额外对齐 smux 帧格式，不在本 SDK 范围内。

## 文件

| 文件 | 说明 |
|------|------|
| `src/main/java/com/gameshield/GameShieldClient.java` | 对外入口：`init` / `startLocalPort` / `startLocalUDP` / `close` |
| `src/main/java/com/gameshield/ShieldSidecar.java` | sidecar 进程管理，stdin/stdout 协议封装 |
| `src/main/java/com/gameshield/Example.java` | 可运行示例 |
| `pom.xml` | Maven 配置，零第三方依赖，Java 8 兼容 |

## 构建

```bash
# Maven
mvn clean package

# 或直接用 JDK（无需 Maven）
javac -d target/classes src/main/java/com/gameshield/*.java
```

## 交付物

把以下两个文件一起放到游戏客户端安装目录：

```
bin/shield-sidecar.exe     # 由 go build -o bin/shield-sidecar.exe ./cmd/shield-sidecar 生成
gameshield-java-1.0.0.jar
```

Linux 平台把 sidecar 换成无后缀的 `shield-sidecar`，并在 `Options.sidecar()` 中指定对应路径。

## 集成（3 步）

```java
import com.gameshield.GameShieldClient;

public class GameMain {
    private GameShieldClient gs;

    public void onGameStart(String appKey, String appSecret) {
        // 1. 初始化：自动调度、建立隧道、启动弱网自适应
        GameShieldClient.Options opts = new GameShieldClient.Options()
                .sidecar("bin/shield-sidecar.exe")
                .scheduler("http://your-console:8080")
                .kcpKey("与节点 edge.yaml 的 kcp_key 一致");
        gs = GameShieldClient.init(appKey, appSecret, opts);

        // 2. 分配本地端口（ServiceID 与控制台「转发规则」一致）
        gs.startLocalPort("login", 7777);
        gs.startLocalUDP("battle", 7778);
    }

    public void connectServer() {
        // 3. 把原本连接游戏服务器域名的代码改为连接本地端口
        Socket s = new Socket("127.0.0.1", 7777);
    }

    public void onGameExit() {
        if (gs != null) gs.close();
    }
}
```

`appKey` / `appSecret` 从控制台「APP 租户」创建租户时获取（AppSecret 只在创建和轮换时显示一次，需妥善保管）。

## 可选配置

| 方法 | 说明 |
|------|------|
| `scheduler(url)` | 调度中心地址，**支持逗号分隔的多个**（主备/多活），按顺序尝试并粘在可用的那个上 |
| `schedulers(url...)` | 同上，链式写法 |
| `publicKey(hex)` | 调度响应验签公钥，可用 `GET http://console:8080/api/schedule/pubkey` 获取；设置后 SDK 会校验每次调度响应 |
| `ossSeed(url)` | 调度接口不可用时的静态种子兜底 |
| `anycast("ip1,ip2")` | 最后一层兜底节点 IP，端口默认 9001/9002 |
| `tlsServerName(name)` | 启用 TLS 隧道并设置 SNI；留空为明文 TCP |
| `enableUDP(false)` | 关闭 UDP 加速，只保留 TCP |
| `autoRestart(false)` | 关闭 sidecar 进程看门狗（默认开启：进程挂了自动重启并重放端口分配） |

### 地址不写死：五级配置解析

`scheduler` 与 `sidecar` 都不必写在代码里，按优先级解析（高 → 低）：

1. 代码里显式设置 `.scheduler(...)`
2. JVM 系统属性 `-Dgs.scheduler=...` / `-Dgs.sidecar=...`
3. 环境变量 `GS_SCHEDULER` / `GS_SIDECAR`
4. 工作目录 `gameshield.properties`（UTF-8）
5. 内置默认值

```properties
# gameshield.properties
scheduler=https://shield-a.yourgame.com,https://shield-b.yourgame.com
sidecar=bin/shield-sidecar
```

换调度中心只需改配置重启 APP，不用重新发版。详见 `INTEGRATION.md` 第 3.4 节。

## 运行时自愈能力

| 层次 | 触发 | 处理 | 是否需业务参与 |
|------|------|------|--------------|
| 隧道层 | 节点故障 / RTT 连续 2 次超阈值 | `mbbLoop` 后台建新隧道原子替换；旧隧道上的长连接等其自然结束（最长 5 分钟）再关 | 否 |
| 进程层 | sidecar 进程被 OOM/安全软件杀掉 | 看门狗 2 秒内发现，重启并重放全部 `ADD` 命令 | 否 |
| 业务层 | 已建立的连接随隧道断 | 业务重连 `127.0.0.1:<本地端口>` | **是** |

业务侧可用 `gs.isHealthy()` / `gs.restartIfDead()` 主动检查，见 `INTEGRATION.md` 第 5 节。

## 运行示例

```bash
# 发行包内直接用 jar（推荐, 无需编译）
java -jar sdk/java/target/gameshield-java-1.0.0.jar \
  <AppKey> <AppSecret> http://127.0.0.1:8080 bin/shield-sidecar

# 或编译后用 classes
javac --release 8 -encoding UTF-8 -d sdk/java/target/classes sdk/java/src/main/java/com/gameshield/*.java
java -cp sdk/java/target/classes com.gameshield.IntegrationExample \
  <AppKey> <AppSecret> http://127.0.0.1:8080 bin/shield-sidecar
```

> Linux 下 sidecar 没有 `.exe` 后缀；示例会自动探测 `bin/` 里的实际文件名。
> 第三个位置参数若是 64 位十六进制，会被识别为调度验签公钥（`--pubkey=` 亦可）。

也可用环境变量 `GS_APP_KEY` / `GS_APP_SECRET` 代替前两个参数。

## 排错

- **`shield-sidecar READY timeout`**：查看 sidecar 日志（SDK 日志走 stderr，示例会原样打印）。常见原因是调度地址不可达、AppKey/AppSecret 错误、无健康节点。
- **`ERR ADD udp ... : UDP acceleration disabled`**：初始化时未开启 UDP，需 `enableUDP(true)`（默认已开启）。
- **本地端口连不上**：确认 ServiceID 在控制台「转发规则」中存在且协议类型匹配；确认节点回源地址可达。
