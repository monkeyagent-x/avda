#!/usr/bin/env bash
set -Eeuo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd -- "$SCRIPT_DIR/.." && pwd)"

fail() {
  printf '错误：%s\n' "$1" >&2
  exit 1
}

if [[ -f "$ROOT_DIR/docs/local/deploy.env" ]]; then
  # shellcheck source=/dev/null
  source "$ROOT_DIR/docs/local/deploy.env"
fi
if [[ -f "$ROOT_DIR/.env" ]]; then
  # shellcheck source=/dev/null
  source "$ROOT_DIR/.env"
fi

REMOTE_HOST="${AVDA_DEPLOY_TARGET:-}"
if [[ -z "$REMOTE_HOST" ]]; then
  fail "未设置 AVDA_DEPLOY_TARGET（例如 AVDA_DEPLOY_TARGET=user@192.168.1.10 或在 docs/local/deploy.env 中配置）"
fi
REMOTE_TARGET_HOST="${REMOTE_HOST#*@}"
REMOTE_TARGET_HOST="${REMOTE_TARGET_HOST%%:*}"
HEALTH_URL="${AVDA_HEALTH_URL:-http://${REMOTE_TARGET_HOST}:8789/}"
SERVICE_NAME="avda-native"
REMOTE_ROOT="/opt/avda-native"
TIMESTAMP="$(date +%Y%m%d%H%M%S)"
REMOTE_UPLOAD="/tmp/avda-native-${TIMESTAMP}-$$"
REMOTE_CLEANUP_UPLOAD="${REMOTE_UPLOAD}.cleanup.py"
REMOTE_BACKUP="$REMOTE_ROOT/bin/avda.rollback-${TIMESTAMP}-quick-deploy"
LOCAL_BINARY="$ROOT_DIR/bin/avda-linux-amd64"
UPLOAD_STARTED=0

require_command() {
  command -v "$1" >/dev/null 2>&1 || fail "缺少命令：$1"
}

for command in go make node npm ssh scp; do
  require_command "$command"
done

if [[ ! "$REMOTE_HOST" =~ ^[A-Za-z0-9_.@:-]+$ ]]; then
  fail "AVDA_DEPLOY_TARGET 只能包含用户名、主机名、IPv4 或端口分隔符。"
