# Pulse 通用产品分析平台 · 测试规程

[需求与契约](spec.md) · [技术设计](design.md) · [实施计划](plan.md) · [任务清单](task.md)

本规程把 `task.md` 第 8 节的 T01–T40 固化为可重复执行的场景，给出准备数据、操作、预期、计数对账、证据与适用平台。
状态列仅表示当前仓库可执行的检查；未实现或被跳过项必须按证据模板显式记录，不能用“跳过”冒充通过。
所有数据均为合成数据，禁止放入真实用户内容、凭据、真实事件载荷或生产域名。

## 1. 测试数据与夹具

- 事件目录与枚举：`packages/schema/catalog.json`（v1，生成摘要见 `catalog.sha256`）。
- 固定夹具与预期回执：`packages/fixtures/v1/manifest.json` 及同目录 JSON（时间基准 `2026-12-19T08:00:10Z`）。
- 不透明游标与分页：列表 `limit` 默认 50、最大 200，`cursor` 为 Base64URL JSON。
- 集成测试数据库：临时 PostgreSQL 18 空库，执行 `go run ./cmd/migrate -dir migrations up` 后再跑测试；每个场景使用独立随机 `slug` 与 `anonymous_id`。
- 客户端 SDK 测试使用内存 Store/脚本化 Transport（不依赖真实网络）；SQLite 迁移、真实设备与业务应用接入另按支持矩阵记录。

### 1.1 统一命令

```bash
# 服务端静态检查与单元测试（无需数据库）
cd apps/server && GOTOOLCHAIN=local go build ./... && go vet ./... && go test ./...

# 服务端 PostgreSQL 集成测试（需要临时库，禁止生产库）
cd apps/server
go run ./cmd/migrate -dir migrations up
PULSE_INTEGRATION=1 go test ./internal/integration -count=1 -v

# 三端夹具一致性（Go / TypeScript / Dart）
cd apps/server && GOTOOLCHAIN=local go test ./internal/registry -run 'TestFixtures|TestGeneratedCatalogDigest'
node packages/schema/scripts/check-fixtures.mjs
dart run sdks/flutter/tool/check_fixtures.dart

# 生成物漂移
node packages/codegen/generate.mjs --check

# Flutter SDK 测试
cd sdks/flutter && flutter analyze && flutter test

# 浏览器 SDK 测试（含 MarketOurs Web 参考适配端到端与真实 Chrome IndexedDB 回归）
node --test sdks/javascript/test/*.test.mjs
node sdks/javascript/tool/check-indexeddb-browser.mjs --require-browser

# E04 C# SQLite outbox 事务与投递语义
dotnet run --project examples/marketours/api/outbox/MarketOurs.Outbox.csproj

# 本机合成容量探针（需要运行中的本机 API + 合成库）
PULSE_API_URL=http://127.0.0.1:18089 PULSE_LOAD_EVENTS=3000 node tools/capacity-probe.mjs

# G04 本机备份恢复/删除重放演练（仅测试库，禁止生产）
RESTORE_DRILL=1 PGPASSWORD=<dev-pw> deploy/scripts/drill.sh

# Dashboard
pnpm install --frozen-lockfile --ignore-scripts
pnpm dashboard:typecheck && pnpm dashboard:lint && pnpm dashboard:format:check && pnpm dashboard:build
```

### 1.2 计数对账口径

- 批次回执：`accepted + duplicated + rejected = len(events)`，每个输入位置恰有一条结果（`index` 从 0 开始）。
- 事务写入：`输入数 = 唯一落库数 + 重复数 + 拒绝数 + 待处理数`；`待处理数` 只能出现在 5xx/网络失败等可重试响应，绝不能出现在 200 回执中。
- 去重：同项目/应用/环境/`event_id` 在 14 天去重期内只落一条；内容摘要变化返回 `id_conflict`，不覆盖原事件。
- 聚合：同一脏窗口重复执行结果不累加；删除主体后重算不得把已删除事件重新计入。
- 摄取防护：请求失败返回受控错误码与 `request_id`，响应头可带 `Retry-After`，响应体不含载荷与凭据。

## 2. 阶段 A：契约与验证基线

