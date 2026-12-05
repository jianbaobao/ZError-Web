#!/bin/bash
# ZError Web supervisor: Xvfb + ZError desktop app + x11vnc + noVNC gateway.
# Runs in the foreground; systemd or `zerror-web start` keeps it alive.
set -u

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DATA_DIR="${ZERROR_WEB_DATA:-$ROOT/data}"
PORT="${ZERROR_WEB_PORT:-6080}"
BIND="${ZERROR_WEB_BIND:-0.0.0.0}"
SOCKET="${ZERROR_WEB_SOCKET:-}"
PREFIX="${ZERROR_WEB_PREFIX:-}"
SCREEN="${ZERROR_SCREEN:-1440x900}"
SCREEN_W="${SCREEN%x*}"
SCREEN_H="${SCREEN#*x}"

mkdir -p "$DATA_DIR" "$DATA_DIR/logs" "$DATA_DIR/tmp" "$DATA_DIR/home" "$DATA_DIR/app"
chmod 700 "$DATA_DIR" 2>/dev/null || true
echo $$ >"$DATA_DIR/launch.pid"
export HOME="$DATA_DIR/home"
export XDG_DATA_HOME="$HOME/.local/share"
export XDG_CONFIG_HOME="$HOME/.config"
export XDG_CACHE_HOME="$HOME/.cache"
export XDG_RUNTIME_DIR="$DATA_DIR/run"
export TMPDIR="$DATA_DIR/tmp"
mkdir -p "$XDG_DATA_HOME" "$XDG_CONFIG_HOME" "$XDG_CACHE_HOME" "$XDG_RUNTIME_DIR"
chmod 700 "$XDG_RUNTIME_DIR" 2>/dev/null || true

APP_DIR="$DATA_DIR/app"
if [ ! -x "$APP_DIR/AppRun" ]; then
  echo "[launch] extracting ZError runtime, this only happens once ..."
  rm -rf "$DATA_DIR/app.tmp"
  ( cd "$DATA_DIR" && rm -rf squashfs-root && "$ROOT/App/ZError.AppImage" --appimage-extract >/dev/null 2>&1 && mv squashfs-root app.tmp && rm -rf app && mv app.tmp app ) || {
    echo "[launch] ERROR: cannot extract ZError AppImage" >&2
    exit 1
  }
fi

export PATH="$ROOT/bin:$PATH"
export LD_LIBRARY_PATH="$ROOT/lib:$APP_DIR/usr/lib:$APP_DIR/usr/lib/x86_64-linux-gnu${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
export FONTCONFIG_PATH="$ROOT/etc/fonts"
export FONTCONFIG_FILE="$ROOT/etc/fonts/fonts.conf"
export XDG_DATA_DIRS="$ROOT/share:/usr/share:${XDG_DATA_DIRS:-}"
export XKB_CONFIG_ROOT="$ROOT/share/X11/xkb"
export LIBGL_ALWAYS_SOFTWARE=1
export MESA_LOADER_DRIVER_OVERRIDE=swrast
export GALLIUM_DRIVER=llvmpipe
export EGL_PLATFORM=x11
export LIBGL_DRIVERS_PATH="$ROOT/lib/dri"
export __EGL_VENDOR_LIBRARY_FILENAMES="$ROOT/etc/glvnd/egl_vendor.d/50_mesa.json"
export __GLX_VENDOR_LIBRARY_NAME=mesa
export WEBKIT_DISABLE_COMPOSITING_MODE=1
export WEBKIT_DISABLE_DMABUF_RENDERER=1
export GDK_BACKEND=x11
export NO_AT_BRIDGE=1
export GTK_USE_PORTAL=0
export GSETTINGS_BACKEND=memory
export MALLOC_ARENA_MAX=2
unset WAYLAND_DISPLAY XDG_SESSION_TYPE
export LANG="${LANG:-C.UTF-8}"

