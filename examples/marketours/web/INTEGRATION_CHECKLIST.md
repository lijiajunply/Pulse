# MarketOurs Web 真实仓库接入清单（E02）

目标仓库：MarketOurs `app/webapp`（React + TypeScript + Vite）。接入前需复核实际分支、提交与依赖锁；本仓库只提供 SDK、参考适配、自动化测试与核销清单，不修改业务仓库。

## 目标文件与动作（来自 design §2.3）

| 目标位置 | 接入动作 | 必须验证 |
|---|---|---|
| `app/webapp/src/App.tsx` | 在应用入口初始化 `Pulse.initialize`，并挂载 `RouteVisibilityAdapter`（`examples/marketours/web/pulse-web-adapter.js`） | `/admin`、OAuth/身份回调在初始化与路由监听两处排除；StrictMode 重挂不重复初始化/页面事件 |
| `pages/{home,hot,post,admin}` | 使用固定页面映射：`/`、`/hot`、`/login`、`/register`、`/post/create`、`/post/:id` → `post_detail`、`/tag/:slug` → `tag`、`/teacher/:id/reviews` → `teacher_reviews` 等；`/admin/**` 排除 | 只上报固定页面名，不上报动态 ID、查询参数、OAuth code；虚拟列表按本地内容键曝光去重 |
| `services/{postService,fileService}.ts` | 业务拦截器/服务层只调用 `client.track`/`client.page`/`ExposureTracker`；不复制请求 headers、响应体、搜索词、正文、图片 URL | 零敏感字段；曝光 ≥50% 面积且连续 1000ms；点击透传随机 `exposure_id`，曝光前快点排除匹配点击率 |
| 设置/说明页 | 同意说明复用现有 i18n；提供撤回与独立删除入口（`optOut`、`requestDeletion`、`deletionStatus`） | 拒绝/撤回后零分析请求、零身份/队列；删除凭证与回执独立保存 |
| 管理端路由 | 不做任何 SDK 初始化/监听（由排除规则兜底 + 入口判断） | `/admin` 初始路由零采集；从管理端切到用户页后仅记录一次前台会话开始 |

## 已在本仓库执行的替代验证

```bash
node --test sdks/javascript/test/*.test.mjs
node packages/schema/scripts/check-fixtures.mjs
```

- `marketours-adapter.test.mjs`：以真实适配文件 + 假 DOM/fetch 覆盖 `/admin` 初始零批次、动态路径只上报固定页面名、原始路径/参数不泄漏、固定页 `register_verify`、曝光计时与内容键去重。
- `sdk.test.mjs`：授权门控、IndexedDB 回退、队列上限/租约、发送状态分类、多 Tab 广播撤回、路由排除、配置收窄采样。

## 仍需外部仓库完成的核销项（阻塞）

- [ ] 在 MarketOurs 目标分支安装并锁定 `@pulse/javascript` 版本，确认真实 Vite 构建与生产 bundle 不泄漏 Key/载荷。
- [ ] 真实浏览器多 Tab/IndexedDB 刷新恢复回归（本机 Chrome 自动化见 `sdks/javascript/tool/check-indexeddb-browser.mjs`）。
- [ ] 页面路由与业务事件逐条核销：文件、触发条件、排除分支、期望次数、证据。
- [ ] 与移动端相同业务定义核对详情浏览/曝光/发布/互动计数口径。
- [ ] 管理端零采集的真实路由回归与灰度放量记录。
