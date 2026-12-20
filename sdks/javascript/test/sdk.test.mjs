import test from 'node:test'
import assert from 'node:assert/strict'
import {
  BrowserPulseClient,
  Pulse,
  ConsentController,
  ConsentState,
  ConfigManager,
  ConfigSnapshot,
  StableSampler,
  MemoryQueueStore,
  openQueueStore,
  FlushEngine,
  MemoryKvStore,
  InMemoryConsentStore,
  InMemoryDeletionStore,
  InMemoryConfigCache,
  MemorySessionStore,
  ScreenNameMapper,
  BrowserSession,
  RouteVisibilityAdapter,
  ExposureTracker,
  createWebStorage,
} from '../src/index.js'
import { randomUuid } from '../src/random.js'

function fakeTransport() {
  const calls = []
  const handlers = { post: null, get: null }
  return {
    calls,
    handlers,
    async postJson(path, opts) {
      calls.push({ method: 'POST', path, body: opts?.body })
      if (handlers.post) return handlers.post(path, opts)
      return { status: null, json: null, text: null, headers: {}, error: new Error('offline') }
    },
    async get(path, opts) {
      calls.push({ method: 'GET', path, body: null })
      if (handlers.get) return handlers.get(path, opts)
      return { status: null, json: null, text: null, headers: {}, error: new Error('offline') }
    },
  }
}

function baseOptions(transport, overrides = {}) {
  return {
    endpoint: 'https://pulse.invalid',
    apiKey: 'pk_client_test.secret',
    scopeAlias: `scope-${randomUuid()}`,
    appVersion: '2.0.0',
    appBuild: '200',
    consentStore: new InMemoryConsentStore(),
    deletionStore: new InMemoryDeletionStore(),
    queueStore: new MemoryQueueStore(),
    configCache: new InMemoryConfigCache(),
    sharedStore: new MemorySessionStore(),
    tabStore: new MemorySessionStore(),
    transport,
    autoTimers: false,
    random: () => 0.5,
    ...overrides,
  }
}

const configV3 = {
  revision: 3,
  enabled: true,
  ttl_seconds: 21600,
  flush_interval_seconds: 30,
  batch_size: 20,
  events: {
    app_startup_completed: { enabled: true, sample_rate: 1 },
    screen_viewed: { enabled: true, sample_rate: 1 },
  },
}

test('未授权时不建队列、不生成身份、不发起任何网络请求', async () => {
  const transport = fakeTransport()
  const queue = new MemoryQueueStore()
  const deletion = new InMemoryDeletionStore()
  const consent = new InMemoryConsentStore()
  const client = new BrowserPulseClient(baseOptions(transport, {
    queueStore: queue, deletionStore: deletion, consentStore: consent,
  }))
  await client.initialize()
  assert.equal(await client.track('app_startup_completed', { properties: { duration_ms: 100 } }), false)
  assert.equal(await client.page('/home'), false)
  await client.onForeground()
  await new Promise((r) => setTimeout(r, 10))
  assert.equal(transport.calls.length, 0)
  assert.equal(await queue.count(), 0)
  assert.equal(client.currentAnonymousId, null)
  assert.equal(deletion.credentials.size, 0)
  await client.deny()
  await new Promise((r) => setTimeout(r, 10))
  assert.equal(transport.calls.length, 0)
  assert.equal(client.consent.state, ConsentState.DENIED)
  await client.dispose()
})

