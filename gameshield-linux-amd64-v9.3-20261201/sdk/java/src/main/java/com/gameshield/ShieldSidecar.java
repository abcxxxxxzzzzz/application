package com.gameshield;

import java.io.BufferedReader;
import java.io.BufferedWriter;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStreamWriter;
import java.nio.charset.Charset;
import java.util.ArrayList;
import java.util.Iterator;
import java.util.List;
import java.util.concurrent.BlockingQueue;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;

/**
 * 管理 shield-sidecar 子进程，并把 stdin/stdout 文本协议封装成同步方法。
 * 仅依赖 JDK，不引入任何第三方库。
 *
 * <p>生命周期要点（APP 切后台 / 被系统回收时都靠这几条保证不断服）：
 * <ul>
 *   <li><b>看门狗</b>：每 2 秒检查 sidecar 进程，进程意外退出时自动重启，
 *       并把之前下发过的 {@code ADD} 端口分配命令原样重放，业务无需重新 init。</li>
 *   <li><b>网络重连在 sidecar 内部</b>：隧道断了由 Go 侧 make-before-break 循环重建，
 *       Java 侧不参与，也不影响已监听的本地端口。</li>
 *   <li><b>无孤儿进程</b>：宿主进程退出时 stdin 管道关闭，sidecar 读到 EOF 自行退出；
 *       JVM 正常退出时还会由 shutdown hook 显式 close。</li>
 * </ul>
 */
public final class ShieldSidecar {

    /** sidecar 运行日志（stderr，SDK 内部日志）回调。 */
    public interface LogListener {
        void onLog(String line);
    }

    /** 看门狗轮询间隔。 */
    private static final long WATCHDOG_INTERVAL_MS = 2000L;

    private final List<String> command;
    private final long readyTimeoutMs;
    private final long commandTimeoutMs;
    private final LogListener logListener;
    private final Charset charset = Charset.forName("UTF-8");

    private final BlockingQueue<String> protocolLines = new LinkedBlockingQueue<String>();
    /** 最近若干行 sidecar 输出（含 stderr），失败时随异常一起抛出。 */
    private final java.util.Deque<String> recentLog = new java.util.ArrayDeque<String>();
    private static final int RECENT_LOG_MAX = 20;
    private final Object commandLock = new Object();

    /** 已下发的端口分配命令，进程重启后按序重放。 */
    private final List<String> addCommands = new ArrayList<String>();

    private Process process;
    private BufferedWriter writer;
    private Thread readerThread;
    private Thread watchdog;
    private volatile boolean started;
    private volatile boolean closing;
    /** 进程意外退出后是否自动重启（默认 true）。 */
    private volatile boolean autoRestart = true;

    private ShieldSidecar(Builder b) {
        this.command = b.buildCommand();
        this.readyTimeoutMs = b.readyTimeoutMs;
        this.commandTimeoutMs = b.commandTimeoutMs;
        this.logListener = b.logListener;
        this.autoRestart = b.autoRestart;
    }

    public static Builder builder(String executable, String appKey, String appSecret) {
        return new Builder(executable, appKey, appSecret);
    }

    /** 启动 sidecar 并等待 READY。失败时抛出 IllegalStateException。 */
    public void start() {
        if (started) {
            return;
        }
        closing = false;
        synchronized (commandLock) {
            launch();
            awaitReady();
            started = true;
        }
        startWatchdog();
    }

