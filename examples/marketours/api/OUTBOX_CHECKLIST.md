# MarketOurs 服务端可信事实与 Outbox 接入清单（E04）

目标仓库：MarketOurs `api/MarketOurs.WebAPI/MarketOurs.DataAPI`（ASP.NET Core，开发 SQLite / 生产候选 PostgreSQL）。平台侧已提供 `/v1/batch` 服务端信封、`/v1/identities/{link,unlink}`、`/v1/config` 与 `trusted_facts` 业务唯一约束；本仓库提供 C# 参考适配与 SQLite 可执行验证。

## 目标文件与动作（来自 design §2.3、§3.1）

| 目标位置 | 接入动作 | 必须验证 |
|---|---|---|
| `Services/PostService.cs` | 在帖子写入的**同一数据库事务**内调用 `OutboxStore.Enqueue(conn, tx, operationId, "post_created", subjectRef, ...)`；禁止事务内调用 Pulse HTTP | 事务回滚不留 outbox；提交后事实与业务行同生共死；`operation_id` 业务唯一 |
| 业务 outbox 表迁移 | SQLite 与 PostgreSQL 各一份等价 DDL：唯一 `(operation_id, fact_type)`、`event_id` 创建时固定、7 天过期索引；删除清单与 outbox 同周期清理 | 重复发布/重试复用同一 `event_id`；7 天未确认转脱敏计数并停止重放 |
| 后台投递 Worker | 提交后调用 `OutboxDeliverer.DeliverOneAsync`（或平台 `internal/outbox`）；200 accepted/duplicated 标 delivered；rejected/400/413/422 丢弃并计数；网络/5xx 退避重试；401/403 退避等待配置/Key | 断网不阻塞发帖；重试不重复计数；已授权/已撤回主体按服务端 Key 与身份关联状态处理 |
| 身份绑定 | 登录/切换账号时由业务后端验证账号与安装绑定后调用 `/v1/identities/link`；退出/切号调用 `/unlink`；主体删除重放与平台清单一致 | 客户端自报账号 ID 不参与；同一安装同一时刻最多一个关联；跨项目不可关联 |
| 可信事实对账 | 平台按 `operation_id` 生成 `trusted_facts`，与客户端 `post_publish_completed` 分开展示 | 客户端超时但后端已提交时两者可同时存在，不能相加；业务库与 Pulse 同授权范围核对 |

## 已在本仓库执行的验证

```bash
# C# / Microsoft.Data.Sqlite 参考适配（E04 SQLite 事务与投递语义）
dotnet run --project examples/marketours/api/outbox/MarketOurs.Outbox.csproj
# 期望输出: csharp_outbox_sqlite_ok tests=15 provider=Microsoft.Data.Sqlite file=temp

# Go / PostgreSQL outbox 事务与真实 HTTP 投递
cd apps/server && PULSE_INTEGRATION=1 go test ./internal/integration -run TestOutboxBusinessTransactionAndDelivery -v
```

- C# 测试覆盖：事务回滚不留事实、提交持久化、重复 operation_id 返回同一 event_id、服务端信封包含 subject_ref/operation_id 且不含 anonymous/session/device、200 accepted/duplicated 确认、rejected 丢弃、500 重试保持 event_id 与退避、7 天过期丢弃不重放。
- Go 测试覆盖：真实 PostgreSQL 事务回滚/提交、幂等 enqueue、真实 HTTP 投递到 Pulse 服务端并核对 `events`/`trusted_facts`、网络失败重试后仅一条事件、过期丢弃。

## 仍需外部仓库完成的核销项（阻塞）

- [ ] 在 MarketOurs 实际分支创建 SQLite 与 PostgreSQL 迁移并分别跑通事务回滚/断网/重试测试。
- [ ] 在 `PostService.cs` 真实写入路径接入 outbox，确认发布接口延迟与可用性不受 Pulse 停机影响。
- [ ] 真实账号登录/退出/切号接入 link/unlink，核对授权范围与删除清单。
- [ ] 与平台 `trusted_facts` 按相同授权/环境对账真实发布数据。
