// console: 游戏盾控制中心 —— 多租户商业后台 + 调度中心 + 控制台前端
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"gameshield/internal/config"
	"gameshield/internal/console"
	"gameshield/internal/store"
)

func main() {
	cfgPath := flag.String("c", "deploy/console.yaml", "config file path")
	// 离线重置管理员密码: 忘了密码又不方便清库时用。
	// 只连数据库改 bcrypt 哈希, 不启动 HTTP 服务。
	resetUser := flag.String("reset-password", "", "重置指定管理员账号的密码后退出 (例: -reset-password admin)")
	resetPwd := flag.String("new-password", "", "配合 -reset-password: 直接指定新密码; 留空则交互输入")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.LoadConsole(*cfgPath)
	if err != nil {
		logger.Error("load config failed", "err", err)
		os.Exit(1)
	}

	// ---- 离线改密模式: 先做纯本地校验, 免得连上库才发现密码不合格 ----
	if *resetUser != "" {
		pwd := *resetPwd
		if pwd == "" {
			fmt.Print("请输入新密码: ")
			b, _ := console.ReadPassword()
			pwd = strings.TrimSpace(b)
		}
		if pwd == "" {
			fmt.Fprintln(os.Stderr, "新密码不能为空")
			os.Exit(1)
		}
		if msg := console.CheckPasswordStrength(pwd); msg != "" {
			fmt.Fprintln(os.Stderr, msg)
			os.Exit(1)
		}
		st, err := store.Open(cfg.MySQL)
		if err != nil {
			fmt.Fprintln(os.Stderr, "连不上数据库，无法改密：", err)
			fmt.Fprintln(os.Stderr, "请确认 deploy/console.yaml 里的 mysql.dsn 正确，且 MySQL 已启动。")
			os.Exit(1)
		}
		defer st.Close()
		if err := console.ResetPassword(context.Background(), st, *resetUser, pwd); err != nil {
			fmt.Fprintln(os.Stderr, "重置失败:", err)
			os.Exit(1)
		}
		fmt.Printf("已重置账号 %s 的密码，直接用它登录即可（无需重启 console）\n", *resetUser)
		return
	}

	st, err := store.Open(cfg.MySQL)
	if err != nil {
		logger.Error("open database failed", "err", err)
		os.Exit(1)
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv, err := console.NewServer(cfg, st, logger)
	if err != nil {
		logger.Error("init console failed", "err", err)
		os.Exit(1)
	}

	// 启动后台任务: 接口调用日志批量落库
	srv.StartBackground(ctx)

	// 注意: 线路组为 APP 独占绑定, 不在启动时自动分配, 避免抢占管理员为特定租户预留的组。
	// 需要批量分配时可调用 POST /api/groups/bind-all。

	// 启动时确保管理员账号存在 (默认 admin / admin@2026, 可用 ADMIN_PASSWORD 覆盖)
	if err := srv.EnsureAdmin(ctx); err != nil {
		logger.Error("ensure admin failed", "err", err)
		os.Exit(1)
	}

	// 定时扫描: 超过心跳超时未上报的节点自动标记离线
	go func() {
		tick := time.NewTicker(10 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				n, err := st.SweepOffline(ctx, cfg.NodeOfflineAfter)
				if err != nil {
					logger.Warn("sweep offline nodes failed", "err", err)
				} else if n > 0 {
					logger.Warn("nodes marked offline", "count", n)
					srv.NotifyNodeOffline(int(n))
				}
			}
		}
	}()

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	logger.Info("console started", "addr", cfg.ListenAddr)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("console exited with error", "err", err)
		os.Exit(1)
	}
	logger.Info("console stopped gracefully")
}
