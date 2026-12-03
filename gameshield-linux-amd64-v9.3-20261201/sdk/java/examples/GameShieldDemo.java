package demo;

import com.gameshield.GameShieldClient;

import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.Socket;

/**
 * 给 APP 开发的最小集成模板 —— 直接照抄这一段就能接上游戏盾。
 *
 * <p>要改的地方只有三处，都标了 {@code TODO}：
 * <ol>
 *   <li>AppKey / AppSecret（控制台「APP 租户」里拿）</li>
 *   <li>调度地址（默认本机 console）</li>
 *   <li>ServiceID 与本地端口（与「转发规则」里配的一致）</li>
 * </ol>
 *
 * <p>关于「切后台会不会断」的结论写在 {@link #onAppBackground()} / {@link #onAppForeground()} 上。
 */
public final class GameShieldDemo {

    // ---------------------------------------------------------------- TODO 改这里
    private static final String APP_KEY = "faf24a57fdf26ef2883bc84f1241b245";
    private static final String APP_SECRET = "60b0efb328bddbe7e6586ef1d408e0677b946ad4d7af2708df24b20961346026";
    /** KCP 密钥，与节点 deploy/edge.yaml 的 kcp_key 一致；只用 TCP 可以留空。 */
    private static final String KCP_KEY = "f69372a41050778b45dff26886deaddf";
    /** 是否有 UDP 业务。纯 TCP 游戏保持 false，省一个 UDP 隧道。 */
    private static final boolean ENABLE_UDP = false;

    /** ServiceID -> 本地端口。ServiceID 必须与控制台「转发规则」里的一致。 */
    private static final String LOGIN_SERVICE = "login";
    private static final int LOGIN_PORT = 7777;
    private static final String BATTLE_SERVICE = "battle";
    private static final int BATTLE_PORT = 7778;

    /** 允许命令行覆盖，方便开发机直接跑：-Dgs.appKey=... -Dgs.appSecret=... */
    private static String appKey() {
        String v = System.getProperty("gs.appKey");
        if (v == null) {
            v = System.getenv("GS_APP_KEY");
        }
        return v != null && v.length() > 0 ? v : APP_KEY;
    }

    private static String appSecret() {
        String v = System.getProperty("gs.appSecret");
        if (v == null) {
            v = System.getenv("GS_APP_SECRET");
        }
        return v != null && v.length() > 0 ? v : APP_SECRET;
    }

    private GameShieldClient gs;

    // ================================================================ 生命周期

    /** APP 启动时调用一次（不要每次重连都调）。 */
    public void onAppStart() {
        // 调度地址与 sidecar 路径都「不写死」：
        //   1) 代码里显式设置（下面注释掉的两行）
        //   2) -Dgs.scheduler=... / -Dgs.sidecar=...
        //   3) 环境变量 GS_SCHEDULER / GS_SIDECAR
        //   4) 工作目录 gameshield.properties 的 scheduler / sidecar
        //   5) 内置默认值
        // 上线后想换调度中心，改 2/3/4 任一项即可，不用重新打包 APP。
        GameShieldClient.Options opts = new GameShieldClient.Options()
                // 单个：
                // .scheduler("https://shield.yourgame.com")
                // 多个（主备/多活，按顺序尝试，前一个挂了自动切下一个）：
                // .scheduler("https://shield-a.yourgame.com,https://shield-b.yourgame.com")
                // 或 .schedulers("https://a.example.com", "https://b.example.com")
                .kcpKey(KCP_KEY)
                // 只用 TCP 业务时关掉 UDP（省一个 UDP 隧道、也不再依赖 kcp_key）。
                // 有 UDP 战斗流量就保持默认 true。
                .enableUDP(ENABLE_UDP)
                // sidecar 进程挂了自动重启并重放端口分配，默认就是 true
                .autoRestart(true)
                // 调试期打开 sidecar 日志；上线可传 null 关掉
                .logListener(new com.gameshield.ShieldSidecar.LogListener() {
                    @Override
                    public void onLog(String line) {
                        System.out.println("[sidecar] " + line);
                    }
                });

        // 只 init 一次：内部会启动 sidecar、拉调度、竞速建隧道，约 200ms
        gs = GameShieldClient.init(appKey(), appSecret(), opts);

        // 分配本地端口。之后游戏里就把「连服务器域名」改成「连 127.0.0.1:7777」
        gs.startLocalPort(LOGIN_SERVICE, LOGIN_PORT);
        // 只有开了 UDP 才能分配 UDP 端口，否则会抛 "UDP acceleration disabled"
        if (ENABLE_UDP) {
            gs.startLocalUDP(BATTLE_SERVICE, BATTLE_PORT);
        }
    }

