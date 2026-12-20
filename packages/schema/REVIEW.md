# Pulse v1 契约评审记录（A02）

状态：已固化 v1 初始目录（`catalog_version: 1.0.0`，摘要见 `catalog.sha256`）。
本记录列出指标分母、枚举假设与隐私字段清单，作为实施与验收依据。

## 1. 已登记 SDK 与来源

| SDK 名 | 用途 | 允许来源 |
|---|---|---|
| `pulse_flutter` | 光序 / MarketOurs Flutter | client |
| `pulse_web` | MarketOurs Web 浏览器 | client |
| `pulse_http` | 业务后端可信事实适配器 | server |

- 客户端事件必须携带 `anonymous_id`、`session_id`、`sequence` 与 `device`、`config_version`。
- 服务端事件必须使用服务端 Key，携带 `subject_ref`，省略 `anonymous_id`、`session_id`、`sequence`、`device`、`config_version`。
- 同一 Key 只能对应一个来源类别；混合来源直接拒绝。

## 2. 固定枚举与边界（catalog.json）

- `event_name`: `^[a-z][a-z0-9_]{0,63}$`；类型：`lifecycle/page/track/exposure/performance/error`。
- `entry_source`、`result`、`failure_reason`、`failure_stage/import_stage`、`trigger`、`data_source`、`count_bucket`、`launch_type`、`login_mode`、`course_type`、`import_source`、`action_source`、`action_result`、`method`、`feed_type`、`position_bucket`、`cancel_stage`、`notification_type` 与 `page_name` 均按 spec §4 固化。
- `action_id` 仅允许内置固定 ID（动态学校入口归 `school_tool`）；`widget_type` 先固化常用小组件类型，未知入口归 `other`。
- `locale` 支持列表：`zh_CN/zh_TW/en_US/en_GB/ja_JP/ko_KR/fr_FR/de_DE`。
- 每条事件 8 KiB、每批 1–100 条、传输体与解压后各 512 KiB、属性最多 30 个、发生时间允许过去 7 天/未来 5 分钟、`duration_ms` 0–600000。
- 失败终态（`result=failed`）必带 `failure_reason`；导入失败同时必带 `failure_stage`。
- 同一事件多版本并存：`event_name` 可在项目字典中发布多个 `event_version`，旧版本按其定义继续校验。

## 3. 指标分母（冻结）

| 指标 | 分子 | 分母 / 去重单位 | 边界 |
|---|---|---|---|
| DAU / WAU / MAU | 有至少一次前台会话开始、可见页面或主动交互的去重实例 | 1 / 7 / 30 个自然日（项目时区），按 `anonymous_id` 去重，禁止日 UV 相加 | 服务端事件、后台任务、纯性能事件不计 |
| 新增 | 首次可统计日期落在窗口内的实例 | 同范围历史首次活动 | 光序不启用账号关联 |
| 激活 | 首次 `schedule_ready(has_courses=true)` 等按项目定义 | 新增实例 | 指标修订记录生效日 |
| 功能使用率 | 使用该功能的不同实例 | 缺能力集合时仅展示全体活跃占比 | 不假称可用人群比例 |
| 业务成功率 | `attempt_id` 去重后的 success | success + failed（不含 cancelled/empty/denied/superseded） | 无分母显示无数据；付款码按 ready/(ready+failed) |
| 曝光点击率 | 窗口内有点击的不同 `exposure_id` | 有效曝光 ID，同来源/会话/采样组且点击在曝光之后 | 无匹配详情只计浏览 |
| 发帖与创作者 | 客户端按 `attempt_id`，可信事实按 `operation_id` | 分开展示，不相加 | 创作者仅按有可信主体时去重 |
| 性能 P50/P95 | 精确离散分位：排序后第 `ceil(p×N)` 项 | `duration_ms` 有效样本，按版本/来源分组 | 默认成功终态，失败另列；不平均各日 P95 |
| 版本采用率 | 窗口内每实例最后一次前台版本 | 活跃实例（互斥） | 版本使用过的人数另行标注 |
| 数据质量 | 重复、拒绝分别计数 | 可解析事件输入数 | 信封拒绝按请求另计；延迟 `received_at - occurred_at` |

## 4. 隐私与禁止字段

禁止落库、日志、导出与错误消息中的字段类别：

- 账号/身份：邮箱、手机号、学号、账号 ID、密码、令牌、凭据。
- 网络与设备：完整 IP、精确 UA、设备名称、精确定位、学校、宿舍。
- 学业与业务内容：成绩、课表内容、付款数据、二维码、帖子正文、搜索词、教师姓名与评分、反馈正文。
- 技术内容：网页 URL/WebView 地址、脚本结果、截图、未处理异常原文。

已声明的属性名黑名单与目录严格白名单双重校验：未知属性与敏感属性名统一返回 `forbidden_field`，绝不写入事件表。

## 5. 待后续阶段决策（不阻塞 P0 合成数据开发）

- 生产 OIDC 提供方、生产区域、域名、备份位置与保留期最终确认（A04）。
- `widget_type` 与 `action_id` 内置值集合可由产品在首次接入前评审扩充；扩充必须先更新目录并生成新摘要。
