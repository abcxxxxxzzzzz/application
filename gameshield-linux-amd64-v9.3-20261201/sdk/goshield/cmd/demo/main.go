// demo: SDK 集成示例 —— 游戏客户端侧仅需 3 步
package main

import (
	"flag"
	"log"

	"gameshield/sdk/goshield"
)

func main() {
	var (
		appKey     = flag.String("key", "", "AppKey")
		appSecret  = flag.String("secret", "", "AppSecret")
		scheduler  = flag.String("scheduler", "http://127.0.0.1:8080", "调度中心地址")
		tcpService = flag.String("tcp", "login", "TCP 业务 ServiceID (空=跳过)")
		tcpPort    = flag.Int("tcp-port", 7777, "TCP 本地映射端口")
		udpService = flag.String("udp", "", "UDP 业务 ServiceID (空=跳过)")
		udpPort    = flag.Int("udp-port", 7778, "UDP 本地映射端口")
	)
	flag.Parse()

	if *appKey == "" || *appSecret == "" {
		log.Fatal("usage: demo -key <AppKey> -secret <AppSecret>")
	}

	// 1. 初始化: GameShieldManager.init(appKey, appSecret)
	gs := goshield.New(*appKey, *appSecret,
		goshield.WithSchedulerURL(*scheduler),
		goshield.WithAnycastIPs("127.0.0.1"), // 兜底 Anycast (演示)
		goshield.WithUDP(),
	)

	// 2. 启动 (自动调度 + 建隧道 + 弱网自适应)
	if err := gs.Start(); err != nil {
		log.Fatalf("start: %v", err)
	}

	// 3. 将游戏原本连接服务器域名的代码, 替换为连接 SDK 返回的本地端口
	if *tcpService != "" {
		if err := gs.StartLocalPort(*tcpService, *tcpPort); err != nil {
			log.Fatalf("local tcp: %v", err)
		}
		log.Printf("TCP: connect 127.0.0.1:%d (service=%s)", *tcpPort, *tcpService)
	}
	if *udpService != "" {
		if err := gs.StartLocalUDP(*udpService, *udpPort); err != nil {
			log.Fatalf("local udp: %v", err)
		}
		log.Printf("UDP: connect 127.0.0.1:%d (service=%s)", *udpPort, *udpService)
	}

	select {} // 常驻
}
