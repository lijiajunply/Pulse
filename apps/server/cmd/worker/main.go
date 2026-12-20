package main

import (
	"context"
	"log"
	"os/signal"
	"syscall"
	"time"

	"pulse/apps/server/internal/aggregation"
	"pulse/apps/server/internal/alerts"
	"pulse/apps/server/internal/analytics"
	"pulse/apps/server/internal/config"
	"pulse/apps/server/internal/privacy"
	"pulse/apps/server/internal/storage"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	db, err := storage.NewPostgres(cfg)
	if err != nil {
		log.Fatalf("连接数据库失败: %v", err)
	}
	if sqlDB, err := db.DB(); err == nil {
		defer func() { _ = sqlDB.Close() }()
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Printf("[%s] %s worker 已启动，轮询间隔 %s", cfg.Env, cfg.AppName, cfg.Worker.PollInterval)

	ticker := time.NewTicker(cfg.Worker.PollInterval)
	defer ticker.Stop()
	lastRetention := time.Time{}

	runTick := func() {
		now := time.Now().UTC()
		deletions, err := privacy.ProcessDeletions(db)
		if err != nil {
			log.Printf("删除任务失败: %v", err)
		}
		windows, err := aggregation.ProcessDirtyWindows(db, now, 20)
		if err != nil {
			log.Printf("聚合任务失败: %v", err)
		}
		if alertEvents, err := alerts.EvaluateAlerts(db, now); err != nil {
			log.Printf("告警评估失败: %v", err)
		} else if alertEvents > 0 {
			log.Printf("产生告警事件: %d", alertEvents)
		}
		if exported, err := analytics.ProcessExports(db, now); err != nil {
			log.Printf("导出任务失败: %v", err)
		} else if exported > 0 {
			log.Printf("导出任务完成: %d", exported)
		}
		if now.Sub(lastRetention) >= 5*time.Minute {
			lastRetention = now
			if counts, err := aggregation.RunRetention(db, now); err != nil {
				log.Printf("保留清理失败: %v", err)
			} else if counts["events"] > 0 || counts["event_dedup"] > 0 {
				log.Printf("保留清理完成: events=%d dedup=%d", counts["events"], counts["event_dedup"])
			}
		}
		if deletionCount := deletions; deletionCount > 0 || windows > 0 {
			log.Printf("worker tick: deletions=%d windows=%d", deletions, windows)
		}
	}

	for {
		select {
		case <-ctx.Done():
			log.Println("worker 已退出")
			return
		case <-ticker.C:
			runTick()
		}
	}
}
