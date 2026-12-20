// 队列契约与 Memory / IndexedDB 双实现。
// 队列对象字段：localId, scope, consentEpoch, eventId, occurredAt, contextSnapshot, payload, attempts,
// nextRetryAt, leaseUntil, priority, expiresAt。

export class QueueDiagnostics {
  constructor(init = {}) {
    this.pending = init.pending ?? 0
    this.expiredDropped = init.expiredDropped ?? 0
    this.lowPriorityDropped = init.lowPriorityDropped ?? 0
    this.normalDropped = init.normalDropped ?? 0
    this.rejectedByReason = init.rejectedByReason ?? {}
    this.storageFallback = init.storageFallback ?? false
    this.fallbackReason = init.fallbackReason ?? null
  }
}

function toMillis(value) {
  if (!value) return null
  const ms = new Date(value).getTime()
  return Number.isNaN(ms) ? null : ms
}

function sortReady(events, now) {
  const nowMs = now.getTime()
  return events
    .filter((e) => {
      const exp = toMillis(e.expiresAt)
      if (exp !== null && exp <= nowMs) return false
      const retry = toMillis(e.nextRetryAt)
      if (retry !== null && retry > nowMs) return false
      const lease = toMillis(e.leaseUntil)
      if (lease !== null && lease > nowMs) return false
      return true
    })
    .sort((a, b) => {
      const p = (b.priority ?? 1) - (a.priority ?? 1)
      if (p !== 0) return p
      return toMillis(a.occurredAt) - toMillis(b.occurredAt)
    })
}

export class MemoryQueueStore {
  constructor({ maxSize = 2000 } = {}) {
    this.scope = ''
    this.consentEpoch = 0
    this.events = []
    this.nextId = 1
    this.metrics = { expiredDropped: 0, lowPriorityDropped: 0, normalDropped: 0, rejected: {} }
    this.maxSize = maxSize
    this.storageFallback = false
  }

  async open({ scope, consentEpoch }) {
    this.scope = scope
    this.consentEpoch = consentEpoch
  }

  async enqueue(event) {
    const nowMs = Date.now()
    const current = this.events
    if (current.length >= this.maxSize) {
      this.events = current.filter((e) => {
        const exp = toMillis(e.expiresAt)
        const drop = exp !== null && exp <= nowMs
        if (drop) this.metrics.expiredDropped += 1
        return !drop
      })
      while (this.events.length >= this.maxSize) {
        const low = this.events
          .filter((e) => (e.priority ?? 1) <= 0)
          .sort((a, b) => toMillis(a.occurredAt) - toMillis(b.occurredAt))
        if (low.length > 0) {
          this.events = this.events.filter((e) => e.localId !== low[0].localId)
          this.metrics.lowPriorityDropped += 1
          continue
        }
        const normal = this.events
          .filter((e) => (e.priority ?? 1) < 2)
          .sort((a, b) => toMillis(a.occurredAt) - toMillis(b.occurredAt))
        const target = normal.length > 0
          ? normal[0]
          : [...this.events].sort((a, b) => toMillis(a.occurredAt) - toMillis(b.occurredAt))[0]
        if (!target) break
        this.events = this.events.filter((e) => e.localId !== target.localId)
        this.metrics.normalDropped += 1
      }
    }
    const stored = {
      ...event,
      scope: this.scope,
      consentEpoch: this.consentEpoch,
      localId: this.nextId++,
      attempts: event.attempts ?? 0,
      priority: event.priority ?? 1,
    }
    this.events.push(stored)
  }

  async leaseBatch({ max, leaseMs = 30000, now = new Date() }) {
    const nowMs = now.getTime()
    const ready = sortReady(this.events, now)
    const selected = ready.slice(0, max)
    const leased = []
    for (const ev of selected) {
      const updated = {
        ...ev,
        attempts: (ev.attempts ?? 0) + 1,
        leaseUntil: new Date(nowMs + leaseMs).toISOString(),
      }
      const idx = this.events.findIndex((e) => e.localId === ev.localId)
      if (idx >= 0) this.events[idx] = updated
      leased.push(updated)
    }
    return leased
  }

