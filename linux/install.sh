#!/bin/bash
# ZError Web installer for Debian / Ubuntu Linux servers.
#
# Usage:
#   sudo ./install.sh [--bundle DIR] [--port 6080] [--password PASS]
#                     [--prefix /opt/zerror-web] [--data /var/lib/zerror-web]
#
# The runtime is a single static Go binary; no Python is required on the host.
set -euo pipefail

BUNDLE_DIR=""
PORT="6080"
PASSWORD=""
WEB_MODE="0"
PREFIX="/opt/zerror-web"
DATA_DIR="/var/lib/zerror-web"
SERVICE_NAME="zerror-web"
SERVICE_USER="zerror"

log()  { printf '\033[1;32m[ZError]\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33m[ZError]\033[0m %s\n' "$*"; }
die()  { printf '\033[1;31m[ZError]\033[0m %s\n' "$*" >&2; exit 1; }

while [ $# -gt 0 ]; do
  case "$1" in
    --bundle) BUNDLE_DIR="${2:-}"; shift 2 ;;
    --port) PORT="${2:-}"; shift 2 ;;
  --web) WEB_MODE="1"; shift ;;
    --password) PASSWORD="${2:-}"; shift 2 ;;
    --prefix) PREFIX="${2:-}"; shift 2 ;;
    --data) DATA_DIR="${2:-}"; shift 2 ;;
    -h|--help)
      cat <<'EOF'
用法: sudo ./install.sh [选项]
  --bundle DIR     包含 App/ bin/ lib/ share/ 的运行时目录
  --web            纯 Web 模式（内置前端，不需要虚拟屏幕/VNC）
  --port PORT      网页端口，默认 6080
  --password PASS  网页访问密码，默认随机生成
  --prefix DIR     安装目录，默认 /opt/zerror-web
  --data DIR       数据目录，默认 /var/lib/zerror-web
EOF
      exit 0
      ;;
    *) die "未知参数: $1" ;;
  esac
done

[ "$(id -u)" = "0" ] || die "请使用 root 运行（sudo ./install.sh）"
[ "$(uname -m)" = "x86_64" ] || die "当前仅提供 x86_64 版本，当前架构: $(uname -m)"

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
if [ -z "$BUNDLE_DIR" ]; then
  if [ -x "$SCRIPT_DIR/bundle/bin/zerror-fnos" ]; then
    BUNDLE_DIR="$SCRIPT_DIR/bundle"
  elif [ -x "$SCRIPT_DIR/bin/zerror-fnos" ]; then
    BUNDLE_DIR="$SCRIPT_DIR"
  else
    die "找不到运行时文件，请使用 --bundle 指定目录"
  fi
fi
[ -x "$BUNDLE_DIR/bin/zerror-fnos" ] || die "运行时目录不完整: $BUNDLE_DIR"

# All runtime libraries are bundled, so system packages are optional niceties.
if command -v apt-get >/dev/null 2>&1; then
  log "安装可选系统依赖（失败不影响运行）..."
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq 2>/dev/null || warn "apt update 失败，继续使用包内自带组件"
  apt-get install -y -qq --no-install-recommends \
    fonts-noto-cjk ca-certificates >/dev/null 2>&1 \
    || warn "字体包安装失败，将使用包内自带字体"
fi

if ! id "$SERVICE_USER" >/dev/null 2>&1; then
  log "创建系统用户 $SERVICE_USER ..."
  useradd --system --user-group --home-dir "$DATA_DIR" --shell /usr/sbin/nologin "$SERVICE_USER"
fi

log "停止旧服务（如果存在）..."
if command -v systemctl >/dev/null 2>&1 && systemctl list-unit-files 2>/dev/null | grep -q "^${SERVICE_NAME}.service"; then
  systemctl stop "$SERVICE_NAME" >/dev/null 2>&1 || true
fi

