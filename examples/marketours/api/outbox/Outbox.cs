using System.Security.Cryptography;
using System.Text;
using System.Text.Json;
using Microsoft.Data.Sqlite;

namespace MarketOurs.Outbox;

public sealed record OutboxFact(
    Guid Id,
    Guid OperationId,
    string FactType,
    Guid EventId,
    string SubjectRef,
    DateTimeOffset OccurredAt,
    string PropertiesJson,
    string Status = "pending",
    int Attempts = 0,
    DateTimeOffset? NextAttemptAt = null,
    DateTimeOffset? DeliveredAt = null,
    DateTimeOffset? ExpiresAt = null);

/// <summary>
/// 业务数据库 outbox 参考实现（E04 / SQLite 验证；生产可等价替换为 Npgsql/PostgreSQL）。
/// 约束：Enqueue 必须在业务事务内调用，只写本地 outbox 表，绝不调用 Pulse HTTP；
/// 提交后由独立 Worker 调用 DeliverDue 投递，event_id 在登记时固定，重试复用同一 event_id。
/// </summary>
public sealed class OutboxStore
{
    public const int RetryWindowDays = 7;

    public static void EnsureSchema(SqliteConnection conn)
    {
        using var cmd = conn.CreateCommand();
        cmd.CommandText = """
            CREATE TABLE IF NOT EXISTS outbox_facts (
              id TEXT PRIMARY KEY,
              operation_id TEXT NOT NULL,
              fact_type TEXT NOT NULL,
              event_id TEXT NOT NULL,
              subject_ref TEXT NOT NULL,
              occurred_at TEXT NOT NULL,
              properties_json TEXT NOT NULL,
              status TEXT NOT NULL DEFAULT 'pending',
              attempts INTEGER NOT NULL DEFAULT 0,
              next_attempt_at TEXT NULL,
              delivered_at TEXT NULL,
              expires_at TEXT NOT NULL,
              last_error TEXT NULL,
              created_at TEXT NOT NULL,
              updated_at TEXT NOT NULL,
              UNIQUE (operation_id, fact_type)
            );
            CREATE INDEX IF NOT EXISTS outbox_facts_ready_idx ON outbox_facts(status, next_attempt_at, expires_at);
            """;
        cmd.ExecuteNonQuery();
    }

    /// <summary>在业务事务内登记事实；唯一 (operation_id, fact_type) 幂等返回已存在行。</summary>
    public static OutboxFact Enqueue(SqliteConnection conn, SqliteTransaction tx, Guid operationId,
        string factType, string subjectRef, DateTimeOffset occurredAt, string? propertiesJson = null)
    {
        if (tx == null) throw new InvalidOperationException("Enqueue requires active business transaction");
        if (operationId == Guid.Empty) throw new ArgumentException("operation_id required");
        if (string.IsNullOrWhiteSpace(factType)) throw new ArgumentException("fact_type required");
        if (!subjectRef.StartsWith("subj_", StringComparison.Ordinal) || subjectRef.Length < 8)
            throw new ArgumentException("verified subject_ref required");
        var props = string.IsNullOrWhiteSpace(propertiesJson)
            ? JsonSerializer.Serialize(new Dictionary<string, object> { ["operation_id"] = operationId.ToString() })
            : propertiesJson;
        var existing = FindByOperation(conn, tx, operationId, factType);
        if (existing != null) return existing;
        var now = DateTimeOffset.UtcNow;
        var fact = new OutboxFact(Guid.NewGuid(), operationId, factType, Guid.NewGuid(), subjectRef,
            occurredAt, props, "pending", 0, null, null, now.AddDays(RetryWindowDays));
        using var cmd = conn.CreateCommand();
        cmd.Transaction = tx;
        cmd.CommandText = """
            INSERT INTO outbox_facts
              (id, operation_id, fact_type, event_id, subject_ref, occurred_at, properties_json,
               status, attempts, expires_at, created_at, updated_at)
            VALUES ($id,$op,$type,$event,$subject,$occurred,$props,'pending',0,$expires,$now,$now)
            """;
        cmd.Parameters.AddWithValue("$id", fact.Id.ToString());
        cmd.Parameters.AddWithValue("$op", operationId.ToString());
        cmd.Parameters.AddWithValue("$type", factType);
        cmd.Parameters.AddWithValue("$event", fact.EventId.ToString());
        cmd.Parameters.AddWithValue("$subject", subjectRef);
        cmd.Parameters.AddWithValue("$occurred", occurredAt.UtcDateTime.ToString("O"));
        cmd.Parameters.AddWithValue("$props", props);
        cmd.Parameters.AddWithValue("$expires", fact.ExpiresAt!.Value.UtcDateTime.ToString("O"));
        cmd.Parameters.AddWithValue("$now", now.UtcDateTime.ToString("O"));
        cmd.ExecuteNonQuery();
        return fact;
    }