  async markDone(localId) {
    this.events = this.events.filter((e) => e.localId !== localId)
  }

  async release(localId, { nextRetryAt = null, clearLease = true } = {}) {
    const idx = this.events.findIndex((e) => e.localId === localId)
    if (idx < 0) return
    const updated = { ...this.events[idx], nextRetryAt: nextRetryAt ?? null }
    if (clearLease) updated.leaseUntil = null
    this.events[idx] = updated
  }

  async clear() {
    this.events = []
  }

  async count() {
    return this.events.length
  }

  async recordRejected(reason, count = 1) {
    this.metrics.rejected[reason] = (this.metrics.rejected[reason] ?? 0) + count
  }

  async diagnostics() {
    return new QueueDiagnostics({
      pending: this.events.length,
      expiredDropped: this.metrics.expiredDropped,
      lowPriorityDropped: this.metrics.lowPriorityDropped,
      normalDropped: this.metrics.normalDropped,
      rejectedByReason: { ...this.metrics.rejected },
      storageFallback: this.storageFallback,
    })
  }

  async close() {}
}

function idbRequest(req) {
  return new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req.result)
    req.onerror = () => reject(req.error)
  })
}

function txDone(tx) {
  return new Promise((resolve, reject) => {
    tx.oncomplete = () => resolve()
    tx.onerror = () => reject(tx.error)
    tx.onabort = () => reject(tx.error ?? new Error('transaction aborted'))
  })
}

function rowToEvent(row) {
  return {
    localId: row.localId,
    scope: row.scope,
    consentEpoch: row.consentEpoch,
    eventId: row.eventId,
    occurredAt: row.occurredAt,
    contextSnapshot: typeof row.contextSnapshot === 'string' ? JSON.parse(row.contextSnapshot) : row.contextSnapshot,
    payload: typeof row.payload === 'string' ? JSON.parse(row.payload) : row.payload,
    attempts: row.attempts ?? 0,
    nextRetryAt: row.nextRetryAt ?? null,
    leaseUntil: row.leaseUntil ?? null,
    priority: row.priority ?? 1,
    expiresAt: row.expiresAt,
  }
}

function eventToRow(event) {
  return {
    scope: event.scope,
    consentEpoch: event.consentEpoch,
    eventId: event.eventId,
    occurredAt: new Date(event.occurredAt).toISOString(),
    contextSnapshot: JSON.stringify(event.contextSnapshot ?? {}),
    payload: JSON.stringify(event.payload ?? {}),
    attempts: event.attempts ?? 0,
    nextRetryAt: event.nextRetryAt ? new Date(event.nextRetryAt).toISOString() : null,
    leaseUntil: event.leaseUntil ? new Date(event.leaseUntil).toISOString() : null,
    priority: event.priority ?? 1,
    expiresAt: new Date(event.expiresAt).toISOString(),
  }
}

export class IndexedDbQueueStore {
  constructor({ databaseName = 'pulse_queue', indexedDB: idb = globalThis.indexedDB } = {}) {
    this.databaseName = databaseName
    this.idb = idb
    this.db = null
    this.scope = ''
    this.consentEpoch = 0
    this.storageFallback = false
  }