| 编号 | 阶段 | 准备 | 操作 | 预期 | 对账与证据 | 状态 |
|---|---|---|---|---|---|---|
| T01 | A | 固定夹具与三端生成物 | 运行 Go/TS/Dart 夹具校验与 `codegen --check` | 三端对 15 个夹具得到一致状态/原因/字段；目录与摘要无漂移 | `packages/fixtures/v1/manifest.json`、各端命令输出、`evidence/T01.log` | 可运行（P0） |
| T02 | A | 字段/枚举/条件/时间/体积/敏感字段负例 | 运行 `internal/registry` 测试与混合夹具 | 未知字段、敏感字段、未知事件、缺必填、错误类型/枚举/版本、超 8 KiB、7 天/5 分钟边界均按受控原因拒绝 | 逐条回执与夹具预期一致；`packages/schema/REVIEW.md` | 可运行（P0） |
| T03 | A | 同一事件多版本定义 | 发布 v1 与 v2；分别用旧/新 `event_version` 校验；退役旧版本后重放已确认 `event_id` | 历史版本按各自定义校验；退役后同 ID 同内容返回 duplicated、不同内容 id_conflict；不可原地改语义 | 定义版本唯一约束、审计记录 | 可运行（P0，基础） |
| T04 | A/B | 空 PostgreSQL 18 数据库 | 执行全部迁移；重复执行；检查跨项目组合外键与分区表 | 空库一次成功、重复执行 no-op；跨项目应用/环境关联在数据库层拒绝；`/readyz` 在迁移前 503、迁移后 200 | `goose_db_version`、`\d` 输出、就绪探测响应 | 可运行（P0） |

## 3. 阶段 B：后端最小闭环

| 编号 | 阶段 | 准备 | 操作 | 预期 | 对账与证据 | 状态 |
|---|---|---|---|---|---|---|
| T05 | B | 账号 A/B、两个项目、开发/生产环境、client/server Key | A 访问 B 的项目详情/概览/字典/配置；用错误环境 Key 采集；吊销 Key 后重试 | 跨项目统一 404；Key 仅作用于绑定项目/应用/环境/来源；吊销后 401 | 集成测试 `TestP0Pipeline` 权限段与审计记录 | 可运行（P0） |
| T06 | B | 开发环境账号与 Cookie 会话 | 登录、写请求携带/缺少 CSRF、开发者访问生产明细、分析角色访问配置 | 无会话 401；Cookie 写请求缺 CSRF 403；开发者生产实时明细 403、非生产 200；分析角色配置写 403 | `iam` 权限矩阵单测、集成测试角色段 | 可运行（P0） |
| T07 | B | 配置草稿与已发布版本 | 用过期/当前 `If-Match` 更新草稿；并发两次更新；发布、回滚到历史 revision | 旧版本冲突 409；发布创建不可变 revision；回滚创建更高 revision；`/v1/config` 返回 ETag，`If-None-Match` 命中 304 | 集成测试配置段、`config_versions` 行 | 可运行（P0） |
| T08 | B | `mixed_batch.json` 与同批重复/冲突夹具 | POST `/v1/batch` 与 `/v1/capture` | 合法/非法混合逐条回执；同批重复 accepted/duplicated；同批冲突 id_conflict；capture 多事件 422 | 回执计数与数据库唯一事件数对账 | 可运行（P0） |
| T09 | B | 同一事件并发、跨月重放、事务失败注入 | 并发提交同 ID；重试同批；修改内容重放；断开事务后重试 | 仅一条事件；重复返回 duplicated；修改返回 id_conflict；事务失败不返回 200 | 并发测试日志、`event_dedup` 与 `events` 计数 | 可运行（P0，基础） |
| T10 | B | 已授权安装及随机删除凭证 | enroll 首次/同绑定重复/不同凭证冲突；错误证明 delete；重复 delete；status 查询 | 首次 201，重复 200，冲突 409；错误证明 403；delete 202 幂等同回执；status 只返回阶段与完成时间 | 集成测试隐私段、`installations` 与 `deletion_requests` | 可运行（P0） |
| T11 | B | 待删除主体的事件、安装、日活 | 创建删除请求并运行 Worker 状态机多轮 | verified→blocked→purging→recomputing→completed；事件/会话/按主体派生表被清理；完成时间可查 | 状态转换记录、删除前后计数 | 可运行（P0） |
| T12 | B | 删除竞态与恢复快照 | 删除同时投递旧队列/新事件；模拟备份恢复后重放删除清单 | 删除后重放被 `deleted_subject` 拒绝；恢复后不复活；删除清单保留 | 集成测试删除段、`ReplayDeletionBlocklist` 测试证据 | 可运行（P0，基础） |
| T13 | A/C | 独立 Flutter SDK 包与两套依赖锁 | 初始化/依赖解析/静态分析；未同意时调用各 API | 包可解析分析；未同意零网络、零队列写入、零匿名身份生成 | `sdks/flutter/pubspec.lock`、`flutter analyze`、SDK 首条测试 | 可运行（P0，依赖锁接入待 D05/D06 复核） |
| T14 | C | 同意→撤回→再同意竞态 | 入队后撤回；撤回时正在发送；再同意 | 撤回清空队列/缓存/身份/会话；在途响应不落本地；再同意使用新 epoch 身份、不恢复旧事件；删除凭证保留 | `pulse_sdk_test.dart` 授权生命周期用例 | 可运行（P0） |
| T15 | C | 离线/400/413/429/500/损坏回执/拆批 | 驱动 `PulseFlushEngine` 各状态码与拆分 | 200 逐条处理；未知回执保留重试；5xx 退避抖动；400 丢弃并计数；413 拆批、单条仍超限丢弃；429 至少等 Retry-After；401 暂停不丢 | `pulse_sdk_test.dart` flush 引擎用例与计数 | 可运行（P0） |
| T16 | C | 2000 条上限、过期、优先级、租约 | 内存队列模拟容量与租约；检查 SQLite schema | 先删过期，再淘汰低优先级曝光/性能，再普通；租约 30 秒内不会被并发领取；已确认不重算 | 队列测试、`SqliteQueueStore` 迁移钩子 | 可运行（P0，SQLite 真机待接入验证） |
| T17 | C | 本地允许列表、远程配置、采样率、TTL | 远程开启本地未批准事件；下发旧 revision；配置过期；相同实例曝光/点击采样 | 远程不能扩张本地范围；旧 revision 被忽略；过期暂停新增；同实例稳定同桶；304 续期生效 | 配置测试用例 | 可运行（P0） |
| T18 | C | 会话时钟注入 | 29/30 分钟边界、短暂后台、页面重复/未知路由 | 30 分钟无前台活动建新会话；短暂后台继续；首开仅一次、每会话 app_opened；同页面不双计、未知路由跳过 | 会话测试用例 | 可运行（P0） |

