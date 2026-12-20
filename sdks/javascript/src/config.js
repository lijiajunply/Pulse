import { catalog } from '../../../packages/schema/src/validator.mjs'

export class ConfigSnapshot {
  constructor(init = {}) {
    this.revision = Number.isInteger(init.revision) ? init.revision : 0
    this.enabled = init.enabled === true
    this.ttlSeconds = Number.isInteger(init.ttl_seconds) ? init.ttl_seconds : 21600
    this.flushIntervalSeconds = Number.isInteger(init.flush_interval_seconds) ? init.flush_interval_seconds : 30
    this.batchSize = Number.isInteger(init.batch_size) ? init.batch_size : 20
    this.events = {}
    if (init.events && typeof init.events === 'object') {
      for (const [name, cfg] of Object.entries(init.events)) {
        this.events[name] = {
          enabled: cfg?.enabled === true,
          sampleRate: typeof cfg?.sample_rate === 'number' ? cfg.sample_rate : 0,
        }
      }
    }
  }

  static builtinMinimal() {
    return new ConfigSnapshot({
      revision: 0,
      enabled: true,
      ttl_seconds: 21600,
      flush_interval_seconds: 30,
      batch_size: 20,
      events: {
        app_first_opened: { enabled: true, sample_rate: 1 },
        app_opened: { enabled: true, sample_rate: 1 },
        app_updated: { enabled: true, sample_rate: 1 },
        app_startup_completed: { enabled: true, sample_rate: 1 },
        screen_viewed: { enabled: true, sample_rate: 1 },
      },
    })
  }

  toJSON() {
    return {
      revision: this.revision,
      enabled: this.enabled,
      ttl_seconds: this.ttlSeconds,
      flush_interval_seconds: this.flushIntervalSeconds,
      batch_size: this.batchSize,
      events: Object.fromEntries(
        Object.entries(this.events).map(([name, cfg]) => [
          name,
          { enabled: cfg.enabled, sample_rate: cfg.sampleRate },
        ]),
      ),
    }
  }
}

// 固定分桶采样：与事件名无关，曝光与匹配点击落入相同桶。
export class StableSampler {
  static bucket(scopeKey, anonymousId, samplingVersion = 1) {
    const input = `${scopeKey}|${samplingVersion}|${anonymousId}`
    let hash = 0x811c9dc5
    for (let i = 0; i < input.length; i++) {
      hash ^= input.charCodeAt(i)
      hash = Math.imul(hash, 0x01000193) >>> 0
    }
    return hash % 10000
  }

  static sampled({ scopeKey, anonymousId, rate, samplingVersion = 1 }) {
    if (rate >= 1) return true
    if (rate <= 0) return false
    return StableSampler.bucket(scopeKey, anonymousId, samplingVersion) < Math.round(rate * 10000)
  }
}

export const publishedEventNames = (() => {
  const names = new Set()
  for (const name of Object.keys(catalog.shared_events ?? {})) names.add(name)
  for (const project of Object.values(catalog.projects ?? {})) {
    for (const name of Object.keys(project.events ?? {})) names.add(name)
  }
  return names
})()

export const catalogPageNames = new Set(catalog.enums?.page_name ?? [])

export function sanitizeLocalAllowlist(allowed) {
  return new Set([...allowed].filter((name) => publishedEventNames.has(name)))
}

export const DEFAULT_LOCAL_ALLOWLIST = [
  'app_first_opened',
  'app_opened',
  'app_updated',
  'app_startup_completed',
  'screen_viewed',
]

export class ConfigManager {
  constructor({
    scopeKey,
    consentEpoch,
    localAllowedEvents,
    publishedEvents = publishedEventNames,
    cache,
    now = () => new Date(),
  }) {
    this.scopeKey = scopeKey
    this.consentEpoch = consentEpoch
    this.localAllowedEvents = new Set(localAllowedEvents)
    this.publishedEvents = new Set(publishedEvents)
    this.cache = cache
    this.now = now
    this.snapshot = null
    this.fetchedAt = null
    this.expiresAt = null
    this.etag = null
    this.paused = false
  }

