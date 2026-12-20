# Pulse 部署、备份恢复与删除重放手册（G04）

本目录区分本机 Docker Compose 演练与生产发布。生产发布、真实域名、OIDC、保留期与区域仍需 A04 负责人确认；本手册不授权真实部署。

## 备份（每日/按周期）

```bash
export PGPASSWORD='<db-password>'
export DB_NAME=pulse DB_HOST=127.0.0.1 DB_PORT=5432 DB_USER=pulse
deploy/scripts/backup.sh /secure/backups
```

- 使用 `pg_dump --format=custom` 生成加密卷内备份，同时产出 `.sha256` 校验文件。
- 同步导出**独立删除清单** `pulse-<timestamp>.manifest.json`（只包含删除主体范围/回执摘要，不含回执凭证明文），删除清单保留周期不短于备份周期。
- 默认保留 30 天轮转（`BACKUP_RETENTION_DAYS`），备份目录权限 0700、文件 umask 077；日志不打印密码/载荷。
- 生产应将备份与删除清单写入不同密钥管理的存储位置，并将摘要登记到发布/审计记录。

## 恢复演练/恢复（先恢复、后重放、最后开放）

```bash
export PGPASSWORD='<db-password>'
export RESTORE_REPLACE_TARGET=1   # 仅测试/演练目标库允许重建
deploy/scripts/restore.sh /secure/backups/pulse-<timestamp> pulse_restored
```

恢复脚本按顺序执行：

1. 校验 dump 的 SHA-256，摘要不符立即拒绝。
2. 恢复到全新目标库（拒绝覆盖源数据库）；执行 `cmd/migrate` 升级到当前版本。
3. `cmd/recovery -mode gate-on` 设置 `system_state.recovery_required=true`；此时 `/readyz` 返回 503 `recovery=pending`，服务不接就绪流量。
4. `cmd/recovery -mode replay -file <manifest>` 重放独立删除清单，清理热库事件、会话、安装与身份关联。
5. `cmd/recovery -mode verify -file <manifest>` 再次校验不存在已删除主体事件；通过后才把闸门置为 false，`/readyz` 恢复 200。
6. 兼容窗口：保留至少最后一个受支持旧客户端停用后 7 天的兼容校验器；旧 SDK 与配置回滚通过配置发布新 revision 完成，不修改历史数据。

## 本机演练

```bash
# 仅允许测试/本机实例
export PGPASSWORD=pulse_dev_pw RESTORE_DRILL=1 DB_NAME=pulse
deploy/scripts/drill.sh
```

演练脚本创建临时备份目录与 `pulse_drill_<pid>` 临时库，验证备份校验、迁移、删除清单重放与恢复闸门，然后清理临时库。演练结果写入 `docs/pulse-analytics/evidence/`，不得附真实凭据。

## 故障与回滚

- 删除重放前保持读写闸门关闭；若验证发现复活事件，保持闸门关闭并重新执行 `replay`。
- 迁移失败或服务版本回退时先停止写确认，保留最近兼容镜像；不做破坏性降级。
- 配置发布错误通过历史快照发布更高 revision 回滚；不补造已丢弃事件。