test('同意后拉取配置、校验采样、入队、flush 与撤回保留删除凭证', async () => {
  const transport = fakeTransport()
  const queue = new MemoryQueueStore()
  const deletion = new InMemoryDeletionStore()
  const batches = []
  transport.handlers.get = async (path) => {
    if (path === '/v1/config') return { status: 200, json: configV3, headers: { etag: '"r3"' }, error: null }
    return { status: null, json: null, headers: {}, error: new Error('offline') }
  }
  transport.handlers.post = async (path, opts) => {
    if (path === '/v1/privacy/enroll') return { status: 201, json: { data: {} }, headers: {}, error: null }
    if (path === '/v1/batch') {
      const decoded = JSON.parse(opts.body)
      batches.push(decoded)
      return {
        status: 200,
        json: {
          batch_id: decoded.batch_id,
          results: decoded.events.map((_, index) => ({ index, status: 'accepted' })),
        },
        headers: {},
        error: null,
      }
    }
    return { status: 404, json: {}, headers: {}, error: null }
  }
  const client = new BrowserPulseClient(baseOptions(transport, {
    queueStore: queue, deletionStore: deletion,
  }))
  await client.initialize()
  await client.optIn()
  await new Promise((r) => setTimeout(r, 10))
  const firstAnon = client.currentAnonymousId
  assert.ok(firstAnon)
  assert.equal(client.config.revision, 3)
  const credential = await deletion.readCredential(client.baseScope)
  assert.ok(credential)

  assert.equal(await client.track('app_startup_completed', { properties: { duration_ms: 42 } }), true)
  assert.equal(await client.page('/home', { entrySource: 'home' }), true)
  // 未知路由 / 动态路径 / 管理端与 OAuth 路径零采集
  assert.equal(await client.page('/admin/users'), false)
  assert.equal(await client.page('/oauth/callback?code=secret'), false)
  assert.equal(await client.page('/teacher/123'), false)
  assert.equal(await queue.count(), 2)

  const summary = await client.flush()
  assert.equal(summary.accepted, 2)
  assert.equal(await queue.count(), 0)
  const batch = batches[0]
  assert.equal(batch.context.config_version, 3)
  assert.equal(batch.context.sdk.name, 'pulse_web')
  assert.equal(batch.events[0].event, 'app_startup_completed')
  assert.equal(batch.events[0].properties.duration_ms, 42)
  const screen = batch.events.find((e) => e.event === 'screen_viewed')
  assert.equal(screen.properties.screen_name, 'home')
  assert.equal(screen.properties.entry_source, 'home')

  // 撤回：清空队列/身份/配置，保留独立删除凭证
  await client.optOut()
  assert.equal(await queue.count(), 0)
  assert.equal(client.currentAnonymousId, null)
  assert.equal(client.consent.state, ConsentState.DENIED)
  assert.equal(await deletion.readCredential(client.baseScope), credential)
  const callsBefore = transport.calls.length
  assert.equal(await client.track('app_startup_completed', { properties: { duration_ms: 9 } }), false)
  await client.flush()
  assert.equal(transport.calls.length, callsBefore)
  // 再同意生成新身份，不恢复旧事件
  await client.optIn()
  const secondAnon = client.currentAnonymousId
  assert.notEqual(secondAnon, firstAnon)
  assert.equal(await queue.count(), 0)
  await client.dispose()
})