    public static OutboxFact? FindByOperation(SqliteConnection conn, SqliteTransaction? tx, Guid operationId, string factType)
    {
        using var cmd = conn.CreateCommand();
        cmd.Transaction = tx;
        cmd.CommandText = "SELECT id,event_id,status,attempts,next_attempt_at,delivered_at,expires_at,properties_json FROM outbox_facts WHERE operation_id=$op AND fact_type=$type";
        cmd.Parameters.AddWithValue("$op", operationId.ToString());
        cmd.Parameters.AddWithValue("$type", factType);
        using var reader = cmd.ExecuteReader();
        if (!reader.Read()) return null;
        return new OutboxFact(Guid.Parse(reader.GetString(0)), operationId, factType, Guid.Parse(reader.GetString(1)),
            "", DateTimeOffset.UtcNow, reader.GetString(7), reader.GetString(2), reader.GetInt32(3),
            ReadTime(reader, 4), ReadTime(reader, 5), ReadTime(reader, 6));
    }

    private static DateTimeOffset? ReadTime(SqliteDataReader reader, int ordinal) =>
        reader.IsDBNull(ordinal) ? null : DateTimeOffset.Parse(reader.GetString(ordinal));

    public static string BuildBatchPayload(OutboxFact fact, Guid batchId, DateTimeOffset now)
    {
        var props = JsonSerializer.Deserialize<Dictionary<string, object?>>(fact.PropertiesJson) ?? new();
        if (!props.ContainsKey("operation_id")) props["operation_id"] = fact.OperationId.ToString();
        var body = new Dictionary<string, object?>
        {
            ["schema_version"] = 1,
            ["batch_id"] = batchId.ToString(),
            ["sent_at"] = now.UtcDateTime.ToString("O"),
            ["context"] = new Dictionary<string, object>
            {
                ["sdk"] = new Dictionary<string, string> { ["name"] = "pulse_http", ["version"] = "1.0.0" },
                ["app"] = new Dictionary<string, string> { ["version"] = "2.0.0", ["build"] = "200" },
            },
            ["events"] = new[]
            {
                new Dictionary<string, object?>
                {
                    ["event_id"] = fact.EventId.ToString(),
                    ["event_version"] = 1,
                    ["subject_ref"] = fact.SubjectRef,
                    ["event"] = fact.FactType,
                    ["type"] = "track",
                    ["occurred_at"] = fact.OccurredAt.UtcDateTime.ToString("O"),
                    ["properties"] = props,
                },
            },
        };
        return JsonSerializer.Serialize(body);
    }

    public static OutboxFact? ClaimDue(SqliteConnection conn, DateTimeOffset now)
    {
        using var cmd = conn.CreateCommand();
        cmd.CommandText = """
            SELECT id,operation_id,fact_type,event_id,subject_ref,occurred_at,properties_json,
                   status,attempts,next_attempt_at,delivered_at,expires_at
            FROM outbox_facts
            WHERE status IN ('pending','failed') AND (next_attempt_at IS NULL OR next_attempt_at <= $now)
            ORDER BY created_at ASC LIMIT 1
            """;
        cmd.Parameters.AddWithValue("$now", now.UtcDateTime.ToString("O"));
        using var reader = cmd.ExecuteReader();
        if (!reader.Read()) return null;
        return new OutboxFact(Guid.Parse(reader.GetString(0)), Guid.Parse(reader.GetString(1)), reader.GetString(2),
            Guid.Parse(reader.GetString(3)), reader.GetString(4), DateTimeOffset.Parse(reader.GetString(5)),
            reader.GetString(6), reader.GetString(7), reader.GetInt32(8), ReadTime(reader, 9), ReadTime(reader, 10), ReadTime(reader, 11));
    }

    public static void MarkDelivered(SqliteConnection conn, Guid id, DateTimeOffset now) => UpdateStatus(conn, id, "delivered", null, null, now);
    public static void MarkDropped(SqliteConnection conn, Guid id, string reason, DateTimeOffset now) => UpdateStatus(conn, id, "dropped", null, null, now, reason);
    public static void MarkRetry(SqliteConnection conn, Guid id, int attempts, DateTimeOffset nextAttempt, string reason, DateTimeOffset now) =>
        UpdateStatus(conn, id, "failed", attempts, nextAttempt, now, reason);

