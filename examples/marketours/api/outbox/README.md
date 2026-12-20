# MarketOurs C# Outbox 参考适配

`Outbox.cs` 是事务内 outbox + 提交后投递的最小参考实现，`Program.cs` 使用 Microsoft.Data.Sqlite 执行 15 项断言，覆盖事务回滚、业务唯一、重试复用 event_id、拒绝/过期丢弃与信封字段边界。

```bash
dotnet run --project examples/marketours/api/outbox/MarketOurs.Outbox.csproj
# csharp_outbox_sqlite_ok tests=15 provider=Microsoft.Data.Sqlite file=temp
```

生产接入须在业务仓库中使用实际 EF Core/Npgsql/SQLite 迁移与 `PostService` 事务路径，参考 `../OUTBOX_CHECKLIST.md`。