## 4. 阶段 D：后台与双项目试点

| 编号 | 阶段 | 准备 | 操作 | 预期 | 对账与证据 | 状态 |
|---|---|---|---|---|---|---|
| T19 | D | 两个授权项目与慢查询 | 在项目间切换、后退、直接访问无权项目、权限撤销 | 查询 key 含项目/环境/权限；旧请求取消；不闪现前项目内容；区分无权限/无数据/真实 0 | Dashboard 组件检查与人工走查截图 | 可运行（P0 基础，浏览器回归待执行） |
| T20 | D | 接入项目、事件与拒绝记录 | 打开 `/setup`、`/events`、`/live`、`/quality`；暂停/恢复轮询 | 接入状态按首条有效落库点亮；字典展示版本/条件/枚举/来源/启停；实时 5 秒游标、默认 15 分钟最长 24 小时；未知字段只显示受控类别 | 页面截图与接口响应 | 可运行（P0 基础） |
| T21 | D | 配置草稿、发布、生产/开发环境、不同角色 | 编辑草稿、冲突保存、发布、回滚；分析角色写配置 | 冲突可见并提示；开发角色不能生产发布；回滚产生更高 revision；历史不可变 | 页面操作日志与 `audit_logs` | 可运行（P0 基础） |
| T22 | D | general/utility/community 模板与缺失事件 | 切换模板查看概览重点指标；移除某事件定义 | 缺事件显示待接入而非 0；付款码只显示已知终态比例；模板无引擎硬编码分支 | `templates/` 快照与页面截图 | 部分（模板快照已定义，页面按 catalog 模板展示） |
| T23 | D | 光序 25 个事件与业务接入代码 | 逐事件核销：文件、条件、排除分支、期望次数、证据；跑通一条导入链 | 事件终态互斥、空转非空去重、自动刷新不伪造付款码、拒绝采集时业务等价、无敏感字段 | 光序接入核销表与业务仓库提交（跨仓库待执行） | 待业务仓库接入 |
| T24 | B/D/F | 合成事件覆盖多实例/多日/成功失败 | 人工复算 DAU/WAU/MAU、新增、功能、成功率、性能与版本；核对重复日期与版本变更 | 指标口径与 §6.2 一致；日 UV 不相加；P95 为离散分位；版本采用率互斥 | 夹具复算表、`overview/performance` 响应 | 可运行（P0 基础） |
| T25 | B | 脏窗口任务与并发新事件 | 领取任务后写入新事件；模拟 Worker 崩溃/租约过期；重跑 | generation 变化不被旧任务误清；崩溃后可重新领取；重跑不累加 | `dirty_windows` 与 `daily_*` 对账 | 可运行（P0 基础） |
| T26 | B | 延迟、时钟偏差与无样本查询 | 写入迟到事件、负延迟、空窗口；查询质量与就绪 | 显示 as_of、水位、sample_size、warnings（no_data/时钟偏差）；无数据与真实 0 区分；运行指标不含载荷 | 质量接口响应、Worker/运行日志 | 可运行（P0 基础） |

