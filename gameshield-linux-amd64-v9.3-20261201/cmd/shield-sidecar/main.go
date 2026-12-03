// shield-sidecar: 供 Java / C# / Python 等非 Go 客户端使用的本地代理进程。
//
// 它封装 goshield SDK 的完整协议栈（调度/HMAC握手/smux/KCP），对上层只暴露
// 一个极简的 stdin/stdout 文本协议，宿主语言无需复刻私有协议即可集成。
//
// 启动参数:
//
//	shield-sidecar -key <AppKey> -secret <AppSecret> -scheduler <URL> [options]
//
// stdout 协议行 (宿主语言按行读取):
//
//	READY                       初始化完成，可以下发命令
//	OK <cmd...>                 命令成功
//	ERR <cmd...> : <reason>     命令失败
//	PONG                        PING 的响应
//
// stdin 命令:
//
//	PING                        探活
//	ADD tcp <ServiceID> <port>  分配本地 TCP 端口，业务流量走 smux 隧道 (长连接)
//	ADD udp <ServiceID> <port>  分配本地 UDP 端口，业务流量走 KCP 隧道
//	ADD ws  <ServiceID> <port> [path]  启动本地 WebSocket 长连接网关 (默认路径 /)
//	QUIT                        优雅退出
//
// 注意: SDK 自身的日志输出到 stderr，不会污染 stdout 协议行。
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"gameshield/sdk/goshield"
)

func main() {
	var (
		appKey    = flag.String("key", "", "AppKey (required)")
		appSecret = flag.String("secret", "", "AppSecret (required)")
		scheduler = flag.String("scheduler", "", "调度中心地址; 多个用逗号分隔 (也可用环境变量 GS_SCHEDULER)")
		ossSeed   = flag.String("oss", "", "OSS 静态调度种子 URL (可选)")
		anycast   = flag.String("anycast", "", "兜底 IP 列表, 逗号分隔 (可选)")
		kcpKey    = flag.String("kcp-key", "", "KCP 加密密钥, 须与节点 kcp_key 一致")
		pubKey    = flag.String("pubkey", "", "调度响应验签公钥 hex (可选, 见 /api/schedule/pubkey)")
		tlsName   = flag.String("tls-server-name", "", "TLS SNI, 留空为明文 TCP")
		noUDP     = flag.Bool("no-udp", false, "禁用 UDP 加速")
	)
	flag.Parse()

	if *appKey == "" || *appSecret == "" {
		fmt.Fprintln(os.Stderr, "shield-sidecar: -key and -secret are required")
		os.Exit(2)
	}

	// 调度地址来源优先级: -scheduler 参数 > 环境变量 GS_SCHEDULER > 本机默认。
	// 支持逗号分隔的多个地址 (主备/多活), SDK 内部按顺序尝试并粘在可用的那个上。
	schedRaw := strings.TrimSpace(*scheduler)
	if schedRaw == "" {
		schedRaw = strings.TrimSpace(os.Getenv("GS_SCHEDULER"))
	}
	if schedRaw == "" {
		schedRaw = "http://127.0.0.1:8080"
	}
	opts := []func(*goshield.Options){
		goshield.WithSchedulerURL(schedRaw),
		func(o *goshield.Options) {
			if *pubKey != "" {
				o.SchedulePubKey = *pubKey
			}
		},
	}
	if *ossSeed != "" {
		opts = append(opts, goshield.WithOSSSeedURL(*ossSeed))
	}
	if *anycast != "" {
		parts := strings.Split(*anycast, ",")
		clean := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				clean = append(clean, p)
			}
		}
		if len(clean) > 0 {
			opts = append(opts, goshield.WithAnycastIPs(clean...))
		}
	}
	if *kcpKey != "" {
		opts = append(opts, goshield.WithKCPKey(*kcpKey))
	}
	if *tlsName != "" {
		opts = append(opts, goshield.WithTLS(*tlsName))
	}
	if !*noUDP {
		opts = append(opts, goshield.WithUDP())
	}

	client := goshield.New(*appKey, *appSecret, opts...)
	if err := client.Start(); err != nil {
		fmt.Printf("ERR start : %v\n", err)
		os.Exit(1)
	}
	defer client.Close()

	fmt.Println("READY")

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 4096), 64*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		switch {
		case line == "PING":
			fmt.Println("PONG")

		case line == "QUIT":
			fmt.Println("OK QUIT")
			return

		case len(fields) >= 4 && fields[0] == "ADD":
			proto, serviceID, portStr := fields[1], fields[2], fields[3]
			port, err := strconv.Atoi(portStr)
			if err != nil || port <= 0 || port > 65535 {
				fmt.Printf("ERR %s : invalid port %q\n", line, portStr)
				continue
			}
			var addErr error
			switch proto {
			case "tcp":
				addErr = client.StartLocalPort(serviceID, port)
			case "udp":
				addErr = client.StartLocalUDP(serviceID, port)
			case "ws":
				path := "/"
				if len(fields) >= 5 {
					path = fields[4]
				}
				addErr = client.StartLocalWS(serviceID, port, path)
			default:
				fmt.Printf("ERR %s : unknown protocol %q\n", line, proto)
				continue
			}
			if addErr != nil {
				fmt.Printf("ERR %s : %v\n", line, addErr)
				continue
			}
			fmt.Printf("OK %s\n", line)

		default:
			fmt.Printf("ERR %s : unknown command\n", line)
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintln(os.Stderr, "shield-sidecar: stdin:", err)
	}
}
