# Pulse 验收证据索引

所有证据均为本地合成数据运行结果，不含真实用户载荷、生产凭据或业务内容。

| 证据 | 覆盖 | 生成命令 |
|---|---|---|
| `A01-native-go-build.log` | A01 工程可复现性、干净输入构建 | 干净临时目录执行 Go/pnpm 构建与检查 |
| `P0-verification.log` | T01–T26 当前可执行部分、三端夹具一致性、迁移、集成测试、SDK 测试、Dashboard 构建 | 见 `docs/pulse-analytics/test.md` §1.1 |
| `P1-verification.log` | E/F 阶段后端、浏览器 SDK、Flutter SDK 与 Dashboard 分析页面 | 见 `docs/pulse-analytics/test.md` §1.1 |
| `G-verification.log` | G01–G04 路径/分群/拖拽看板/告警容量/恢复演练与完整回归 | 见 `docs/pulse-analytics/test.md` §1.1 |
| `E02-E04-adapters.log` | E02 参考适配端到端测试、E04 C# SQLite outbox、真实 Chrome IndexedDB 回归 | 见日志内命令 |
| `G05-capacity-local.log` | 本机单实例合成容量基线（3000 事件，吞吐/延迟/存储/WAL/连接池） | `PULSE_API_URL=... node tools/capacity-probe.mjs` |
| `G05-final-verification.log` | 迁移 up/down/up、三端夹具、Go 单元/集成、JS/Flutter/浏览器 IndexedDB、C# outbox、G04 演练、Dashboard 全量回归 | 日志内逐项命令 |

当前未执行/需外部提供的事项（D05–D07 真实应用与真机、E02/E04 真实业务仓库接入、A04 生产决策与真实应用基线、生产容量压测/通知渠道、生产备份存储与正式恢复演练、G05 最终签认）已列在 `docs/pulse-analytics/decisions.md` §4 与 `acceptance-matrix.md`，不得以本索引证据视为全部通过。
