SERVER_DIR := apps/server

.PHONY: help server-run server-dev server-worker server-build server-tidy server-fmt server-vet server-test server-lint \
        db-up db-down db-docker db-stop psql migrate-create migrate-up migrate-status migrate-down migrate-redo \
        dashboard-install dashboard-dev dashboard-build dashboard-preview dashboard-typecheck dashboard-lint \
        dashboard-format dashboard-format-check

help: ## 显示可用命令
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}'

server-run: ## 直接运行 API
	$(MAKE) -C $(SERVER_DIR) run

server-dev: ## 热重载 API（需 air）
	$(MAKE) -C $(SERVER_DIR) dev

server-worker: ## 运行 Worker
	$(MAKE) -C $(SERVER_DIR) worker

server-build: ## 编译 api / worker / migrate 到 apps/server/bin/
	$(MAKE) -C $(SERVER_DIR) build

server-tidy: ## 同步 Go 依赖
	$(MAKE) -C $(SERVER_DIR) tidy

server-fmt: ## 格式化 Go 代码
	$(MAKE) -C $(SERVER_DIR) fmt

server-vet: ## go vet
	$(MAKE) -C $(SERVER_DIR) vet

server-test: ## 运行 Go 测试
	$(MAKE) -C $(SERVER_DIR) test

server-lint: ## golangci-lint
	$(MAKE) -C $(SERVER_DIR) lint

db-up: ## 启动本机 Homebrew Postgres
	$(MAKE) -C $(SERVER_DIR) db-up

db-down: ## 停止本机 Homebrew Postgres
	$(MAKE) -C $(SERVER_DIR) db-down

db-docker: ## 用 docker compose 启动 Postgres
	$(MAKE) -C $(SERVER_DIR) db-docker

db-stop: ## 停止 docker compose 的 Postgres
	$(MAKE) -C $(SERVER_DIR) db-stop

psql: ## 连接本地数据库
	$(MAKE) -C $(SERVER_DIR) psql

migrate-create: ## 新建迁移：make migrate-create name=add_projects
	$(MAKE) -C $(SERVER_DIR) migrate-create name=$(name)

migrate-up: ## 执行所有未执行的迁移
	$(MAKE) -C $(SERVER_DIR) migrate-up

migrate-status: ## 查看迁移状态
	$(MAKE) -C $(SERVER_DIR) migrate-status

migrate-down: ## 回滚最近一个迁移
	$(MAKE) -C $(SERVER_DIR) migrate-down

migrate-redo: ## 回滚并重新执行最近一个迁移
	$(MAKE) -C $(SERVER_DIR) migrate-redo

dashboard-install: ## 安装前端依赖（pnpm workspace）
	pnpm install

dashboard-dev: ## 启动 Dashboard 开发服务器（http://localhost:5173）
	pnpm --filter @pulse/dashboard dev

dashboard-build: ## 类型检查并构建 Dashboard
	pnpm --filter @pulse/dashboard build

dashboard-preview: ## 预览 Dashboard 构建产物（http://localhost:4173）
	pnpm --filter @pulse/dashboard preview

dashboard-typecheck: ## Dashboard TypeScript 类型检查
	pnpm --filter @pulse/dashboard typecheck

dashboard-lint: ## Dashboard 静态检查（oxlint）
	pnpm --filter @pulse/dashboard lint

dashboard-format: ## Dashboard 格式化（Prettier）
	pnpm --filter @pulse/dashboard format

dashboard-format-check: ## 检查 Dashboard 格式
	pnpm --filter @pulse/dashboard format:check
