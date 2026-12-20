package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"pulse/apps/server/internal/config"
	"pulse/apps/server/internal/privacy"
	"pulse/apps/server/internal/storage"
)

func main() {
	mode := flag.String("mode", "", "manifest|gate-on|replay|verify|status")
	file := flag.String("file", "", "删除清单文件路径（replay/verify 输入，manifest 输出）")
	out := flag.String("out", "", "manifest 模式输出文件")
	flag.Parse()
	if *mode == "" {
		fmt.Fprintln(os.Stderr, "用法: recovery -mode manifest -out <file> | gate-on | replay -file <file> | verify -file <file> | status")
		os.Exit(2)
	}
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
	switch *mode {
	case "manifest":
		entries, err := privacy.ExportDeletionManifest(db)
		if err != nil {
			log.Fatalf("导出删除清单失败: %v", err)
		}
		raw, err := privacy.ManifestJSON(entries)
		if err != nil {
			log.Fatalf("序列化清单失败: %v", err)
		}
		path := *out
		if path == "" {
			path = *file
		}
		if path == "" {
			fmt.Print(string(raw))
			return
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			log.Fatalf("写入清单失败: %v", err)
		}
		fmt.Printf("deletion_manifest_entries=%d path=%s\n", len(entries), path)
	case "gate-on":
		if err := privacy.SetRecoveryPending(db, true); err != nil {
			log.Fatalf("设置恢复闸门失败: %v", err)
		}
		fmt.Println("recovery_gate=pending")
	case "replay", "verify":
		if *file == "" {
			log.Fatalf("-file 必填")
		}
		raw, err := os.ReadFile(*file)
		if err != nil {
			log.Fatalf("读取清单失败: %v", err)
		}
		entries, err := privacy.ParseManifest(raw)
		if err != nil {
			log.Fatalf("解析清单失败: %v", err)
		}
		if *mode == "replay" {
			n, err := privacy.ReplayDeletionManifest(db, entries)
			if err != nil {
				log.Fatalf("重放删除清单失败: %v", err)
			}
			fmt.Printf("replayed_entries=%d\n", n)
			return
		}
		// verify：若传清单先重放确保幂等，再验证无复活事件并开放读写。
		n, err := privacy.ReplayDeletionManifest(db, entries)
		if err != nil {
			log.Fatalf("验证前重放删除清单失败: %v", err)
		}
		resurrected, err := privacy.VerifyNoResurrectedSubjects(db)
		if err != nil {
			log.Fatalf("验证删除状态失败: %v", err)
		}
		if resurrected > 0 {
			log.Fatalf("恢复验证失败: 仍有 %d 条已删除主体事件，保持恢复闸门关闭", resurrected)
		}
		if err := privacy.SetRecoveryPending(db, false); err != nil {
			log.Fatalf("解除恢复闸门失败: %v", err)
		}
		fmt.Printf("recovery_verified entries=%d resurrected=0 gate=open at=%s\n", n, time.Now().UTC().Format(time.RFC3339))
	case "status":
		fmt.Printf("recovery_pending=%v\n", privacy.RecoveryPending(db))
	default:
		log.Fatalf("未知模式 %q", *mode)
	}
}
