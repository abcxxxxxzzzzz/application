package com.gameshield;

/**
 * Java 游戏客户端接入游戏盾的入口。
 *
 * <pre>
 *   GameShieldClient.Options opts = new GameShieldClient.Options()
 *       .sidecar("bin/shield-sidecar.exe")
 *       .scheduler("http://127.0.0.1:8080");
 *
 *   try (GameShieldClient gs = GameShieldClient.init(appKey, appSecret, opts)) {
 *       gs.startLocalPort("login", 7777);   // 游戏连接 127.0.0.1:7777
 *       gs.startLocalUDP("battle", 7778);   // UDP 战斗流量走 KCP
 *       ...
 *   }
 * </pre>
 *
 * 集成三步：init -> 分配本地端口 -> 把游戏原本连接服务器的地址改为 127.0.0.1:端口。
 */
public final class GameShieldClient implements AutoCloseable {

    /** 可选项，全部有默认值。 */
    public static final class Options {
        /** 未配置任何调度地址时的兜底值（仅本机调试用）。 */
        public static final String DEFAULT_SCHEDULER = "http://127.0.0.1:8080";

        private String sidecar = "";
        private String scheduler = "";
        private String ossSeed = "";
        private String anycast = "";
        private String kcpKey = "";
        private String publicKey = "";
        private String tlsServerName = "";
        private boolean enableUDP = true;
        private boolean autoRestart = true;
        private long readyTimeoutMs = 20000;
        /** sidecar 运行日志回调；默认打到 stderr，便于排障。 */
        private ShieldSidecar.LogListener logListener = new ShieldSidecar.LogListener() {
            @Override
            public void onLog(String line) {
                System.err.println("[sidecar] " + line);
            }
        };

        /**
         * sidecar 可执行文件路径，Windows 用 .exe，Linux 用无后缀文件名。
         * 不设置时按 {@code -Dgs.sidecar} → 环境变量 {@code GS_SIDECAR} →
         * {@code gameshield.properties} 的 {@code sidecar} → 平台默认值 依次解析。
         */
        public Options sidecar(String v) { this.sidecar = v; return this; }

        /**
         * 调度中心地址。<b>支持多个</b>，用逗号分隔，按顺序尝试，前一个不可用自动切下一个：
         *
         * <pre>
         *   .scheduler("https://shield-a.yourgame.com,https://shield-b.yourgame.com")
         * </pre>
         *
         * 也可以写成链式多行（见 {@link #schedulers(String...)}）。
         * 不设置时按 {@code -Dgs.scheduler} → 环境变量 {@code GS_SCHEDULER} →
         * {@code gameshield.properties} 的 {@code scheduler} → 本机 8080 依次解析。
         */
        public Options scheduler(String v) { this.scheduler = v; return this; }

        /** 调度中心列表（多活/主备），等价于用逗号拼接后传给 {@link #scheduler(String)}。 */
        public Options schedulers(String... urls) {
            if (urls == null || urls.length == 0) {
                return this;
            }
            StringBuilder sb = new StringBuilder();
            for (String u : urls) {
                if (u == null || u.trim().length() == 0) {
                    continue;
                }
                if (sb.length() > 0) {
                    sb.append(',');
                }
                sb.append(u.trim());
            }
            this.scheduler = sb.toString();
            return this;
        }

        /** 多云 OSS 静态调度种子 URL（兜底源，可选）。 */
        public Options ossSeed(String v) { this.ossSeed = v; return this; }
        /** 兜底 Anycast IP，逗号分隔（可选）。 */
        public Options anycast(String v) { this.anycast = v; return this; }
        /** KCP 加密密钥，须与节点 edge.yaml 的 kcp_key 一致。 */
        public Options kcpKey(String v) { this.kcpKey = v; return this; }
        /** 调度响应验签公钥 hex，可用 GET /api/schedule/pubkey 获取。 */
        public Options publicKey(String v) { this.publicKey = v; return this; }
        /** TLS SNI；留空表示明文 TCP 隧道。 */
        public Options tlsServerName(String v) { this.tlsServerName = v; return this; }
        public Options enableUDP(boolean v) { this.enableUDP = v; return this; }
        /**
         * sidecar 进程意外退出时是否自动重启并重放端口分配（默认 true）。
         * 关闭后需要业务自己调用 {@link GameShieldClient#restartIfDead()}。
         */
        public Options autoRestart(boolean v) { this.autoRestart = v; return this; }
        public Options readyTimeoutMs(long v) { this.readyTimeoutMs = v; return this; }
        /** 自定义 sidecar 日志回调（传 null 表示不输出）。 */
        public Options logListener(ShieldSidecar.LogListener v) { this.logListener = v; return this; }

        /** 解析生效的调度地址串（可能是逗号分隔的多个）。 */
        String resolveScheduler() {
            if (notBlank(scheduler)) {
                return scheduler.trim();
            }
            String v = firstNonBlank(
                    System.getProperty("gs.scheduler"),
                    System.getenv("GS_SCHEDULER"),
                    Config.get("scheduler"));
            return v != null ? v : DEFAULT_SCHEDULER;
        }

        /** 解析生效的 sidecar 路径。 */
        String resolveSidecar() {
            if (notBlank(sidecar)) {
                return sidecar.trim();
            }
            String v = firstNonBlank(
                    System.getProperty("gs.sidecar"),
                    System.getenv("GS_SIDECAR"),
                    Config.get("sidecar"));
            return v != null ? v : defaultSidecarName();
        }
    }

    private static boolean notBlank(String s) {
        return s != null && s.trim().length() > 0;
    }