    /** 拉起子进程并挂上输出读取线程（不等待 READY）。 */
    private void launch() {
        try {
            ProcessBuilder pb = new ProcessBuilder(command);
            pb.redirectErrorStream(true);
            process = pb.start();
            writer = new BufferedWriter(
                    new OutputStreamWriter(process.getOutputStream(), charset));
        } catch (IOException e) {
            throw new IllegalStateException("cannot start shield-sidecar: " + e.getMessage(), e);
        }

        final BufferedReader reader = new BufferedReader(
                new InputStreamReader(process.getInputStream(), charset));
        readerThread = new Thread(new Runnable() {
            @Override
            public void run() {
                String line;
                try {
                    while ((line = reader.readLine()) != null) {
                        if (isProtocolLine(line)) {
                            protocolLines.offer(line);
                        } else {
                            remember(line);
                            log(line);
                        }
                    }
                } catch (IOException ignored) {
                    // 进程退出时读取结束，属正常情况
                }
            }
        }, "gameshield-sidecar-reader");
        readerThread.setDaemon(true);
        readerThread.start();
    }

    /** 等待 READY / ERR / 超时。 */
    private void awaitReady() {
        long deadline = System.currentTimeMillis() + readyTimeoutMs;
        while (System.currentTimeMillis() < deadline) {
            if (!process.isAlive()) {
                // 进程已退出: 先把残留输出读干净再抛错, 否则真正的失败原因会丢
                String extra = drainOnExit();
                int code = exitCode(process);
                String msg = "shield-sidecar exited before READY (exit=" + code + ")";
                if (!extra.isEmpty()) {
                    msg += "\n--- 未读到的协议输出 ---" + extra;
                }
                throw new IllegalStateException(msg + tail());
            }
            String line;
            try {
                line = protocolLines.poll(200, TimeUnit.MILLISECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new IllegalStateException("interrupted while waiting for READY", e);
            }
            if (line == null) {
                continue;
            }
            if ("READY".equals(line)) {
                return;
            }
            if (line.startsWith("ERR ")) {
                throw new IllegalStateException("shield-sidecar start failed: " + line + tail());
            }
        }
        String msg = "shield-sidecar READY timeout (" + readyTimeoutMs + "ms)";
        destroy();
        throw new IllegalStateException(msg + tail());
    }

    // ---------------------------------------------------------------- 看门狗

    private void startWatchdog() {
        if (watchdog != null) {
            return;
        }
        watchdog = new Thread(new Runnable() {
            @Override
            public void run() {
                while (!closing) {
                    try {
                        Thread.sleep(WATCHDOG_INTERVAL_MS);
                    } catch (InterruptedException e) {
                        return;
                    }
                    if (closing || !started || !autoRestart) {
                        continue;
                    }
                    Process p = process;
                    if (p != null && p.isAlive()) {
                        continue;
                    }
                    log("[watchdog] shield-sidecar 进程已退出 (exit=" + exitCode(p) + ")，自动重启…");
                    try {
                        restart();
                        log("[watchdog] shield-sidecar 已恢复，端口分配已重放");
                    } catch (RuntimeException e) {
                        log("[watchdog] 自动重启失败，2 秒后重试: " + e.getMessage());
                    }
                }
            }
        }, "gameshield-sidecar-watchdog");
        watchdog.setDaemon(true);
        watchdog.start();
    }

    /** 重启 sidecar 并重放全部 ADD 命令（线程安全，可被看门狗或业务方调用）。 */
    public void restart() {
        synchronized (commandLock) {
            if (closing) {
                throw new IllegalStateException("shield-sidecar is closing");
            }
            started = false;
            protocolLines.clear();
            destroy();
            launch();
            awaitReady();
            started = true;
            List<String> replay;
            synchronized (addCommands) {
                replay = new ArrayList<String>(addCommands);
            }
            for (String cmd : replay) {
                try {
                    sendLocked(cmd);
                } catch (RuntimeException e) {
                    log("[watchdog] 重放失败 " + cmd + ": " + e.getMessage());
                }
            }
        }
    }

    /** 若进程已退出则重启，返回是否发生过重启。业务可在关键时刻主动调用。 */
    public boolean restartIfDead() {
        Process p = process;
        if (p != null && p.isAlive()) {
            return false;
        }
        restart();
        return true;
    }

    /** sidecar 进程当前是否存活。 */
    public boolean isAlive() {
        Process p = process;
        return started && p != null && p.isAlive();
    }

    public void setAutoRestart(boolean v) {
        this.autoRestart = v;
    }

    // ---------------------------------------------------------------- 协议

    /** 记录最近若干行输出（环形，最多 RECENT_LOG_MAX 行）。 */
    private void remember(String line) {
        synchronized (recentLog) {
            recentLog.addLast(line);
            while (recentLog.size() > RECENT_LOG_MAX) {
                recentLog.removeFirst();
            }
        }
    }

    private void log(String line) {
        if (logListener != null) {
            logListener.onLog(line);
        }
    }

    /** 最近若干行 sidecar 输出，用于失败时一并抛出，避免"exited before READY"没有上下文。 */
    private String tail() {
        StringBuilder sb = new StringBuilder();
        synchronized (recentLog) {
            if (recentLog.isEmpty()) {
                return "";
            }
            sb.append("\n--- shield-sidecar 输出（最近 ").append(recentLog.size()).append(" 行）---");
            for (String l : recentLog) {
                sb.append('\n').append(l);
            }
        }
        return sb.toString();
    }

    /** 进程已退出时，把缓冲区里剩余的协议行也读干净（ERR 行常常晚于进程退出到达）。 */
    private String drainOnExit() {
        try {
            if (readerThread != null) {
                readerThread.join(300);
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
        StringBuilder sb = new StringBuilder();
        String line;
        while ((line = protocolLines.poll()) != null) {
            sb.append('\n').append(line);
        }
        return sb.toString();
    }

    /** 向 sidecar 发送一条命令，返回 OK/PONG 协议行；ERR 或超时抛异常。 */
    public String send(String commandLine) {
        // 不在锁外判 started: 看门狗重启期间 started 会短暂为 false,
        // 这里让调用方排队等重启完成，而不是直接抛错。
        synchronized (commandLock) {
            return sendLocked(commandLine);
        }
    }

    /** 已持有 commandLock 时使用，避免重入死锁。 */
    private String sendLocked(String commandLine) {
        if (!started) {
            throw new IllegalStateException("shield-sidecar is not started");
        }
        try {
            writer.write(commandLine);
            writer.newLine();
            writer.flush();
        } catch (IOException e) {
            throw new IllegalStateException("cannot write to shield-sidecar", e);
        }
        long deadline = System.currentTimeMillis() + commandTimeoutMs;
        while (System.currentTimeMillis() < deadline) {
            if (!process.isAlive()) {
                throw new IllegalStateException("shield-sidecar exited while handling: " + commandLine);
            }
            String line;
            try {
                line = protocolLines.poll(200, TimeUnit.MILLISECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new IllegalStateException("interrupted while waiting for reply", e);
            }
            if (line == null) {
                continue;
            }
            if (line.startsWith("ERR ")) {
                throw new IllegalStateException(line);
            }
            if (line.startsWith("OK ") || "PONG".equals(line)) {
                // 端口分配成功后记录，供进程重启时重放
                if (commandLine.startsWith("ADD ")) {
                    recordAdd(commandLine);
                }
                return line;
            }
        }
        throw new IllegalStateException("shield-sidecar command timeout: " + commandLine);
    }

    /** 记住 ADD 命令（同 proto+serviceID+port 的旧命令被替换，避免重放时重复监听）。 */
    private void recordAdd(String cmd) {
        String key = addKey(cmd);
        if (key == null) {
            return;
        }
        synchronized (addCommands) {
            for (Iterator<String> it = addCommands.iterator(); it.hasNext(); ) {
                if (key.equals(addKey(it.next()))) {
                    it.remove();
                }
            }
            addCommands.add(cmd.trim());
        }
    }

    private static String addKey(String cmd) {
        String[] f = cmd.trim().split("\\s+");
        if (f.length < 4 || !"ADD".equals(f[0])) {
            return null;
        }
        return f[1] + "|" + f[2] + "|" + f[3];
    }

    /** 优雅关闭：停看门狗 -> 发 QUIT -> 3 秒不退则强制结束。 */
    public void close() {
        closing = true;
        autoRestart = false;
        Thread w = watchdog;
        if (w != null) {
            w.interrupt();
            watchdog = null;
        }
        if (!started && process == null) {
            return;
        }
        if (started) {
            try {
                send("QUIT");
            } catch (RuntimeException ignored) {
                // 进程可能已退出，直接进入结束流程
            }
        }
        destroy();
        started = false;
    }

    /** 结束子进程（不等待业务收尾）。 */
    private void destroy() {
        Process p = process;
        if (p == null) {
            return;
        }
        try {
            if (!p.waitFor(3, TimeUnit.SECONDS)) {
                p.destroyForcibly();
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            p.destroyForcibly();
        }
    }

    private static int exitCode(Process p) {
        if (p == null) {
            return -1;
        }
        try {
            return p.exitValue();
        } catch (IllegalThreadStateException e) {
            return -1;
        }
    }

    private static boolean isProtocolLine(String line) {
        return "READY".equals(line) || "PONG".equals(line)
                || line.startsWith("OK ") || line.startsWith("ERR ");
    }

    public static final class Builder {
        private final String executable;
        private final String appKey;
        private final String appSecret;
        private String scheduler = "http://127.0.0.1:8080";
        private String ossSeed = "";
        private String anycast = "";
        private String kcpKey = "";
        private String publicKey = "";
        private String tlsServerName = "";
        private boolean enableUDP = true;
        private boolean autoRestart = true;
        private long readyTimeoutMs = 20000;
        private long commandTimeoutMs = 10000;
        private LogListener logListener;

        private Builder(String executable, String appKey, String appSecret) {
            this.executable = executable;
            this.appKey = appKey;
            this.appSecret = appSecret;
        }

        public Builder scheduler(String v) { this.scheduler = v; return this; }
        public Builder ossSeed(String v) { this.ossSeed = v; return this; }
        public Builder anycast(String v) { this.anycast = v; return this; }
        public Builder kcpKey(String v) { this.kcpKey = v; return this; }
        public Builder publicKey(String v) { this.publicKey = v; return this; }
        public Builder tlsServerName(String v) { this.tlsServerName = v; return this; }
        public Builder enableUDP(boolean v) { this.enableUDP = v; return this; }
        public Builder autoRestart(boolean v) { this.autoRestart = v; return this; }
        public Builder readyTimeoutMs(long v) { this.readyTimeoutMs = v; return this; }
        public Builder commandTimeoutMs(long v) { this.commandTimeoutMs = v; return this; }
        public Builder logListener(LogListener v) { this.logListener = v; return this; }

        private List<String> buildCommand() {
            List<String> cmd = new ArrayList<String>();
            cmd.add(executable);
            cmd.add("-key");
            cmd.add(appKey);
            cmd.add("-secret");
            cmd.add(appSecret);
            cmd.add("-scheduler");
            cmd.add(scheduler);
            if (notEmpty(ossSeed)) { cmd.add("-oss"); cmd.add(ossSeed); }
            if (notEmpty(anycast)) { cmd.add("-anycast"); cmd.add(anycast); }
            if (notEmpty(kcpKey)) { cmd.add("-kcp-key"); cmd.add(kcpKey); }
            if (notEmpty(publicKey)) { cmd.add("-pubkey"); cmd.add(publicKey); }
            if (notEmpty(tlsServerName)) { cmd.add("-tls-server-name"); cmd.add(tlsServerName); }
            if (!enableUDP) { cmd.add("-no-udp"); }
            return cmd;
        }

        public ShieldSidecar build() { return new ShieldSidecar(this); }
    }

    private static boolean notEmpty(String s) {
        return s != null && s.trim().length() > 0;
    }
}
