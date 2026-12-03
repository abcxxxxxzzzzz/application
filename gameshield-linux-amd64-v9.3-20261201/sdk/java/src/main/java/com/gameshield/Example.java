package com.gameshield;

/** Java 客户端集成示例（编译后可直接运行，参数见 README）。 */
public final class Example {

    public static void main(String[] args) throws Exception {
        String appKey = arg(args, 0, System.getenv("GS_APP_KEY"));
        String appSecret = arg(args, 1, System.getenv("GS_APP_SECRET"));
        String scheduler = arg(args, 2, "http://127.0.0.1:8080");
        String sidecar = arg(args, 3, "bin/shield-sidecar.exe");

        if (appKey == null || appSecret == null) {
            System.err.println("usage: Example <AppKey> <AppSecret> [SchedulerURL] [SidecarPath]");
            System.err.println("   or set env GS_APP_KEY / GS_APP_SECRET");
            return;
        }

        GameShieldClient.Options opts = new GameShieldClient.Options()
                .sidecar(sidecar)
                .scheduler(scheduler);

        try (GameShieldClient gs = GameShieldClient.init(appKey, appSecret, opts)) {
            // 业务 ServiceID 与控制台「转发规则」中配置的保持一致
            gs.startLocalPort("login", 7777);
            gs.startLocalUDP("battle", 7778);

            System.out.println("GameShield ready: connect 127.0.0.1:7777 (login)");
            System.out.println("                  127.0.0.1:7778/udp (battle)");

            // 此处把游戏原本连接服务器的地址替换为 127.0.0.1:7777 即可。
            // 示例进程保持运行；真实游戏中随游戏生命周期调用 close()。
            Thread.currentThread().join();
        }
    }

    private static String arg(String[] args, int index, String fallback) {
        return args.length > index && args[index].length() > 0 ? args[index] : fallback;
    }
}
