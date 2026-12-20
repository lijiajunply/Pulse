# pulse_flutter（Pulse v1 SDK）

独立 Flutter/Dart 采集 SDK：授权状态机、SQLite 队列、可靠发送、配置收窄、会话/页面语义、独立删除入口。

## 特性（S02–S05、S13、S15）

- `Pulse.initialize(PulseOptions(...))` 幂等初始化，同一 `endpoint + scopeAlias` 只有一个发送器。
- **未同意/拒绝/撤回**：不建立队列库、不生成匿名 ID/删除凭证、不读取配置、不发起任何网络请求。
- **同意后**：按 `endpoint + 项目/环境别名 + 授权代次` 隔离身份与队列；生成随机删除凭证并异步登记（离线可重试）。
- **撤回**：取消定时器、清空队列/配置/分析身份/会话；删除凭证与回执保留在独立 `DeletionCredentialStore`，支持撤回后主动删除。
- **队列**：SQLite 持久化（`SqliteQueueStore`），单事务租约 30 秒，2000 条上限，7 天过期，先淘汰低优先级曝光/性能再普通事件，记录丢弃与拒绝诊断计数。
- **发送**：200 逐条处理；未知回执保留重试；5xx/408/网络指数退避（首轮约 2 秒、上限 15 分钟、抖动）；400/415/422 停止坏包重放；413 拆批、单条超限丢弃；429 遵守 `Retry-After`；401/403 暂停环境不丢事件。
- **配置**：6 小时 TTL + 抖动刷新；缓存按 scope/epoch 隔离；只取本地允许 ∩ 已发布定义 ∩ 远程启用的交集；拒绝旧 revision 覆盖；过期暂停新增采集但允许配置检查；固定分桶采样（曝光与匹配点击同桶）。
- **会话/页面**：30 分钟无前台活动新会话；短暂后台继续；首开一次、每会话 `app_opened`；固定页面映射，未知路由跳过，同页面不双计。
- **删除**：`requestDeletion()` 使用独立保存的安装证明与凭证；`deletionStatus()` 只读阶段与完成时间。
- 所有公开写方法不向业务抛出异常；`track/page` 只做本地校验与入队，不等待网络。

## 快速开始

见 `examples/lumaris/flutter_snippet.dart` 与 `examples/marketours/flutter_snippet.dart`。最小代码：

```dart
final pulse = await Pulse.initialize(PulseOptions(
  endpoint: 'https://pulse.example.invalid',
  apiKey: '<CLIENT_KEY>',
  scopeAlias: 'app/production/ios',
  appVersion: '1.0.0',
  appBuild: '1',
  allowedEvents: const {'app_opened','screen_viewed','app_startup_completed'},
));
await pulse.optIn();
await pulse.onForeground();
await pulse.track('app_startup_completed', properties: {'duration_ms': 420});
await pulse.flush();
```

## 支持矩阵

| 平台 | 状态 | 说明 |
|---|---|---|
| iOS / Android Flutter | 代码支持，待业务仓库接入验证 | SQLite 通过 `sqflite`；真机/离线重启由 D05/D06 复核 |
| macOS Flutter | 代码支持，待光序单列验收 | 同上 |
| Web / 其他平台 | 空实现边界待接入 | 浏览器使用 P1 `sdks/javascript`；未验证平台不得阻塞业务 |

## 诊断与迁移

- `await pulse.diagnostics()` 返回同意状态、代次、配置 revision/过期、暂停标记、队列长度与本地/队列拒绝原因计数，不含载荷与凭据。
- SQLite schema 版本 `1`，`onUpgrade` 预留增量迁移钩子；升级不得清空未确认事件或重置同意状态。
- 发布物需固定版本、变更说明与生成目录摘要（`lib/src/catalog.g.dart` 由 `packages/codegen` 生成，CI 校验漂移）。
