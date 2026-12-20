import test from 'node:test'
import assert from 'node:assert/strict'
import { Pulse } from '../src/index.js'
import {
  attachMarketOursWebPulse,
  createMarketOursWebPulse,
  createFeedExposureTracker,
  onFeedItemVisibility,
} from '../../../examples/marketours/web/pulse-web-adapter.js'

function browserResponse(status, json, headers = {}) {
  return {
    status,
    headers: {
      forEach(callback) {
        for (const [key, value] of Object.entries(headers)) callback(value, key)
      },
    },
    text: async () => JSON.stringify(json),
  }
}

test('MarketOurs Web 参考适配端到端：/admin 初始零采集、动态路径只上报固定页面名、不泄漏原始路径', async () => {
  const batches = []
  const remoteConfig = {
    revision: 2,
    enabled: true,
    ttl_seconds: 21600,
    flush_interval_seconds: 30,
    batch_size: 20,
    events: {
      app_first_opened: { enabled: true, sample_rate: 1 },
      app_opened: { enabled: true, sample_rate: 1 },
      screen_viewed: { enabled: true, sample_rate: 1 },
      post_detail_viewed: { enabled: true, sample_rate: 1 },
    },
  }
  const fetchImpl = async (url, init = {}) => {
    const path = new URL(url).pathname
    if (path.endsWith('/v1/config')) return browserResponse(200, remoteConfig, { etag: '"r2"' })
    if (path.endsWith('/v1/privacy/enroll')) return browserResponse(201, { data: {} })
    if (path.endsWith('/v1/batch')) {
      const body = JSON.parse(init.body)
      batches.push(body)
      return browserResponse(200, {
        batch_id: body.batch_id,
        results: body.events.map((_, index) => ({ index, status: 'accepted' })),
      })
    }
    return browserResponse(404, {})
  }
  const endpoint = `https://pulse.invalid/${crypto.randomUUID()}`
  const client = await createMarketOursWebPulse({
    endpoint,
    apiKey: 'pk_client_marketours.secret',
    environment: 'production',
    appVersion: '2.0.0',
    appBuild: '200',
    fetchImpl,
    autoTimers: false,
  })
  let adapter
  try {
    await client.initialize()
    await client.optIn()
    await new Promise((r) => setTimeout(r, 10))
  
    const listeners = {}
    const fakeWindow = {
      location: { pathname: '/admin/dashboard' },
      history: { pushState() {}, replaceState() {} },
      addEventListener(name, fn) {
        listeners[name] = fn
      },
      removeEventListener() {},
    }
    const fakeDoc = {
      visibilityState: 'visible',
      addEventListener(name, fn) {
        listeners[name] = fn
      },
      removeEventListener() {},
    }
    adapter = attachMarketOursWebPulse(client, fakeWindow, fakeDoc)
    await new Promise((r) => setTimeout(r, 10))
    await client.flush()
    assert.equal(batches.length, 0, '/admin 初始路径不应产生任何采集批次')
  
    // 从管理端切到帖子详情动态路径：只映射固定 session/page 名称，不上传原始路径或动态 ID
    await adapter.handleLocation('/post/abc123?token=secret-value')
    await client.flush()
    assert.equal(batches.length, 1)
    const serialized = JSON.stringify(batches[0])
    assert.ok(!serialized.includes('abc123'))
    assert.ok(!serialized.includes('secret-value'))
    assert.ok(!serialized.includes('/admin'))
    const events = batches[0].events
    const screen = events.find((e) => e.event === 'screen_viewed')
    assert.ok(screen)
    assert.equal(screen.properties.screen_name, 'post_detail')
    assert.equal(screen.type, 'page')
    const names = events.map((e) => e.event)
    assert.ok(names.includes('app_first_opened'))
    assert.ok(names.includes('app_opened'))
  
    // 再次路由到 OAuth 回调与管理端：零新增批次
    const countBefore = batches.length
    await adapter.handleLocation('/oauth/callback?code=oauth-secret')
    await adapter.handleLocation('/admin/users')
    await client.flush()
    assert.equal(batches.length, countBefore)
  
    // 固定页面 register_verify 允许上报固定名称
    await adapter.handleLocation('/register/verify?phone=private')
    await client.flush()
    const all = JSON.stringify(batches)
    assert.ok(all.includes('register_verify'))
    assert.ok(!all.includes('private'))
    assert.ok(!all.includes('oauth-secret'))
  
    // 曝光辅助：1000ms + 内容键去重 + 刷新；仅随机 exposure ID 对外
    const exposed = []
    const tracker = createFeedExposureTracker((entry) => exposed.push(entry))
    onFeedItemVisibility(tracker, 'elem-1', 'local-content-key', 0.8, 0)
    onFeedItemVisibility(tracker, 'elem-1', 'local-content-key', 0.8, 1000)
    assert.equal(exposed.length, 1)
    assert.ok(exposed[0].exposureId)
    assert.equal(JSON.stringify(exposed[0]).includes('local-content-key'), true) // 仅本地回调，SDK 不外传内容键
  } finally {
    adapter?.stop()
    await client.dispose().catch(() => {})
    await Pulse.resetForTests().catch(() => {})
  }
})
