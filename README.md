# Pulse 通用产品分析平台

自建的通用产品分析平台，首期服务光序与 MarketOurs。需求与契约见:

- [需求与数据契约](docs/pulse-analytics/spec.md)
- [技术设计](docs/pulse-analytics/design.md)
- [分阶段实施计划](docs/pulse-analytics/plan.md)

当前仓库已完成 P0 基础闭环：v1 契约/夹具/三端校验器、Go 服务与 PostgreSQL 迁移、管理 API 与权限、采集/去重/聚合/删除流程、Flutter SDK 核心、以及 Dashboard 项目页。

已实现范围与证据见 [测试规程](docs/pulse-analytics/test.md) 与 `docs/pulse-analytics/evidence/`。P1 核心也已补充：浏览器 SDK、身份关联 API、可信事实 outbox 参考实现、结构化趋势/漏斗/留存 API、保存分析、聚合导出与 Dashboard 分析页面；P2 高级路径/分群/拖拽看板与真实业务仓库接入/生产演练按任务清单继续推进。

## 目录结构

```
apps/server/           Go 模块化服务（API / Worker / 迁移）
  cmd/api/             API 入口：HTTP 服务、健康探针、优雅关闭
  cmd/worker/          Worker 入口：聚合、清理、删除等后台任务
  cmd/migrate/         goose 迁移命令
  internal/config/     环境变量加载与校验
  internal/storage/    Postgres 连接与连接池
  internal/iam/        管理身份与角色授权
  internal/project/    工作空间、项目、应用、环境
  internal/ingest/     采集契约与可靠写入
  internal/registry/   事件/属性定义与配置发布
  internal/privacy/    删除凭证与删除工作流
  internal/analytics/  查询编译与标准分析
  internal/aggregation/聚合重算与保留清理
  migrations/          SQL 迁移文件
  .env.example         本地环境变量模板
  .air.toml            热重载配置
  .golangci.yml        静态检查配置
apps/dashboard/       React + TypeScript + Vite + shadcn/ui + TanStack Query/Table + ECharts
pnpm-workspace.yaml   pnpm workspace（apps/dashboard、packages/*、sdks/javascript）
sdks/flutter/         Flutter 采集 SDK（待初始化）
sdks/javascript/      浏览器采集 SDK（待初始化）
packages/protocol/    OpenAPI 与协议定义（待初始化）
packages/schema/      事件定义格式（待初始化）
packages/fixtures/    正反样例与固定夹具（待初始化）
packages/codegen/     Dart / TS / Go 定义生成（待初始化）
templates/            项目模板：general / utility / community
deploy/               部署与备份恢复手册
examples/             示例接入
docker-compose.yml    本机开发用 Postgres 18
Makefile              常用命令入口
```

## 环境要求

| 工具 | 版本 | 说明 |
|---|---|---|
| Go | 1.27.4+ | `go version`（与 `apps/server/go.mod` 一致） |
| Node.js | 24+ | `node -v` |
| pnpm | 12+ | `pnpm -v` |
| Postgres | 18 | 本机 Homebrew 或 docker compose 二选一 |
| air | 最新 | 热重载，`go install github.com/air-verse/air@latest` |
| golangci-lint | 最新 | 可选，`brew install golangci-lint` |

## 快速开始

```bash
# 1. 配置（首次，.env 已 gitignore）
cp apps/server/.env.example apps/server/.env

# 2. 启动 Postgres（二选一）
make db-docker    # docker compose 启动 Postgres 18
# make db-up      # 或本机 Homebrew 服务（首次需建角色与库，见下）

# Homebrew 方式首次需要建库建用户
psql -d postgres -c "CREATE ROLE pulse LOGIN PASSWORD 'pulse_dev_pw'"
createdb -O pulse pulse

# 3. 迁移（当前还没有迁移文件）
make migrate-status
make migrate-up

# 4. 跑起来
make server-dev   # 热重载 API
make server-run   # 或普通运行
make server-worker # 另开终端运行 Worker
```

