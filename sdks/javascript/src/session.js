import { catalogPageNames } from './config.js'
import { randomUuid } from './random.js'

export const SESSION_IDLE_MS = 30 * 60 * 1000

const DEFAULT_EXCLUDED = [
  /^\/admin(\/|$)/,
  /^\/oauth(\/|$)/,
  /^\/auth\/callback(\/|$)/,
  /^\/login\/callback(\/|$)/,
]

// 固定页面映射：未知路由与排除路径跳过，禁止上传动态路径或 OAuth 参数。
export class ScreenNameMapper {
  constructor({ overrides = {}, dynamicRules = [], excludedPatterns = DEFAULT_EXCLUDED, knownPages = catalogPageNames } = {}) {
    this.overrides = { ...overrides }
    this.dynamicRules = dynamicRules
    this.excludedPatterns = excludedPatterns
    this.knownPages = knownPages
  }

  isExcluded(rawPath) {
    const path = String(rawPath ?? '').split('?')[0].split('#')[0]
    return this.excludedPatterns.some((re) => re.test(path))
  }

  mapRoute(rawPath) {
    if (typeof rawPath !== 'string') return null
    let path = rawPath.trim()
    if (!path) return null
    if (/^https?:\/\//i.test(path)) {
      try {
        path = new URL(path).pathname
      } catch {
        return null
      }
    }
    path = path.split('?')[0].split('#')[0]
    if (!path.startsWith('/')) path = `/${path}`
    if (this.isExcluded(path)) return null
    if (Object.prototype.hasOwnProperty.call(this.overrides, path)) return this.overrides[path]
    for (const rule of this.dynamicRules) {
      if (rule.pattern.test(path) && this.knownPages.has(rule.name)) return rule.name
    }
    const cleaned = path.replace(/^\/+|\/+$/g, '')
    if (!cleaned || cleaned.includes('/')) return null
    if (cleaned === 'admin') return null
    return this.knownPages.has(cleaned) ? cleaned : null
  }
}

export class BrowserSession {
  constructor({ sharedStore, tabStore, scopeKey, now = () => new Date(), idGenerator = randomUuid } = {}) {
    this.sharedStore = sharedStore
    this.tabStore = tabStore
    this.scopeKey = scopeKey
    this.now = now
    this.idGenerator = idGenerator
    this.state = {
      sessionId: null,
      lastActivityAt: null,
      sequence: 0,
      lastScreen: null,
      entrySource: null,
      firstOpenedSent: false,
      anonymousId: null,
    }
  }

  _sharedKey() {
    return `pulse_instance_v1:${this.scopeKey}`
  }
  _tabKey() {
    return `pulse_tab_session_v1:${this.scopeKey}`
  }

  async load() {
    const sharedRaw = await this.sharedStore.read(this._sharedKey())
    const tabRaw = await this.tabStore.read(this._tabKey())
    if (sharedRaw) {
      this.state.firstOpenedSent = sharedRaw.firstOpenedSent === true
      this.state.anonymousId = sharedRaw.anonymousId ?? null
    }
    if (tabRaw) {
      Object.assign(this.state, {
        sessionId: tabRaw.sessionId ?? null,
        lastActivityAt: tabRaw.lastActivityAt ?? null,
        sequence: Number.isInteger(tabRaw.sequence) ? tabRaw.sequence : 0,
        lastScreen: tabRaw.lastScreen ?? null,
        entrySource: tabRaw.entrySource ?? null,
        firstOpenedSent: sharedRaw?.firstOpenedSent === true || tabRaw.firstOpenedSent === true,
        anonymousId: sharedRaw?.anonymousId ?? tabRaw.anonymousId ?? null,
      })
    }
  }

  async save() {
    await this.sharedStore.write(this._sharedKey(), {
      firstOpenedSent: this.state.firstOpenedSent,
      anonymousId: this.state.anonymousId,
    })
    await this.tabStore.write(this._tabKey(), {
      sessionId: this.state.sessionId,
      lastActivityAt: this.state.lastActivityAt,
      sequence: this.state.sequence,
      lastScreen: this.state.lastScreen,
      entrySource: this.state.entrySource,
      firstOpenedSent: this.state.firstOpenedSent,
    })
  }

  async ensureAnonymousId() {
    if (!this.state.anonymousId) {
      this.state.anonymousId = this.idGenerator()
      await this.save()
    }
    return this.state.anonymousId
  }

  get anonymousId() {
    return this.state.anonymousId
  }

  _isExpired(t) {
    if (!this.state.sessionId || !this.state.lastActivityAt) return true
    return t.getTime() - new Date(this.state.lastActivityAt).getTime() >= SESSION_IDLE_MS
  }

  async _resetSessionOnly(t, entrySource) {
    this.state.sessionId = this.idGenerator()
    this.state.sequence = 0
    this.state.lastScreen = null
    this.state.entrySource = entrySource ?? null
    this.state.lastActivityAt = t.toISOString()
  }

  // 前台生命周期：返回是否需要发送 app_first_opened / app_opened 与对应序号。
  async foreground({ entrySource = 'normal', at = this.now(), emitOpened = true } = {}) {
    const t = new Date(at)
    if (this._isExpired(t)) {
      const emitFirst = !this.state.firstOpenedSent
      await this._resetSessionOnly(t, entrySource)
      if (emitFirst) this.state.firstOpenedSent = true
      const launchType = emitFirst ? 'cold' : 'resume'
      const seq = this.state.sequence++
      await this.save()
      return {
        isNewSession: true,
        sessionId: this.state.sessionId,
        sequence: seq,
        emitFirstOpened: emitFirst,
        emitOpened,
        launchType,
      }
    }
    this.state.lastActivityAt = t.toISOString()
    const seq = this.state.sequence++
    await this.save()
    return {
      isNewSession: false,
      sessionId: this.state.sessionId,
      sequence: seq,
      emitFirstOpened: false,
      emitOpened: false,
      launchType: 'resume',
    }
  }

