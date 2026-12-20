using System.Net;
using System.Text;
using System.Text.Json;
using MarketOurs.Outbox;
using Microsoft.Data.Sqlite;

var dbPath = Path.Combine(Path.GetTempPath(), $"pulse-outbox-{Guid.NewGuid():N}.sqlite");
var connectionString = $"Data Source={dbPath}";
int tests = 0;
void Assert(bool condition, string message)
{
    tests++;
    if (!condition) throw new Exception("assertion failed: " + message);
}

try
{
    await using var conn = new SqliteConnection(connectionString);
    await conn.OpenAsync();
    OutboxStore.EnsureSchema(conn);

    // 1. 业务事务回滚：outbox 不得留存
    var opRollback = Guid.NewGuid();
    await using (var tx = (SqliteTransaction)await conn.BeginTransactionAsync())
    {
        var fact = OutboxStore.Enqueue(conn, tx, opRollback, "post_created", "subj_sqlite_0001",
            DateTimeOffset.UtcNow, "{\"operation_id\":\"" + opRollback + "\"}");
        Assert(fact.EventId != Guid.Empty, "event_id assigned");
        await tx.RollbackAsync();
    }
    Assert(OutboxStore.FindByOperation(conn, null, opRollback, "post_created") == null, "rollback leaves no outbox fact");

    // 2. 提交事务与同 operation_id 幂等（event_id 固定）
    var op1 = Guid.NewGuid();
    OutboxFact fact1;
    await using (var tx = (SqliteTransaction)await conn.BeginTransactionAsync())
    {
        fact1 = OutboxStore.Enqueue(conn, tx, op1, "post_created", "subj_sqlite_0001",
            DateTimeOffset.UtcNow.AddSeconds(-5), "{\"operation_id\":\"" + op1 + "\"}");
        var dup = OutboxStore.Enqueue(conn, tx, op1, "post_created", "subj_sqlite_0001",
            DateTimeOffset.UtcNow, "{\"operation_id\":\"" + op1 + "\"}");
        Assert(dup.EventId == fact1.EventId && dup.Id == fact1.Id, "same operation reuses event_id");
        await tx.CommitAsync();
    }
    Assert(OutboxStore.FindByOperation(conn, null, op1, "post_created") != null, "commit persists fact");
    var payload = OutboxStore.BuildBatchPayload(fact1, Guid.NewGuid(), DateTimeOffset.UtcNow);
    Assert(payload.Contains(fact1.EventId.ToString()) && payload.Contains("subj_sqlite_0001"), "server envelope has subject_ref");
    Assert(!payload.Contains("anonymous_id") && !payload.Contains("session_id") && !payload.Contains("device"), "server envelope omits client identity/device");

    // 3. 200 accepted / duplicated 确认；rejected 丢弃；500 重试保持 event_id；过期丢弃
    var fake = new FakeHandler();
    var deliverer = new OutboxDeliverer(new HttpClient(fake), "http://pulse.invalid", "server-key");
    var due = OutboxStore.ClaimDue(conn, DateTimeOffset.UtcNow.AddMinutes(1))!;
    fake.Next = (HttpStatusCode.OK, "{\"batch_id\":\"x\",\"results\":[{\"index\":0,\"status\":\"accepted\"}]}");
    var outcome = await deliverer.DeliverOneAsync(conn, due, DateTimeOffset.UtcNow.AddMinutes(1));
    Assert(outcome == "delivered", "accepted delivered");
    Assert(OutboxStore.ClaimDue(conn, DateTimeOffset.UtcNow.AddMinutes(2)) == null, "delivered not due again");

    var op2 = Guid.NewGuid();
    await using (var tx2 = (SqliteTransaction)await conn.BeginTransactionAsync())
    {
        OutboxStore.Enqueue(conn, tx2, op2, "post_created", "subj_sqlite_0002",
            DateTimeOffset.UtcNow, "{\"operation_id\":\"" + op2 + "\"}");
        await tx2.CommitAsync();
    }
    var due2 = OutboxStore.ClaimDue(conn, DateTimeOffset.UtcNow.AddMinutes(1))!;
    var eventIdBefore = due2.EventId;
    fake.Next = (HttpStatusCode.InternalServerError, "{}");
    outcome = await deliverer.DeliverOneAsync(conn, due2, DateTimeOffset.UtcNow.AddMinutes(1));
    Assert(outcome == "retry", "500 retried");
    var retried = OutboxStore.FindByOperation(conn, null, op2, "post_created")!;
    Assert(retried.EventId == eventIdBefore && retried.Status == "failed" && retried.Attempts == 1, "retry keeps event_id");
    Assert(OutboxStore.ClaimDue(conn, DateTimeOffset.UtcNow.AddMinutes(1)) == null, "retry respects backoff");
    var dueAfterBackoff = OutboxStore.ClaimDue(conn, DateTimeOffset.UtcNow.AddMinutes(3))!;
    fake.Next = (HttpStatusCode.OK, "{\"results\":[{\"index\":0,\"status\":\"duplicated\"}]}");
    outcome = await deliverer.DeliverOneAsync(conn, dueAfterBackoff, DateTimeOffset.UtcNow.AddMinutes(3));
    Assert(outcome == "delivered", "duplicated confirmed delivered");

    var op3 = Guid.NewGuid();
    await using (var tx3 = (SqliteTransaction)await conn.BeginTransactionAsync())
    {
        OutboxStore.Enqueue(conn, tx3, op3, "post_created", "subj_sqlite_0003",
            DateTimeOffset.UtcNow, "{\"operation_id\":\"" + op3 + "\"}");
        await tx3.CommitAsync();
    }
    var due3 = OutboxStore.ClaimDue(conn, DateTimeOffset.UtcNow.AddMinutes(1))!;
    fake.Next = (HttpStatusCode.OK, "{\"results\":[{\"index\":0,\"status\":\"rejected\",\"reason\":\"deleted_subject\"}]}");
    outcome = await deliverer.DeliverOneAsync(conn, due3, DateTimeOffset.UtcNow.AddMinutes(1));
    Assert(outcome == "dropped_rejected", "rejected fact dropped");

    var op4 = Guid.NewGuid();
    await using (var tx4 = (SqliteTransaction)await conn.BeginTransactionAsync())
    {
        OutboxStore.Enqueue(conn, tx4, op4, "post_created", "subj_sqlite_0004",
            DateTimeOffset.UtcNow, "{\"operation_id\":\"" + op4 + "\"}");
        await tx4.CommitAsync();
    }
    var due4 = OutboxStore.ClaimDue(conn, DateTimeOffset.UtcNow.AddMinutes(1))!;
    outcome = await deliverer.DeliverOneAsync(conn, due4, DateTimeOffset.UtcNow.AddDays(8));
    Assert(outcome == "dropped_expired", "expired fact dropped");
    Assert(fake.CallCount == 4, "expired dropped without network replay");

    Console.WriteLine($"csharp_outbox_sqlite_ok tests={tests} provider=Microsoft.Data.Sqlite file=temp");
}
finally
{
    if (File.Exists(dbPath)) File.Delete(dbPath);
}

sealed class FakeHandler : HttpMessageHandler
{
    public (HttpStatusCode Status, string Body) Next = (HttpStatusCode.OK, "{\"results\":[]}");
    public int CallCount { get; private set; }
    protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken cancellationToken)
    {
        CallCount++;
        return Task.FromResult(new HttpResponseMessage(Next.Status)
        {
            Content = new StringContent(Next.Body, Encoding.UTF8, "application/json"),
        });
    }
}