  async open({ scope, consentEpoch }) {
    if (!this.idb) throw new Error('IndexedDB unavailable')
    this.scope = scope
    this.consentEpoch = consentEpoch
    if (!this.db) {
      this.db = await new Promise((resolve, reject) => {
        const req = this.idb.open(this.databaseName, 1)
        req.onupgradeneeded = () => {
          const db = req.result
          if (!db.objectStoreNames.contains('queue_events')) {
            const store = db.createObjectStore('queue_events', { keyPath: 'localId', autoIncrement: true })
            store.createIndex('scope_epoch', ['scope', 'consentEpoch'], { unique: false })
          }
          if (!db.objectStoreNames.contains('queue_metrics')) {
            db.createObjectStore('queue_metrics', { keyPath: 'name' })
          }
        }
        req.onsuccess = () => resolve(req.result)
        req.onerror = () => reject(req.error)
        req.onblocked = () => reject(new Error('IndexedDB blocked'))
      })
    }
    // 新授权 epoch/环境不恢复旧事件。
    await this._transact('readwrite', ['queue_events'], async (tx, store) => {
      const all = await idbRequest(store.getAll())
      for (const row of all) {
        if (row.scope !== this.scope || row.consentEpoch !== this.consentEpoch) {
          await idbRequest(store.delete(row.localId))
        }
      }
    })
  }

  _transact(mode, stores, fn) {
    return new Promise((resolve, reject) => {
      if (!this.db) {
        reject(new Error('IndexedDB not opened'))
        return
      }
      const tx = this.db.transaction(stores, mode)
      const done = txDone(tx)
      const store = stores.length === 1 ? tx.objectStore(stores[0]) : stores.map((s) => tx.objectStore(s))
      Promise.resolve(fn(tx, store)).then(
        (value) => done.then(() => resolve(value), reject),
        (err) => {
          try {
            tx.abort()
          } catch {
            /* ignore */
          }
          reject(err)
        },
      )
    })
  }

  async _bumpMetric(store, name, by) {
    if (!by) return
    const existing = await idbRequest(store.get(name))
    await idbRequest(store.put({ name, value: (existing?.value ?? 0) + by }))
  }

  async enqueue(event) {
    const maxSize = event.maxSize ?? 2000
    const nowMs = Date.now()
    const maxEvents = this.maxSize ?? maxSize
    await this._transact('readwrite', ['queue_events', 'queue_metrics'], async (_tx, [store, metrics]) => {
      const all = await idbRequest(store.getAll())
      const mine = all.filter((r) => r.scope === this.scope && r.consentEpoch === this.consentEpoch)
      let count = mine.length
      if (count >= maxEvents) {
        let expired = 0
        for (const row of mine) {
          if (toMillis(row.expiresAt) <= nowMs) {
            await idbRequest(store.delete(row.localId))
            expired += 1
            count -= 1
          }
        }
        await this._bumpMetric(metrics, 'expired_dropped', expired)
      }
      while (count >= maxEvents) {
        const remaining = (await idbRequest(store.getAll())).filter(
          (r) => r.scope === this.scope && r.consentEpoch === this.consentEpoch,
        )
        const low = remaining
          .filter((r) => (r.priority ?? 1) <= 0)
          .sort((a, b) => toMillis(a.occurredAt) - toMillis(b.occurredAt))
        if (low.length > 0) {
          await idbRequest(store.delete(low[0].localId))
          await this._bumpMetric(metrics, 'low_dropped', 1)
          count -= 1
          continue
        }
        const normal = remaining
          .filter((r) => (r.priority ?? 1) < 2)
          .sort((a, b) => toMillis(a.occurredAt) - toMillis(b.occurredAt))
        const target = normal[0] ?? remaining.sort((a, b) => toMillis(a.occurredAt) - toMillis(b.occurredAt))[0]
        if (!target) break
        await idbRequest(store.delete(target.localId))
        await this._bumpMetric(metrics, 'normal_dropped', 1)
        count -= 1
      }
      const row = eventToRow({ ...event, scope: this.scope, consentEpoch: this.consentEpoch })
      await idbRequest(store.add(row))
    })
  }

  async _myRows(store) {
    // 使用复合索引范围查询当前 scope+epoch 的事件。
    const index = store.index('scope_epoch')
    return idbRequest(index.getAll(IDBKeyRange.only([this.scope, this.consentEpoch])))
  }

