#!/bin/bash
# Uninstall ZError Web.
#
#   sudo ./uninstall.sh            # 保留数据
#   sudo ./uninstall.sh --purge    # 连数据与用户一起删除
#
# 支持自定义安装位置：
#   sudo ./uninstall.sh --prefix /opt/zv --data /var/lib/zv
#
# 从安装目录里运行时（$PREFIX/uninstall.sh）会自动识别 PREFIX，
# 并从 install.conf 读回 DATA_DIR；否则回落到默认值。
set -euo pipefail

PREFIX=""
DATA_DIR=""
SERVICE_NAME="zerror-web"
SERVICE_USER="zerror"
PURGE="0"

for arg in "$@"; do
  case "$arg" in
    --purge) PURGE="1" ;;
    --prefix=*) PREFIX="${arg#*=}" ;;
    --data=*) DATA_DIR="${arg#*=}" ;;
    *) echo "未知参数: $arg" >&2; exit 1 ;;
  esac
done

[ "$(id -u)" = "0" ] || { echo "请使用 root 运行" >&2; exit 1; }

# 从安装目录里直接运行时，脚本自身位置就是 PREFIX。
if [ -z "$PREFIX" ]; then
  SELF_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
  if [ -x "$SELF_DIR/bin/zerror-fnos" ]; then
    PREFIX="$SELF_DIR"
  fi
fi

# install.conf 记录安装时实际使用的 PREFIX / DATA_DIR。
if [ -z "$PREFIX" ] && [ -f /etc/zerror-web.conf ]; then
  # shellcheck disable=SC1091
  . /etc/zerror-web.conf
fi
if [ -z "$PREFIX" ]; then
  PREFIX="/opt/zerror-web"
fi
if [ -z "$DATA_DIR" ]; then
  if [ -f "$PREFIX/install.conf" ]; then
    # shellcheck disable=SC1090
    . "$PREFIX/install.conf"
  fi
fi
[ -n "$DATA_DIR" ] || DATA_DIR="/var/lib/zerror-web"

echo "程序目录: $PREFIX"
echo "数据目录: $DATA_DIR"

# 1. 停 systemd 服务
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl stop "$SERVICE_NAME" >/dev/null 2>&1 || true
  systemctl disable "$SERVICE_NAME" >/dev/null 2>&1 || true
fi

# 2. 停后台进程（无 systemd 的安装会留一个守护进程）
if [ -f "$DATA_DIR/zerror-fnos.pid" ]; then
  PID="$(head -n1 "$DATA_DIR/zerror-fnos.pid" 2>/dev/null | tr -d '[:space:]')"
  if [ -n "${PID:-}" ] && kill -0 "$PID" 2>/dev/null; then
    kill -TERM "$PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      kill -0 "$PID" 2>/dev/null || break
      sleep 1
    done
    kill -KILL "$PID" 2>/dev/null || true
  fi
fi
# 兜底：按可执行文件路径匹配，避免 PID 文件丢失时漏杀
pkill -f "$PREFIX/bin/zerror-fnos" >/dev/null 2>&1 || true
pkill -f "$PREFIX/bin/Xvfb" >/dev/null 2>&1 || true
pkill -f "$PREFIX/bin/x11vnc" >/dev/null 2>&1 || true
sleep 2

# 3. 清 systemd 单元
rm -f "/etc/systemd/system/${SERVICE_NAME}.service"
rm -f "/etc/systemd/system/multi-user.target.wants/${SERVICE_NAME}.service"
if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload >/dev/null 2>&1 || true
fi

# 4. 清 wrapper 与程序目录
rm -f /usr/local/bin/zerror-web /etc/zerror-web.conf
rm -rf "$PREFIX"

# 5. 清共享运行时残留（xkbcomp 软链与 X socket 锁）
rm -rf /tmp/.zx
rm -f /tmp/.X11-unix/.zerror-* 2>/dev/null || true

if [ "$PURGE" = "1" ]; then
  rm -rf "$DATA_DIR"
  if id "$SERVICE_USER" >/dev/null 2>&1; then
    userdel "$SERVICE_USER" >/dev/null 2>&1 || true
  fi
  echo "已删除程序与数据。"
else
  echo "已删除程序，数据保留在 $DATA_DIR（重新安装可继续使用）。"
  echo "如要彻底删除（脚本本身已随程序目录删除）："
  echo "  sudo rm -rf $DATA_DIR && sudo userdel $SERVICE_USER"
fi