test('flush 引擎：畸形回执保留、400 丢弃、429 等待、413 拆批、401 暂停、sendBeacon 不确认', async () => {
  const now = new Date('2026-12-20T10:00:00Z')
  let clock = new Date(now)
  const queue = new MemoryQueueStore()
  await queue.open({ scope: 's', consentEpoch: 1 })
  const enqueue = (id) => queue.enqueue({
    scope: 's', consentEpoch: 1, eventId: id, occurredAt: clock.toISOString(),
    contextSnapshot: { config_version: 1 }, payload: { event_id: id },
    expiresAt: new Date(clock.getTime() + 7 * 86400000).toISOString(),
  })
  await enqueue('e1')
  let responder = async () => ({ status: 200, json: { results: [] }, headers: {}, error: null })
  const transport = {
    async postJson() {
      return responder()
    },
  }
  const engine = new FlushEngine({
    queue, transport, apiKey: 'k', now: () => clock, random: () => 0.5,
    idGenerator: () => '00000000-0000-4000-8000-000000000001',
  })
  let summary = await engine.flush({ maxBatchSize: 20 })
  assert.equal(summary.retried, 1)
  assert.equal(await queue.count(), 1)

  clock = new Date(clock.getTime() + 10000)
  responder = async () => ({ status: 400, json: { code: 'invalid_json' }, headers: {}, error: null })
  summary = await engine.flush({ maxBatchSize: 20 })
  assert.equal(summary.rejected, 1)
  assert.equal(await queue.count(), 0)
  assert.equal((await queue.diagnostics()).rejectedByReason.http_400, 1)

  await enqueue('e2')
  responder = async () => ({ status: 429, headers: { 'retry-after': '120' }, json: {}, error: null })
  summary = await engine.flush({ maxBatchSize: 20 })
  assert.equal(summary.errorCode, 'rate_limited')
  assert.equal(summary.retryAfterMs, 120000)
  assert.equal(await queue.count(), 1)

  // 413 拆批：4 条 -> 两半各 2 -> 四个单条成功
  const q2 = new MemoryQueueStore()
  await q2.open({ scope: 's2', consentEpoch: 1 })
  for (let i = 0; i < 4; i++) {
    await q2.enqueue({
      scope: 's2', consentEpoch: 1, eventId: `x${i}`, occurredAt: clock.toISOString(),
      contextSnapshot: {}, payload: { event_id: `x${i}` },
      expiresAt: new Date(clock.getTime() + 7 * 86400000).toISOString(),
    })
  }
  let singles = 0
  const splitEngine = new FlushEngine({
    queue: q2, apiKey: 'k', now: () => clock, random: () => 0.5,
    transport: {
      async postJson(_path, opts) {
        const events = JSON.parse(opts.body).events
        if (events.length > 1) return { status: 413, headers: {}, error: null }
        singles += 1
        return { status: 200, json: { results: [{ index: 0, status: 'accepted' }] }, headers: {}, error: null }
      },
    },
  })
  summary = await splitEngine.flush({ maxBatchSize: 20 })
  assert.equal(singles, 4)
  assert.equal(summary.accepted, 4)
  assert.equal(await q2.count(), 0)

  // 401 暂停不丢事件
  const q3 = new MemoryQueueStore()
  await q3.open({ scope: 's3', consentEpoch: 1 })
  await q3.enqueue({
    scope: 's3', consentEpoch: 1, eventId: 'p', occurredAt: clock.toISOString(),
    contextSnapshot: {}, payload: {}, expiresAt: new Date(clock.getTime() + 86400000).toISOString(),
  })
  const pauseEngine = new FlushEngine({
    queue: q3, apiKey: 'k', now: () => clock,
    transport: { async postJson() { return { status: 401, headers: {}, error: null } } },
  })
  summary = await pauseEngine.flush({ maxBatchSize: 20 })
  assert.equal(summary.paused, true)
  assert.equal(await q3.count(), 1)

  // sendBeacon 无逐条回执：不得确认；URL 不含凭据
  const q4 = new MemoryQueueStore()
  await q4.open({ scope: 's4', consentEpoch: 1 })
  await q4.enqueue({
    scope: 's4', consentEpoch: 1, eventId: 'b', occurredAt: clock.toISOString(),
    contextSnapshot: {}, payload: { event_id: 'b' }, expiresAt: new Date(clock.getTime() + 86400000).toISOString(),
  })
  const beaconCalls = []
  const beaconEngine = new FlushEngine({
    queue: q4, apiKey: 'secret-key-must-not-leak', now: () => clock, endpoint: 'https://pulse.invalid',
    sendBeacon: (url, blob) => beaconCalls.push({ url, blob }),
  })
  summary = await beaconEngine.flushBeacon({ maxBatchSize: 20 })
  assert.equal(summary.beaconSent, true)
  assert.equal(summary.unconfirmed, 1)
  assert.equal(await q4.count(), 1)
  assert.equal(beaconCalls.length, 1)
  assert.ok(!beaconCalls[0].url.includes('secret-key'))
})

test('队列上限按过期→低优先级→普通淘汰；30 秒租约防并发重复发送；IndexedDB 不可用退回有界内存', async () => {
  const now = new Date()
  const queue = new MemoryQueueStore()
  await queue.open({ scope: 'cap', consentEpoch: 1 })
  const mk = (id, priority, expiresAt) => ({
    scope: 'cap', consentEpoch: 1, eventId: id, occurredAt: now.toISOString(),
    contextSnapshot: {}, payload: {}, priority, expiresAt: expiresAt.toISOString(),
  })
  await queue.enqueue(mk('expired', 0, new Date(now.getTime() - 1000)))
  await queue.enqueue(mk('old-low', 0, new Date(now.getTime() + 86400000)))
  await queue.enqueue(mk('normal', 1, new Date(now.getTime() + 86400000)))
  await queue.enqueue(mk('important', 2, new Date(now.getTime() + 86400000)))
  queue.maxSize = 2
  await queue.enqueue(mk('last', 2, new Date(now.getTime() + 86400000)))
  const diag = await queue.diagnostics()
  assert.equal(diag.expiredDropped, 1)
  assert.equal(diag.lowPriorityDropped, 1)
  assert.equal(diag.normalDropped, 1)
  assert.equal(await queue.count(), 2)

  const leased = await queue.leaseBatch({ max: 1, leaseMs: 30000, now })
  assert.equal(leased.length, 1)
  assert.equal(leased[0].attempts, 1)
  const second = await queue.leaseBatch({ max: 1, leaseMs: 30000, now: new Date(now.getTime() + 5000) })
  assert.equal(second.length, 1)
  assert.notEqual(second[0].localId, leased[0].localId)
  const none = await queue.leaseBatch({ max: 5, leaseMs: 30000, now: new Date(now.getTime() + 5000) })
  assert.equal(none.length, 0)
  const afterExpiry = await queue.leaseBatch({ max: 5, leaseMs: 30000, now: new Date(now.getTime() + 36000) })
  assert.equal(afterExpiry.length, 2)

  const fallback = await openQueueStore({ scope: 'fallback', consentEpoch: 1, indexedDB: undefined })
  assert.equal(fallback.storageFallback, true)
  await fallback.enqueue(mk('f1', 1, new Date(now.getTime() + 86400000)))
  assert.equal(await fallback.count(), 1)
  assert.equal((await fallback.diagnostics()).storageFallback, true)
  // 禁用 localStorage 时退回内存存储
  const mem = createWebStorage('local', new MemoryKvStore())
  mem.setItem('x', '1')
  assert.equal(mem.getItem('x'), '1')
})