APP_LOG="$DATA_DIR/logs/app.log"
XVFB_LOG="$DATA_DIR/logs/xvfb.log"
VNC_LOG="$DATA_DIR/logs/x11vnc.log"
SERVER_LOG="$DATA_DIR/logs/server.log"
rotate() {
  for file in "$1"; do
    if [ -f "$file" ] && [ "$(stat -c%s "$file" 2>/dev/null || echo 0)" -gt 5242880 ]; then
      mv -f "$file" "$file.1" 2>/dev/null || true
    fi
  done
}
rotate "$APP_LOG"; rotate "$XVFB_LOG"; rotate "$VNC_LOG"; rotate "$SERVER_LOG"

STOPPING=0
XVFB_PID=""
VNC_PID=""
SERVER_PID=""
APP_PID=""
APP_WATCH_PID=""

cleanup() {
  STOPPING=1
  echo "[launch] stopping ..."
  [ -n "$APP_PID" ] && kill "$APP_PID" 2>/dev/null || true
  [ -n "$APP_WATCH_PID" ] && kill "$APP_WATCH_PID" 2>/dev/null || true
  [ -n "$VNC_PID" ] && kill "$VNC_PID" 2>/dev/null || true
  [ -n "$SERVER_PID" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "$XVFB_PID" ] && kill "$XVFB_PID" 2>/dev/null || true
  sleep 1
  [ -n "$APP_PID" ] && kill -9 "$APP_PID" 2>/dev/null || true
  [ -n "$APP_WATCH_PID" ] && kill -9 "$APP_WATCH_PID" 2>/dev/null || true
  [ -n "$VNC_PID" ] && kill -9 "$VNC_PID" 2>/dev/null || true
  [ -n "$SERVER_PID" ] && kill -9 "$SERVER_PID" 2>/dev/null || true
  [ -n "$XVFB_PID" ] && kill -9 "$XVFB_PID" 2>/dev/null || true
  [ -n "${DISPLAY_NUM:-}" ] && rm -f "/tmp/.X${DISPLAY_NUM}-lock" 2>/dev/null || true
  rm -f "$DATA_DIR/launch.pid" 2>/dev/null || true
  exit 0
}
trap cleanup INT TERM

find_display() {
  local n
  for n in $(seq 99 130); do
    if [ ! -e "/tmp/.X11-unix/X${n}" ] && [ ! -e "/tmp/.X${n}-lock" ]; then
      echo "$n"
      return 0
    fi
  done
  return 1
}

DISPLAY_NUM="$(find_display)" || { echo "[launch] no free X display" >&2; exit 1; }
export DISPLAY=":${DISPLAY_NUM}"

# Xvfb (Xorg) calls /usr/bin/xkbcomp by an absolute path.  The bundled Xvfb is
# patched to use /dev/shm instead, so the keymap compiler travels with us.
if [ -L /dev/shm/xkbcomp ] && [ ! -O /dev/shm/xkbcomp ]; then
  rm -f /dev/shm/xkbcomp 2>/dev/null || true
fi
ln -sfn "$ROOT/bin/xkbcomp" /dev/shm/xkbcomp 2>/dev/null || true

echo "[launch] starting Xvfb :${DISPLAY_NUM} ${SCREEN}"
Xvfb ":${DISPLAY_NUM}" -screen 0 "${SCREEN}x24" -nolisten tcp -xkbdir "$ROOT/share/X11/xkb" >>"$XVFB_LOG" 2>&1 &
XVFB_PID=$!
sleep 2
if ! kill -0 "$XVFB_PID" 2>/dev/null; then
  echo "[launch] Xvfb failed, see $XVFB_LOG" >&2
  cleanup
fi

run_app() {
  while [ "$STOPPING" = "0" ]; do
    echo "[launch] starting ZError app"
    "$APP_DIR/AppRun" >>"$APP_LOG" 2>&1 &
    APP_PID=$!
    wait "$APP_PID"
    APP_PID=""
    [ "$STOPPING" = "1" ] && break
    echo "[launch] ZError exited, restarting in 2s"
    sleep 2
  done
}
run_app &
APP_WATCH_PID=$!

