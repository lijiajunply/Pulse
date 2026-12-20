# @pulse/javascript（Pulse v1 浏览器 SDK）

面向 MarketOurs Web 等 React/SPA 站点的浏览器采集 SDK：授权门控、IndexedDB 持久队列、单发送租约、多 Tab 撤回同步、配置收窄采样、SPA 可见路由与曝光计时。

## 能力

- **未授权零请求**：`Pulse.initialize()` 只读取本地授权选择；未同意/拒绝/撤回时不创建队列、不生成匿名 ID 或删除凭证、不读取配置、不发起网络请求。
- **授权与身份**：`optIn()` 生成新授权代次与范围隔离匿名实例；`optOut()` 清空队列/缓存/身份/会话并广播其他标签页同步撤回，删除凭证与回执保存在独立 `deletionStore`，`requestDeletion()` 撤回后仍可主动发起。
- **队列**：IndexedDB 事务队列（`openQueueStore`），2000 条上限、7 天过期、先清过期再淘汰低优先级曝光/性能、最后普通事件；30 秒租约防止多 Tab 重复发送；IndexedDB 不可用或存储被禁用时退回受限内存队列并在诊断中标记 `storageFallback`。
- **可靠发送**：`FlushEngine` 处理 200 逐条回执（accepted/duplicated/rejected）、畸形回执保留重试、400/415/422 停止坏包重放、413 二分拆批、429 遵守 `Retry-After`、401/403 暂停环境、408/5xx/网络指数退避（首轮约 2 秒、上限 15 分钟、抖动）。`sendBeacon` 无逐条回执，只尽力发送不确认且不在 URL 中携带凭据。
- **配置**：按 endpoint + 环境别名 + 授权代次隔离缓存；本地允许列表 ∩ 已发布定义 ∩ 远程启用；拒绝旧 revision 覆盖；TTL 过期暂停新增采集但允许配置检查；固定分桶采样让曝光与匹配点击落入相同桶。
- **会话与路由**：每标签页独立会话（sessionStorage），匿名实例跨标签页共享；30 分钟无前台活动新会话；短暂后台继续；`RouteVisibilityAdapter` 只监听最终可见 SPA 路由，`/admin/**`、OAuth/身份回调零采集，动态路径只映射固定页面名不上传原始路径；同页面/StrictMode 重挂不双计。
- **曝光**：`ExposureTracker` 可见面积 ≥50% 且连续 1000ms 才计曝光，离屏/遮挡/后台重置未完成计时，列表展示按本地内容键去重，手动 `refresh()` 生成新展示，曝光 ID 随机 UUID 供点击透传。

## 快速开始

```js
import { Pulse, RouteVisibilityAdapter, ScreenNameMapper } from '@pulse/javascript'

const pulse = await Pulse.initialize({
  endpoint: 'https://pulse.example.invalid',
  apiKey: '<CLIENT_KEY>',
  scopeAlias: 'marketours/production/web',
  appVersion: '2.0.0',
  appBuild: '200',
  catalogProject: 'marketours',
  allowedEvents: ['app_opened', 'screen_viewed', 'post_detail_viewed', 'post_publish_completed'],
})

// 用户明确同意后
await pulse.optIn()

const mapper = new ScreenNameMapper({ overrides: { '/': 'home', '/login': 'login' } })
const adapter = new RouteVisibilityAdapter({ client: pulse, mapper })
adapter.start('/')
```

## 测试

```bash
node --test sdks/javascript/test/*.test.mjs
node packages/schema/scripts/check-fixtures.mjs
```

## 支持与边界

| 环境 | 状态 |
|---|---|
| 现代浏览器（IndexedDB + BroadcastChannel + fetch） | 代码支持；真实浏览器/多标签页回归与 MarketOurs Web 接入见 E02 |
| 隐私模式/禁用存储 | 退回有界内存队列并标记 `storageFallback`，不阻塞应用 |
| Node 单元测试 | 使用内存存储与注入传输层运行 10 组测试 |
| 非浏览器/旧版环境 | 未验证平台使用空实现/降级，不阻塞业务 |
