package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ai-gateway/internal/config"
	"ai-gateway/internal/quota"
	"ai-gateway/internal/server"
	"ai-gateway/internal/store"
)

func main() {
	initEnv := flag.Bool("init-env", false, "生成一份随机密码和密钥的 .env 就退出")
	impKeys := flag.Bool("import-keys", false, "把 .env 里填的三家 API 密钥加密存进库，然后清空 .env 里的原文")
	flag.Parse()
	if *impKeys {
		if err := importKeys(".env"); err != nil {
			slog.Error("没有导入完", "err", err)
			os.Exit(1)
		}
		return
	}
	if *initEnv {
		if err := config.InitEnv(".env"); err != nil {
			slog.Error("没有生成 .env", "err", err)
			os.Exit(1)
		}
		slog.Info("已生成 .env，管理员密码在里面的 ADMIN_PASSWORD")
		return
	}
	if err := run(); err != nil {
		slog.Error("网关退出", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	db, err := store.Open(cfg.DSN)
	if err != nil {
		return err
	}
	q := quota.New(db)
	h, err := server.New(db, cfg, q)
	if err != nil {
		return err
	}

	// 收到 Ctrl+C 或 docker stop 时 ctx 结束
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go q.RunSweeper(ctx, cfg.StaleAfter)

	srv := &http.Server{Addr: cfg.Addr, Handler: h, ReadHeaderTimeout: 10 * time.Second} // 不设写超时，流式回答可能要几分钟
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("网关启动", "addr", cfg.Addr)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	// 优雅退出：不收新请求，给进行中的回答最多 30 秒说完、结算完
	slog.Info("正在停止，等进行中的请求结束")
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