# Wait for the real application window and make it fill the virtual screen.
echo "[launch] waiting for ZError window"
WINDOW=""
find_window() {
  local w
  for w in $(xdotool search --name "ZError" 2>/dev/null); do
    eval "$(xdotool getwindowgeometry --shell "$w" 2>/dev/null)" || continue
    if [ "${WIDTH:-0}" -ge 640 ] && [ "${HEIGHT:-0}" -ge 480 ]; then
      echo "$w"
      return 0
    fi
  done
  for w in $(xdotool search --onlyvisible --class "zerror" 2>/dev/null); do
    eval "$(xdotool getwindowgeometry --shell "$w" 2>/dev/null)" || continue
    if [ "${WIDTH:-0}" -ge 640 ] && [ "${HEIGHT:-0}" -ge 480 ]; then
      echo "$w"
      return 0
    fi
  done
  for w in $(xdotool search --onlyvisible --class "." 2>/dev/null); do
    eval "$(xdotool getwindowgeometry --shell "$w" 2>/dev/null)" || continue
    if [ "${WIDTH:-0}" -ge 640 ] && [ "${HEIGHT:-0}" -ge 480 ]; then
      echo "$w"
      return 0
    fi
  done
  return 1
}
for _ in $(seq 1 25); do
  sleep 1
  WINDOW="$(find_window)" && break
done
if [ -n "$WINDOW" ]; then
  xdotool windowmove "$WINDOW" 0 0
  xdotool windowsize "$WINDOW" "$SCREEN_W" "$SCREEN_H"
  xdotool windowfocus "$WINDOW" 2>/dev/null || true
  xdotool mousemove $((SCREEN_W / 2)) $((SCREEN_H / 2)) 2>/dev/null || true
  echo "[launch] window $WINDOW resized to ${SCREEN_W}x${SCREEN_H}"
else
  echo "[launch] warning: ZError window not detected yet"
fi

# The app restores its own preferred size shortly after startup; keep fitting it
# to the virtual screen for a while so the browser always shows the full UI.
fit_window() {
  local i w
  for i in $(seq 1 120); do
    sleep 1
    w="$(find_window)" || continue
    xdotool windowmove "$w" 0 0 2>/dev/null || true
    xdotool windowsize "$w" "$SCREEN_W" "$SCREEN_H" 2>/dev/null || true
  done
}
fit_window &

VNC_PORT=""
for p in $(seq 5900 5940); do
  if ! (exec 3<>"/dev/tcp/127.0.0.1/${p}") 2>/dev/null; then
    VNC_PORT="$p"
    break
  fi
done
if [ -z "$VNC_PORT" ]; then
  echo "[launch] no free VNC port" >&2
  cleanup
fi
echo "[launch] starting x11vnc on 127.0.0.1:${VNC_PORT}"
x11vnc -display ":${DISPLAY_NUM}" -rfbport "$VNC_PORT" -localhost -forever -shared \
  -nopw -noxdamage -repeat -wait 30 -defer 30 -speeds lan -ncache 0 \
  >>"$VNC_LOG" 2>&1 &
VNC_PID=$!
sleep 2
if ! kill -0 "$VNC_PID" 2>/dev/null; then
  echo "[launch] x11vnc failed, see $VNC_LOG" >&2
  cleanup
fi

echo "[launch] starting web gateway (port ${PORT}, socket ${SOCKET:-none}, prefix ${PREFIX:-/})"
SERVER_ARGS=(--bind "$BIND" --port "$PORT"
  --vnc-host 127.0.0.1 --vnc-port "$VNC_PORT"
  --root "$ROOT/share/novnc" --data "$DATA_DIR")
if [ -n "$SOCKET" ]; then
  SERVER_ARGS+=(--unix-socket "$SOCKET" --prefix "$PREFIX" --gateway)
fi
python3 "$ROOT/server.py" "${SERVER_ARGS[@]}" >>"$SERVER_LOG" 2>&1 &
SERVER_PID=$!
sleep 1
if ! kill -0 "$SERVER_PID" 2>/dev/null; then
  echo "[launch] web gateway failed, see $SERVER_LOG" >&2
  cleanup
fi

wait "$SERVER_PID"
echo "[launch] web gateway exited"
cleanup
