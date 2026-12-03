#!/bin/bash
# Shared helpers for the fnOS lifecycle scripts.
set -u

APP_ROOT="${TRIM_APPDEST:-/var/apps/zerror/target}/server"
DATA_DIR="${TRIM_PKGVAR:-/var/apps/zerror/var}/web"
TRIM_APPVER="${TRIM_APPVER:-2.3.1}"

python_bin() {
  if [ -x /var/apps/python312/target/bin/python3 ]; then
    echo /var/apps/python312/target/bin/python3
  elif command -v python3 >/dev/null 2>&1; then
    command -v python3
  elif [ -x /var/apps/python311/target/bin/python3 ]; then
    echo /var/apps/python311/target/bin/python3
  else
    echo python3
  fi
}

prepare_runtime() {
  mkdir -p "$DATA_DIR" "$DATA_DIR/home" "$DATA_DIR/logs" "$DATA_DIR/tmp"
  chmod 700 "$DATA_DIR" 2>/dev/null || true
  chmod +x "$APP_ROOT/zerror-web" "$APP_ROOT/launch.sh" "$APP_ROOT/bin/"* 2>/dev/null || true

  if [ ! -x "$DATA_DIR/app/AppRun" ] || [ "$(cat "$DATA_DIR/app/.version" 2>/dev/null)" != "$TRIM_APPVER" ]; then
    echo "正在展开 ZError 运行文件 ..."
    rm -rf "$DATA_DIR/app.tmp" "$DATA_DIR/squashfs-root"
    if ( cd "$DATA_DIR" && "$APP_ROOT/App/ZError.AppImage" --appimage-extract >/dev/null 2>&1 ); then
      mv "$DATA_DIR/squashfs-root" "$DATA_DIR/app.tmp" 2>/dev/null || true
      rm -rf "$DATA_DIR/app"
      mv "$DATA_DIR/app.tmp" "$DATA_DIR/app" 2>/dev/null || true
      printf '%s\n' "$TRIM_APPVER" >"$DATA_DIR/app/.version"
    else
      echo "无法展开 ZError 运行文件，请检查安装空间。" >"${TRIM_TEMP_LOGFILE:-/dev/null}"
      return 1
    fi
  fi
  return 0
}
