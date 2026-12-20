#!/usr/bin/env bash
# Pulse 恢复与删除清单重放（G04）：校验摘要、恢复备份、执行迁移、开启恢复闸门、
# 重放独立删除清单并验证无复活主体后，才解除就绪闸门。
# 用法: PGPASSWORD=... deploy/scripts/restore.sh <BACKUP_PREFIX> <TARGET_DB>
# 例:   deploy/scripts/restore.sh backups/pulse-20261221T001500Z pulse_restored
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
if [ "$#" -lt 2 ]; then
  echo "用法: restore.sh <BACKUP_PREFIX（不含 .dump）> <TARGET_DB>" >&2
  exit 2
fi
PREFIX="$1"
TARGET_DB="$2"
SOURCE_DB="${DB_NAME:-pulse}"
DUMP="$PREFIX.dump"
MANIFEST="$PREFIX.manifest.json"
CHECK="$DUMP.sha256"

PGHOST="${PGHOST:-${DB_HOST:-127.0.0.1}}"
PGPORT="${PGPORT:-${DB_PORT:-5432}}"
PGUSER="${PGUSER:-${DB_USER:-pulse}}"
PGPASSWORD="${PGPASSWORD:-${DB_PASSWORD:-}}"
if [ -z "$PGPASSWORD" ]; then
  echo "restore: PGPASSWORD 或 DB_PASSWORD 必填" >&2
  exit 2
fi
if [ "$TARGET_DB" = "$SOURCE_DB" ]; then
  echo "restore: 拒绝覆盖源数据库 ($SOURCE_DB)，请指定新的恢复目标库" >&2
  exit 2
fi
if [ ! -f "$DUMP" ] || [ ! -f "$MANIFEST" ] || [ ! -f "$CHECK" ]; then
  echo "restore: 缺少 dump/manifest/sha256 文件: $PREFIX" >&2
  exit 2
fi
export PGPASSWORD PGHOST PGPORT PGUSER
umask 077

hash_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}
EXPECTED="$(awk '{print $1}' "$CHECK")"
ACTUAL="$(hash_file "$DUMP")"
if [ "$EXPECTED" != "$ACTUAL" ]; then
  echo "restore: 备份校验和不匹配，拒绝恢复" >&2
  exit 3
fi

# 恢复目标必须是独立库；允许使用 -recreate 目标已存在时先断开并重建（仅本地演练）。
if createdb "$TARGET_DB" 2>/dev/null; then
  :
elif [ "${RESTORE_REPLACE_TARGET:-0}" = "1" ]; then
  dropdb --if-exists "$TARGET_DB"
  createdb "$TARGET_DB"
else
  echo "restore: 目标库 $TARGET_DB 已存在；设置 RESTORE_REPLACE_TARGET=1 可在演练中重建" >&2
  exit 4
fi

pg_restore --no-owner --no-privileges --clean --if-exists --dbname="$TARGET_DB" "$DUMP"

export DB_HOST="$PGHOST" DB_PORT="$PGPORT" DB_USER="$PGUSER" DB_NAME="$TARGET_DB"
export DB_PASSWORD="$PGPASSWORD" DB_SSLMODE="${DB_SSLMODE:-disable}"
export APP_ENV="${APP_ENV:-development}" GIN_MODE=release

recovery_cmd() {
  if [ -n "${PULSE_RECOVERY_BIN:-}" ]; then
    "$PULSE_RECOVERY_BIN" "$@"
  else
    (cd "$ROOT/apps/server" && go run ./cmd/recovery "$@")
  fi
}

(cd "$ROOT/apps/server" && go run ./cmd/migrate -dir migrations up)
# 先封闸门，重放删除清单并验证无复活事件，验证通过后才解除就绪。
recovery_cmd -mode gate-on
recovery_cmd -mode replay -file "$MANIFEST"
recovery_cmd -mode verify -file "$MANIFEST"

echo "restore_ok target=$TARGET_DB source_prefix=$(basename "$PREFIX") gate=open"