启动 Dashboard：

```bash
# 首次安装前端依赖（pnpm workspace）
make dashboard-install
cp apps/dashboard/.env.example apps/dashboard/.env.local

# 开发服务器，默认代理 /api、/v1、/healthz、/readyz 到 127.0.0.1:8080
make dashboard-dev        # http://localhost:5173
make dashboard-build      # 类型检查并构建到 apps/dashboard/dist
make dashboard-typecheck
make dashboard-lint
make dashboard-format
```

启动后：

- `GET http://localhost:8080/healthz` → 存活探针，`{"status":"ok"}`
- `GET http://localhost:8080/readyz` → 就绪探针，检查数据库连通性

就绪探针与存活探针分开，与设计文档中“健康探针区分进程存活和可接收”一致。

## 配置项

全部通过环境变量注入，本地由 `apps/server/.env` 提供（已 gitignore）。见 [apps/server/.env.example](apps/server/.env.example)。

| 变量 | 默认值 | 说明 |
|---|---|---|
| `APP_NAME` | `pulse` | 服务名 |
| `APP_ENV` | `development` | 运行环境 |
| `APP_PORT` | `8080` | API 端口 |
| `GIN_MODE` | `debug` | `debug` / `release` / `test` |
| `DB_HOST` / `DB_PORT` | `127.0.0.1` / `5432` | Postgres 地址 |
| `DB_USER` / `DB_PASSWORD` / `DB_NAME` | `pulse` / 空 / `pulse` | 账号与库名，密码必填 |
| `DB_SSLMODE` | `disable` | 本地关闭 SSL，生产按部署环境设置 |
| `DB_TIMEZONE` | `UTC` | 默认 UTC 存储 |
| `DB_MAX_OPEN_CONNS` / `DB_MAX_IDLE_CONNS` | `25` / `5` | 连接池 |
| `DB_CONN_MAX_LIFETIME` | `30m` | 连接最长存活时间 |
| `WORKER_POLL_INTERVAL` | `5s` | Worker 轮询间隔 |
| `CORS_ALLOW_ORIGINS` | `http://localhost:5173,http://127.0.0.1:5173` | Dashboard 开发服务器跨域白名单 |

生产环境设置 `APP_ENV=production`、`GIN_MODE=release`，由部署平台注入 `DB_PASSWORD` 等敏感值，不要提交 `.env`。

Dashboard 环境变量见 [apps/dashboard/.env.example](apps/dashboard/.env.example)：

| 变量 | 默认值 | 说明 |
|---|---|---|
| `VITE_API_BASE_URL` | `/api/v1` | 管理 API 基地址，供 `src/lib/api.ts` 使用 |
| `VITE_API_PROXY_TARGET` | `http://127.0.0.1:8080` | Vite 开发服务器代理目标（仅开发环境） |

前端详细配置与目录说明见 [apps/dashboard/README.md](apps/dashboard/README.md)。

## 验证与校验

```bash
# 服务端
cd apps/server && GOTOOLCHAIN=local go build ./... && go vet ./... && go test ./...

# 数据库迁移与集成测试（使用临时/本机开发库，禁止生产库）
cd apps/server
go run ./cmd/migrate -dir migrations up
PULSE_INTEGRATION=1 go test ./internal/integration -count=1 -v

# 协议夹具三端一致性与生成物漂移
cd apps/server && go test ./internal/registry
node packages/schema/scripts/check-fixtures.mjs
dart run sdks/flutter/tool/check_fixtures.dart
node packages/codegen/generate.mjs --check

# Flutter SDK
cd sdks/flutter && flutter analyze && flutter test

# 浏览器 SDK
node --test sdks/javascript/test/*.test.mjs

# Dashboard
pnpm dashboard:typecheck && pnpm dashboard:lint && pnpm dashboard:format:check && pnpm dashboard:build
```

