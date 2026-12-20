package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"pulse/apps/server/internal/config"
)

func main() {
	dir := flag.String("dir", "migrations", "迁移文件目录")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: migrate [-dir migrations] <up|up-by-one|down|status|redo|reset|version|create> [args]")
		os.Exit(2)
	}

	command := args[0]

	// create 只需要目录，不需要连接数据库和读取配置。
	if command == "create" {
		if len(args) < 2 {
			log.Fatalf("用法: migrate create <name> [sql|go]")
		}
		kind := "sql"
		if len(args) >= 3 {
			kind = args[2]
		}
		if err := goose.Create(nil, *dir, args[1], kind); err != nil {
			log.Fatalf("创建迁移失败: %v", err)
		}
		return
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	db, err := sql.Open("pgx", cfg.DB.DSN())
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer func() { _ = db.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if err := goose.SetDialect("postgres"); err != nil {
		log.Fatalf("设置数据库方言失败: %v", err)
	}
	if err := goose.RunContext(ctx, command, db, *dir, args[1:]...); err != nil {
		log.Fatalf("执行迁移 %q 失败: %v", command, err)
	}
}