fi
if [[ ! "$HEALTH_URL" =~ ^https?://[A-Za-z0-9.:-]+(:[0-9]+)?(/[A-Za-z0-9._~:/%-]*)?$ ]]; then
  fail "AVDA_HEALTH_URL 格式无效。"
fi

cleanup_remote_upload() {
  if [[ "$UPLOAD_STARTED" == "1" ]]; then
    ssh -o BatchMode=yes -o ConnectTimeout=10 "$REMOTE_HOST" "rm -f '$REMOTE_UPLOAD' '$REMOTE_CLEANUP_UPLOAD'" >/dev/null 2>&1 || true
  fi
}
trap cleanup_remote_upload EXIT

cd "$ROOT_DIR"
if [[ ! -x "$ROOT_DIR/web/node_modules/.bin/vite" ]]; then
  printf '安装前端构建依赖…\n'
  npm ci --prefix web
fi

printf '构建前端并更新 Go 内嵌页面…\n'
npm run build --prefix web
node scripts/embed-web.mjs

printf '构建 Linux amd64 服务…\n'
make build-native-linux
[[ -s "$LOCAL_BINARY" ]] || fail "没有生成 Linux 部署程序：$LOCAL_BINARY"

printf '上传到 %s…\n' "$REMOTE_HOST"
UPLOAD_STARTED=1
scp -p -o BatchMode=yes -o ConnectTimeout=10 "$LOCAL_BINARY" "$REMOTE_HOST:$REMOTE_UPLOAD"
scp -p -o BatchMode=yes -o ConnectTimeout=10 "$SCRIPT_DIR/cleanup-legacy-jellyfin-workflows.py" "$REMOTE_HOST:$REMOTE_CLEANUP_UPLOAD"

REMOTE_COMMAND="sh -s -- '$REMOTE_UPLOAD' '$REMOTE_CLEANUP_UPLOAD' '$REMOTE_BACKUP' '$SERVICE_NAME' '$HEALTH_URL'"
ssh -o BatchMode=yes -o ConnectTimeout=10 "$REMOTE_HOST" "$REMOTE_COMMAND" <<'REMOTE_SCRIPT'
set -eu

upload_path=$1
cleanup_path=$2
backup_path=$3
service_name=$4
health_url=$5
target=/opt/avda-native/bin/avda
database=/opt/avda-native/data/avda.db
service_dropin_dir="/etc/systemd/system/${service_name}.service.d"
media_storage_dropin="$service_dropin_dir/20-avda-media-storage.conf"
database_backup="${database}.predeploy-$(date +%Y%m%d%H%M%S)-$$"
next="$target.next-$$"
restore="$target.restore-$$"
response=$(mktemp)

cleanup() {
	rm -f "$upload_path" "$cleanup_path" "$next" "$response"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

if [ ! -s "$upload_path" ]; then
  echo "上传的程序不存在或为空。" >&2
  exit 1
fi
if [ ! -x "$target" ]; then
  echo "现有程序不存在：$target" >&2
  exit 1
fi
if ! systemctl is-active --quiet "$service_name"; then
  echo "服务 $service_name 当前未运行，停止部署以保留现场。" >&2
  exit 1
fi
if ! command -v curl >/dev/null 2>&1; then
  echo "服务器缺少 curl，无法完成部署后的 HTTP 检查。" >&2
  exit 1
fi
if ! command -v python3 >/dev/null 2>&1; then
  echo "服务器缺少 python3，无法创建 SQLite 在线快照。" >&2
  exit 1
fi
if [ ! -f "$database" ]; then
  echo "SQLite 数据库不存在：$database" >&2
  exit 1
fi

umask 077
python3 - "$database" "$database_backup" <<'PYTHON_BACKUP'
import os
import sqlite3
import sys

source_path, backup_path = sys.argv[1:]
source = sqlite3.connect(f"file:{source_path}?mode=ro", uri=True, timeout=30)
backup = sqlite3.connect(backup_path, timeout=30)
try:
    source.backup(backup)
    check = backup.execute("PRAGMA integrity_check").fetchone()
    if not check or check[0] != "ok":
        raise RuntimeError(f"SQLite integrity check failed: {check}")
finally:
    backup.close()
    source.close()
os.chmod(backup_path, 0o600)
PYTHON_BACKUP

# File moves must remove the exact source files after publishing the destination.
# Keep ProtectSystem=strict, but allow writes only inside the dedicated media disk
# where the configurable import roots and library target are stored.
install -d -m 0755 "$service_dropin_dir"
cat > "$media_storage_dropin" <<'AVDA_SYSTEMD'
[Service]
ReadWritePaths=/mnt/disk
AVDA_SYSTEMD
systemctl daemon-reload
effective_write_paths=$(systemctl show "$service_name" -p ReadWritePaths --value)
case " $effective_write_paths " in
  *" /mnt/disk "*) ;;
  *) echo "systemd 未将媒体存储目录加入可写范围。" >&2; exit 1 ;;
esac

rollback() {
  echo "新程序未通过启动或页面检查，正在恢复旧程序…" >&2
  systemctl stop "$service_name" >/dev/null 2>&1 || true
  install -o 1000 -g 1000 -m 0755 "$backup_path" "$restore"
  mv -f "$restore" "$target"
  database_restore="${database}.restore-$$"
  install -o 1000 -g 1000 -m 0600 "$database_backup" "$database_restore"
  mv -f "$database_restore" "$database"
  rm -f "${database}-wal" "${database}-shm"
  systemctl reset-failed "$service_name" >/dev/null 2>&1 || true
  systemctl start "$service_name" || true
}

if ! systemctl stop "$service_name"; then
  echo "无法停止服务，未清理任何旧数据。" >&2
  exit 1
fi
if ! python3 "$cleanup_path" "$database"; then
  echo "旧工作流数据清理失败，正在恢复数据库快照…" >&2
  database_restore="${database}.restore-$$"
  install -o 1000 -g 1000 -m 0600 "$database_backup" "$database_restore"
  mv -f "$database_restore" "$database"
  rm -f "${database}-wal" "${database}-shm"
  systemctl start "$service_name" || true
  exit 1
fi

cp -p "$target" "$backup_path"
install -o 1000 -g 1000 -m 0755 "$upload_path" "$next"
mv -f "$next" "$target"

if ! systemctl restart "$service_name"; then
  rollback
  exit 1
fi

attempt=0
healthy=0
while [ "$attempt" -lt 30 ]; do
  if systemctl is-active --quiet "$service_name" \
    && curl --noproxy '*' -fsS --max-time 3 "$health_url" -o "$response" 2>/dev/null \
    && grep -qi '<html' "$response"; then
    healthy=1
    break
  fi
  attempt=$((attempt + 1))
  sleep 1
done

if [ "$healthy" -ne 1 ]; then
  rollback
  exit 1
fi

printf '部署成功。回滚程序：%s\n数据库快照：%s\n' "$backup_path" "$database_backup"
REMOTE_SCRIPT

printf '页面检查通过：%s\n' "$HEALTH_URL"
