import { Validator as PulseValidator } from '../../../packages/schema/src/validator.mjs'
import { ConfigManager, DEFAULT_LOCAL_ALLOWLIST, sanitizeLocalAllowlist } from './config.js'
import { ConsentController, ConsentState } from './consent.js'
import { FlushEngine, FlushSummary } from './engine.js'
import { openQueueStore, MemoryQueueStore } from './queue.js'
import { randomDeleteCredential, randomHex, randomUuid } from './random.js'
import { BrowserSession, RouteVisibilityAdapter, ScreenNameMapper } from './session.js'
import {
  BrowserConfigCache,
  BrowserConsentStore,
  BrowserDeletionStore,
  MemoryKvStore,
  createWebStorage,
} from './storage.js'
import { HttpTransport } from './transport.js'

class AsyncWebKv {
  constructor(storage) {
    this.storage = storage
  }
  async read(key) {
    try {
      const raw = this.storage.getItem(key)
      return raw ? JSON.parse(raw) : null
    } catch {
      return null
    }
  }
  async write(key, value) {
    try {
      this.storage.setItem(key, JSON.stringify(value))
    } catch {
      /* quota/private-mode: ignore */
    }
  }
  async remove(key) {
    try {
      this.storage.removeItem(key)
    } catch {
      /* ignore */
    }
  }
}

const instances = new Map()

export class Pulse {
  static async initialize(options) {
    const key = `${options.endpoint}|${options.scopeAlias}`
    const existing = instances.get(key)
    if (existing && !existing.disposed) return existing
    const client = new BrowserPulseClient(options)
    await client.initialize()
    instances.set(key, client)
    return client
  }

  static async resetForTests() {
    for (const client of instances.values()) await client.dispose()
    instances.clear()
  }
}

export class BrowserPulseClient {
  constructor(options) {
    this.options = { ...options }
    this.baseScope = `${options.endpoint}|${options.scopeAlias}`
    this.catalogProject = options.catalogProject ?? 'marketours'
    this.localStorage = createWebStorage('local')
    this.sessionStorage = createWebStorage('session')
    this.memoryKv = new MemoryKvStore()
    this.deletionStore = options.deletionStore ?? new BrowserDeletionStore(this.localStorage)
    this.consent = new ConsentController({
      store: options.consentStore ?? new BrowserConsentStore(this.localStorage),
      deletionStore: this.deletionStore,
      scopeKey: this.baseScope,
      noticeVersion: options.noticeVersion ?? 'v1',
    })
    this.configCache = options.configCache ?? new BrowserConfigCache(this.localStorage)
    this.sharedStore = options.sharedStore ?? new AsyncWebKv(this.localStorage)
    this.tabStore = options.tabStore ?? new AsyncWebKv(this.sessionStorage)
    this.transport =
      options.transport ??
      new HttpTransport({
        baseUrl: options.endpoint,
        apiKey: options.apiKey,
        fetchImpl: options.fetchImpl ?? globalThis.fetch,
        timeoutMs: options.requestTimeoutMs ?? 10000,
      })
    this.now = options.now ?? (() => new Date())
    this.random = options.random ?? Math.random
    this.monotonicNow =
      options.monotonicNow ??
      (() => (typeof performance !== 'undefined' && typeof performance.now === 'function' ? performance.now() : Date.now()))
    this.autoTimers = options.autoTimers !== false
    this.autoFlush = options.autoFlush !== false
    this.maxQueueSize = options.maxQueueSize ?? 2000
    this.queue = null
    this.queueOpened = false
    this.config = null
    this.engine = null
    this.session = null
    this.activation = 0
    this.anonymousId = null
    this.pendingSinceFlush = 0
    this.localRejected = {}
    this.lastErrorCode = null
    this.paused = false
    this.storageFallback = false
    this.fallbackReason = null
    this.flushTimer = null
    this.configTimer = null
    this.channel = null
    this.timers = new Map()
    this.contextOverrides = {}
    this.disposed = false
  }

  async initialize() {
    await this.consent.load()
    this._ensureChannel()
    if (this.consent.canCollect) await this._activate(this.consent.epoch)
  }

