#!/bin/bash
# Shared helpers for the fnOS lifecycle scripts.
#
# The application is a single static Go binary at target/server/bin/zerror-fnos.
# It supervises Xvfb + ZError + x11vnc and serves the web gateway, so these
# scripts only handle directories, the first-run AppImage extraction, PID
# bookkeeping and the fnOS gateway socket.
set -u

APP_ROOT="${TRIM_APPDEST:-/var/apps/zerror/target}/server"
DATA_DIR="${TRIM_PKGVAR:-/var/apps/zerror/var}/web"
GATEWAY_SOCKET="${TRIM_APPDEST:-/var/apps/zerror/target}/app.sock"
GATEWAY_PREFIX="/app/zerror"
TRIM_APPVER="${TRIM_APPVER:-2.4.0}"

PID_FILE="$DATA_DIR/instance.pid"
BIN="$APP_ROOT/bin/zerror-fnos"

log() {
  echo "[zerror] $*"
}

ensure_dirs() {
  mkdir -p "$DATA_DIR" "$DATA_DIR/home" "$DATA_DIR/logs" \
           "$DATA_DIR/tmp" "$DATA_DIR/secure" "$DATA_DIR/uploads" 2>/dev/null || true
  chmod 700 "$DATA_DIR" 2>/dev/null || true
  chmod 755 "$DATA_DIR/uploads" 2>/dev/null || true
  # The gateway socket must be reachable by the fnOS gateway user.
  mkdir -p "$(dirname "$GATEWAY_SOCKET")" 2>/dev/null || true
  chmod +x "$APP_ROOT/bin/"* 2>/dev/null || true
}

# prepare_runtime extracts the bundled AppImage once per application version.
prepare_runtime() {
  if [ -x "$DATA_DIR/app/AppRun" ] && [ "$(cat "$DATA_DIR/app/.version" 2>/dev/null)" = "$TRIM_APPVER" ]; then
    return 0
  fi
  if [ ! -x "$APP_ROOT/App/ZError.AppImage" ]; then
    echo "安装包缺少 ZError 运行文件。" >"${TRIM_TEMP_LOGFILE:-/dev/null}"
    return 1
  fi
  log "正在展开 ZError 运行文件（首次约 10-20 秒）..."
  rm -rf "$DATA_DIR/squashfs-root" "$DATA_DIR/app.tmp"
  if ( cd "$DATA_DIR" && "$APP_ROOT/App/ZError.AppImage" --appimage-extract >/dev/null 2>&1 ); then
    mv "$DATA_DIR/squashfs-root" "$DATA_DIR/app.tmp" 2>/dev/null || true
    rm -rf "$DATA_DIR/app"
    mv "$DATA_DIR/app.tmp" "$DATA_DIR/app" 2>/dev/null || true
    printf '%s\n' "$TRIM_APPVER" >"$DATA_DIR/app/.version"
    return 0
  fi
  echo "无法展开 ZError 运行文件，请检查安装空间是否充足。" >"${TRIM_TEMP_LOGFILE:-/dev/null}"
  return 1
}

export_env() {
  export ZERROR_ROOT="$APP_ROOT"
  export ZERROR_WEB_DATA="$DATA_DIR"
  export ZERROR_WEB_PORT="${TRIM_SERVICE_PORT:-0}"
  export ZERROR_WEB_BIND="127.0.0.1"
  export ZERROR_WEB_SOCKET="$GATEWAY_SOCKET"
  export ZERROR_WEB_PREFIX="$GATEWAY_PREFIX"
  export ZERROR_GATEWAY=1
}

is_running() {
  [ -f "$PID_FILE" ] || return 1
  local pid
  pid="$(head -n1 "$PID_FILE" 2>/dev/null | tr -d '[:space:]')"
  [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null
}

start_service() {
  export_env
  log "启动 ZError（数据目录 $DATA_DIR）"
  setsid nohup "$BIN" run >>"$DATA_DIR/logs/service.log" 2>&1 &
  echo $! >"$PID_FILE"

  local i
  for i in $(seq 1 60); do
    sleep 1
    if ! is_running; then
      log "启动失败，日志：$DATA_DIR/logs/service.log"
      tail -n 20 "$DATA_DIR/logs/service.log" >"${TRIM_TEMP_LOGFILE:-/dev/null}" 2>/dev/null || true
      return 1
    fi
    if [ -S "$GATEWAY_SOCKET" ]; then
      log "已启动（网关 socket $GATEWAY_SOCKET）"
      return 0
    fi
  done
  log "已启动，但网关 socket 尚未就绪，请查看日志"
  return 0
}

stop_service() {
  if [ ! -f "$PID_FILE" ]; then
    rm -f "$GATEWAY_SOCKET" 2>/dev/null || true
    return 0
  fi
  local pid
  pid="$(head -n1 "$PID_FILE" 2>/dev/null | tr -d '[:space:]')"
  if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
    kill -TERM "$pid" 2>/dev/null || true
    local i
    for i in $(seq 1 20); do
      kill -0 "$pid" 2>/dev/null || break
      sleep 1
    done
    kill -KILL "$pid" 2>/dev/null || true
  fi
  rm -f "$PID_FILE" "$GATEWAY_SOCKET" 2>/dev/null || true
  return 0
}
