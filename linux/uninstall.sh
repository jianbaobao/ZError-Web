#!/bin/bash
# Uninstall ZError Web.  Usage: sudo ./uninstall.sh [--purge]
set -euo pipefail

PREFIX="/opt/zerror-web"
DATA_DIR="/var/lib/zerror-web"
SERVICE_NAME="zerror-web"
SERVICE_USER="zerror"
PURGE="0"

for arg in "$@"; do
  case "$arg" in
    --purge) PURGE="1" ;;
    *) echo "未知参数: $arg" >&2; exit 1 ;;
  esac
done

[ "$(id -u)" = "0" ] || { echo "请使用 root 运行" >&2; exit 1; }

if command -v systemctl >/dev/null 2>&1; then
  systemctl stop "$SERVICE_NAME" >/dev/null 2>&1 || true
  systemctl disable "$SERVICE_NAME" >/dev/null 2>&1 || true
  rm -f "/etc/systemd/system/${SERVICE_NAME}.service"
  systemctl daemon-reload >/dev/null 2>&1 || true
fi
if [ -x "$PREFIX/bin/zerror-fnos" ]; then
  ZERROR_ROOT="$PREFIX" ZERROR_WEB_DATA="$DATA_DIR" "$PREFIX/bin/zerror-fnos" --help >/dev/null 2>&1 || true
fi
if [ -f "$DATA_DIR/zerror-fnos.pid" ]; then
  PID="$(head -n1 "$DATA_DIR/zerror-fnos.pid" 2>/dev/null | tr -d '[:space:]')"
  [ -n "$PID" ] && kill -TERM "$PID" 2>/dev/null || true
fi
rm -f /usr/local/bin/zerror-web
rm -rf "$PREFIX"

if [ "$PURGE" = "1" ]; then
  rm -rf "$DATA_DIR"
  if id "$SERVICE_USER" >/dev/null 2>&1; then
    userdel "$SERVICE_USER" >/dev/null 2>&1 || true
  fi
  echo "已删除程序与数据。"
else
  echo "已删除程序，数据保留在 $DATA_DIR（重新安装可继续使用）。"
  echo "如要彻底删除：sudo rm -rf $DATA_DIR && sudo userdel $SERVICE_USER"
fi
