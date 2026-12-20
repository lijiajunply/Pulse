APP_NAME    := pulse
BIN_DIR     := bin
API_BIN     := $(BIN_DIR)/pulse-api
WORKER_BIN  := $(BIN_DIR)/pulse-worker
MIGRATE_BIN := $(BIN_DIR)/pulse-migrate
GOBIN       := $(shell go env GOPATH)/bin
AIR         := $(GOBIN)/air
COMPOSE     := docker compose -f ../../docker-compose.yml
PG_URL      := postgres://pulse:pulse_dev_pw@127.0.0.1:5432/pulse?sslmode=disable
MIG_DIR     := migrations
MIGRATE     := go run ./cmd/migrate -dir $(MIG_DIR)

.PHONY: help run dev worker build tidy fmt vet test lint db-up db-down db-docker db-stop psql \
        migrate-create migrate-up migrate-status migrate-down migrate-redo

help: ## 显示可用命令
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}'

run: ## 直接运行 API
	go run ./cmd/api

dev: ## 热重载 API（需 air）
	$(AIR) -c .air.toml

worker: ## 直接运行 Worker
	go run ./cmd/worker

build: ## 编译 api / worker / migrate 到 bin/
	go build -o $(API_BIN) ./cmd/api
	go build -o $(WORKER_BIN) ./cmd/worker
	go build -o $(MIGRATE_BIN) ./cmd/migrate

tidy: ## 同步 go.mod / go.sum
	go mod tidy

vet: ## go vet
	go vet ./...

test: ## 运行测试
	go test ./...

lint: ## 静态检查（golangci-lint）
	golangci-lint run ./...

fmt: ## 格式化（gofmt + goimports）
	golangci-lint fmt ./...

db-up: ## 启动本机 Homebrew Postgres
	brew services start postgresql@18

db-down: ## 停止本机 Homebrew Postgres
	brew services stop postgresql@18

db-docker: ## 用 docker compose 启动 Postgres（与 db-up 二选一）
	$(COMPOSE) up -d postgres

db-stop: ## 停止 docker compose 的 Postgres
	$(COMPOSE) down

psql: ## 连接本地数据库
	psql "$(PG_URL)"

migrate-create: ## 新建迁移：make migrate-create name=add_projects
	@test -n "$(name)" || (echo "用法: make migrate-create name=add_projects" && exit 1)
	$(MIGRATE) create $(name) sql

migrate-up: ## 执行所有未执行的迁移
	$(MIGRATE) up

migrate-status: ## 查看迁移状态
	$(MIGRATE) status

migrate-down: ## 回滚最近一个迁移
	$(MIGRATE) down

migrate-redo: ## 回滚并重新执行最近一个迁移
	$(MIGRATE) redo
