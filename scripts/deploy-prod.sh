#!/usr/bin/env bash
# 本地一键构建 -> SFTP 上传 -> SSH 执行线上更新（listmonk_diy 宝塔部署）。
#
# 用法：
#   ./scripts/deploy-prod.sh
#
# 连接配置保存在 ~/.config/listmonk-deploy.env（DEPLOY_HOST / DEPLOY_PORT /
# DEPLOY_USER / DEPLOY_SSH_KEY）；也可用同名环境变量覆盖。
# 密码只在建立 SSH 主连接时交互式输入一次，sftp / 后续 ssh 复用该连接。
# 如果登录用户不是 root，远程更新脚本会自动通过 sudo 执行（sudo 需要输密码时
# 会再提示一次）。

set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

CONF_FILE="${HOME}/.config/listmonk-deploy.env"
if [ -f "$CONF_FILE" ]; then
  # shellcheck disable=SC1090
  . "$CONF_FILE"
fi

HOST="${DEPLOY_HOST:-}"
PORT="${DEPLOY_PORT:-22}"
REMOTE_USER="${DEPLOY_USER:-root}"
SSH_KEY="${DEPLOY_SSH_KEY:-}"
GOARCH_TARGET="${GOARCH_TARGET:-amd64}"

# ---- 线上路径与参数，默认与 install.md 一致 ----
SERVICE="listmonk"
REMOTE_BIN="/opt/listmonk/listmonk"
REMOTE_CONFIG="/etc/listmonk/config.toml"
PG_BIN="/www/server/pgsql/bin"
DB_NAME="listmonk"
PG_USER="postgres"
BACKUP_DIR="/www/backup/listmonk"

if [ -z "$HOST" ]; then
  read -r -p "服务器 IP/域名: " HOST
  read -r -p "SSH 端口 [${PORT}]: " input_port
  PORT="${input_port:-$PORT}"
  read -r -p "SSH 用户名 [${REMOTE_USER}]: " input_user
  REMOTE_USER="${input_user:-$REMOTE_USER}"
  mkdir -p "$(dirname "$CONF_FILE")"
  {
    printf 'DEPLOY_HOST=%s\n' "$HOST"
    printf 'DEPLOY_PORT=%s\n' "$PORT"
    printf 'DEPLOY_USER=%s\n' "$REMOTE_USER"
  } > "$CONF_FILE"
  chmod 600 "$CONF_FILE"
  echo "已保存连接配置到 $CONF_FILE"
fi
[ -n "$HOST" ] || { echo "错误：缺少服务器地址" >&2; exit 1; }

echo "==> 1/5 本地构建（linux/${GOARCH_TARGET}）"
if [ -n "$(git status --porcelain 2>/dev/null || true)" ]; then
  echo "提示：当前工作区有未提交改动，将按当前工作区内容构建。"
fi
make dist GOOS=linux GOARCH="$GOARCH_TARGET"
if ! file listmonk | grep -q 'ELF'; then
  echo "错误：listmonk 不是 Linux ELF 可执行文件，构建异常" >&2
  exit 1
fi

STAMP="$(date +%Y%m%d-%H%M%S)"
REMOTE_TMP_BIN="/tmp/listmonk-new-${STAMP}"
REMOTE_SCRIPT="/tmp/listmonk-update-${STAMP}.sh"
SOCK="$(mktemp /tmp/listmonk-deploy.XXXXXX)"
rm -f "$SOCK"
LOCAL_REMOTE_SCRIPT="$(mktemp /tmp/listmonk-update-XXXXXX.sh)"

cleanup() {
  ssh -S "$SOCK" -O exit "${REMOTE_USER}@${HOST}" >/dev/null 2>&1 || true
  rm -f "$SOCK" "$LOCAL_REMOTE_SCRIPT"
}
trap cleanup EXIT

SSH_COMMON_OPTS=(-o "ServerAliveInterval=30" -o ConnectTimeout=15)
if [ -n "$SSH_KEY" ]; then
  SSH_COMMON_OPTS+=(-i "$SSH_KEY")
fi

cat > "$LOCAL_REMOTE_SCRIPT" <<'REMOTE'
#!/usr/bin/env bash
# 在线上服务器以 root（或 sudo）执行：备份数据库、替换二进制、重启并检查。
set -euo pipefail

if [ "$(id -u)" != "0" ]; then
  echo "错误：该脚本需要 root 权限（请通过 sudo 运行）" >&2
  exit 1
fi

trap 'rm -f "$0" 2>/dev/null || true' EXIT

STAMP="$1"
NEW_BIN="$2"
SERVICE="$3"
REMOTE_BIN="$4"
REMOTE_CONFIG="$5"
PG_BIN="$6"
DB_NAME="$7"
PG_USER="$8"
BACKUP_DIR="$9"