test('会话 30 分钟边界、短暂后台继续、页面去重与路由排除', async () => {
  let clock = new Date('2026-12-20T10:00:00Z')
  const session = new BrowserSession({
    sharedStore: new MemorySessionStore(), tabStore: new MemorySessionStore(),
    scopeKey: 'sess', now: () => clock,
  })
  await session.load()
  await session.ensureAnonymousId()
  const first = await session.foreground({ at: clock, entrySource: 'home' })
  assert.equal(first.isNewSession, true)
  assert.equal(first.emitFirstOpened, true)
  assert.equal(first.launchType, 'cold')
  const sid = first.sessionId

  clock = new Date(clock.getTime() + 29 * 60000)
  const second = await session.foreground({ at: clock, entrySource: 'home' })
  assert.equal(second.isNewSession, false)
  assert.equal(second.sessionId, sid)
  assert.equal(second.emitFirstOpened, false)

  await session.background({ at: clock })
  clock = new Date(clock.getTime() + 2 * 60000)
  const third = await session.foreground({ at: clock, entrySource: 'home' })
  assert.equal(third.isNewSession, false)
  assert.equal(third.sessionId, sid)

  // 30 分钟无前台活动后新会话，不再补发 app_first_opened
  clock = new Date(clock.getTime() + 30 * 60000)
  const fourth = await session.foreground({ at: clock, entrySource: 'notification' })
  assert.equal(fourth.isNewSession, true)
  assert.notEqual(fourth.sessionId, sid)
  assert.equal(fourth.launchType, 'resume')
  assert.equal(fourth.emitFirstOpened, false)

  const mapper = new ScreenNameMapper()
  assert.equal(mapper.mapRoute('/home'), 'home')
  assert.equal(mapper.mapRoute('/score?tab=1'), 'score')
  assert.equal(mapper.mapRoute('/teacher/123'), null)
  assert.equal(mapper.mapRoute('/admin'), null)
  assert.equal(mapper.mapRoute('/admin/users'), null)
  assert.equal(mapper.mapRoute('/oauth/callback?code=1'), null)
  // 动态路径只映射为固定页面名，不上传原始路径
  const marketMapper = new ScreenNameMapper({
    overrides: { '/': 'home', '/login': 'login', '/register/verify': 'register_verify', '/post/create': 'post_create' },
    dynamicRules: [
      { pattern: /^\/post\/(?!create$)[^/]+$/, name: 'post_detail' },
      { pattern: /^\/tag\/[^/]+$/, name: 'tag' },
      { pattern: /^\/teacher\/[^/]+\/reviews$/, name: 'teacher_reviews' },
    ],
  })
  assert.equal(marketMapper.mapRoute('/'), 'home')
  assert.equal(marketMapper.mapRoute('/post/abc123'), 'post_detail')
  assert.equal(marketMapper.mapRoute('/post/create'), 'post_create')
  assert.equal(marketMapper.mapRoute('/tag/campus?tab=hot'), 'tag')
  assert.equal(marketMapper.mapRoute('/teacher/42/reviews'), 'teacher_reviews')
  assert.equal(marketMapper.mapRoute('/admin/posts'), null)
  assert.equal(marketMapper.mapRoute('/admin'), null)
  assert.equal(marketMapper.mapRoute('/oauth/callback'), null)
  assert.equal(marketMapper.mapRoute('/auth/callback?code=x'), null)
  assert.equal(marketMapper.mapRoute('/register/verify'), 'register_verify')
  const screen = await session.screenVisible('/home', { mapper, at: clock })
  assert.equal(screen.event, 'screen_viewed')
  assert.equal(screen.properties.screen_name, 'home')
  assert.equal(await session.screenVisible('/home', { mapper, at: clock }), null)
  const screen2 = await session.screenVisible('/score', { mapper, at: clock })
  assert.equal(screen2.properties.previous_screen, 'home')
})

