#!/bin/bash
# ZError Web installer for Debian / Ubuntu Linux servers.
# Usage:
#   sudo ./install.sh [--bundle DIR] [--port 6080] [--password PASS] [--prefix /opt/zerror-web]
set -euo pipefail

BUNDLE_DIR=""
PORT="6080"
PASSWORD=""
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
    --password) PASSWORD="${2:-}"; shift 2 ;;
    --prefix) PREFIX="${2:-}"; shift 2 ;;
    --data) DATA_DIR="${2:-}"; shift 2 ;;
    -h|--help)
      cat <<'EOF'
用法: sudo ./install.sh [选项]
  --bundle DIR     包含 App/ bin/ lib/ share/ 的运行时目录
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
command -v python3 >/dev/null 2>&1 || die "缺少 python3，请先安装 Python 3.8+"

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
if [ -z "$BUNDLE_DIR" ]; then
  if [ -f "$SCRIPT_DIR/bundle/launch.sh" ]; then
    BUNDLE_DIR="$SCRIPT_DIR/bundle"
  elif [ -f "$SCRIPT_DIR/launch.sh" ]; then
    BUNDLE_DIR="$SCRIPT_DIR"
  else
    die "找不到运行时文件，请使用 --bundle 指定目录"
  fi
fi
[ -f "$BUNDLE_DIR/launch.sh" ] || die "运行时目录不完整: $BUNDLE_DIR"

if command -v apt-get >/dev/null 2>&1; then
  log "安装依赖（失败时使用包内自带运行时）..."
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq || warn "apt update 失败，继续使用内置组件"
  apt-get install -y -qq --no-install-recommends \
    xvfb x11vnc xdotool python3 fonts-noto-cjk ca-certificates curl >/dev/null 2>&1 \
    || warn "系统依赖安装失败，继续使用包内自带组件"
else
  warn "未检测到 apt-get，跳过系统依赖安装，使用包内自带组件"
fi
log "依赖准备完成"

if ! id "$SERVICE_USER" >/dev/null 2>&1; then
  log "创建系统用户 $SERVICE_USER ..."
  useradd --system --user-group --home-dir "$DATA_DIR" --shell /usr/sbin/nologin "$SERVICE_USER"
fi

log "停止旧服务（如果存在）..."
if command -v systemctl >/dev/null 2>&1 && systemctl list-unit-files | grep -q "^${SERVICE_NAME}.service"; then
  systemctl stop "$SERVICE_NAME" >/dev/null 2>&1 || true
fi
if [ -x "$PREFIX/zerror-web" ]; then
  ZERROR_WEB_DATA="$DATA_DIR" ZERROR_WEB_PORT="$PORT" "$PREFIX/zerror-web" stop >/dev/null 2>&1 || true
fi

log "复制程序到 $PREFIX ..."
mkdir -p "$PREFIX"
# keep the data directory out of the install tree
rm -rf "$PREFIX/App" "$PREFIX/bin" "$PREFIX/lib" "$PREFIX/share" "$PREFIX/etc"
cp -a "$BUNDLE_DIR/App" "$BUNDLE_DIR/bin" "$BUNDLE_DIR/lib" "$BUNDLE_DIR/share" "$BUNDLE_DIR/etc" "$PREFIX/"
cp -a "$BUNDLE_DIR/launch.sh" "$BUNDLE_DIR/server.py" "$BUNDLE_DIR/zerror-web" "$BUNDLE_DIR/VERSION" "$PREFIX/"
if [ -f "$SCRIPT_DIR/uninstall.sh" ]; then
  cp -a "$SCRIPT_DIR/uninstall.sh" "$PREFIX/uninstall.sh"
  chmod +x "$PREFIX/uninstall.sh"
fi
chmod +x "$PREFIX/launch.sh" "$PREFIX/zerror-web" "$PREFIX/bin/"*

mkdir -p "$DATA_DIR" "$DATA_DIR/home" "$DATA_DIR/logs" "$DATA_DIR/tmp"
chown -R "$SERVICE_USER:$SERVICE_USER" "$DATA_DIR"
chmod 700 "$DATA_DIR"
rm -f /dev/shm/xkbcomp 2>/dev/null || true

# Expand the AppImage once so the first page load is fast.
APP_VERSION="$(cat "$PREFIX/VERSION" 2>/dev/null || echo 2.3.1)"
if [ ! -x "$DATA_DIR/app/AppRun" ] || [ "$(cat "$DATA_DIR/app/.version" 2>/dev/null)" != "$APP_VERSION" ]; then
  log "展开 ZError 运行文件（约 10 秒）..."
  if ( cd "$DATA_DIR" && "$PREFIX/App/ZError.AppImage" --appimage-extract >/dev/null 2>&1 ); then
    rm -rf "$DATA_DIR/app"
    mv "$DATA_DIR/squashfs-root" "$DATA_DIR/app"
    printf '%s\n' "$APP_VERSION" >"$DATA_DIR/app/.version"
    chown -R "$SERVICE_USER:$SERVICE_USER" "$DATA_DIR/app"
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
    PASSWORD="$(python3 -c 'import secrets,string; a=string.ascii_letters+string.digits; print("".join(secrets.choice(a) for _ in range(10)))')"
    log "已生成随机访问密码"
  fi
fi
python3 "$PREFIX/server.py" --data "$DATA_DIR" --set-password "$PASSWORD" >/dev/null
chown "$SERVICE_USER:$SERVICE_USER" "$DATA_DIR/web.json" "$DATA_DIR/password.txt"
chmod 600 "$DATA_DIR/web.json" "$DATA_DIR/password.txt"

cat >"/etc/systemd/system/${SERVICE_NAME}.service" <<EOF
[Unit]
Description=ZError Web (browser accessible ZError)
After=network.target

[Service]
Type=simple
User=${SERVICE_USER}
Group=${SERVICE_USER}
Environment=ZERROR_WEB_DATA=${DATA_DIR}
Environment=ZERROR_WEB_PORT=${PORT}
Environment=HOME=${DATA_DIR}/home
ExecStart=${PREFIX}/launch.sh
Restart=always
RestartSec=3
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF

cat >"/usr/local/bin/zerror-web" <<EOF
#!/bin/bash
export ZERROR_WEB_DATA="${DATA_DIR}"
export ZERROR_WEB_PORT="${PORT}"
exec "${PREFIX}/zerror-web" "\$@"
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
  if command -v runuser >/dev/null 2>&1; then
    runuser -u "$SERVICE_USER" -- env ZERROR_WEB_DATA="$DATA_DIR" ZERROR_WEB_PORT="$PORT" "$PREFIX/zerror-web" start
  else
    ZERROR_WEB_DATA="$DATA_DIR" ZERROR_WEB_PORT="$PORT" "$PREFIX/zerror-web" start
  fi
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
