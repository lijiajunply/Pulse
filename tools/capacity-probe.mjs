#!/usr/bin/env node
// G05 本机合成容量探针：创建独立合成项目，通过真实 HTTP 采集链路灌入事件并测量
// 批次延迟、吞吐、查询延迟与 /capacity 指标。仅用于本机合成基线，不代表生产容量。
const BASE = (process.env.PULSE_API_URL || 'http://127.0.0.1:18080').replace(/\/$/, '')
const EVENTS = Number(process.env.PULSE_LOAD_EVENTS || 2000)
const BATCH_SIZE = Math.min(100, Number(process.env.PULSE_LOAD_BATCH_SIZE || 100))
const CONCURRENCY = Math.max(1, Number(process.env.PULSE_LOAD_CONCURRENCY || 8))
const DEV_EMAIL = process.env.PULSE_DEV_EMAIL || 'capacity-probe@local.test'

function percentile(values, p) {
  if (values.length === 0) return null
  const sorted = [...values].sort((a, b) => a - b)
  const idx = Math.max(0, Math.ceil(p * sorted.length) - 1)
  return Number(sorted[idx].toFixed(2))
}
function stats(values) {
  return {
    count: values.length,
    p50: percentile(values, 0.5),
    p95: percentile(values, 0.95),
    max: values.length ? Number(Math.max(...values).toFixed(2)) : null,
    avg: values.length ? Number((values.reduce((a, b) => a + b, 0) / values.length).toFixed(2)) : null,
  }
}
async function api(method, path, body, headers = {}) {
  const h = { Accept: 'application/json', ...headers }
  let payload
  if (body !== undefined) {
    h['Content-Type'] = 'application/json'
    payload = JSON.stringify(body)
  }
  const start = performance.now()
  const res = await fetch(`${BASE}${path}`, { method, headers: h, body: payload })
  const text = await res.text()
  const ms = performance.now() - start
  let json = null
  try {
    json = text ? JSON.parse(text) : null
  } catch {
    json = null
  }
  if (!res.ok) {
    throw new Error(`${method} ${path} -> ${res.status} ${text.slice(0, 200)}`)
  }
  return { json, ms, size: Buffer.byteLength(text) }
}
async function main() {
  const uniq = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`
  const dev = { 'X-Pulse-Dev-Account': DEV_EMAIL }
  const ws = await api('POST', '/api/v1/workspaces', { name: `容量探针 ${uniq}`, slug: `cap-ws-${uniq}` }, dev)
  const proj = await api('POST', '/api/v1/projects', {
    workspace_id: ws.json.data.id, name: `容量探针项目 ${uniq}`, slug: `cap-proj-${uniq}`,
    template: 'general', catalog_template: 'lumaris', timezone: 'Asia/Shanghai',
  }, dev)
  const pid = proj.json.data.id
  const envs = await api('GET', `/api/v1/projects/${pid}/environments`, undefined, dev)
  const env = envs.json.data.find((e) => e.slug === 'production') ?? envs.json.data[0]
  const app = await api('POST', `/api/v1/projects/${pid}/apps`, {
    name: 'Capacity App', slug: 'capacity-app', platform: 'flutter',
  }, dev)
  const appId = app.json.data.id
  const keyRes = await api('POST', `/api/v1/projects/${pid}/keys`, {
    application_id: appId, environment_id: env.id, kind: 'client', name: 'capacity client key',
  }, dev)
  const clientKey = keyRes.json.data.key

  const now = Date.now()
  const totalBatches = Math.ceil(EVENTS / BATCH_SIZE)
  const batches = []
  let seqCounter = 0
  for (let b = 0; b < totalBatches; b++) {
    const count = Math.min(BATCH_SIZE, EVENTS - b * BATCH_SIZE)
    const events = []
    for (let i = 0; i < count; i++) {
      const seq = seqCounter++
      const occurred = new Date(now - (seq % 3500) * 1000).toISOString()
      events.push({
        event_id: crypto.randomUUID(),
        event_version: 1,
        anonymous_id: `00000000-0000-4000-8000-${String(seq % 500).padStart(12, '0')}`,
        session_id: `10000000-0000-4000-8000-${String(seq % 500).padStart(12, '0')}`,
        sequence: seq,
        event: 'app_startup_completed',
        type: 'performance',
        occurred_at: occurred,
        properties: { duration_ms: 50 + (seq % 1500) },
      })
    }
    batches.push({
      schema_version: 1,
      batch_id: crypto.randomUUID(),
      sent_at: new Date().toISOString(),
      context: {
        sdk: { name: 'pulse_http', version: '1.0.0' },
        app: { version: '2.0.0', build: '200' },
        device: { platform: 'ios', os_version: '26', device_type: 'phone', locale: 'zh_CN' },
        config_version: 0,
      },
      events,
    })
  }
  const batchLatency = []
  let accepted = 0
  let index = 0
  const worker = async () => {
    for (;;) {
      const my = index++
      if (my >= batches.length) return
      const res = await api('POST', '/v1/batch', batches[my], { 'X-Pulse-Key': clientKey })
      batchLatency.push(res.ms)
      accepted += res.json.accepted ?? 0
    }
  }
  const ingestStart = performance.now()
  await Promise.all(Array.from({ length: CONCURRENCY }, () => worker()))
  const ingestMs = performance.now() - ingestStart

  const from = new Date(now - 2 * 3600 * 1000).toISOString()
  const to = new Date(now + 60 * 1000).toISOString()
  const scopeQuery = { environment_id: env.id, application_id: appId, from, to }
  const qs = (obj) => new URLSearchParams(obj).toString()

  const querySamples = {
    overview: [],
    quality: [],
    performance: [],
    trends_miss: [],
    trends_hit: [],
    capacity: [],
  }
  const trendBody = {
    ...scopeQuery, event: 'app_startup_completed', aggregation: 'p95_duration_ms', interval: 'hour',
  }
  for (let i = 0; i < 5; i++) {
    querySamples.overview.push((await api('GET', `/api/v1/projects/${pid}/overview?${qs(scopeQuery)}`, undefined, dev)).ms)
    querySamples.quality.push((await api('GET', `/api/v1/projects/${pid}/quality?${qs(scopeQuery)}`, undefined, dev)).ms)
    querySamples.performance.push((await api('GET', `/api/v1/projects/${pid}/performance?${qs(scopeQuery)}`, undefined, dev)).ms)
    querySamples.capacity.push((await api('GET', `/api/v1/projects/${pid}/capacity`, undefined, dev)).ms)
    const trend = await api('POST', `/api/v1/projects/${pid}/insights/trends`, trendBody, dev)
    if (i === 0) querySamples.trends_miss.push(trend.ms)
    else querySamples.trends_hit.push(trend.ms)
  }
  const capacity = (await api('GET', `/api/v1/projects/${pid}/capacity`, undefined, dev)).json.data
  console.log(JSON.stringify({
    probe: 'pulse-local-synthetic-capacity',
    generated_at: new Date().toISOString(),
    note: '本机单实例合成数据基线；非生产容量报告，不替代生产压测与成本核算',
    config: { events_requested: EVENTS, batch_size: BATCH_SIZE, concurrency: CONCURRENCY, timezone: 'Asia/Shanghai' },
    ingest: {
      events_accepted: accepted,
      batches: batches.length,
      wall_ms: Number(ingestMs.toFixed(2)),
      events_per_second: Number((accepted / (ingestMs / 1000)).toFixed(2)),
      batch_latency_ms: stats(batchLatency),
    },
    queries_ms: Object.fromEntries(Object.entries(querySamples).map(([k, v]) => [k, stats(v)])),
    capacity: {
      event_count: capacity.event_count,
      events_30d: capacity.events_30d,
      estimated_event_bytes: capacity.estimated_event_bytes,
      database_bytes: capacity.database_bytes,
      index_bytes: capacity.index_bytes,
      wal_bytes: capacity.wal_bytes,
      queue_depth: capacity.queue_depth,
      oldest_pending_seconds: capacity.oldest_pending_seconds,
      ingest_latency_p95_ms: capacity.ingest_latency_p95_ms,
      event_duration_p95_ms: capacity.event_duration_p95_ms,
      connections: capacity.connections,
      cost: capacity.cost,
    },
  }, null, 2))
}
main().catch((error) => {
  console.error('capacity_probe_failed:', error.message)
  process.exit(1)
})
