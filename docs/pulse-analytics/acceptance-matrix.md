# Pulse 全阶段验收对照（G05）

本矩阵汇总 S01–S16、A–G 阶段任务的当前实现、可重复证据和外部阻塞项。**G05 尚未宣称全部通过**：跨仓库真实接入、真机/真实生产环境、生产决策与生产容量/恢复演练仍需外部条件。

## 1. 需求行为（S01–S16）

| 编号 | 当前状态 | 已实现/证据 | 未完成与阻塞 |
|---|---|---|---|
| S01 项目/环境隔离 | 已实现 | 工作空间/项目/应用/环境/Key/成员 API、所有查询按项目+环境授权、跨项目统一 404；`TestP0Pipeline`、`TestIdentityLinkAndTrustedFacts` | 跨仓库第三项目真实接入待业务仓库 |
| S02 授权与删除 | 已实现 | Flutter/JS SDK 授权门控、撤回/再同意、独立删除入口；`flutter test`、`js tests`、`TestP0Pipeline` | 真实应用说明/i18n 接入待 D05/D06/E02 |
| S03 契约校验 | 已实现 | catalog/OpenAPI/fixtures、三端校验、逐条回执、定义版本；`P0-verification.log` | 真实新定义发布流程需业务字典评审 |
| S04 可靠幂等 | 已实现 | 事务去重/`id_conflict`/重试退避/413/429/401 处理；Go 集成 + Python/JS/Dart SDK 测试 | 真实弱网/进程重启真机验证待业务仓库 |
| S05 会话/页面 | 已实现 | Flutter/JS 30 分钟边界、页面去重、后台语义；SDK 测试 | 真机进程被杀与路由适配接线待业务验收 |
| S06 光序事件 | 契约实现 | spec §4.1 25 个事件目录与校验；示例片段 | D05 业务仓库真实核销/设备证据阻塞 |
| S07 MarketOurs 事件 | 契约+Web 参考 | MarketOurs 事件目录、Web 参考适配与测试、移动示例 | D06/E02 真实仓库核销阻塞 |
| S08 可信事实/关联 | 后端+参考实现 | `/v1/identities/{link,unlink}`、`trusted_facts`、`internal/outbox`、C# SQLite outbox 15 项断言 | E04 真实业务库 SQLite/PostgreSQL 接入阻塞 |
| S09 管理后台 | 已实现 | Dashboard 工作空间/项目/接入/概览/实时/字典/配置/质量/设置/告警/容量/路径/分群/看板/导出页 | 真实浏览器全面走查与业务验收待执行 |
| S10 可复算统计 | 已实现 | 事件发生日统计、水位/样本量、概览/性能/趋势/漏斗/留存/路径/分群 | 生产大数据量复算与跨端对账待 F06 |
| S11 分析工具 | 已实现核心 | 趋势/分组/漏斗/留存/路径/分群/保存分析/看板；集成测试 | P2 拖拽与高阶能力真实浏览器回归待执行 |
| S12 权限/审计 | 已实现 | 角色矩阵单测、CSRF 双提交、拒绝审计、导出权限复检；集成测试 | 生产 OIDC 选型（A04-D01）阻塞 |
| S13 保留/删除/恢复 | 已实现+本机演练 | 保留清理、删除状态机、独立删除清单、恢复闸门、`drill.sh`、告警/容量清理 | 生产备份存储与恢复演练（A04-D04）阻塞 |
| S14 可观测/隔离 | 已实现基础 | `/capacity`、健康/就绪、连接池、限流、查询缓存、本机容量探针 | 生产容量压测/告警通知/预算（A04-D08）阻塞 |
| S15 配置发布 | 已实现 | 草稿 `If-Match`、不可变发布、回滚更高 revision、`/v1/config` ETag/304、收窄范围 | 真实 SDK 配置周期与故障演练待业务验收 |
| S16 升级/灰度 | 部分 | 迁移 up/down、兼容版本校验、本机容量/恢复演练、前滚配置 | 真实灰度 5%→25%→100%、生产发布与跨仓库回滚演练阻塞 |

## 2. 阶段任务与证据

| 阶段 | 已完成可验证范围 | 阻塞/未完成 | 证据 |
|---|---|---|---|
| A | A01–A03 完成；A04 决策登记完成（待外部签认） | 生产决策签认、真实应用基线 | `P0-verification.log`、`decisions.md` |
| B | B01、B03–B10 完成并集成测试；OIDC 生产身份除外 | B02 生产 OIDC、真实业务接入 | `P0-verification.log`、`P1-verification.log`、`G-verification.log` |
| C | C01–C05 Flutter SDK；C06 示例/支持矩阵 | C06 两套业务依赖锁与真机编译证据 | `P0-verification.log` |
| D | D01–D04 Dashboard 与模板 | D05–D07 真实业务接入/设备/灰度 | Dashboard 构建 + `P1/P0` 日志 |
| E | E01 JS SDK、E02 Web 参考适配+测试、E03 身份关联、E04 Go/C# outbox 参考实现 | 真实业务仓库接入与生产环境验证 | `E02-E04-adapters.log`、`P1-verification.log` |
| F | F01–F05 趋势/漏斗/留存/性能版本/保存分析/导出/模板 | F04/F06 真实跨端与业务后核对账 | `P1-verification.log` |
| G | G01 路径/分群、G02 看板布局、G03 告警/容量、G04 备份恢复脚本+本机演练 | G05 生产容量报告、通知渠道、正式恢复演练与最终签认 | `G-verification.log`、`G05-capacity-local.log` |

## 3. 本轮新增本机验收证据

- **E02 真实适配测试**：`sdks/javascript/test/marketours-adapter.test.mjs`（真实适配器 + 假 DOM/fetch 端到端，验证 `/admin` 初始零采集、动态路径仅上报固定页面名、不泄漏原始路径/查询参数、固定页 `register_verify`、曝光去重）。
- **E04 C# SQLite outbox**：`examples/marketours/api/outbox`，`dotnet run` 输出 `csharp_outbox_sqlite_ok tests=15`。
- **真实浏览器 IndexedDB 回归**：`sdks/javascript/tool/check-indexeddb-browser.mjs` 用本机 Chrome headless CDP 执行，输出 `browser_indexeddb_check=ok tests=19`。
- **本机合成容量探针**：`tools/capacity-probe.mjs` 在临时 PostgreSQL 18 + API 单实例上灌入 3000 条合成事件；记录吞吐、批次 P50/P95、查询 P50/P95、存储/WAL/队列/连接池/成本模型字段（`G05-capacity-local.log`）。
- **G04 本机恢复演练**：`deploy/scripts/drill.sh` 备份→恢复→删除清单重放→闸门验证（`G-verification.log`）。
