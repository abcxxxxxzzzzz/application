# GameShield 移动端 SDK 接入手册（Android / iOS）

面向 **Android / iOS APP 开发方**。

桌面端的 `shield-sidecar` 方案在移动端**不可用**——Android/iOS 不允许 APP 启动外部可执行文件。
移动端改为把 Go 内核直接编译成动态库，在 APP 进程内运行。

---

## 1. 给移动端什么包

| 平台 | 交付物 | 大小量级 | 说明 |
|---|---|---|---|
| Android | `gameshield-android-<版本>.aar` | 约 8~12 MB | 含 arm64-v8a / armeabi-v7a / x86_64 三种 ABI |
| iOS | `GameShield.xcframework` | 约 10~15 MB | 含真机 arm64 + 模拟器 arm64/x86_64 |

**只有这一个文件**，不需要 sidecar，不需要额外配置。

构建（在你们自己的构建机上执行，产物随包发出去）：

```bash
# Android（需要 Go + Android SDK + NDK）
export ANDROID_HOME=/path/to/android-sdk
export ANDROID_NDK_HOME=$ANDROID_HOME/ndk/25.2.9519653
./package-mobile.sh android 1.0.0

# iOS（必须在 macOS + Xcode 上）
./package-mobile.sh ios 1.0.0
```

首次构建前装一次 gomobile：

```bash
go install golang.org/x/mobile/cmd/gomobile@latest
gomobile init
```

---

## 2. Android 接入

### 2.1 放文件

把 `gameshield-android-1.0.0.aar` 放进 `app/libs/`，`build.gradle` 里加：

```gradle
android {
    defaultConfig {
        ndk {
            // 按需裁剪，能减小包体
            abiFilters 'arm64-v8a', 'armeabi-v7a'
        }
    }
}

dependencies {
    implementation fileTree(dir: 'libs', include: ['*.aar'])
}
```

### 2.2 权限

`AndroidManifest.xml`：

```xml
<uses-permission android:name="android.permission.INTERNET" />
<uses-permission android:name="android.permission.ACCESS_NETWORK_STATE" />
```

**还有一个容易踩的坑**：`targetSdk >= 28` 时系统默认禁止明文流量，连 `127.0.0.1` 也会被拦。
需要放行本地回环：

```xml
<!-- 方式一：全局放开（简单，但会放开所有明文流量） -->
<application android:usesCleartextTraffic="true" ... />
```

```xml
<!-- 方式二：只放行本地回环（推荐） -->
<application android:networkSecurityConfig="@xml/network_security_config" ... />
```

```xml
<!-- res/xml/network_security_config.xml -->
<?xml version="1.0" encoding="utf-8"?>
<network-security-config>
    <domain-config cleartextTrafficPermitted="true">
        <domain includeSubdomains="false">127.0.0.1</domain>
        <domain includeSubdomains="false">localhost</domain>
    </domain-config>
</network-security-config>
```

### 2.3 代码（Kotlin）

```kotlin
import com.gameshield.mobile.Mobile

class GameShieldManager {
    private var client: Mobile.Client? = null

    /** APP 启动时调用一次，放在后台线程（约 200ms）。 */
    fun start(appKey: String, appSecret: String) {
        val c = Mobile.newClient(appKey, appSecret)
        // 多个调度中心用逗号分隔，按顺序尝试、自动切换
        c.setScheduler("https://shield-a.yourgame.com,https://shield-b.yourgame.com")
        c.setEnableUDP(false)          // 纯 TCP 游戏保持 false，省电省流量
        c.setLogger(object : Mobile.Logger {
            override fun onLog(line: String) { Log.d("GameShield", line) }
        })

        val err = c.start()            // 返回 null 表示成功
        if (err != null) {
            Log.e("GameShield", "启动失败: ${err.message}")
            return
        }
        // ServiceID 必须与控制台「转发规则」里的一致
        c.addTCP("login", 7777)
        client = c
    }

    /** 游戏里连 127.0.0.1:7777 即可。 */
    fun onResume() {
        val c = client ?: return
        if (!c.healthy()) {
            // 隧道不可用时，SDK 内部会自动重建；这里只做业务侧重连
        }
        reconnectGameSocket()
    }

    fun stop() {
        client?.close()
        client = null
    }
}
```

