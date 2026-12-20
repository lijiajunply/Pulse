import { randomUuid } from './random.js'

export class FlushSummary {
  constructor(init = {}) {
    this.accepted = init.accepted ?? 0
    this.duplicated = init.duplicated ?? 0
    this.rejected = init.rejected ?? 0
    this.retried = init.retried ?? 0
    this.dropped = init.dropped ?? 0
    this.paused = init.paused ?? false
    this.errorCode = init.errorCode ?? null
    this.retryAfterMs = init.retryAfterMs ?? null
    this.beaconSent = init.beaconSent ?? false
    this.unconfirmed = init.unconfirmed ?? 0
  }
}

function backoffMs(attempts, random) {
  const exponent = Math.max(0, (attempts ?? 1) - 1)
  const base = Math.min(15 * 60 * 1000, 2000 * 2 ** Math.min(exponent, 20))
  return Math.round(base * (0.5 + random()))
}

function parseRetryAfter(raw) {
  if (!raw) return null
  const seconds = Number.parseInt(String(raw).trim(), 10)
  if (Number.isFinite(seconds) && seconds >= 0) return Math.max(1, seconds) * 1000
  const date = Date.parse(raw)
  if (!Number.isNaN(date)) return Math.max(0, date - Date.now())
  return null
}

export class FlushEngine {
  constructor({
    queue,
    transport,
    apiKey,
    now = () => new Date(),
    random = Math.random,
    requestTimeoutMs = 10000,
    idGenerator = randomUuid,
    sendBeacon = null,
    endpoint = '',
  } = {}) {
    this.queue = queue
    this.transport = transport
    this.apiKey = apiKey
    this.now = now
    this.random = random
    this.requestTimeoutMs = requestTimeoutMs
    this.idGenerator = idGenerator
    this.sendBeacon = sendBeacon
    this.endpoint = endpoint
    this.paused = false
    this.cooldownUntilMs = null
    this.inflight = null
  }

  flush({ maxBatchSize = 20, consentEpoch = 0, isEpochCurrent = () => true } = {}) {
    if (this.inflight) return this.inflight
    const promise = this._flushLoop(maxBatchSize, consentEpoch, isEpochCurrent).finally(() => {
      this.inflight = null
    })
    this.inflight = promise
    return promise
  }

  async _flushLoop(maxBatchSize, consentEpoch, isEpochCurrent) {
    let accepted = 0, duplicated = 0, rejected = 0, retried = 0, dropped = 0
    let errorCode = null
    let retryAfterMs = null
    if (this.paused) return new FlushSummary({ paused: true, errorCode: 'paused' })
    if (this.cooldownUntilMs && this.now().getTime() < this.cooldownUntilMs) {
      return new FlushSummary({ errorCode: 'cooldown', retryAfterMs: this.cooldownUntilMs - this.now().getTime() })
    }
    const max = Math.max(1, Math.min(100, maxBatchSize || 20))
    for (;;) {
      if (!isEpochCurrent()) {
        return new FlushSummary({ accepted, duplicated, rejected, retried, dropped, errorCode: 'epoch_changed' })
      }
      const now = this.now()
      const leased = await this.queue.leaseBatch({ max, leaseMs: 30000, now })
      if (leased.length === 0) break
      let stop = false
      for (const group of groupByContext(leased)) {
        if (!isEpochCurrent()) {
          return new FlushSummary({ accepted, duplicated, rejected, retried, dropped, errorCode: 'epoch_changed' })
        }
        const res = await this._sendGroup(group, consentEpoch, isEpochCurrent)
        accepted += res.accepted
        duplicated += res.duplicated
        rejected += res.rejected
        retried += res.retried
        dropped += res.dropped
        if (res.paused || res.errorCode === 'rate_limited' || !isEpochCurrent()) {
          errorCode = res.errorCode
          retryAfterMs = res.retryAfterMs
          stop = true
          break
        }
      }
      if (stop) break
      if (leased.length < max) break
    }
    return new FlushSummary({ accepted, duplicated, rejected, retried, dropped, paused: this.paused, errorCode, retryAfterMs })
  }

