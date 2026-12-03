#!/bin/bash
# ZError Web one-line installer (downloads the latest GitHub release).
# Usage: curl -fsSL .../install-remote.sh | sudo bash
set -euo pipefail

REPO="${ZERROR_REPO:-jianbaobao/ZError-Web}"
ASSET="ZError-Web-linux-x86_64.run"
URL="https://github.com/${REPO}/releases/latest/download/${ASSET}"

if [ "$(id -u)" != "0" ]; then
  echo "请使用 root 运行：curl -fsSL ... | sudo bash" >&2
  exit 1
fi
if [ "$(uname -m)" != "x86_64" ]; then
  echo "当前仅提供 x86_64 版本，当前架构: $(uname -m)" >&2
  exit 1
fi

TMP_DIR="$(mktemp -d /tmp/zerror-install.XXXXXX)"
trap 'rm -rf "$TMP_DIR"' EXIT
echo "[ZError] 从 GitHub 下载安装包（约 250 MB）..."
if command -v curl >/dev/null 2>&1; then
  curl -fL --retry 3 --progress-bar -o "$TMP_DIR/zerror.run" "$URL"
elif command -v wget >/dev/null 2>&1; then
  wget -O "$TMP_DIR/zerror.run" "$URL"
else
  echo "需要 curl 或 wget" >&2
  exit 1
fi
chmod +x "$TMP_DIR/zerror.run"
"$TMP_DIR/zerror.run" "$@"