> 生成的类名以 `gomobile` 实际产物为准（一般是 `com.gameshield.mobile.Mobile`）。
> 若与上面不一致，用 Android Studio 的自动补全确认即可，API 名字是固定的
> （`newClient` / `setScheduler` / `start` / `addTCP` / `healthy` / `close`）。

---

## 3. iOS 接入

### 3.1 放文件

把 `GameShield.xcframework` 拖进 Xcode 工程的 **Frameworks, Libraries, and Embedded Content**，
设置为 **Embed & Sign**。

### 3.2 代码（Swift）

```swift
import GameShield

final class GameShieldManager {
    private var client: MobileClient?

    func start(appKey: String, appSecret: String) {
        guard let c = MobileNewClient(appKey, appSecret) else { return }
        c.setScheduler("https://shield-a.yourgame.com,https://shield-b.yourgame.com")
        c.setEnableUDP(false)
        c.setLogger(LogBridge())

        if let err = c.start() {          // nil 表示成功
            print("GameShield 启动失败: \(err.localizedDescription)")
            return
        }
        c.addTCP("login", 7777)
        client = c
    }

    func stop() {
        client?.close()
        client = nil
    }
}

final class LogBridge: NSObject, MobileLogger {
    func onLog(_ line: String?) {
        guard let line = line else { return }
        print("[GameShield] \(line)")
    }
}
```

> Objective-C 桥接的函数名以实际产物为准（一般是 `MobileNewClient` / `MobileClient` / `MobileLogger`）。
> 在 Xcode 里对 framework 头文件做一次跳转定义即可确认。

### 3.3 iOS 注意

- **ATS 不影响**：App Transport Security 只约束 `URLSession` 这类 HTTP 栈，
  裸 TCP 连 `127.0.0.1` 不受限制，不需要在 `Info.plist` 加例外
- **后台会挂起**：iOS 进入后台后进程很快被挂起，socket 随之断开。
  在 `applicationDidEnterBackground` 里不要 `close()`；回前台在
  `applicationWillEnterForeground` 里做业务重连即可

---

## 4. 移动端专属注意事项

| 场景 | 现象 | 处理 |
|---|---|---|
| APP 切后台 | Android 进 Doze / iOS 挂起，连接断 | **不要 `close()`**；回前台重连本地端口 |
| 网络切换（WiFi ↔ 4G） | 隧道断，SDK 3 秒内自动重建 | 业务重连本地端口 |
| 进程被系统回收 | 全部断开 | 重新 `start()`，约 200ms |
| 省电模式 | 后台心跳被限制 | 业务心跳间隔别低于 10 秒 |
| 首次启动 | `start()` 约 200ms | 放后台线程，别阻塞 UI |

### 移动端和桌面端的差别

| | 桌面（Java/C#） | 移动端（Android/iOS） |
|---|---|---|
| 交付物 | jar + sidecar 二进制 | 单个 `.aar` / `.xcframework` |
| 进程模型 | 独立 sidecar 子进程 | 进程内动态库 |
| 额外内存 | 十几 MB（独立进程） | 十几 MB（进程内） |
| 协议升级 | 只换 sidecar 二进制 | 重新集成新 AAR/XCFramework |
| 后台保活 | 无影响 | 需要业务侧处理挂起 |

---

## 5. 排障

| 现象 | 原因 | 处理 |
|---|---|---|
| `start()` 返回 `调度成功但下发 0 个节点` | APP 未绑线路组 / 组内节点离线 | 控制台绑线路组 + 「归组」 |
| `start()` 返回 `调度失败: ... 403` | AppKey/AppSecret 不对 | 核对密钥 |
| 本地端口连不上（Android） | 明文流量被拦 | 配 `network_security_config` 放行 127.0.0.1 |
| 本地端口连不上（通用） | ServiceID 与控制台「转发规则」不一致 | 核对 ServiceID 与 tcp/udp |
| 连上就断，反复重连 | 业务没做心跳，被中间设备回收 | 加应用层心跳（10 秒） |
| `UnsatisfiedLinkError` / 找不到 .so | ABI 被裁剪掉了 | `abiFilters` 里保留 `arm64-v8a` |

---

## 6. 一句话总结

移动端只需要 **一个 aar / 一个 xcframework**，代码里 `newClient → setScheduler → start → addTCP`，
然后游戏连 `127.0.0.1:7777`。剩下的选节点、换节点、重连、弱网切换全部由 SDK 内部完成。