echo "[remote 1/4] 备份数据库"
mkdir -p "$BACKUP_DIR"
DUMP="$BACKUP_DIR/${DB_NAME}-pre-upgrade-${STAMP}.dump"
runuser -u "$PG_USER" -- "$PG_BIN/pg_dump" -Fc "$DB_NAME" > "$DUMP"
ls -lh "$DUMP"

echo "[remote 2/4] 停止服务并备份旧二进制"
systemctl stop "$SERVICE"
cp -a "$REMOTE_BIN" "${REMOTE_BIN}.bak.${STAMP}"

echo "[remote 3/4] 安装新二进制"
install -o root -g root -m 0755 "$NEW_BIN" "$REMOTE_BIN"
rm -f "$NEW_BIN"
"$REMOTE_BIN" --version || true

echo "[remote 4/4] 启动服务（ExecStartPre 自动执行 --upgrade --yes）"
if ! systemctl start "$SERVICE"; then
  echo "错误：systemctl start 失败，最近日志：" >&2
  journalctl -u "$SERVICE" -n 80 --no-pager >&2 || true
  echo "回滚：systemctl stop $SERVICE && install -o root -g root -m 0755 ${REMOTE_BIN}.bak.${STAMP} ${REMOTE_BIN} && systemctl start $SERVICE" >&2
  exit 1
fi
sleep 2
if ! systemctl is-active --quiet "$SERVICE"; then
  echo "错误：服务启动后未保持运行，最近日志：" >&2
  journalctl -u "$SERVICE" -n 80 --no-pager >&2 || true
  echo "回滚：systemctl stop $SERVICE && install -o root -g root -m 0755 ${REMOTE_BIN}.bak.${STAMP} ${REMOTE_BIN} && systemctl start $SERVICE" >&2
  exit 1
fi
systemctl status "$SERVICE" --no-pager -l | head -n 15 || true

HTTP_CODE="$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:9000/admin || true)"
echo "本机探测 http://127.0.0.1:9000/admin -> HTTP ${HTTP_CODE}"
echo "升级前数据库备份：$DUMP"
echo "旧二进制备份：${REMOTE_BIN}.bak.${STAMP}"
REMOTE

echo "==> 2/5 建立 SSH 连接（需要输入一次密码）"
ssh -M -N -f -S "$SOCK" -p "$PORT" "${SSH_COMMON_OPTS[@]}" \
  -o ControlPersist=300 "${REMOTE_USER}@${HOST}"

REMOTE_UID="$(ssh -p "$PORT" -S "$SOCK" -o "ControlPath=${SOCK}" -o ControlMaster=no \
  "${SSH_COMMON_OPTS[@]}" "${REMOTE_USER}@${HOST}" id -u)"

echo "==> 3/5 SFTP 上传二进制和远程更新脚本"
sftp -P "$PORT" -o "ControlPath=${SOCK}" -o ControlMaster=no \
  "${SSH_COMMON_OPTS[@]}" "${REMOTE_USER}@${HOST}" <<EOF
put "${ROOT_DIR}/listmonk" "${REMOTE_TMP_BIN}"
put "${LOCAL_REMOTE_SCRIPT}" "${REMOTE_SCRIPT}"
EOF

if [ "$REMOTE_UID" = "0" ]; then
  echo "==> 4/5 线上备份数据库、替换二进制并启动（root）"
  ssh -tt -p "$PORT" -S "$SOCK" -o "ControlPath=${SOCK}" -o ControlMaster=no \
    "${SSH_COMMON_OPTS[@]}" "${REMOTE_USER}@${HOST}" \
    bash "$REMOTE_SCRIPT" "$STAMP" "$REMOTE_TMP_BIN" "$SERVICE" "$REMOTE_BIN" \
    "$REMOTE_CONFIG" "$PG_BIN" "$DB_NAME" "$PG_USER" "$BACKUP_DIR"
else
  echo "==> 4/5 线上备份数据库、替换二进制并启动（sudo，如提示请输入 ${REMOTE_USER} 的 sudo 密码）"
  ssh -tt -p "$PORT" -S "$SOCK" -o "ControlPath=${SOCK}" -o ControlMaster=no \
    "${SSH_COMMON_OPTS[@]}" "${REMOTE_USER}@${HOST}" \
    sudo bash "$REMOTE_SCRIPT" "$STAMP" "$REMOTE_TMP_BIN" "$SERVICE" "$REMOTE_BIN" \
    "$REMOTE_CONFIG" "$PG_BIN" "$DB_NAME" "$PG_USER" "$BACKUP_DIR"
fi

echo "==> 5/5 更新完成"