  get currentAnonymousId() {
    return this.consent.canCollect ? this.anonymousId : null
  }

  _ensureChannel() {
    if (this.channel) return
    const factory =
      this.options.broadcastChannelFactory ??
      (typeof BroadcastChannel !== 'undefined' ? (name) => new BroadcastChannel(name) : null)
    if (!factory) return
    try {
      this.channel = factory(`pulse:${this.baseScope}`)
      this.channel.onmessage = (event) => {
        const data = event?.data
        if (!data || data.type !== 'opt-out' || data.scope !== this.baseScope) return
        void this._handleRemoteOptOut()
      }
    } catch {
      this.channel = null
    }
  }

  async _handleRemoteOptOut() {
    if (this.disposed) return
    if (this.consent.state === ConsentState.GRANTED) {
      await this.consent.optOut()
      await this._deactivate({ clearQueue: true })
    }
  }

  async _activate(epoch) {
    if (this.disposed) return
    const activation = ++this.activation
    this.lastErrorCode = null
    this.paused = false
    this.pendingSinceFlush = 0
    const epochKey = `${this.baseScope}#epoch${epoch}`
    let anon = await this.deletionStore.readInstallationId(epochKey)
    if (!anon) {
      anon = randomUuid()
      await this.deletionStore.saveInstallationId(epochKey, anon)
    }
    await this.deletionStore.saveInstallationId(this.baseScope, anon)
    this.anonymousId = anon
    let cred = await this.deletionStore.readCredential(this.baseScope)
    if (!cred) {
      cred = randomDeleteCredential()
      await this.deletionStore.saveCredential(this.baseScope, cred)
    }

    if (this.options.queueStore) {
      this.queue = this.options.queueStore
      await this.queue.open({ scope: this.baseScope, consentEpoch: epoch })
    } else {
      this.queue = await openQueueStore({
        scope: this.baseScope,
        consentEpoch: epoch,
        indexedDB: this.options.indexedDB ?? (typeof globalThis !== 'undefined' ? globalThis.indexedDB : undefined),
        databaseName: this.options.databaseName ?? 'pulse_queue',
        maxSize: this.maxQueueSize,
      })
    }
    this.queueOpened = true
    this.storageFallback = Boolean(this.queue?.storageFallback)
    this.fallbackReason = this.queue?.fallbackReason ?? null

    const scopeKey = `${this.baseScope}#epoch${epoch}`
    this.config = new ConfigManager({
      scopeKey,
      consentEpoch: epoch,
      localAllowedEvents: sanitizeLocalAllowlist(this.options.allowedEvents ?? DEFAULT_LOCAL_ALLOWLIST),
      cache: this.configCache,
      now: () => this.now(),
    })
    await this.config.loadCached()
    this.engine = new FlushEngine({
      queue: this.queue,
      transport: this.transport,
      apiKey: this.options.apiKey,
      now: () => this.now(),
      random: this.random,
      requestTimeoutMs: this.options.requestTimeoutMs ?? 10000,
      endpoint: this.options.endpoint,
      sendBeacon: this.options.sendBeacon ?? (typeof navigator !== 'undefined' && typeof navigator.sendBeacon === 'function' ? navigator.sendBeacon.bind(navigator) : null),
    })
    this.session = new BrowserSession({
      sharedStore: this.sharedStore,
      tabStore: this.tabStore,
      scopeKey,
      now: () => this.now(),
      idGenerator: randomUuid,
    })
    await this.session.load()
    this.session.state.anonymousId = anon
    await this.session.save()
    if (activation !== this.activation) return
    this._scheduleTimers()
    void this._enroll(epoch, anon, cred, activation)
    void this._refreshConfigInternal(activation)
  }

  _clearTimers() {
    const clearI = this.options.clearIntervalFn ?? clearInterval
    const clearT = this.options.clearTimeoutFn ?? clearTimeout
    if (this.flushTimer) clearI(this.flushTimer)
    if (this.configTimer) clearT(this.configTimer)
    this.flushTimer = null
    this.configTimer = null
  }