  async leaseBatch({ max, leaseMs = 30000, now = new Date() }) {
    const nowMs = now.getTime()
    return this._transact('readwrite', ['queue_events'], async (_tx, store) => {
      const rows = (await this._myRows(store)).map(rowToEvent)
      const selected = sortReady(rows, now).slice(0, max)
      const leased = []
      for (const ev of selected) {
        const updated = {
          ...ev,
          attempts: ev.attempts + 1,
          leaseUntil: new Date(nowMs + leaseMs).toISOString(),
        }
        const row = { ...eventToRow(updated), localId: ev.localId }
        await idbRequest(store.put(row))
        leased.push(updated)
      }
      return leased
    })
  }

  async markDone(localId) {
    await this._transact('readwrite', ['queue_events'], async (_tx, store) => {
      await idbRequest(store.delete(localId))
    })
  }

  async release(localId, { nextRetryAt = null, clearLease = true } = {}) {
    await this._transact('readwrite', ['queue_events'], async (_tx, store) => {
      const row = await idbRequest(store.get(localId))
      if (!row) return
      row.nextRetryAt = nextRetryAt ? new Date(nextRetryAt).toISOString() : null
      if (clearLease) row.leaseUntil = null
      await idbRequest(store.put(row))
    })
  }

  async clear() {
    await this._transact('readwrite', ['queue_events'], async (_tx, store) => {
      const rows = await this._myRows(store)
      for (const row of rows) await idbRequest(store.delete(row.localId))
    })
  }

  async count() {
    let total = 0
    await this._transact('readonly', ['queue_events'], async (_tx, store) => {
      total = (await this._myRows(store)).length
    })
    return total
  }

  async recordRejected(reason, count = 1) {
    await this._transact('readwrite', ['queue_metrics'], async (_tx, store) => {
      await this._bumpMetric(store, `reject:${reason}`, count)
    })
  }

  async diagnostics() {
    let pending = 0
    const rejected = {}
    let expiredDropped = 0
    let lowPriorityDropped = 0
    let normalDropped = 0
    await this._transact('readonly', ['queue_events', 'queue_metrics'], async (_tx, [events, metrics]) => {
      pending = (await this._myRows(events)).length
      const rows = await idbRequest(metrics.getAll())
      for (const r of rows) {
        if (r.name === 'expired_dropped') expiredDropped = r.value
        else if (r.name === 'low_dropped') lowPriorityDropped = r.value
        else if (r.name === 'normal_dropped') normalDropped = r.value
        else if (r.name.startsWith('reject:')) rejected[r.name.slice(7)] = r.value
      }
    })
    return new QueueDiagnostics({
      pending,
      expiredDropped,
      lowPriorityDropped,
      normalDropped,
      rejectedByReason: rejected,
      storageFallback: false,
    })
  }

  async close() {
    if (this.db) {
      this.db.close()
      this.db = null
    }
  }
}

// openQueueStore 打开持久队列；IndexedDB 不可用或被禁用时退回受限内存队列并标记 storageFallback。
export async function openQueueStore({
  scope,
  consentEpoch,
  indexedDB: idb = typeof globalThis !== 'undefined' ? globalThis.indexedDB : undefined,
  databaseName = 'pulse_queue',
  maxSize = 2000,
} = {}) {
  if (idb) {
    try {
      const store = new IndexedDbQueueStore({ databaseName, indexedDB: idb })
      await store.open({ scope, consentEpoch })
      return store
    } catch (err) {
      const mem = new MemoryQueueStore({ maxSize: Math.min(maxSize, 500) })
      mem.storageFallback = true
      mem.fallbackReason = err?.message ?? 'indexeddb_open_failed'
      await mem.open({ scope, consentEpoch })
      return mem
    }
  }
  const mem = new MemoryQueueStore({ maxSize: Math.min(maxSize, 500) })
  mem.storageFallback = true
  mem.fallbackReason = 'indexeddb_unavailable'
  await mem.open({ scope, consentEpoch })
  return mem
}