    /** APP 退出时调用；不调也不会留孤儿进程（有 shutdown hook + stdin EOF 双保险）。 */
    public void onAppExit() {
        if (gs != null) {
            gs.close();
            gs = null;
        }
    }

    // ================================================================ 后台与重连

    /**
     * APP 切到后台时调用。
     *
     * <p><b>结论：什么都不用做，不要 close()。</b>
     * <ul>
     *   <li>PC / 服务端 Java：进程还在跑，sidecar 子进程也还在，连接保持。</li>
     *   <li>移动端：进程被系统冻结时连接会断，但本地端口 7777 仍然存在，
     *       回前台后游戏重连 127.0.0.1:7777 即可，sidecar 会自动重新建隧道。</li>
     * </ul>
     */
    public void onAppBackground() {
        // 故意留空：不要在这里 close()，否则回前台还得重新 init（约 200ms + 重新调度）。
    }

    /**
     * APP 回到前台时调用。做两件事：
     * <ol>
     *   <li>确认 sidecar 进程还活着（被系统杀过就重启并重放端口分配）</li>
     *   <li>让游戏业务连接重连一次本地端口</li>
     * </ol>
     */
    public void onAppForeground() {
        if (gs == null) {
            onAppStart();
            return;
        }
        if (!gs.isHealthy()) {
            // 进程级兜底：autoRestart 已经在跑，这里只是把等待变成同步，避免业务连空端口
            gs.restartIfDead();
        }
        // 业务层：把游戏的长连接重连一次（本地端口一直有效，重连几乎瞬时）
        reconnectGameSocket();
    }

    // ================================================================ 业务连接

    private Socket gameSocket;

    /**
     * 连接本地端口。注意：这里连的是 127.0.0.1，不是游戏服务器地址。
     * 建议带重试 —— 隧道刚重建的瞬间，首次建流可能失败。
     */
    public Socket connectGameSocket(int retries) throws IOException {
        IOException last = null;
        for (int i = 0; i < retries; i++) {
            Socket s = new Socket();
            try {
                s.connect(new InetSocketAddress("127.0.0.1", LOGIN_PORT), 3000);
                gameSocket = s;
                return s;
            } catch (IOException e) {
                last = e;
                try {
                    s.close();
                } catch (IOException ignored) {
                }
                // 退避：200ms / 400ms / 600ms ...
                try {
                    Thread.sleep(200L * (i + 1));
                } catch (InterruptedException ie) {
                    Thread.currentThread().interrupt();
                    break;
                }
            }
        }
        throw last != null ? last : new IOException("connect 127.0.0.1:" + LOGIN_PORT + " failed");
    }

    private void reconnectGameSocket() {
        if (gameSocket != null) {
            try {
                gameSocket.close();
            } catch (IOException ignored) {
            }
            gameSocket = null;
        }
        try {
            connectGameSocket(5);
            System.out.println("[demo] 已重连 127.0.0.1:" + LOGIN_PORT);
        } catch (IOException e) {
            System.out.println("[demo] 重连失败（稍后由业务心跳重试）: " + e.getMessage());
        }
    }

    // ================================================================ main

    public static void main(String[] args) throws Exception {
        GameShieldDemo app = new GameShieldDemo();
        app.onAppStart();
        System.out.println("[demo] GameShield 就绪，游戏请连接 127.0.0.1:" + LOGIN_PORT
                + " (tcp) / " + BATTLE_PORT + " (udp)");

        Socket s = app.connectGameSocket(5);
        System.out.println("[demo] 本地端口已连通: " + s.getRemoteSocketAddress());

        // 模拟：切后台 -> 回前台
        app.onAppBackground();
        Thread.sleep(1000);
        app.onAppForeground();

        System.out.println("[demo] 保持运行 30 秒，可在此观察断线重连日志…");
        Thread.sleep(30000);

        app.onAppExit();
        System.out.println("[demo] 已退出");
    }
}
