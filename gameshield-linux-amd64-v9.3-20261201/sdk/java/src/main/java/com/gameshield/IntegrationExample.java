package com.gameshield;

import java.io.File;

/**
 * Java 客户端完整集成示例 —— 每一步都有详细日志输出, 便于验证接入是否成功。
 *
 * 运行 (推荐直接用发行包里的 jar, 不需要先编译):
 *   java -jar sdk/java/target/gameshield-java-1.0.0.jar \
 *        <AppKey> <AppSecret> [SchedulerURL] [SidecarPath] [ServiceID] [LocalPort]
 *
 * 也兼容编译后的 classes 目录:
 *   java -cp sdk/java/target/classes com.gameshield.IntegrationExample <AppKey> <AppSecret> ...
 *
 * 参数可以按位置传, 也可以用命名参数 (混用也行):
 *   --pubkey=<调度验签公钥hex>   --scheduler=http://127.0.0.1:8080
 *   --sidecar=bin/shield-sidecar --service=login  --port=7777
 *
 * 第三个位置参数如果是一串 64 位十六进制, 会被自动识别为「调度验签公钥」而不是调度地址
 * (很多人会顺手把 /api/schedule/pubkey 的返回值贴在这一位)。
 *
 * 也可全部走环境变量: GS_APP_KEY / GS_APP_SECRET / GS_SCHEDULER / GS_SIDECAR /
 *                    GS_PUBKEY / GS_SERVICE / GS_PORT
 *
 * 日志分级: [STEP] 步骤  [OK] 成功  [FAIL] 失败  [INFO] 说明
 */
public final class IntegrationExample {

    private static final String DEFAULT_SCHEDULER = "http://127.0.0.1:8080";

    private static void step(int n, String title) {
        System.out.println("[STEP " + n + "] " + title);
    }
    private static void ok(String msg) { System.out.println("[OK]   " + msg); }
    private static void fail(String msg) { System.out.println("[FAIL] " + msg); }
    private static void info(String msg) { System.out.println("[INFO] " + msg); }

    /** 64 位十六进制 (Ed25519 公钥)。 */
    private static boolean isHex64(String s) {
        if (s == null || s.length() != 64) return false;
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            boolean hex = (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F');
            if (!hex) return false;
        }
        return true;
    }

    /** 依次尝试常见 sidecar 路径, 找到第一个存在的。
     *  两种文件名都试 (发行包跨平台时不必改命令)。 */
    private static String resolveSidecar(String given) {
        String os = System.getProperty("os.name", "").toLowerCase();
        boolean win = os.contains("win");
        String preferred = win ? "shield-sidecar.exe" : "shield-sidecar";
        String other = win ? "shield-sidecar" : "shield-sidecar.exe";
        String[] candidates = {
                given,
                "bin/" + preferred, "bin/" + other,
                "./bin/" + preferred, "./bin/" + other,
                preferred, other,
                "../bin/" + preferred, "../bin/" + other,
                "../../bin/" + preferred, "../../bin/" + other,
        };
        for (String c : candidates) {
            if (c == null || c.isEmpty()) continue;
            File f = new File(c);
            if (f.isFile()) return c;
        }
        return given == null ? "" : given;
    }

    private static String env(String key, String def) {
        String v = System.getenv(key);
        return (v == null || v.isEmpty()) ? def : v;
    }