    private static void UpdateStatus(SqliteConnection conn, Guid id, string status, int? attempts, DateTimeOffset? next, DateTimeOffset now, string? reason = null)
    {
        using var cmd = conn.CreateCommand();
        cmd.CommandText = """
            UPDATE outbox_facts SET status=$status,
              attempts=COALESCE($attempts, attempts), next_attempt_at=$next,
              delivered_at=CASE WHEN $status='delivered' THEN $now ELSE delivered_at END,
              last_error=$reason, updated_at=$now WHERE id=$id
            """;
        cmd.Parameters.AddWithValue("$status", status);
        cmd.Parameters.AddWithValue("$attempts", (object?)attempts ?? DBNull.Value);
        cmd.Parameters.AddWithValue("$next", next.HasValue ? next.Value.UtcDateTime.ToString("O") : DBNull.Value);
        cmd.Parameters.AddWithValue("$now", now.UtcDateTime.ToString("O"));
        cmd.Parameters.AddWithValue("$reason", (object?)reason ?? DBNull.Value);
        cmd.Parameters.AddWithValue("$id", id.ToString());
        cmd.ExecuteNonQuery();
    }
}

/// <summary>提交后投递器：不得在业务事务中调用；网络/5xx 退避重试，7 天过期丢弃。</summary>
public sealed class OutboxDeliverer
{
    private readonly HttpClient _http;
    private readonly string _pulseBaseUrl;
    private readonly string _serverKey;

    public OutboxDeliverer(HttpClient http, string pulseBaseUrl, string serverKey)
    {
        _http = http;
        _pulseBaseUrl = pulseBaseUrl.TrimEnd('/');
        _serverKey = serverKey;
    }

    public async Task<string> DeliverOneAsync(SqliteConnection conn, OutboxFact fact, DateTimeOffset now, CancellationToken ct = default)
    {
        if (fact.ExpiresAt.HasValue && fact.ExpiresAt.Value <= now)
        {
            OutboxStore.MarkDropped(conn, fact.Id, "expired", now);
            return "dropped_expired";
        }
        var body = OutboxStore.BuildBatchPayload(fact, Guid.NewGuid(), now);
        using var req = new HttpRequestMessage(HttpMethod.Post, $"{_pulseBaseUrl}/v1/batch");
        req.Headers.Add("X-Pulse-Key", _serverKey);
        req.Content = new StringContent(body, Encoding.UTF8, "application/json");
        try
        {
            using var resp = await _http.SendAsync(req, ct);
            var text = await resp.Content.ReadAsStringAsync(ct);
            if (resp.StatusCode == System.Net.HttpStatusCode.OK)
            {
                using var doc = JsonDocument.Parse(text);
                var result = doc.RootElement.GetProperty("results")[0];
                var status = result.GetProperty("status").GetString();
                if (status is "accepted" or "duplicated")
                {
                    OutboxStore.MarkDelivered(conn, fact.Id, now);
                    return "delivered";
                }
                if (status == "rejected")
                {
                    var reason = result.TryGetProperty("reason", out var r) ? r.GetString() : "rejected";
                    OutboxStore.MarkDropped(conn, fact.Id, $"rejected:{reason}", now);
                    return "dropped_rejected";
                }
            }
            if (resp.StatusCode is System.Net.HttpStatusCode.Unauthorized or System.Net.HttpStatusCode.Forbidden)
            {
                OutboxStore.MarkRetry(conn, fact.Id, fact.Attempts + 1, now.AddSeconds(60), "unauthorized", now);
                return "retry";
            }
            if (resp.StatusCode is System.Net.HttpStatusCode.BadRequest or System.Net.HttpStatusCode.UnsupportedMediaType or System.Net.HttpStatusCode.UnprocessableEntity)
            {
                OutboxStore.MarkDropped(conn, fact.Id, "envelope_rejected", now);
                return "dropped_envelope";
            }
            var retryAfter = 2 * Math.Pow(2, Math.Min(fact.Attempts, 9));
            OutboxStore.MarkRetry(conn, fact.Id, fact.Attempts + 1, now.AddSeconds(Math.Min(retryAfter, 900)), $"http_{(int)resp.StatusCode}", now);
            return "retry";
        }
        catch (Exception)
        {
            var retryAfter = 2 * Math.Pow(2, Math.Min(fact.Attempts, 9));
            OutboxStore.MarkRetry(conn, fact.Id, fact.Attempts + 1, now.AddSeconds(Math.Min(retryAfter, 900)), "network", now);
            return "retry";
        }
    }
}