  async _sendGroup(group, consentEpoch, isEpochCurrent) {
    if (group.events.length > 100) {
      const first = { context: group.context, events: group.events.slice(0, 100) }
      const rest = { context: group.context, events: group.events.slice(100) }
      const a = await this._sendGroup(first, consentEpoch, isEpochCurrent)
      const b = await this._sendGroup(rest, consentEpoch, isEpochCurrent)
      return mergeSummary(a, b)
    }
    const envelope = {
      schema_version: 1,
      batch_id: this.idGenerator(),
      sent_at: this.now().toISOString(),
      context: group.context,
      events: group.events.map((e) => e.payload),
    }
    const resp = await this.transport.postJson('/v1/batch', {
      body: JSON.stringify(envelope),
      timeoutMs: this.requestTimeoutMs,
    })
    if (!isEpochCurrent()) return new FlushSummary({ errorCode: 'epoch_changed' })
    const status = resp?.status ?? null
    if (resp?.error || status === null || status === 408 || status >= 500) {
      await this._retryAll(group.events)
      return new FlushSummary({ retried: group.events.length, errorCode: 'transport' })
    }
    if (status === 401 || status === 403) {
      this.paused = true
      await this._releaseAll(group.events)
      return new FlushSummary({ paused: true, errorCode: 'unauthorized' })
    }
    if (status === 429) {
      const delay = parseRetryAfter(resp.headers?.['retry-after']) ?? backoffMs(group.events[0].attempts, this.random)
      this.cooldownUntilMs = this.now().getTime() + delay
      const retryAt = new Date(this.now().getTime() + delay)
      for (const ev of group.events) {
        await this.queue.release(ev.localId, { nextRetryAt: retryAt })
      }
      return new FlushSummary({ retried: group.events.length, errorCode: 'rate_limited', retryAfterMs: delay })
    }
    if (status === 413) {
      if (group.events.length === 1) {
        await this.queue.markDone(group.events[0].localId)
        await this.queue.recordRejected('payload_too_large')
        return new FlushSummary({ rejected: 1, dropped: 1 })
      }
      const half = Math.floor(group.events.length / 2)
      const a = await this._sendGroup({ context: group.context, events: group.events.slice(0, half) }, consentEpoch, isEpochCurrent)
      const b = await this._sendGroup({ context: group.context, events: group.events.slice(half) }, consentEpoch, isEpochCurrent)
      return mergeSummary(a, b)
    }
    if (status === 400 || status === 415 || status === 422) {
      for (const ev of group.events) {
        await this.queue.markDone(ev.localId)
        await this.queue.recordRejected(`http_${status}`)
      }
      return new FlushSummary({ rejected: group.events.length, dropped: group.events.length, errorCode: 'bad_request' })
    }
    if (status !== 200) {
      await this._retryAll(group.events)
      return new FlushSummary({ retried: group.events.length, errorCode: 'unexpected_status' })
    }
    const results = resp.json?.results
    if (!Array.isArray(results)) {
      await this._retryAll(group.events)
      return new FlushSummary({ retried: group.events.length, errorCode: 'malformed_response' })
    }
    const seen = new Set()
    let accepted = 0, duplicated = 0, rejected = 0, retried = 0
    for (const raw of results) {
      if (!raw || typeof raw !== 'object') continue
      const idx = raw.index
      if (!Number.isInteger(idx) || idx < 0 || idx >= group.events.length || seen.has(idx)) continue
      seen.add(idx)
      const ev = group.events[idx]
      if (raw.status === 'accepted') {
        await this.queue.markDone(ev.localId)
        accepted += 1
      } else if (raw.status === 'duplicated') {
        await this.queue.markDone(ev.localId)
        duplicated += 1
      } else if (raw.status === 'rejected') {
        await this.queue.markDone(ev.localId)
        await this.queue.recordRejected(typeof raw.reason === 'string' ? raw.reason : 'rejected')
        rejected += 1
      } else {
        await this.queue.release(ev.localId, { nextRetryAt: new Date(this.now().getTime() + backoffMs(ev.attempts, this.random)) })
        retried += 1
      }
    }
    for (let i = 0; i < group.events.length; i++) {
      if (seen.has(i)) continue
      const ev = group.events[i]
      await this.queue.release(ev.localId, { nextRetryAt: new Date(this.now().getTime() + backoffMs(ev.attempts, this.random)) })
      retried += 1
    }
    return new FlushSummary({ accepted, duplicated, rejected, retried })
  }

  async _retryAll(events) {
    for (const ev of events) {
      await this.queue.release(ev.localId, {
        nextRetryAt: new Date(this.now().getTime() + backoffMs(ev.attempts, this.random)),
      })
    }
  }

  async _releaseAll(events) {
    for (const ev of events) {
      await this.queue.release(ev.localId)
    }
  }

  // sendBeacon 无逐条回执：仅尽力发送，绝不标记已确认，保留队列等待正常重试。
  async flushBeacon({ maxBatchSize = 20, isEpochCurrent = () => true } = {}) {
    if (!this.sendBeacon || this.paused) return new FlushSummary({ errorCode: 'beacon_unavailable' })
    const leased = await this.queue.leaseBatch({
      max: Math.min(20, maxBatchSize || 20),
      leaseMs: 30000,
      now: this.now(),
    })
    if (leased.length === 0) return new FlushSummary({ beaconSent: true, unconfirmed: 0 })
    let unconfirmed = 0
    for (const group of groupByContext(leased)) {
      if (!isEpochCurrent()) break
      const envelope = {
        schema_version: 1,
        batch_id: this.idGenerator(),
        sent_at: this.now().toISOString(),
        context: group.context,
        events: group.events.map((e) => e.payload),
      }
      try {
        const blob = typeof Blob !== 'undefined'
          ? new Blob([JSON.stringify(envelope)], { type: 'application/json' })
          : JSON.stringify(envelope)
        // 凭证禁止放 URL；sendBeacon 仅由宿主提供带认证的代理/Service Worker 转发。
        this.sendBeacon(`${this.endpoint}/v1/batch`, blob)
      } catch {
        /* ignore */
      }
      // 不确认：仅释放租约，等待正常 flush 获取 200 逐条回执。
      for (const ev of group.events) {
        await this.queue.release(ev.localId)
        unconfirmed += 1
      }
    }
    return new FlushSummary({ beaconSent: true, unconfirmed })
  }
}

function groupByContext(events) {
  const groups = new Map()
  for (const ev of events) {
    const key = JSON.stringify(ev.contextSnapshot ?? {})
    if (!groups.has(key)) groups.set(key, { context: ev.contextSnapshot ?? {}, events: [] })
    groups.get(key).events.push(ev)
  }
  return [...groups.values()]
}

function mergeSummary(a, b) {
  return new FlushSummary({
    accepted: a.accepted + b.accepted,
    duplicated: a.duplicated + b.duplicated,
    rejected: a.rejected + b.rejected,
    retried: a.retried + b.retried,
    dropped: a.dropped + b.dropped,
    paused: a.paused || b.paused,
    errorCode: a.errorCode ?? b.errorCode,
    retryAfterMs: a.retryAfterMs ?? b.retryAfterMs,
  })
}