    public static void main(String[] args) {
        // ---- 参数解析: 位置参数 + --name=value, 并自动识别 pubkey ----
        String appKey = null, appSecret = null, scheduler = null, sidecar = null;
        String serviceID = null, pubkey = null;
        int localPort = 0;
        int pos = 0;

        for (String a : args) {
            if (a == null) continue;
            if (a.startsWith("--")) {
                int eq = a.indexOf('=');
                String k = eq > 0 ? a.substring(2, eq).trim() : a.substring(2).trim();
                String v = eq > 0 ? a.substring(eq + 1).trim() : "";
                if (k.equals("pubkey") || k.equals("public-key") || k.equals("publicKey")) pubkey = v;
                else if (k.equals("scheduler") || k.equals("url")) scheduler = v;
                else if (k.equals("sidecar")) sidecar = v;
                else if (k.equals("service") || k.equals("serviceid")) serviceID = v;
                else if (k.equals("port")) { try { localPort = Integer.parseInt(v); } catch (Exception ignored) { } }
                else if (k.equals("key") || k.equals("appkey")) appKey = v;
                else if (k.equals("secret") || k.equals("appsecret")) appSecret = v;
                else info("忽略未知参数: " + a);
                continue;
            }
            // 位置参数: 前两位固定是 AppKey/AppSecret, 其余按「长得像什么」自动归类,
            // 这样 <AppKey> <Secret> <pubkey> <url> <sidecar> 这种常见顺序也能正确识别。
            if (pos == 0) { appKey = a; pos++; continue; }
            if (pos == 1) { appSecret = a; pos++; continue; }
            pos++;
            if (isHex64(a)) { pubkey = a; continue; }
            if (a.contains("://")) { scheduler = a; continue; }
            if (a.indexOf('/') >= 0 || a.indexOf('\\') >= 0
                    || a.endsWith(".exe") || a.startsWith("shield-sidecar")) { sidecar = a; continue; }
            if (a.matches("\\d{1,5}")) {
                try { localPort = Integer.parseInt(a); } catch (Exception ignored) { }
                continue;
            }
            if (serviceID == null || serviceID.isEmpty()) { serviceID = a; continue; }
            info("忽略多余参数: " + a);
        }

        if (appKey == null || appKey.isEmpty()) appKey = env("GS_APP_KEY", appKey);
        if (appSecret == null || appSecret.isEmpty()) appSecret = env("GS_APP_SECRET", appSecret);
        if (scheduler == null || scheduler.isEmpty()) scheduler = env("GS_SCHEDULER", DEFAULT_SCHEDULER);
        if (sidecar == null || sidecar.isEmpty()) sidecar = env("GS_SIDECAR", "");
        if (serviceID == null || serviceID.isEmpty()) serviceID = env("GS_SERVICE", "login");
        if (pubkey == null || pubkey.isEmpty()) pubkey = env("GS_PUBKEY", "");
        if (localPort <= 0) {
            try { localPort = Integer.parseInt(env("GS_PORT", "7777")); } catch (Exception e) { localPort = 7777; }
        }

        System.out.println("============================================================");
        System.out.println(" GameShield Java 集成验证");
        System.out.println("============================================================");

        step(1, "检查参数");
        if (appKey == null || appSecret == null || appKey.isEmpty() || appSecret.isEmpty()) {
            fail("缺少 AppKey / AppSecret。请从控制台「APP 租户」页创建 APP 后获取。");
            info("用法: java -jar sdk/java/target/gameshield-java-1.0.0.jar <AppKey> <AppSecret> [SchedulerURL] [SidecarPath] [ServiceID] [LocalPort]");
            info("  或: --pubkey=<公钥hex> --scheduler=<地址> --sidecar=<路径> --service=login --port=7777");
            return;
        }
        ok("AppKey=" + appKey.substring(0, Math.min(8, appKey.length())) + "..., AppSecret 长度=" + appSecret.length());

        step(2, "检查 sidecar 文件是否存在");
        String resolved = resolveSidecar(sidecar);
        File exe = new File(resolved);
        if (!exe.isFile()) {
            fail("找不到 sidecar: " + (resolved.isEmpty() ? "(未指定)" : exe.getAbsolutePath()));
            info("当前目录=" + new File(".").getAbsolutePath());
            File bin = new File("bin");
            if (bin.isDirectory()) {
                String[] ls = bin.list();
                if (ls != null && ls.length > 0) {
                    StringBuilder sb = new StringBuilder();
                    for (String s : ls) sb.append(s).append(' ');
                    info("bin/ 下有: " + sb.toString().trim());
                }
            }
            info("Linux/macOS 用 bin/shield-sidecar（无 .exe 后缀）; Windows 用 bin/shield-sidecar.exe");
            info("请确认当前目录是发行包根目录（能看到 bin/ 和 sdk/），或显式传 --sidecar=<绝对路径>");
            return;
        }
        if (!exe.canExecute()) {
            info("提示: " + resolved + " 没有可执行权限, 可执行 chmod +x " + resolved);
        }
        ok("sidecar 存在: " + exe.getAbsolutePath());

        // 调度地址连通性预检: 域名写错/控制台没启动时, 先给一条明确的提示,
        // 比等 sidecar READY 超时再看日志快得多。
        try {
            java.net.URL u = new java.net.URL(scheduler);
            String host = u.getHost();
            int port = u.getPort() > 0 ? u.getPort() : 80;
            try (java.net.Socket s = new java.net.Socket()) {
                s.connect(new java.net.InetSocketAddress(host, port), 2000);
                ok("调度中心可连接: " + host + ":" + port);
            }
        } catch (java.net.UnknownHostException e) {
            fail("调度地址的域名无法解析: " + scheduler);
            info("若控制台就跑在本机, 请用 http://127.0.0.1:8080; 若是容器/内网, 确认该主机名可达");
            return;
        } catch (Exception e) {
            fail("调度中心连接失败: " + scheduler + " (" + e.getMessage() + ")");
            info("请确认 console 已启动、端口未被防火墙拦截; 本机部署通常用 http://127.0.0.1:8080");
            return;
        }

        step(3, "初始化 (启动 sidecar -> 调度 -> 竞速建隧道)");
        info("调度中心=" + scheduler + ", ServiceID=" + serviceID + ", 本地端口=" + localPort
                + ", 公钥=" + (pubkey == null || pubkey.isEmpty() ? "(未固定, 使用调度响应自带)" : pubkey.substring(0, 8) + "..."));

        GameShieldClient.Options opts = new GameShieldClient.Options()
                .sidecar(resolved)
                .scheduler(scheduler)
                .readyTimeoutMs(20000);
        if (pubkey != null && !pubkey.isEmpty()) {
            opts.publicKey(pubkey);
        }

        GameShieldClient gs;
        try {
            long t0 = System.currentTimeMillis();
            gs = GameShieldClient.init(appKey, appSecret, opts);
            ok("初始化完成, 耗时 " + (System.currentTimeMillis() - t0) + "ms");
        } catch (RuntimeException e) {
            String msg = String.valueOf(e.getMessage());
            fail("初始化失败: " + msg);
            String low = msg.toLowerCase();
            // 注意: "调度失败" 有两种完全不同的原因 —— 请求被拒 / 请求成功但下发 0 个节点。
            // 必须先按内容分流, 否则会把「节点没起来」误判成「密钥错了」。
            boolean emptyNodes = low.contains("0 个节点") || low.contains("no available node")
                    || low.contains("all seed sources failed") || low.contains("%!w(<nil>)");
            if (emptyNodes) {
                info("原因: 调度接口能连通（AppKey/AppSecret 与签名都没问题），但没有下发任何节点。");
                info("处理: 1) 控制台「APP 租户」→ 给该 APP 绑定一个线路组");
                info("      2) 控制台「节点集群」→ 确认组内节点 Alive=true（30s 内有心跳）");
                info("      3) 确认节点 node_group 等于线路组名（节点列表里的「归组」按钮）");
                info("      4) 若刚改过 edge.yaml，先 ./start-edge.sh 把节点跑起来，等 10 秒再重试");
                info("      提示: 上面的报错里「线路组「xxx」」就是当前 APP 绑定的组名，照着核对");
            } else if (low.contains("403") || low.contains("401") || low.contains("forbidden")
                    || low.contains("bad signature") || low.contains("stale timestamp")) {
                info("原因: 调度请求被拒绝。AppKey/AppSecret 不匹配，或该 APP 已停用。");
                info("处理: 到控制台「APP 租户」核对密钥（重置后旧密钥立即失效），并确认 APP 状态为启用");
            } else if (low.contains("signature mismatch")) {
                info("原因: 调度响应的 Ed25519 签名校验失败。");
                info("处理: 去掉 --pubkey 参数重试（或从 /api/schedule/pubkey 重新获取当前公钥）");
            } else if (low.contains("no route") || low.contains("serviceid")) {
                info("原因: ServiceID 没有对应的转发规则。");
                info("处理: 控制台「转发规则」新增 ServiceID=" + serviceID + "，协议选 tcp");
            } else if (low.contains("cannot start shield-sidecar")) {
                info("原因: sidecar 无法启动（权限/架构/路径）。");
                info("处理: chmod +x " + resolved + "，并确认它是 Linux 版本（file " + resolved + "）");
            } else if (low.contains("connection refused") || low.contains("no such host")
                    || low.contains("i/o timeout")) {
                info("原因: 连不上调度地址 " + scheduler + "。");
                info("处理: 本机部署用 http://127.0.0.1:8080；容器内用 http://<宿主机IP>:8080");
            } else {
                info("排查顺序: 1) 控制台是否启动  2) AppKey/Secret 是否正确  3) APP 是否绑定线路组且节点在线");
                info("          4) 上面 [sidecar] 开头的日志就是 sidecar 的原始报错，通常直接说明原因");
            }
            return;
        }

        try (GameShieldClient client = gs) {
            step(4, "探活");
            ok("ping=" + client.ping());

            step(5, "分配本地 TCP 端口");
            try {
                client.startLocalPort(serviceID, localPort);
                ok("ServiceID='" + serviceID + "' -> 127.0.0.1:" + localPort);
            } catch (RuntimeException e) {
                fail("分配端口失败: " + e.getMessage());
                info("排查: 控制台「转发规则」是否配置了 ServiceID='" + serviceID + "' 且协议=tcp");
                return;
            }

            step(6, "验证本地端口可连接");
            try (java.net.Socket s = new java.net.Socket()) {
                s.connect(new java.net.InetSocketAddress("127.0.0.1", localPort), 3000);
                ok("成功连接 127.0.0.1:" + localPort + " (隧道已打通)");
            } catch (Exception e) {
                fail("本地端口连接失败: " + e.getMessage());
                info("排查: 节点是否在线、转发规则的源站 IP:Port 是否可达");
            }

            step(7, "完成");
            info("在游戏代码中把原本连接服务器域名的地址改为 127.0.0.1:" + localPort);
            info("每次接口调用的日志可在控制台「接口调用日志」页查看");
            System.out.println("============================================================");
        }
    }
}