## 5. 阶段 E/F：Web、可信事件与标准分析

| 编号 | 阶段 | 准备 | 操作 | 预期 | 对账与证据 | 状态 |
|---|---|---|---|---|---|---|
| T27 | E | 浏览器 SDK、多 Tab、IndexedDB/存储禁用 | 离线入队、多 Tab 领取、刷新恢复、撤回同步、sendBeacon 无回执 | 单发送租约；撤回同步；无回执不标成功；存储禁用退到有界内存 | `sdks/javascript/test/sdk.test.mjs`（10 组）：未授权零请求、授权生命周期、队列淘汰/租约、发送状态分类、路由/会话、曝光、多 Tab 广播撤回、IndexedDB 不可用回退 | 可运行（Node 单元测试；真实浏览器 IndexedDB 回归待 E02） |
| T28 | E | MarketOurs Web 与路由 | `/admin`、OAuth 回调、SPA StrictMode、虚拟列表去重 | 管理端与回调零采集；StrictMode 不双计；虚拟列表按本地内容键曝光 | `examples/marketours/web/` 参考适配与路由/排除/曝光测试 | 参考实现可运行（真实 MarketOurs 仓库接入待 E02） |
| T29 | E | 服务端可信关联区间 | link/unlink、跨安装、退出/切号、跨项目 | 同一时刻最多一个关联；不追溯合并；跨项目/环境不可关联 | `TestIdentityLinkAndTrustedFacts`、部分唯一索引 `person_identities_one_open_idx`、审计记录 | 可运行（P1 后端） |
| T30 | E | 两数据库 outbox | 事务提交/回滚、断网重试、超时但已入库 | 不阻塞业务发布；同 operation_id 业务唯一；7 天过期；可信事实与客户端终态分开展示 | `internal/outbox` 参考实现与 `TestOutboxBusinessTransactionAndDelivery`、`trusted_facts` 唯一约束 | 参考实现可运行（真实业务仓库 SQLite/PostgreSQL 接入待 E04） |
| T31 | F | 结构化查询请求与输入 | 编译趋势查询；注入非法字段/操作/分组；越权与超时 | 仅固定 SQL 表达式与参数绑定；10 过滤/2 分组/Top20/90d 明细/730d 聚合限制；拒绝任意 SQL | `TestInsightsFunnelsRetentionExports`（趋势计数/成功率/P95、缓存水位、非法字段 422） | 可运行（P1 后端 + `/insights` 页面） |
| T32 | F | 漏斗多步骤夹具 | 严格/非严格、首次入口、attempt 关联、24h 窗口 | 按发生时间与序号排序，同尝试不串，未成熟单列，显示流失与中位耗时 | 集成测试严格/非严格漏斗计数、`/funnels` 页面与保存分析 | 可运行（P1 后端 + 页面） |
| T33 | F | 跨时区/午夜/迟到起始 | 日/周留存 D1/D3/D7/D14/D30，重算新旧组 | 未成熟日期留空；首日修正重算；主体删除扣减正确 | 集成测试 D1 回访与 D30 未成熟留空、`/retention` 页面 | 可运行（P1 后端 + 页面） |
| T34 | F | 性能/版本/可信指标 | 对比同平台同窗口，检查授权覆盖与样本不足 | 互斥采用率、精确分位、可信事实不混客户端、样本不足不评价升降 | 既有 `/performance`、`/versions/compare`；概览 identity/trusted 分列；集成测试性能精确 P95 | 部分可运行（真实跨端业务对账待 F06） |
| T35 | D/G | 项目停止、Key 轮换、发布回退 | 受限演练关闭项目、轮换 Key、SDK/配置/服务回退与兼容窗口 | 仅影响目标项目；旧客户端行为明确；不补造已丢弃事件；兼容窗口覆盖退役后至少 7 天 | 集成测试覆盖项目禁用/Key 吊销/配置发布回滚/审计；兼容窗口与真实 SDK 回退演练仍待业务仓库 | 部分可运行（P0 API 已覆盖，真实跨仓库回退待 G05） |
| T36 | F/G | 模板分享、路径、分群、看板 | 修改模板/布局、复制保存分析、第三人访问权限变化 | 旧看板固定旧定义，缺字段显式待接入；权限即时失效 | `TestPathsCohortsDashboardsLayout`：路径连续节点折叠/深度/低频并入其他、分群版本与评估/删除扣减、看板布局重排/尺寸/跨看板组件拒绝；`/paths`、`/cohorts`、拖拽看板 UI（键盘排序 + 表格替代） | 可运行（P2 核心后端 + Dashboard；真实浏览器拖拽与第三业务项目接入回归待执行） |
| T37 | B/F/G | 限额与过载 | 低限流下发送、单项目过载、连接池占满 | 返回 429/Retry-After、其他项目可用；缓存键包含权限与水位；超限返回缩窗提示 | 限流单测、查询窗/缓存键测试、`/capacity` 返回事件量/WAL/索引/连接池/延迟/成本；单项目压测报告待生产环境 | 部分可运行（实现与合成容量指标已验证，压测容量报告待 G05） |
| T38 | D/F/G | 审计/导出/到期/恢复材料 | 检查删除与审计；导出任务权限与短时下载；保留清理 | 生产默认禁原始导出；权限撤销后旧下载失效；到期与删除流程可核查 | 集成测试导出/撤销/审计；`deploy/scripts/drill.sh` 本机合成备份→恢复→删除清单重放→闸门校验通过（见 `evidence/G-verification.log`）；生产独立备份存储与权限演练待真实环境 | 可运行（本机演练通过；生产备份存储待执行） |
| T39 | A/D/E | 两应用基准版本与拒绝采集流 | 比较启动/内存/网络/核心流程；填写放量记录 | 基线含设备/系统/构建/方式；拒绝采集业务等价；5%→25%→100% 证据完整 | 跨仓库基线文档与放量记录 | 待业务仓库与真实环境执行 |
| T40 | G | 告警阈值与容量工具 | 连续窗口低样本/高拒绝/恢复；容量成本核算；完整恢复演练 | 冷却 30 分钟、连续两个健康窗口恢复；容量报告；备份恢复后重放删除清单再开放 | `TestAlertsCapacityRecovery` 覆盖低样本不触发、连续两窗/冷却/两健康窗恢复、聚合落后规则、容量指标、恢复闸门与删除清单重放；`deploy/scripts/{backup,restore,drill}.sh` 演练通过 | 可运行（本机合成演练通过；真实通知渠道与生产容量报告待 G05） |

## 6. 证据记录模板

每个 T 编号在 `docs/pulse-analytics/evidence/` 保存脱敏日志或写入 PR 描述，至少包含：

```text
任务 / S 编号 / T 编号：
负责人 / 仓库 / 分支 / 提交 / PR：
环境 / 平台 / 工具链 / SDK 与服务版本：
契约摘要（catalog sha256）/ 事件定义版本 / 配置 revision / 指标版本：
验证命令与结果 / 输入、唯一、重复、拒绝、删除、待处理对账：
断言、脱敏截图或性能分布证据路径：
回滚步骤 / 未验证平台与跳过项：
剩余风险 / 负责人 / 处理条件 / 复查日期：
```

不得在证据中附真实凭据、用户内容、完整 IP、账号、课表/成绩、帖子正文或完整事件载荷。
