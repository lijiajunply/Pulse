# Pulse v1 契约夹具

`v1/manifest.json` 记录固定时间基准 `now`、项目模板、来源、停用/删除主体状态以及预期逐条回执。
夹具全部使用合成 UUID 与合成值，禁止放入真实用户内容。

## 用例

| 文件 | 预期 |
|---|---|
| `valid_batch.json` | 合法批次，1 accepted（spec §3.2 示例） |
| `mixed_batch.json` | 合法与 5 种拒绝混合，逐条回执按输入位置 |
| `duplicate_in_batch.json` | 同批重复 ID，accepted 1 / duplicated 1 |
| `id_conflict.json` | 同 ID 内容变化，accepted 1 / rejected `id_conflict` |
| `time_bounds.json` | 过去 >7 天与未来 >5 分钟 `invalid_time`，窗口内 accepted |
| `unknown_fields_envelope.json` | 顶层未知 `project_id` 被 422 `forbidden_field` 拒绝 |
| `sensitive_fields.json` | 属性含 `password`，`forbidden_field` 不落库 |
| `event_too_large.json` | 单事件超过 8 KiB，`event_too_large` |
| `boundary_size_ok.json` | 单事件恰好 8192 字节，accepted |
| `disabled_event.json` | 停用定义，`disabled` |
| `deleted_subject.json` | 已请求删除主体，`deleted_subject` |
| `unsupported_version.json` | 事件版本不支持，`unsupported_version` |
| `missing_failure_reason.json` | 失败终态缺少 `failure_reason` |
| `server_event.json` | 服务端可信事件 `post_created` accepted |
| `client_server_event.json` | 客户端 Key 伪造服务端事件，`invalid_source` |

## 跨语言校验

- Go：`cd apps/server && go test ./internal/registry`
- JS/TS 校验器：`node packages/schema/scripts/check-fixtures.mjs`
- Dart 校验器：`dart run sdks/flutter/tool/check_fixtures.dart`
- 生成物漂移：`node packages/codegen/generate.mjs --check`

三端共用同一 `manifest.json` 与 `packages/schema/catalog.json`，结果必须一致。