  _scheduleTimers() {
    this._clearTimers()
    if (!this.autoTimers || !this.config) return
    const setI = this.options.setIntervalFn ?? setInterval
    const setT = this.options.setTimeoutFn ?? setTimeout
    const epoch = this.consent.epoch
    const activation = this.activation
    this.flushTimer = setI(() => {
      if (this.activation === activation && this.consent.epoch === epoch) void this.flush()
    }, Math.max(5, this.config.flushIntervalSeconds) * 1000)
    const delay = this.config.nextRefreshDelayMs(this.random)
    this.configTimer = setT(() => {
      if (this.activation === activation && this.consent.epoch === epoch) void this.refreshConfig()
    }, delay)
  }

  async _deactivate({ clearQueue }) {
    this.activation += 1
    this._clearTimers()
    const q = this.queue
    if (q && this.queueOpened) {
      if (clearQueue) {
        try {
          await q.clear()
        } catch {
          /* ignore */
        }
      }
      try {
        await q.close()
      } catch {
        /* ignore */
      }
    }
    this.queueOpened = false
    this.queue = null
    this.engine = null
    if (this.config) {
      await this.config.clearForOptOut()
      this.config = null
    }
    if (this.session) {
      try {
        await this.session.clear()
      } catch {
        /* ignore */
      }
      this.session = null
    }
    this.anonymousId = null
    this.pendingSinceFlush = 0
  }

  async optIn() {
    if (this.disposed) return
    if (this.consent.state === ConsentState.GRANTED) return
    const epoch = await this.consent.optIn()
    await this._activate(epoch)
  }

  async optOut() {
    if (this.disposed) return
    if (this.consent.state !== ConsentState.DENIED) {
      await this.consent.optOut()
    }
    try {
      this.channel?.postMessage({ type: 'opt-out', scope: this.baseScope })
    } catch {
      /* ignore */
    }
    await this._deactivate({ clearQueue: true })
  }

  async deny() {
    return this.optOut()
  }

  async clear() {
    if (!this.consent.canCollect || !this.queue) return
    await this.queue.clear()
    this.pendingSinceFlush = 0
  }

  async _enroll(epoch, anon, credential, activation) {
    try {
      const res = await this.transport.postJson('/v1/privacy/enroll', {
        headers: { 'X-Pulse-Key': this.options.apiKey, 'Content-Type': 'application/json' },
        body: JSON.stringify({ anonymous_id: anon, delete_token: credential }),
        timeoutMs: this.options.requestTimeoutMs ?? 10000,
      })
      if (activation === this.activation && res.status === 409) {
        this.lastErrorCode = 'enrollment_conflict'
      }
    } catch {
      /* 离线可稍后重试，不阻塞业务 */
    }
  }

  async refreshConfig() {
    if (!this.consent.canCollect) return false
    return this._refreshConfigInternal(this.activation)
  }

  async _refreshConfigInternal(activation) {
    if (!this.consent.canCollect || !this.config) return false
    const cfg = this.config
    const headers = {
      'X-Pulse-Key': this.options.apiKey,
      Accept: 'application/json',
    }
    if (cfg.etag) headers['If-None-Match'] = cfg.etag
    try {
      const res = await this.transport.get('/v1/config', {
        headers,
        timeoutMs: this.options.requestTimeoutMs ?? 10000,
      })
      if (activation !== this.activation || !this.consent.canCollect) return false
      if (res.status === 200 && res.json && typeof res.json === 'object') {
        await cfg.applyRemote({ etag: res.headers?.etag ?? null, snapshotJson: res.json, fetchedAt: this.now() })
        this.paused = false
        if (this.engine) this.engine.paused = false
        this.lastErrorCode = null
        this._scheduleTimers()
        return true
      }
      if (res.status === 304) {
        await cfg.touch(this.now())
        this.paused = false
        if (this.engine) this.engine.paused = false
        this.lastErrorCode = null
        this._scheduleTimers()
        return true
      }
      if (res.status === 401 || res.status === 403) {
        this.paused = true
        cfg.paused = true
        if (this.engine) this.engine.paused = true
        this.lastErrorCode = 'unauthorized'
        return false
      }
      if (res.error || (res.status !== null && res.status >= 500)) {
        this.lastErrorCode = 'config_unavailable'
      }
    } catch {
      this.lastErrorCode = 'config_unavailable'
    }
    return false
  }

