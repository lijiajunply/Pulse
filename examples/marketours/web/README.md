# MarketOurs Web 接入清单（E02）

本目录为参考适配片段；`MarketOurs` 仓库正式接入需按实际分支复核后合入。

- **初始化与幂等**：模块加载时调用 `Pulse.initialize`（`scopeAlias` 含项目/环境/web）；StrictMode 重挂返回同一实例，不重复启动发送器。
- **排除路径**：`/admin/**`、OAuth/身份回调（`/oauth/**`、`/auth/callback`、`/login/callback`）在初始化和路由监听两处排除，不产生 SDK 请求、队列或页面事件。
- **SPA 路由**：只监听最终可见路由（`RouteVisibilityAdapter` 包装 `pushState/replaceState/popstate/hashchange` 并等待 `visibilityState=visible`）；动态路径（`/post/:id`、`/tag/:slug`、`/teacher/:id/reviews`）只映射为固定页面名，不上传原始路径、查询参数或内容 ID。
- **事件一致性**：移动端与 Web 使用同一事件定义和属性约束；`post_exposed` 需可见面积 ≥50% 且连续 1000ms，`ExposureTracker` 按本地内容键去重，手动刷新调用 `refresh()`，后台/离屏重置未完成计时。点击透传随机 `exposure_id`，曝光前快点不匹配曝光但仍可报告详情。
- **隐私边界**：业务请求拦截器不得把请求 headers、响应体、搜索词、帖子正文、教师姓名/评分复制给 SDK；SDK 载荷仅包含已声明属性与随机 UUID。
- **多 Tab**：共享匿名实例（localStorage），每标签页独立会话（sessionStorage），撤回通过 BroadcastChannel 同步并停止其他标签页采集；`sendBeacon` 无回执不确认。
- **i18n 与说明**：同意说明、隐私设置与撤回/删除入口复用项目现有 i18n 文案；撤回后删除凭证独立保留，`requestDeletion()` 仍可发起删除。

本地检查：

```bash
node --test sdks/javascript/test/*.test.mjs
node packages/schema/scripts/check-fixtures.mjs
```
