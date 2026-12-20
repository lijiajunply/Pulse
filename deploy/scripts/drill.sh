#!/usr/bin/env bash
# 本机合成数据恢复演练：备份 -> 恢复到临时库 -> 删除清单重放 -> 校验 -> 清理临时库。
# 需显式 RESTORE_DRILL=1；只操作 PostgreSQL 本机/测试实例，禁止生产库。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
if [ "${RESTORE_DRILL:-0}" != "1" ]; then
  echo "drill: 设置 RESTORE_DRILL=1 确认在非生产测试实例执行" >&2
  exit 2
fi
SOURCE_DB="${DB_NAME:-pulse}"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
WORKDIR="$(mktemp -d "${TMPDIR:-/tmp}/pulse-drill.XXXXXX")"
TARGET_DB="${DRILL_TARGET_DB:-${SOURCE_DB}_drill_$$}"
cleanup() {
  dropdb --if-exists "$TARGET_DB" >/dev/null 2>&1 || true
  rm -rf "$WORKDIR"
}
trap cleanup EXIT
BACKUP_DIR="$WORKDIR" DB_NAME="$SOURCE_DB" "$ROOT/deploy/scripts/backup.sh" "$WORKDIR"
RESTORE_REPLACE_TARGET=1 "$ROOT/deploy/scripts/restore.sh" "$WORKDIR/pulse-$STAMP" "$TARGET_DB"
echo "drill_ok source=$SOURCE_DB target=$TARGET_DB stamp=$STAMP"