  _contextSnapshot() {
    const device = {
      platform: this.contextOverrides.platform ?? this.options.platform ?? 'web',
      ...(this.options.osVersion || this.contextOverrides.os_version
        ? { os_version: this.contextOverrides.os_version ?? this.options.osVersion }
        : {}),
      ...(this.options.deviceType || this.contextOverrides.device_type
        ? { device_type: this.contextOverrides.device_type ?? this.options.deviceType }
        : {}),
      locale: this.contextOverrides.locale ?? this.options.locale ?? 'zh_CN',
    }
    return {
      sdk: {
        name: this.options.sdkName ?? 'pulse_web',
        version: this.options.sdkVersion ?? '1.0.0',
      },
      app: {
        version: this.options.appVersion ?? '1.0.0',
        build: this.options.appBuild ?? '1',
      },
      device,
      config_version: this.config?.revision ?? 0,
    }
  }

  _recordReject(reason) {
    this.localRejected[reason] = (this.localRejected[reason] ?? 0) + 1
  }

  async _enqueueEvent(eventName, {
    properties = {},
    occurredAt = null,
    background = false,
    trigger = null,
    sessionIdOverride = null,
    sequenceOverride = null,
    bypassConfig = false,
  } = {}) {
    if (!this.consent.canCollect || !this.queue || !this.config || !this.session) return false
    const epoch = this.consent.epoch
    const anon = this.anonymousId
    if (!anon) return false
    const at = occurredAt ? new Date(occurredAt) : this.now()
    const cfg = this.config
    if (!bypassConfig) {
      const decision = cfg.check(eventName, { anonymousId: anon })
      if (!decision.allowed) {
        this._recordReject(decision.reason ?? 'not_allowed')
        return false
      }
    }
    const validator = new PulseValidator({
      project: this.catalogProject,
      source: 'client',
      now: this.now(),
    })
    const def = validator.events.get(eventName)
    if (!def) {
      this._recordReject('unknown_event')
      return false
    }
    const props = { ...properties }
    const declared = new Set(Object.keys(def.properties ?? {}))
    const isBackground = background || trigger === 'background'
    if (isBackground && trigger && declared.has('trigger')) {
      if (!('trigger' in props)) props.trigger = trigger
    }
    let sessionId = sessionIdOverride
    let sequence = sequenceOverride
    const omitSession = isBackground && (def.foreground === false || props.trigger === 'background')
    if (!omitSession && (sessionId == null || sequence == null)) {
      await this.session.touch({ at })
      if (!this.session.state.sessionId) {
        await this.session.foreground({ at, emitOpened: false })
      }
      sessionId = this.session.state.sessionId
      sequence = this.session.nextSequence()
      await this.session.save()
    }
    const payload = {
      event_id: randomUuid(),
      event_version: def.version,
      anonymous_id: anon,
      ...(sessionId ? { session_id: sessionId } : {}),
      ...(sequence != null ? { sequence } : {}),
      event: eventName,
      type: def.type,
      occurred_at: at.toISOString(),
      properties: props,
    }
    const context = this._contextSnapshot()
    const validation = validator.validateEvents({
      batchId: randomUuid(),
      events: [{ index: 0, raw: payload }],
    })
    if (validation.results[0]?.status !== 'accepted') {
      this._recordReject(validation.results[0]?.reason ?? 'invalid')
      return false
    }
    const type = def.type ?? 'track'
    let priority = type === 'exposure' || type === 'performance' ? 0 : 1
    if ('result' in props || eventName.endsWith('_completed') || eventName.endsWith('_ready') || eventName.endsWith('_created')) {
      priority = 2
    }
    await this.queue.enqueue({
      scope: this.baseScope,
      consentEpoch: epoch,
      eventId: payload.event_id,
      occurredAt: at.toISOString(),
      contextSnapshot: context,
      payload,
      attempts: 0,
      nextRetryAt: null,
      leaseUntil: null,
      priority,
      expiresAt: new Date(this.now().getTime() + 7 * 24 * 60 * 60 * 1000).toISOString(),
      maxSize: this.maxQueueSize,
    })
    this.pendingSinceFlush += 1
    const threshold = Math.max(1, cfg.batchSize || 20)
    if (this.autoFlush && this.pendingSinceFlush >= threshold) {
      this.pendingSinceFlush = 0
      void this.flush()
    }
    return true
  }