test('路由可见性适配器：管理端与 OAuth 路径在监听处零采集，重复路由不双计', async () => {
  const pageCalls = []
  const fakeClient = {
    async onForeground() { pageCalls.push('foreground') },
    async onBackground() { pageCalls.push('background') },
    async page(path) { pageCalls.push(`page:${path}`) },
  }
  const listeners = {}
  const win = {
    location: { pathname: '/home' },
    addEventListener: (name, fn) => { listeners[name] = fn },
    removeEventListener: () => {},
    history: { pushState: () => {}, replaceState: () => {} },
  }
  const doc = {
    visibilityState: 'visible',
    addEventListener: (name, fn) => { listeners[name] = fn },
    removeEventListener: () => {},
  }
  const adapter = new RouteVisibilityAdapter({ client: fakeClient, windowRef: win, documentRef: doc })
  adapter.start('/home')
  await new Promise((r) => setTimeout(r, 5))
  assert.ok(pageCalls.includes('page:/home'))
  await adapter.handleLocation('/admin/users')
  const before = pageCalls.length
  await adapter.handleLocation('/admin/users')
  assert.equal(pageCalls.length, before)
  await adapter.handleLocation('/oauth/callback')
  assert.equal(pageCalls.length, before)
  adapter.stop()
})

test('曝光计时：可见面积≥50% 且连续 1000ms，后台/离屏重置，内容键去重与刷新', () => {
  let now = 0
  const exposed = []
  const tracker = new ExposureTracker({ now: () => now, idGenerator: () => 'exp-1', onExposed: (e) => exposed.push(e) })
  tracker.setVisibility('card-1', { contentKey: 'post-1', visibleRatio: 0.49, at: now })
  tracker.setVisibility('card-1', { contentKey: 'post-1', visibleRatio: 0.9, at: now })
  now = 999
  tracker.setVisibility('card-1', { contentKey: 'post-1', visibleRatio: 0.8, at: now })
  assert.equal(exposed.length, 0)
  now = 1000
  tracker.setVisibility('card-1', { contentKey: 'post-1', visibleRatio: 0.8, at: now })
  assert.equal(exposed.length, 1)
  assert.equal(exposed[0].exposureId, 'exp-1')
  now = 2000
  tracker.setVisibility('card-2', { contentKey: 'post-1', visibleRatio: 0.9, at: now })
  assert.equal(exposed.length, 1)
  tracker.refresh()
  tracker.setVisibility('card-2', { contentKey: 'post-1', visibleRatio: 0.9, at: now })
  now = 3000
  tracker.setVisibility('card-2', { contentKey: 'post-1', visibleRatio: 0.9, at: now })
  assert.equal(exposed.length, 2)
  // 背景重置未完成计时；已曝光 ID 仍保留供点击透传
  now = 4000
  tracker.setVisibility('card-3', { contentKey: 'post-3', visibleRatio: 0.9, at: now })
  tracker.background()
  now = 5000
  tracker.setVisibility('card-3', { contentKey: 'post-3', visibleRatio: 0.9, at: now })
  assert.equal(exposed.length, 2)
  assert.ok(tracker.resolveClick(exposed[0].exposureId))
  assert.equal(tracker.resolveClick('not-exposed'), null)
})

