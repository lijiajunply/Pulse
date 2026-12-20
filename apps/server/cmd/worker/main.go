package main

import (
	"context"
	"log"
	"os/signal"
	"syscall"
	"time"

	"pulse/apps/server/internal/config"
	"pulse/apps/server/internal/storage"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	if _, err := storage.NewPostgres(cfg); err != nil {
		log.Fatalf("连接数据库失败: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Printf("[%s] %s worker 已启动，轮询间隔 %s", cfg.Env, cfg.AppName, cfg.Worker.PollInterval)

	ticker := time.NewTicker(cfg.Worker.PollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Println("worker 已退出")
			return
		case <-ticker.C:
			// TODO: 领取 dirty_windows / 到期清理 / 删除任务等后台工作。
		}
	}
}