  // 后台不结束会话；下一次前台活动超过 30 分钟才建新会话。
  async background({ at = this.now() } = {}) {
    if (!this.state.lastActivityAt) this.state.lastActivityAt = new Date(at).toISOString()
    await this.save()
  }

  // 无会话时静默建立会话（不产生 app_opened）；用于事件归属与页面。
  async touch({ at = this.now() } = {}) {
    const t = new Date(at)
    if (this._isExpired(t)) {
      await this._resetSessionOnly(t, 'normal')
      await this.save()
      return true
    }
    this.state.lastActivityAt = t.toISOString()
    await this.save()
    return false
  }

  nextSequence() {
    return this.state.sequence++
  }

  // 仅当顶层可见页面实际变化时返回事件数据；同页面（StrictMode 重挂/返回）不双计。
  async screenVisible(rawPath, { mapper, entrySource = 'normal', at = this.now() } = {}) {
    const screen = mapper ? mapper.mapRoute(rawPath) : rawPath
    if (!screen) return null
    const t = new Date(at)
    await this.touch({ at: t })
    if (this.state.lastScreen === screen) return null
    const previous = this.state.lastScreen
    this.state.lastScreen = screen
    const seq = this.nextSequence()
    await this.save()
    return {
      sessionId: this.state.sessionId,
      sequence: seq,
      event: 'screen_viewed',
      properties: {
        screen_name: screen,
        entry_source: entrySource,
        ...(previous ? { previous_screen: previous } : {}),
      },
    }
  }

  async rotateIdentity() {
    this.state.anonymousId = this.idGenerator()
    this.state.sessionId = null
    this.state.lastActivityAt = null
    this.state.sequence = 0
    this.state.lastScreen = null
    this.state.firstOpenedSent = false
    await this.save()
    return this.state.anonymousId
  }

  async clear({ keepFirstOpened = false } = {}) {
    const first = keepFirstOpened ? this.state.firstOpenedSent : false
    this.state = {
      sessionId: null,
      lastActivityAt: null,
      sequence: 0,
      lastScreen: null,
      entrySource: null,
      firstOpenedSent: first,
      anonymousId: null,
    }
    await this.sharedStore.remove(this._sharedKey())
    await this.tabStore.remove(this._tabKey())
  }
}

// 监听浏览器可见性/路由；只处理最终可见路由，隐藏期间不计停留。
export class RouteVisibilityAdapter {
  constructor({ client, mapper = new ScreenNameMapper(), windowRef = globalThis.window, documentRef = globalThis.document } = {}) {
    this.client = client
    this.mapper = mapper
    this.windowRef = windowRef
    this.documentRef = documentRef
    this.started = false
    this.currentPath = null
    this._onVisibility = null
    this._onLocation = null
    this._origPush = null
    this._origReplace = null
  }

  start(initialPath) {
    if (this.started) return
    this.started = true
    const win = this.windowRef
    const doc = this.documentRef
    this._onLocation = () => {
      const path = win?.location?.pathname ?? '/'
      void this.handleLocation(path)
    }
    this._onVisibility = () => {
      if (!doc) return
      if (doc.visibilityState === 'hidden') {
        void this.client.onBackground()
      } else if (doc.visibilityState === 'visible') {
        const path = win?.location?.pathname ?? this.currentPath ?? '/'
        if (this.mapper.isExcluded(path)) return
        void this.client.onForeground({ entrySource: 'normal' })
        if (this.currentPath) void this.client.page(this.currentPath, { mapper: this.mapper })
      }
    }
    if (win?.history) {
      this._origPush = win.history.pushState?.bind(win.history)
      this._origReplace = win.history.replaceState?.bind(win.history)
      const wrap = (orig) => (...args) => {
        const result = orig?.(...args)
        queueMicrotask(() => this._onLocation?.())
        return result
      }
      if (this._origPush) win.history.pushState = wrap(this._origPush)
      if (this._origReplace) win.history.replaceState = wrap(this._origReplace)
      win.addEventListener?.('popstate', this._onLocation)
      win.addEventListener?.('hashchange', this._onLocation)
    }
    doc?.addEventListener?.('visibilitychange', this._onVisibility)
    const initial = initialPath ?? win?.location?.pathname ?? '/'
    this.currentPath = this.mapper.isExcluded(initial) ? null : initial
    if (doc?.visibilityState !== 'hidden' && this.currentPath !== null) {
      void this.client.onForeground({ entrySource: 'normal' })
      void this.handleLocation(initial)
    }
  }

  async handleLocation(path) {
    if (!this.started) return
    if (this.mapper.isExcluded(path)) {
      this.currentPath = null
      return
    }
    const wasExcluded = this.currentPath === null
    this.currentPath = path
    if (this.documentRef?.visibilityState === 'hidden') return
    if (wasExcluded) await this.client.onForeground({ entrySource: 'normal' })
    await this.client.page(path, { mapper: this.mapper })
  }

  stop() {
    if (!this.started) return
    this.started = false
    const win = this.windowRef
    const doc = this.documentRef
    doc?.removeEventListener?.('visibilitychange', this._onVisibility)
    win?.removeEventListener?.('popstate', this._onLocation)
    win?.removeEventListener?.('hashchange', this._onLocation)
    if (this._origPush) win.history.pushState = this._origPush
    if (this._origReplace) win.history.replaceState = this._origReplace
  }
}
