// MarketOurs Web 参考适配（E02）：固定路由映射、/admin 与 OAuth/身份回调零采集、
// StrictMode 幂等、虚拟列表按本地内容键曝光去重。该文件不复制业务正文、headers 或响应。
import { Pulse, ScreenNameMapper, ExposureTracker, RouteVisibilityAdapter } from '../../../sdks/javascript/src/index.js'

export function createMarketOursWebPulse(options) {
  return Pulse.initialize({
    endpoint: options.endpoint,
    apiKey: options.apiKey,
    scopeAlias: `marketours/${options.environment}/web`,
    appVersion: options.appVersion ?? '2.0.0',
    appBuild: options.appBuild ?? '200',
    platform: 'web',
    locale: options.locale ?? 'zh_CN',
    catalogProject: 'marketours',
    noticeVersion: options.noticeVersion ?? 'v1',
    allowedEvents: options.allowedEvents ?? [
      'app_first_opened', 'app_opened', 'app_updated', 'app_startup_completed',
      'screen_viewed', 'post_detail_viewed', 'post_exposed', 'post_liked', 'post_unliked',
      'post_create_started', 'post_publish_started', 'post_publish_completed',
      'post_create_cancelled', 'comment_created', 'register_started', 'register_completed',
      'login_started', 'login_completed', 'feed_loaded', 'feed_refreshed', 'feed_load_more',
    ],
    fetchImpl: options.fetchImpl,
    autoTimers: options.autoTimers,
  })
}

// 固定页面与动态路由映射：仅上报固定页面名，不从路径提取内容 ID。
export const marketOursMapper = new ScreenNameMapper({
  overrides: {
    '/': 'home',
    '/hot': 'hot',
    '/login': 'login',
    '/register': 'register',
    '/register/verify': 'register_verify',
    '/post/create': 'post_create',
    '/profile': 'profile',
    '/notifications': 'notifications',
    '/settings': 'settings',
  },
  dynamicRules: [
    { pattern: /^\/post\/(?!create$)[^/]+$/, name: 'post_detail' },
    { pattern: /^\/tag\/[^/]+$/, name: 'tag' },
    { pattern: /^\/teacher\/[^/]+\/reviews$/, name: 'teacher_reviews' },
  ],
  // 管理端、OAuth/身份回调在初始化与路由监听两处都会排除；这里显式重复声明。
  excludedPatterns: [
    /^\/admin(\/|$)/,
    /^\/oauth(\/|$)/,
    /^\/auth\/callback(\/|$)/,
    /^\/login\/callback(\/|$)/,
  ],
})

export function attachMarketOursWebPulse(client, windowRef, documentRef) {
  // new RouteVisibilityAdapter({ client, mapper: marketOursMapper, windowRef, documentRef }).start()
  const adapter = new RouteVisibilityAdapter({ client, mapper: marketOursMapper, windowRef, documentRef })
  adapter.start()
  return adapter
}

// 虚拟列表曝光：同一列表展示按本地内容键去重；手动刷新调用 refresh() 生成新展示；
// 曝光 ID 由本地随机生成并随点击透传；不向服务端上传内容键或列表位置明细。
export function createFeedExposureTracker(onExposed) {
  return new ExposureTracker({ onExposed })
}

// 虚拟列表项可见性回调示例：保持 50% 面积与连续 1000ms 由 ExposureTracker 判定。
export function onFeedItemVisibility(tracker, elementKey, localContentKey, visibleRatio, nowMs) {
  tracker.setVisibility(elementKey, {
    contentKey: localContentKey,
    visibleRatio,
    at: nowMs,
    metadata: { feed_type: 'home' },
  })
}

// 页面卸载前仅尽力 flushBeacon，不把未确认事件当作成功；确认由下次正常 flush 完成。
export function onPageHide(client) {
  void client.flush({ beacon: true })
}