log "复制程序到 $PREFIX ..."
mkdir -p "$PREFIX"
rm -rf "$PREFIX/App" "$PREFIX/bin" "$PREFIX/lib" "$PREFIX/share" "$PREFIX/etc"
cp -a "$BUNDLE_DIR/App" "$BUNDLE_DIR/bin" "$BUNDLE_DIR/lib" "$BUNDLE_DIR/share" "$BUNDLE_DIR/etc" "$PREFIX/"
[ -f "$BUNDLE_DIR/VERSION" ] && cp -a "$BUNDLE_DIR/VERSION" "$PREFIX/VERSION"
if [ -f "$SCRIPT_DIR/uninstall.sh" ]; then
  cp -a "$SCRIPT_DIR/uninstall.sh" "$PREFIX/uninstall.sh"
  chmod +x "$PREFIX/uninstall.sh"
fi
chmod +x "$PREFIX/bin/"*
# 记录实际安装位置，卸载脚本据此定位程序与数据目录。
{
  printf 'PREFIX=%s\n' "$PREFIX"
  printf 'DATA_DIR=%s\n' "$DATA_DIR"
} >"$PREFIX/install.conf"
ln -sfn "$PREFIX/install.conf" /etc/zerror-web.conf

mkdir -p "$DATA_DIR" "$DATA_DIR/home" "$DATA_DIR/logs" "$DATA_DIR/tmp" \
         "$DATA_DIR/secure" "$DATA_DIR/uploads"
# $DATA_DIR/run holds XDG runtime state (dbus, keyring, document portal). Some
# entries are FUSE mount points that cannot be stat'd while the previous session
# is still shutting down, and `chown -R` aborts on them — which used to break
# upgrades. Chown the mutable dirs individually and tolerate the runtime one.
chown "$SERVICE_USER:$SERVICE_USER" "$DATA_DIR"
for _dir in home logs tmp secure uploads; do
  chown -R "$SERVICE_USER:$SERVICE_USER" "$DATA_DIR/$_dir" 2>/dev/null || true
done
chmod 700 "$DATA_DIR"
chmod 755 "$DATA_DIR/uploads"
# Remove a stale keymap symlink left by an older layout.
rm -f /dev/shm/xkbcomp 2>/dev/null || true

# Expand the AppImage once so the first page load is fast.
APP_VERSION="$(cat "$PREFIX/VERSION" 2>/dev/null || echo 2.4.0)"
if [ ! -x "$DATA_DIR/app/AppRun" ] || [ "$(cat "$DATA_DIR/app/.version" 2>/dev/null)" != "$APP_VERSION" ]; then
  log "展开 ZError 运行文件（约 10-20 秒）..."
  if ( cd "$DATA_DIR" && "$PREFIX/App/ZError.AppImage" --appimage-extract >/dev/null 2>&1 ); then
    rm -rf "$DATA_DIR/app"
    mv "$DATA_DIR/squashfs-root" "$DATA_DIR/app"
    printf '%s\n' "$APP_VERSION" >"$DATA_DIR/app/.version"
    chown -R "$SERVICE_USER:$SERVICE_USER" "$DATA_DIR/app" 2>/dev/null || true
  else
    warn "展开失败，首次启动时会自动重试。"
    rm -rf "$DATA_DIR/squashfs-root"
  fi
fi

if [ -z "$PASSWORD" ]; then
  if [ -f "$DATA_DIR/password.txt" ]; then
    PASSWORD="$(head -n1 "$DATA_DIR/password.txt")"
    log "沿用已有访问密码"
  else
    PASSWORD="$(tr -dc 'A-Za-z0-9' </dev/urandom | head -c 10)"
    log "已生成随机访问密码"
  fi
fi
runuser -u "$SERVICE_USER" -- env ZERROR_ROOT="$PREFIX" ZERROR_WEB_DATA="$DATA_DIR" \
  "$PREFIX/bin/zerror-fnos" passwd "$PASSWORD" >/dev/null 2>&1 \
  || "$PREFIX/bin/zerror-fnos" passwd "$PASSWORD" >/dev/null