  // 本地非阻塞提交：校验、采样、入队；绝不向业务抛出异常或等待网络。
  async track(event, { properties = {}, occurredAt = null, background = false, trigger = null } = {}) {
    try {
      return await this._enqueueEvent(event, { properties, occurredAt, background, trigger })
    } catch {
      this._recordReject('sdk_error')
      return false
    }
  }

  async onForeground({ entrySource = 'normal', at = null } = {}) {
    try {
      if (!this.consent.canCollect || !this.session) return
      const when = at ? new Date(at) : this.now()
      const start = await this.session.foreground({ entrySource, at: when, emitOpened: true })
      if (start.emitFirstOpened) {
        await this._enqueueEvent('app_first_opened', {
          properties: { entry_source: entrySource },
          occurredAt: when,
          sessionIdOverride: start.sessionId,
          sequenceOverride: start.sequence,
          bypassConfig: true,
        })
        const seq = this.session.nextSequence()
        await this.session.save()
        await this._enqueueEvent('app_opened', {
          properties: { entry_source: entrySource, launch_type: start.launchType },
          occurredAt: when,
          sessionIdOverride: start.sessionId,
          sequenceOverride: seq,
          bypassConfig: true,
        })
      } else if (start.emitOpened) {
        await this._enqueueEvent('app_opened', {
          properties: { entry_source: entrySource, launch_type: start.launchType },
          occurredAt: when,
          sessionIdOverride: start.sessionId,
          sequenceOverride: start.sequence,
          bypassConfig: true,
        })
      }
    } catch {
      this._recordReject('sdk_error')
    }
  }

  async onBackground({ at = null } = {}) {
    if (!this.consent.canCollect || !this.session) return
    await this.session.background({ at: at ? new Date(at) : this.now() })
    void this.flush()
  }

  // 仅可见最终路由变化发送 screen_viewed；排除 /admin、OAuth 回调、未知与动态路径。
  async page(rawPath, { mapper = null, entrySource = 'normal', at = null } = {}) {
    try {
      if (!this.consent.canCollect || !this.session) return false
      const when = at ? new Date(at) : this.now()
      const map = mapper ?? new ScreenNameMapper()
      const screen = await this.session.screenVisible(rawPath, { mapper: map, entrySource, at: when })
      if (!screen) return false
      await this._enqueueEvent(screen.event, {
        properties: screen.properties,
        occurredAt: when,
        sessionIdOverride: screen.sessionId,
        sequenceOverride: screen.sequence,
      })
      return true
    } catch {
      this._recordReject('sdk_error')
      return false
    }
  }

  attachRouteVisibility(options = {}) {
    const adapter = new RouteVisibilityAdapter({ client: this, ...options })
    adapter.start()
    return adapter
  }

  startTimer() {
    const id = randomUuid()
    this.timers.set(id, this.monotonicNow())
    return id
  }

  endTimer(id, { maxMs = 600000 } = {}) {
    const start = this.timers.get(id)
    if (start == null) return 0
    this.timers.delete(id)
    const elapsed = this.monotonicNow() - start
    if (elapsed < 0) return 0
    return Math.min(Math.round(elapsed), maxMs)
  }

  newAttemptId() {
    return randomUuid()
  }

  setContext(values) {
    const allowed = new Set(['os_version', 'device_type', 'locale', 'platform'])
    for (const [k, v] of Object.entries(values ?? {})) {
      if (allowed.has(k) && v != null) this.contextOverrides[k] = v
    }
  }

  // P1 用户属性与自报身份：1.0 默认不发送任何值，客户端自报账号不可信。
  setUserProperties() {}
  async identify() {
    return false
  }

