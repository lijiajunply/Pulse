#!/usr/bin/env bash
# Pulse 加密/压缩备份与删除清单导出（G04）。
# 用法: PGPASSWORD=... deploy/scripts/backup.sh [BACKUP_DIR]
# 依赖: pg_dump、sha256sum/shasum、Go（或设置 PULSE_RECOVERY_BIN 为已编译 recovery 可执行文件）。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
BACKUP_DIR="${1:-${BACKUP_DIR:-$ROOT/backups}}"
DB_NAME="${DB_NAME:-pulse}"
PGHOST="${PGHOST:-${DB_HOST:-127.0.0.1}}"
PGPORT="${PGPORT:-${DB_PORT:-5432}}"
PGUSER="${PGUSER:-${DB_USER:-pulse}}"
PGPASSWORD="${PGPASSWORD:-${DB_PASSWORD:-}}"
RETENTION_DAYS="${BACKUP_RETENTION_DAYS:-30}"

if [ -z "$PGPASSWORD" ]; then
  echo "backup: PGPASSWORD 或 DB_PASSWORD 必填（不通过命令行参数传递）" >&2
  exit 2
fi
export PGPASSWORD
export PGHOST PGPORT PGUSER
export DB_HOST="$PGHOST" DB_PORT="$PGPORT" DB_USER="$PGUSER" DB_NAME="$DB_NAME"
export DB_PASSWORD="$PGPASSWORD" DB_SSLMODE="${DB_SSLMODE:-disable}"
export APP_ENV="${APP_ENV:-development}" GIN_MODE=release

mkdir -p "$BACKUP_DIR"
chmod 700 "$BACKUP_DIR"
umask 077

TS="$(date -u +%Y%m%dT%H%M%SZ)"
DUMP="$BACKUP_DIR/pulse-$TS.dump"
MANIFEST="$BACKUP_DIR/pulse-$TS.manifest.json"

hash_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

pg_dump --format=custom --no-owner --no-privileges --file="$DUMP" "$DB_NAME"
HASH="$(hash_file "$DUMP")"
printf '%s  %s\n' "$HASH" "$(basename "$DUMP")" > "$DUMP.sha256"

if [ -n "${PULSE_RECOVERY_BIN:-}" ]; then
  "$PULSE_RECOVERY_BIN" -mode manifest -out "$MANIFEST"
else
  (cd "$ROOT/apps/server" && go run ./cmd/recovery -mode manifest -out "$MANIFEST")
fi

# 与备份同周期保留独立删除清单；删除清单不进入主库备份恢复流程。
find "$BACKUP_DIR" -maxdepth 1 -type f -name 'pulse-*' -mtime +"$RETENTION_DAYS" -delete

echo "backup_ok dump=$(basename "$DUMP") sha256=$HASH manifest=$(basename "$MANIFEST") retention_days=$RETENTION_DAYS"