    private static String firstNonBlank(String... vals) {
        for (String v : vals) {
            if (notBlank(v)) {
                return v.trim();
            }
        }
        return null;
    }

    /** 平台默认 sidecar 文件名。 */
    private static String defaultSidecarName() {
        String os = System.getProperty("os.name", "").toLowerCase();
        return os.contains("win") ? "bin/shield-sidecar.exe" : "bin/shield-sidecar";
    }

    private final ShieldSidecar sidecar;
    private volatile Thread shutdownHook;

    private GameShieldClient(ShieldSidecar sidecar) {
        this.sidecar = sidecar;
    }

    /** 使用默认配置初始化。 */
    public static GameShieldClient init(String appKey, String appSecret) {
        return init(appKey, appSecret, new Options());
    }

    /** 初始化：启动 sidecar -> 调度拉取节点 -> 建立隧道。 */
    public static GameShieldClient init(String appKey, String appSecret, Options options) {
        if (appKey == null || appKey.trim().length() == 0) {
            throw new IllegalArgumentException("appKey is required");
        }
        if (appSecret == null || appSecret.trim().length() == 0) {
            throw new IllegalArgumentException("appSecret is required");
        }
        ShieldSidecar sidecar = ShieldSidecar.builder(options.resolveSidecar(), appKey, appSecret)
                .scheduler(options.resolveScheduler())
                .ossSeed(options.ossSeed)
                .anycast(options.anycast)
                .kcpKey(options.kcpKey)
                .publicKey(options.publicKey)
                .tlsServerName(options.tlsServerName)
                .enableUDP(options.enableUDP)
                .autoRestart(options.autoRestart)
                .readyTimeoutMs(options.readyTimeoutMs)
                .logListener(options.logListener)
                .build();
        sidecar.start();
        GameShieldClient client = new GameShieldClient(sidecar);
        client.installShutdownHook();
        return client;
    }

    /**
     * 注册 JVM 退出钩子，确保 APP 正常退出时 sidecar 子进程被回收，不留孤儿进程。
     * 即使没注册，sidecar 也会在父进程消失后因 stdin EOF 自行退出。
     */
    private void installShutdownHook() {
        if (shutdownHook != null) {
            return;
        }
        shutdownHook = new Thread(new Runnable() {
            @Override
            public void run() {
                try {
                    sidecar.close();
                } catch (RuntimeException ignored) {
                    // JVM 退出阶段，尽力而为
                }
            }
        }, "gameshield-shutdown");
        try {
            Runtime.getRuntime().addShutdownHook(shutdownHook);
        } catch (IllegalStateException ignored) {
            // JVM 已在关闭中，忽略
        }
    }

    /** sidecar 进程是否存活（进程级；隧道层的断线重连由 sidecar 内部负责）。 */
    public boolean isHealthy() {
        return sidecar.isAlive();
    }

    /**
     * 若 sidecar 进程已退出则立即重启并重放端口分配。
     * 默认已开启自动重启（{@code Options.autoRestart(true)}），业务一般无需主动调用；
     * 切后台/休眠唤醒后想立刻确认可用性时，可以先调 {@link #isHealthy()} 再调本方法。
     *
     * @return true 表示发生过重启
     */
    public boolean restartIfDead() {
        return sidecar.restartIfDead();
    }

    /** 为 TCP 业务分配本地端口，ServiceID 须与控制台转发规则一致。 */
    public void startLocalPort(String serviceID, int localPort) {
        checkServiceID(serviceID);
        sidecar.send("ADD tcp " + serviceID + " " + localPort);
    }

    /** 为 UDP 业务分配本地端口（KCP 加速），需要 enableUDP=true。 */
    public void startLocalUDP(String serviceID, int localPort) {
        checkServiceID(serviceID);
        sidecar.send("ADD udp " + serviceID + " " + localPort);
    }

    /**
     * 启动本地 WebSocket 长连接网关（ws://127.0.0.1:port/path）。
     * 每条 WS 连接对应一条游戏盾长连接业务流，适合 Web/H5 客户端。
     */
    public void startLocalWS(String serviceID, int localPort) {
        startLocalWS(serviceID, localPort, "/");
    }

    /** 启动本地 WebSocket 长连接网关，可指定路径。 */
    public void startLocalWS(String serviceID, int localPort, String path) {
        checkServiceID(serviceID);
        if (path == null || path.trim().length() == 0) {
            path = "/";
        }
        sidecar.send("ADD ws " + serviceID + " " + localPort + " " + path);
    }

    /**
     * 分配一个本地 TCP 长连接端口（与 startLocalPort 语义相同，显式命名为长连接 API）。
     * 业务侧用一个长连接的 Socket 连接 127.0.0.1:localPort 并持有即可。
     */
    public void startTCPLongConnection(String serviceID, int localPort) {
        startLocalPort(serviceID, localPort);
    }

    /** 探活，返回 sidecar 是否正常响应。 */
    public boolean ping() {
        return "PONG".equals(sidecar.send("PING"));
    }

    @Override
    public void close() {
        Thread h = shutdownHook;
        if (h != null) {
            shutdownHook = null;
            try {
                Runtime.getRuntime().removeShutdownHook(h);
            } catch (IllegalStateException ignored) {
                // JVM 正在关闭，钩子已被触发
            }
        }
        sidecar.close();
    }

    private static void checkServiceID(String serviceID) {
        if (serviceID == null || serviceID.trim().length() == 0
                || serviceID.contains(" ") || serviceID.length() > 255) {
            throw new IllegalArgumentException("invalid ServiceID: " + serviceID);
        }
    }
}
