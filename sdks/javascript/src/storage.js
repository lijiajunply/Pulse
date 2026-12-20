// 存储抽象：浏览器 localStorage/sessionStorage 不可用时退回有界内存实现。
export class MemoryKvStore {
  constructor() {
    this.map = new Map()
  }
  getItem(key) {
    return this.map.has(key) ? this.map.get(key) : null
  }
  setItem(key, value) {
    this.map.set(key, String(value))
  }
  removeItem(key) {
    this.map.delete(key)
  }
  clear() {
    this.map.clear()
  }
}

export function createWebStorage(kind, fallback = new MemoryKvStore()) {
  try {
    if (typeof window === 'undefined') return fallback
    const storage = kind === 'session' ? window.sessionStorage : window.localStorage
    const probe = '__pulse_probe__'
    storage.setItem(probe, '1')
    storage.removeItem(probe)
    return storage
  } catch {
    return fallback
  }
}

export class BrowserConsentStore {
  constructor(storage) {
    this.storage = storage
    this.key = 'pulse_consent_v1'
  }
  async read() {
    try {
      const raw = this.storage.getItem(this.key)
      if (!raw) return null
      const parsed = JSON.parse(raw)
      if (typeof parsed.granted !== 'boolean') return null
      return {
        granted: parsed.granted,
        noticeVersion: parsed.notice_version ?? '',
        decidedAt: parsed.decided_at ?? new Date().toISOString(),
        epoch: Number.isInteger(parsed.epoch) ? parsed.epoch : 0,
      }
    } catch {
      return null
    }
  }
  async write(choice) {
    this.storage.setItem(
      this.key,
      JSON.stringify({
        granted: choice.granted,
        notice_version: choice.noticeVersion,
        decided_at: choice.decidedAt,
        epoch: choice.epoch,
      }),
    )
  }
  async clear() {
    this.storage.removeItem(this.key)
  }
}

export class BrowserDeletionStore {
  constructor(storage, prefix = 'pulse_deletion_v1') {
    this.storage = storage
    this.prefix = prefix
  }
  _get(kind, scope) {
    return this.storage.getItem(`${this.prefix}:${kind}:${scope}`)
  }
  _set(kind, scope, value) {
    this.storage.setItem(`${this.prefix}:${kind}:${scope}`, value)
  }
  async readCredential(scope) {
    return this._get('credential', scope)
  }
  async saveCredential(scope, credential) {
    this._set('credential', scope, credential)
  }
  async readReceipt(scope) {
    return this._get('receipt', scope)
  }
  async saveReceipt(scope, receipt) {
    this._set('receipt', scope, receipt)
  }
  async readInstallationId(scope) {
    return this._get('installation', scope)
  }
  async saveInstallationId(scope, anonymousId) {
    this._set('installation', scope, anonymousId)
  }
  async clearAnonymousId(scope) {
    this.storage.removeItem(`${this.prefix}:installation:${scope}`)
  }
}

export class InMemoryDeletionStore {
  constructor() {
    this.credentials = new Map()
    this.receipts = new Map()
    this.installations = new Map()
  }
  async readCredential(scope) {
    return this.credentials.get(scope) ?? null
  }
  async saveCredential(scope, credential) {
    this.credentials.set(scope, credential)
  }
  async readReceipt(scope) {
    return this.receipts.get(scope) ?? null
  }
  async saveReceipt(scope, receipt) {
    this.receipts.set(scope, receipt)
  }
  async readInstallationId(scope) {
    return this.installations.get(scope) ?? null
  }
  async saveInstallationId(scope, anonymousId) {
    this.installations.set(scope, anonymousId)
  }
  async clearAnonymousId(scope) {
    this.installations.delete(scope)
  }
}

export class InMemoryConsentStore {
  constructor() {
    this.choice = null
  }
  async read() {
    return this.choice
  }
  async write(choice) {
    this.choice = choice
  }
  async clear() {
    this.choice = null
  }
}

export class InMemoryConfigCache {
  constructor() {
    this.map = new Map()
  }
  async read(scopeKey) {
    const raw = this.map.get(scopeKey)
    return raw ? JSON.parse(raw) : null
  }
  async write(scopeKey, value) {
    this.map.set(scopeKey, JSON.stringify(value))
  }
  async remove(scopeKey) {
    this.map.delete(scopeKey)
  }
}

export class BrowserConfigCache {
  constructor(storage) {
    this.storage = storage
  }
  async read(scopeKey) {
    try {
      const raw = this.storage.getItem(`pulse_config_v1:${scopeKey}`)
      return raw ? JSON.parse(raw) : null
    } catch {
      return null
    }
  }
  async write(scopeKey, value) {
    try {
      this.storage.setItem(`pulse_config_v1:${scopeKey}`, JSON.stringify(value))
    } catch {
      // 配额或隐私模式禁用时忽略缓存写入，运行期仍保持内存配置。
    }
  }
  async remove(scopeKey) {
    try {
      this.storage.removeItem(`pulse_config_v1:${scopeKey}`)
    } catch {
      /* ignore */
    }
  }
}

export class MemorySessionStore {
  constructor() {
    this.map = new Map()
  }
  async read(scopeKey) {
    const raw = this.map.get(scopeKey)
    return raw ? JSON.parse(raw) : null
  }
  async write(scopeKey, value) {
    this.map.set(scopeKey, JSON.stringify(value))
  }
  async remove(scopeKey) {
    this.map.delete(scopeKey)
  }
}