test('配置只能收窄本地范围、拒绝旧 revision、过期暂停新增、采样分桶固定', async () => {
  let clock = new Date('2026-12-20T10:00:00Z')
  const cfg = new ConfigManager({
    scopeKey: 's#epoch1', consentEpoch: 1,
    localAllowedEvents: ['app_opened', 'app_startup_completed'],
    publishedEvents: ['app_opened', 'app_startup_completed', 'post_exposed'],
    cache: new InMemoryConfigCache(), now: () => clock,
  })
  const remote = {
    revision: 5, enabled: true, ttl_seconds: 3600, flush_interval_seconds: 30, batch_size: 20,
    events: {
      app_opened: { enabled: true, sample_rate: 1 },
      app_startup_completed: { enabled: true, sample_rate: 1 },
      post_exposed: { enabled: true, sample_rate: 1 },
    },
  }
  await cfg.applyRemote({ etag: '"r5"', snapshotJson: remote, fetchedAt: clock })
  assert.equal(cfg.revision, 5)
  assert.equal(cfg.check('post_exposed', { anonymousId: 'a' }).allowed, false)
  assert.equal(cfg.check('app_opened', { anonymousId: 'a' }).allowed, true)
  assert.equal(await cfg.applyRemote({ etag: '"r4"', snapshotJson: { ...remote, revision: 4 }, fetchedAt: clock }), false)
  assert.equal(cfg.revision, 5)
  clock = new Date(clock.getTime() + 2 * 3600 * 1000)
  assert.equal(cfg.expired, true)
  assert.equal(cfg.canCollectNew(), false)
  assert.equal(cfg.check('app_opened', { anonymousId: 'a' }).reason, 'config_expired')
  await cfg.touch(clock)
  assert.equal(cfg.canCollectNew(), true)
  assert.equal(StableSampler.sampled({ scopeKey: 's', anonymousId: 'a', rate: 0 }), false)
  assert.equal(StableSampler.sampled({ scopeKey: 's', anonymousId: 'a', rate: 1 }), true)
  assert.equal(StableSampler.bucket('s', 'a', 1), StableSampler.bucket('s', 'a', 1))
})

test('多 Tab 撤回同步：广播后其他标签页停止采集并清空队列与身份', async () => {
  const channels = new Map()
  class FakeBus {
    constructor(name) {
      this.name = name
      this.listeners = []
      this.closed = false
      if (!channels.has(name)) channels.set(name, new Set())
      channels.get(name).add(this)
    }
    set onmessage(fn) {
      this.listeners = [fn]
    }
    postMessage(data) {
      for (const other of channels.get(this.name) ?? []) {
        if (other === this || other.closed) continue
        for (const fn of other.listeners) queueMicrotask(() => fn({ data }))
      }
    }
    close() {
      this.closed = true
      channels.get(this.name)?.delete(this)
    }
  }
  const factory = (name) => new FakeBus(name)
  const sharedConsent = new InMemoryConsentStore()
  const sharedDeletion = new InMemoryDeletionStore()
  const endpoint = `https://pulse.invalid/${randomUuid()}`
  const make = () => {
    const transport = fakeTransport()
    transport.handlers.get = async () => ({ status: 200, json: configV3, headers: {}, error: null })
    transport.handlers.post = async () => ({ status: 201, json: { data: {} }, headers: {}, error: null })
    return new BrowserPulseClient(baseOptions(transport, {
      endpoint, scopeAlias: 'tab-sync', consentStore: sharedConsent,
      deletionStore: sharedDeletion, broadcastChannelFactory: factory,
    }))
  }
  const tab1 = make()
  const tab2 = make()
  await tab1.initialize()
  await tab2.initialize()
  await tab1.optIn()
  await tab2.optIn()
  assert.equal(tab1.consent.state, ConsentState.GRANTED)
  assert.equal(tab2.consent.state, ConsentState.GRANTED)
  await tab1.optOut()
  await new Promise((r) => setTimeout(r, 10))
  assert.equal(tab2.consent.state, ConsentState.DENIED)
  assert.equal(tab2.currentAnonymousId, null)
  assert.equal(await tab2.track('app_startup_completed', { properties: { duration_ms: 1 } }), false)
  await tab1.dispose()
  await tab2.dispose()
})
test('管理端初始路径零采集；从管理端切到用户页后才开始会话与页面事件', async () => {
  const calls = []
  const fakeClient = {
    async onForeground(opts) { calls.push(`foreground:${opts?.entrySource ?? ''}`) },
    async onBackground() { calls.push('background') },
    async page(path) { calls.push(`page:${path}`) },
  }
  const doc = { visibilityState: 'visible', addEventListener: () => {}, removeEventListener: () => {} }
  const win = {
    location: { pathname: '/admin/dashboard' },
    addEventListener: () => {},
    removeEventListener: () => {},
    history: { pushState: () => {}, replaceState: () => {} },
  }
  const adapter = new RouteVisibilityAdapter({ client: fakeClient, windowRef: win, documentRef: doc })
  adapter.start('/admin/dashboard')
  await new Promise((r) => setTimeout(r, 5))
  assert.deepEqual(calls, [])
  await adapter.handleLocation('/home')
  assert.ok(calls.some((c) => c === 'foreground:normal'))
  assert.ok(calls.some((c) => c === 'page:/home'))
  const count = calls.length
  await adapter.handleLocation('/oauth/callback')
  assert.equal(calls.length, count)
  adapter.stop()
})