### 已实现能力概览

- **协议与目录**：`packages/protocol/openapi.yaml`、`packages/schema/catalog.json`、`packages/fixtures/v1/`、`packages/codegen/`；Go/TypeScript/Dart 三端校验结果一致。
- **服务端**：`/v1/batch`、`/v1/capture`、`/v1/config`（ETag/304）、`/v1/privacy/{enroll,delete,status}`；管理 API 覆盖工作空间/项目/应用/环境/Key/成员/字典/配置发布回滚/概览/实时/质量/性能/版本/删除/审计；事务去重与 `id_conflict`；Worker 聚合、删除状态机与保留清理；就绪探针检查迁移版本。
- **Flutter SDK**：`sdks/flutter` 提供 `Pulse.initialize` 幂等入口、授权状态机、SQLite 队列与租约、可靠发送（重试/退避/拆批/限流/暂停/逐条回执）、配置收窄与采样、会话/页面语义、独立删除入口。
- **Dashboard**：登录与会话、工作空间/项目创建、`/p/:projectId/{setup,overview,live,events,quality,config,performance,versions,insights,funnels,retention,dashboards,settings}`；项目/环境/应用筛选常驻，图表与表格显示时区、样本量、数据水位与缺数据状态。
- **P1 核心**：`sdks/javascript/` 浏览器 SDK（IndexedDB 队列、多 Tab 撤回同步、可见路由、曝光计时、sendBeacon 不确认）；`/v1/identities/{link,unlink}` 与 `internal/outbox` 事务内 outbox/投递参考实现；`/insights/{trends,breakdown,funnels,retention,paths}`、分群、保存分析/看板/聚合导出 API。
- **P2/G 核心**：路径分析（连续节点折叠、深度 5/上限 10、低频并入其他、最后观察点）、分群 CRUD/动态评估、可拖拽看板布局（服务端布局校验 + 键盘排序 + 表格替代）、告警规则（拒绝率/聚合落后/存储使用，连续窗口/冷却/恢复）、`/capacity` 容量指标、`deploy/scripts/{backup,restore,drill}.sh` 与 `cmd/recovery` 恢复闸门/删除清单重放。

## 常用命令

```bash
make help                  # 根目录查看全部命令
make server-dev            # 热重载 API
make server-worker         # 运行 Worker
make server-build          # 编译到 apps/server/bin/
make server-tidy           # 同步依赖
make server-fmt            # 格式化
make server-vet            # go vet
make server-test           # 测试
make server-lint           # golangci-lint
make psql                  # 连接数据库
make migrate-create name=add_projects
make migrate-up
make migrate-status
make migrate-down
make migrate-redo

make dashboard-install      # 安装前端依赖（pnpm install）
make dashboard-dev          # Dashboard 开发服务器
make dashboard-build        # Dashboard 类型检查并构建
make dashboard-preview      # 预览构建产物
make dashboard-typecheck    # TypeScript 类型检查
make dashboard-lint         # oxlint
make dashboard-format       # Prettier 格式化
```

### 添加 shadcn/ui 组件

```bash
cd apps/dashboard
pnpm dlx shadcn@latest add <component>
```

若终端配置了 HTTP 代理导致 registry 请求失败，可临时取消代理变量后执行：

```bash
env -u http_proxy -u https_proxy -u all_proxy pnpm dlx shadcn@latest add <component>
```

## 约定

- 所有业务时间以 `timestamptz` 按 UTC 存储；项目展示时区默认 `Asia/Shanghai`。
- 管理 API 前缀 `/api/v1`，采集 API 前缀 `/v1`（尚未实现）。
- Dashboard 开发端口 `5173`，预览端口 `4173`；生产构建应经同源网关访问管理 API。
- 采集凭据、服务端密钥只放环境变量或密钥管理，不进日志与构建产物。
- 本地与 CI 只用合成数据。