  async reset() {
    if (!this.consent.canCollect || this.disposed || !this.session) return
    const epoch = this.consent.epoch
    const anon = randomUuid()
    this.anonymousId = anon
    await this.deletionStore.saveInstallationId(`${this.baseScope}#epoch${epoch}`, anon)
    await this.deletionStore.saveInstallationId(this.baseScope, anon)
    await this.session.rotateIdentity()
    this.session.state.anonymousId = anon
    await this.session.save()
  }

  async flush({ beacon = false, maxBatchSize = null } = {}) {
    if (!this.consent.canCollect || !this.engine || !this.config) {
      return new FlushSummary({ errorCode: 'not_granted' })
    }
    const epoch = this.consent.epoch
    const activation = this.activation
    try {
      const max = maxBatchSize ?? Math.min(100, Math.max(1, this.config.batchSize))
      const summary = beacon
        ? await this.engine.flushBeacon({
            maxBatchSize: max,
            isEpochCurrent: () => activation === this.activation && this.consent.canCollect && this.consent.epoch === epoch,
          })
        : await this.engine.flush({
            maxBatchSize: max,
            consentEpoch: epoch,
            isEpochCurrent: () => activation === this.activation && this.consent.canCollect && this.consent.epoch === epoch,
          })
      this.pendingSinceFlush = 0
      if (summary.paused) {
        this.paused = true
        this.lastErrorCode = summary.errorCode
      } else if (summary.errorCode && !['epoch_changed', 'rate_limited'].includes(summary.errorCode)) {
        this.lastErrorCode = summary.errorCode
      }
      return summary
    } catch {
      this.lastErrorCode = 'flush_error'
      return new FlushSummary({ errorCode: 'flush_error' })
    }
  }

  // 独立删除入口：撤回后仍可使用保留的凭证与安装证明。
  async requestDeletion({ anonymousId = null, credential = null } = {}) {
    const cred = credential ?? (await this.deletionStore.readCredential(this.baseScope))
    const anon = anonymousId ?? (await this.deletionStore.readInstallationId(this.baseScope))
    if (!cred || !anon) return null
    try {
      const res = await this.transport.postJson('/v1/privacy/delete', {
        headers: { 'X-Pulse-Key': this.options.apiKey, 'Content-Type': 'application/json' },
        body: JSON.stringify({ anonymous_id: anon, delete_token: cred }),
        timeoutMs: this.options.requestTimeoutMs ?? 10000,
      })
      if ((res.status === 202 || res.status === 200) && typeof res.json?.receipt === 'string') {
        await this.deletionStore.saveReceipt(this.baseScope, res.json.receipt)
        return res.json.receipt
      }
    } catch {
      /* ignore */
    }
    return null
  }

  async deletionStatus({ receipt = null } = {}) {
    const token = receipt ?? (await this.deletionStore.readReceipt(this.baseScope))
    if (!token) return null
    try {
      const res = await this.transport.get('/v1/privacy/status', {
        headers: { 'X-Pulse-Receipt': token },
        timeoutMs: this.options.requestTimeoutMs ?? 10000,
      })
      if (res.status === 200) return res.json
    } catch {
      /* ignore */
    }
    return null
  }

  async diagnostics() {
    let qd = null
    if (this.queue && this.queueOpened) {
      try {
        qd = await this.queue.diagnostics()
      } catch {
        qd = null
      }
    }
    return {
      consentState: this.consent.state,
      consentEpoch: this.consent.epoch,
      configRevision: this.config?.revision ?? 0,
      configExpired: this.config?.expired ?? false,
      paused: this.paused || Boolean(this.engine?.paused),
      lastErrorCode: this.lastErrorCode,
      queuePending: qd?.pending ?? 0,
      localRejected: { ...this.localRejected },
      queueRejected: { ...(qd?.rejectedByReason ?? {}) },
      storageFallback: qd?.storageFallback ?? this.storageFallback,
      fallbackReason: qd?.fallbackReason ?? this.fallbackReason,
    }
  }

  async dispose() {
    if (this.disposed) return
    this.disposed = true
    await this._deactivate({ clearQueue: false })
    try {
      this.channel?.close?.()
    } catch {
      /* ignore */
    }
    this.channel = null
    if (this.options.queueStore && this.queue) {
      try {
        await this.queue.close()
      } catch {
        /* ignore */
      }
    }
  }
}

export { randomHex }
