// edge-gateway: 游戏盾边缘高防网关
// 部署在任意云/IDC 的自管节点服务器上。
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"gameshield/internal/config"
	"gameshield/internal/gateway"
)

func main() {
	cfgPath := flag.String("c", "deploy/edge.yaml", "config file path")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))
	slog.SetDefault(logger)

	cfg, err := config.LoadEdge(*cfgPath)
	if err != nil {
		logger.Error("load config failed", "err", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	gw, err := gateway.New(cfg, logger)
	if err != nil {
		logger.Error("init gateway failed", "err", err)
		os.Exit(1)
	}
	if err := gw.Run(ctx); err != nil {
		logger.Error("gateway exited with error", "err", err)
		os.Exit(1)
	}
}