printf '%s\n' "$PASSWORD" >"$DATA_DIR/password.txt"
chown "$SERVICE_USER:$SERVICE_USER" "$DATA_DIR/password.txt"
chmod 600 "$DATA_DIR/password.txt"
# 纯 Web 模式：把所有启动路径都指向内置前端，避免退化成 VNC 模式。
WEB_ENV=""
if [ "$WEB_MODE" = "1" ]; then
  export ZERROR_WEB_APP="${PREFIX}/share/webapp"
  WEB_ENV="Environment=ZERROR_WEB_APP=${PREFIX}/share/webapp
"
fi

cat >"/etc/systemd/system/${SERVICE_NAME}.service" <<EOF
[Unit]
Description=ZError Web (browser accessible ZError)
After=network.target

[Service]
Type=simple
User=${SERVICE_USER}
Group=${SERVICE_USER}
Environment=ZERROR_ROOT=${PREFIX}
Environment=ZERROR_WEB_DATA=${DATA_DIR}
Environment=ZERROR_WEB_PORT=${PORT}
Environment=ZERROR_WEB_BIND=0.0.0.0
${WEB_ENV}Environment=HOME=${DATA_DIR}/home
ExecStart=${PREFIX}/bin/zerror-fnos run
Restart=always
RestartSec=3
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF

cat >"/usr/local/bin/zerror-web" <<EOF
#!/bin/bash
export ZERROR_ROOT="${PREFIX}"
export ZERROR_WEB_DATA="${DATA_DIR}"
export ZERROR_WEB_PORT="${PORT}"
export ZERROR_WEB_BIND=0.0.0.0
[ -n "${ZERROR_WEB_APP:-}" ] && export ZERROR_WEB_APP
cmd="\${1:-status}"
case "\$cmd" in
  logs) exec tail -n 200 -f "${DATA_DIR}/logs/runtime.log" ;;
  url)  exec "${PREFIX}/bin/zerror-fnos" url ;;
  start|stop|restart)
    if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
      exec systemctl "\$cmd" ${SERVICE_NAME}
    fi
    ;;
esac
exec "${PREFIX}/bin/zerror-fnos" "\$@"
EOF
chmod +x /usr/local/bin/zerror-web

if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  systemctl daemon-reload
  systemctl enable "$SERVICE_NAME" >/dev/null 2>&1 || true
  systemctl restart "$SERVICE_NAME"
  sleep 2
  systemctl --no-pager --lines=0 status "$SERVICE_NAME" >/dev/null 2>&1 || warn "服务状态异常，请查看 journalctl -u $SERVICE_NAME"
else
  warn "未检测到 systemd，使用后台进程启动。"
  runuser -u "$SERVICE_USER" -- env ZERROR_ROOT="$PREFIX" ZERROR_WEB_DATA="$DATA_DIR" \
    ZERROR_WEB_PORT="$PORT" ZERROR_WEB_BIND=0.0.0.0 ${ZERROR_WEB_APP:+ZERROR_WEB_APP="$ZERROR_WEB_APP"} \
    "$PREFIX/bin/zerror-fnos" run >/dev/null 2>&1 &
  sleep 3
fi

IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
[ -n "$IP" ] || IP="<服务器IP>"
cat <<EOF

============================================================
 ZError Web 安装完成
------------------------------------------------------------
 访问地址: http://${IP}:${PORT}/
 访问密码: ${PASSWORD}
 数据目录: ${DATA_DIR}
 程序目录: ${PREFIX}

 常用命令:
   sudo systemctl status ${SERVICE_NAME}
   sudo systemctl restart ${SERVICE_NAME}
   sudo zerror-web passwd            # 修改网页密码
   sudo zerror-web logs              # 查看日志
   sudo zerror-web stop|start        # 手动启停
   sudo journalctl -u ${SERVICE_NAME} -f

 如启用了防火墙，请放行 TCP ${PORT} 端口。
 注意: 请仅在可信网络中使用，并通过 HTTPS 反向代理或 VPN 保护访问。
============================================================
EOF