  get revision() {
    return this.snapshot?.revision ?? 0
  }
  get flushIntervalSeconds() {
    return this.snapshot?.flushIntervalSeconds ?? 30
  }
  get batchSize() {
    return this.snapshot?.batchSize ?? 20
  }
  get expired() {
    if (!this.snapshot || !this.expiresAt) return false
    return this.now().getTime() >= this.expiresAt.getTime()
  }
  get hasValidConfig() {
    return Boolean(this.snapshot && this.expiresAt && this.now().getTime() < this.expiresAt.getTime())
  }

  async loadCached() {
    const raw = await this.cache.read(this.scopeKey)
    if (!raw) return
    const snap = new ConfigSnapshot(raw)
    const expiresAt = raw.expires_at ? new Date(raw.expires_at) : this.now()
    if (!this.snapshot || snap.revision >= this.snapshot.revision) {
      this.snapshot = snap
      this.etag = raw.etag ?? null
      this.expiresAt = expiresAt
      this.fetchedAt = raw.fetched_at ? new Date(raw.fetched_at) : null
    }
  }

  async applyRemote({ etag = null, snapshotJson, fetchedAt = this.now() }) {
    const remote = new ConfigSnapshot(snapshotJson)
    if (this.snapshot && remote.revision < this.snapshot.revision) {
      // 拒绝旧 revision 覆盖新配置。
      return false
    }
    this.snapshot = remote
    this.etag = etag
    this.fetchedAt = new Date(fetchedAt)
    this.expiresAt = new Date(this.fetchedAt.getTime() + remote.ttlSeconds * 1000)
    await this.cache.write(this.scopeKey, {
      ...remote.toJSON(),
      etag,
      fetched_at: this.fetchedAt.toISOString(),
      expires_at: this.expiresAt.toISOString(),
    })
    return true
  }

  async touch(fetchedAt = this.now()) {
    if (!this.snapshot) return
    this.fetchedAt = new Date(fetchedAt)
    this.expiresAt = new Date(this.fetchedAt.getTime() + this.snapshot.ttlSeconds * 1000)
    await this.cache.write(this.scopeKey, {
      ...this.snapshot.toJSON(),
      etag: this.etag,
      fetched_at: this.fetchedAt.toISOString(),
      expires_at: this.expiresAt.toISOString(),
    })
  }

  canCollectNew() {
    if (!this.snapshot) return true
    if (!this.snapshot.enabled) return false
    if (this.expired) return false
    return !this.paused
  }

  check(eventName, { anonymousId }) {
    if (!this.canCollectNew()) {
      return { allowed: false, reason: this.expired ? 'config_expired' : 'disabled', version: this.revision }
    }
    if (!this.localAllowedEvents.has(eventName)) {
      return { allowed: false, reason: 'not_allowed_locally', version: this.revision }
    }
    if (!this.publishedEvents.has(eventName)) {
      return { allowed: false, reason: 'not_published', version: this.revision }
    }
    const snapshot = this.snapshot ?? ConfigSnapshot.builtinMinimal()
    const remote = snapshot.events[eventName]
    if (!remote || !remote.enabled) {
      return { allowed: false, reason: 'disabled_remote', version: snapshot.revision }
    }
    if (!StableSampler.sampled({ scopeKey: this.scopeKey, anonymousId, rate: remote.sampleRate })) {
      return { allowed: false, reason: 'sampled_out', version: snapshot.revision }
    }
    return { allowed: true, reason: null, version: snapshot.revision }
  }

  nextRefreshDelayMs(random = Math.random) {
    const jitter = 0.9 + random() * 0.2
    return Math.round((this.snapshot?.ttlSeconds ?? 21600) * 1000 * jitter)
  }

  async clearForOptOut() {
    this.snapshot = null
    this.etag = null
    this.expiresAt = null
    await this.cache.remove(this.scopeKey)
  }
}
