// 真实浏览器 IndexedDB 回归（通过 Chrome headless 执行，不使用内存替代实现）。
import {
  IndexedDbQueueStore,
  openQueueStore,
  createWebStorage,
  randomUuid,
} from '../src/index.js'

const out = document.getElementById('result')
let tests = 0
function assert(condition, message) {
  tests += 1
  if (!condition) throw new Error(`assertion failed: ${message}`)
}

async function wait(ms) {
  await new Promise((resolve) => setTimeout(resolve, ms))
}

async function run() {
  const dbName = `pulse_browser_${randomUuid().replaceAll('-', '')}`
  const scope = 'marketours/production/web'
  const epoch = 1
  const now = new Date()
  const future = new Date(now.getTime() + 7 * 86400000).toISOString()
  const mk = (id, priority = 1) => ({
    scope,
    consentEpoch: epoch,
    eventId: id,
    occurredAt: now.toISOString(),
    contextSnapshot: { config_version: 1 },
    payload: { event_id: id, event: 'screen_viewed' },
    attempts: 0,
    nextRetryAt: null,
    leaseUntil: null,
    priority,
    expiresAt: future,
    maxSize: 2000,
  })

  const storeA = new IndexedDbQueueStore({ databaseName: dbName })
  await storeA.open({ scope, consentEpoch: epoch })
  assert(storeA.db !== null, 'IndexedDB opened')
  assert(storeA.storageFallback === false, 'real IndexedDB not fallback')
  await storeA.enqueue(mk('e1'))
  await storeA.enqueue(mk('e2', 0))
  await storeA.enqueue(mk('e3', 2))
  assert((await storeA.count()) === 3, 'count after enqueue')
  // 关闭连接后重新打开：验证真实持久化与 schema 复用
  await storeA.close()
  const storeB = new IndexedDbQueueStore({ databaseName: dbName })
  await storeB.open({ scope, consentEpoch: epoch })
  assert((await storeB.count()) === 3, 'persisted across reconnect')
  const storeC = new IndexedDbQueueStore({ databaseName: dbName })
  await storeC.open({ scope, consentEpoch: epoch })

  // 跨连接租约：storeB 领取 2 条后，storeC 不得重复领取同两条
  const leasedB = await storeB.leaseBatch({ max: 2, leaseMs: 30000, now })
  assert(leasedB.length === 2, 'storeB leases 2')
  assert(leasedB[0].attempts === 1, 'lease increments attempts')
  const leasedC = await storeC.leaseBatch({ max: 5, leaseMs: 30000, now })
  assert(leasedC.length === 1, 'storeC only leases remaining row')
  const idsB = new Set(leasedB.map((e) => e.localId))
  assert(!idsB.has(leasedC[0].localId), 'no double lease across connections')
  for (const ev of leasedB) await storeB.markDone(ev.localId)
  await storeC.markDone(leasedC[0].localId)
  assert((await storeB.count()) === 0, 'all leased rows confirmed done')
  // 30 秒租约过期后另一连接可重新领取，未过期时不可重复领取
  await storeB.enqueue(mk('lease-expiry'))
  const leaseFirst = await storeB.leaseBatch({ max: 1, leaseMs: 30000, now })
  assert(leaseFirst.length === 1, 'storeB leases one')
  const blockedLease = await storeC.leaseBatch({ max: 5, leaseMs: 30000, now })
  assert(blockedLease.length === 0, 'active lease blocks other connection')
  const afterExpiryLease = await storeC.leaseBatch({
    max: 5,
    leaseMs: 30000,
    now: new Date(now.getTime() + 31000),
  })
  assert(afterExpiryLease.length === 1, 'expired lease recoverable')
  await storeC.markDone(afterExpiryLease[0].localId)
  assert((await storeB.count()) === 0, 'queue emptied')
  await storeB.recordRejected('invalid_enum')
  const diag = await storeB.diagnostics()
  assert(diag.rejectedByReason.invalid_enum === 1, 'rejected diagnostics persisted')
  assert(diag.storageFallback === false, 'diagnostics real IndexedDB')

  // 新授权代次隔离：旧 epoch 事件不恢复到新 epoch
  await storeB.enqueue(mk('old-epoch'))
  await storeB.close()
  const storeD = new IndexedDbQueueStore({ databaseName: dbName })
  await storeD.open({ scope, consentEpoch: 2 })
  assert((await storeD.count()) === 0, 'new epoch does not restore old rows')
  await storeD.close()
  await storeC.close()
  await new Promise((resolve) => {
    const req = indexedDB.deleteDatabase(dbName)
    req.onsuccess = resolve
    req.onerror = resolve
    req.onblocked = resolve
  })

  // fallback 行为 + 真实 localStorage
  const fallback = await openQueueStore({ scope, consentEpoch: 1, indexedDB: null })
  assert(fallback.storageFallback === true, 'missing IndexedDB falls back to memory')
  const kv = createWebStorage('local')
  kv.setItem('pulse_browser_probe', 'ok')
  assert(kv.getItem('pulse_browser_probe') === 'ok', 'localStorage works')
  kv.removeItem('pulse_browser_probe')

  // 真实 BroadcastChannel 消息
  const chName = `pulse_test_${randomUuid()}`
  const c1 = new BroadcastChannel(chName)
  const c2 = new BroadcastChannel(chName)
  const received = await new Promise((resolve) => {
    c2.onmessage = (event) => resolve(event.data)
    c1.postMessage({ type: 'opt-out', scope })
    setTimeout(() => resolve(null), 1500)
  })
  c1.close()
  c2.close()
  assert(received && received.type === 'opt-out', 'BroadcastChannel delivered')
  await wait(10)

  const marker = `INDEXEDDB_TESTS_OK tests=${tests}`
  out.textContent = marker
  document.title = marker
  return marker
}

run().catch((error) => {
  const marker = `INDEXEDDB_TESTS_FAIL ${String(error?.stack ?? error).replace(/\n/g, ' | ')}`
  out.textContent = marker
  document.title = 'INDEXEDDB_TESTS_FAIL'
})
