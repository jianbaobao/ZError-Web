#!/usr/bin/env python3
"""Add ZError-only controls to noVNC pages.

* vnc.html: floating "upload / logout" buttons for the standalone (password) mode.
* vnc_lite.html: embedded fnOS window mode - no noVNC toolbar, a small
  clipboard/upload/fullscreen bar, and a __ZERROR_BASE__ placeholder that the
  gateway replaces with /app/zerror/ (or / when running on a port).
"""
import sys
from pathlib import Path

VNC_HTML_INJECT = """
<div id="zerror-tools">
  <a href="/upload" target="_blank" rel="noopener">上传文件</a>
  <a href="/logout">退出登录</a>
</div>
<style>
  #zerror-tools {
    position: fixed; right: 14px; bottom: 14px; z-index: 2147483000;
    display: flex; gap: 8px;
    font: 13px/1.4 -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC",
          "Microsoft YaHei", "Noto Sans CJK SC", sans-serif;
  }
  #zerror-tools a {
    display: inline-block; padding: 7px 12px; border-radius: 999px;
    background: rgba(17, 24, 39, .74); color: #fff; text-decoration: none;
    border: 1px solid rgba(255, 255, 255, .18);
    box-shadow: 0 4px 16px rgba(0, 0, 0, .18);
    -webkit-backdrop-filter: blur(8px); backdrop-filter: blur(8px);
  }
  #zerror-tools a:hover { background: rgba(17, 24, 39, .9); }
</style>
"""

LITE_CSS = """
        html, body { background: #f5f6f8; }
        #top_bar { display: none !important; }
        #sendCtrlAltDelButton { display: none !important; }
        #screen { background: #f5f6f8; }
        #zerror-bar {
            position: fixed; right: 14px; bottom: 14px; z-index: 2147483000;
            display: flex; gap: 8px; align-items: center;
            font: 13px/1.4 -apple-system, BlinkMacSystemFont, "Segoe UI",
                  "PingFang SC", "Microsoft YaHei", "Noto Sans CJK SC", sans-serif;
        }
        #zerror-bar button {
            border: 1px solid rgba(15, 23, 42, .1); border-radius: 999px;
            padding: 7px 13px; background: rgba(255, 255, 255, .92); color: #334155;
            box-shadow: 0 4px 16px rgba(30, 41, 59, .12); cursor: pointer;
            -webkit-backdrop-filter: blur(8px); backdrop-filter: blur(8px);
        }
        #zerror-bar button:hover { background: #fff; color: #0f172a; }
        #zerror-status {
            position: fixed; left: 50%; top: 10px; transform: translateX(-50%);
            z-index: 2147483000; padding: 5px 12px; border-radius: 999px;
            background: rgba(15, 23, 42, .72); color: #fff; font: 12px/1.4
            -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", sans-serif;
            pointer-events: none; opacity: 0; transition: opacity .25s;
        }
        #zerror-clip {
            position: fixed; left: 50%; bottom: 64px; transform: translateX(-50%);
            z-index: 2147483001; width: min(560px, calc(100% - 28px));
            background: #fff; border: 1px solid rgba(15, 23, 42, .12);
            border-radius: 14px; box-shadow: 0 18px 50px rgba(15, 23, 42, .22);
            padding: 12px; display: none;
        }
        #zerror-clip textarea {
            width: 100%; height: 96px; resize: vertical; border: 1px solid #d7dce5;
            border-radius: 9px; padding: 9px 10px; font: 14px/1.5 inherit;
            box-sizing: border-box; outline: none;
        }
        #zerror-clip textarea:focus { border-color: #f0ac1c; box-shadow: 0 0 0 3px rgba(240,172,28,.15); }
        #zerror-clip .row { display: flex; justify-content: flex-end; gap: 8px; margin-top: 9px; }
        #zerror-clip .row button { border: 0; border-radius: 8px; padding: 7px 14px; cursor: pointer; }
        #zerror-clip .primary { background: #f2ab16; color: #3d2a00; font-weight: 700; }
        #zerror-clip .ghost { background: #f1f3f7; color: #475569; }
"""

LITE_HTML = """
<div id="zerror-status">正在连接 ZError...</div>
<div id="zerror-clip">
  <textarea id="zerror-clip-text" placeholder="在本地复制中文，粘贴到这里，再点“发送到 ZError”"></textarea>
  <div class="row">
    <button class="ghost" id="zerror-clip-close" type="button">关闭</button>
    <button class="primary" id="zerror-clip-send" type="button">发送到 ZError</button>
  </div>
</div>
<div id="zerror-bar">
  <button id="zerror-clip-open" type="button">粘贴</button>
  <button id="zerror-upload" type="button">上传</button>
  <button id="zerror-fullscreen" type="button">全屏</button>
</div>
"""

LITE_JS = """
        // ---- ZError embedded UI -------------------------------------------
        const zerrorBase = document.baseURI;
        const zerrorStatus = document.getElementById('zerror-status');
        const zerrorBar = document.getElementById('zerror-bar');
        const zerrorClip = document.getElementById('zerror-clip');
        const zerrorClipText = document.getElementById('zerror-clip-text');
        const zerrorClipOpen = document.getElementById('zerror-clip-open');
        const zerrorClipSend = document.getElementById('zerror-clip-send');
        const zerrorClipClose = document.getElementById('zerror-clip-close');
        const zerrorUpload = document.getElementById('zerror-upload');
        const zerrorFullscreen = document.getElementById('zerror-fullscreen');

        function zerrorShowStatus(text) {
            zerrorStatus.textContent = text;
            zerrorStatus.style.opacity = text ? '1' : '0';
        }
        function zerrorHideStatusSoon() {
            window.setTimeout(() => { zerrorStatus.style.opacity = '0'; }, 2500);
        }
        zerrorClipOpen.onclick = () => {
            zerrorClip.style.display = 'block';
            zerrorClipText.focus();
        };
        zerrorClipClose.onclick = () => { zerrorClip.style.display = 'none'; };
        zerrorClipSend.onclick = () => {
            rfb.clipboardPasteFrom(zerrorClipText.value);
            zerrorClip.style.display = 'none';
            zerrorShowStatus('已发送剪贴板');
            zerrorHideStatusSoon();
        };
        zerrorUpload.onclick = () => {
            window.open(new URL('upload', zerrorBase).href, '_blank');
        };
        zerrorFullscreen.onclick = () => {
            const root = document.documentElement;
            if (document.fullscreenElement) {
                document.exitFullscreen().catch(() => {});
            } else if (root.requestFullscreen) {
                root.requestFullscreen().catch(() => {});
            }
        };

        rfb.addEventListener('clipboard', (event) => {
            zerrorClipText.value = event.detail.text || '';
        });
        rfb.addEventListener('connect', () => {
            zerrorShowStatus('已连接 ZError');
            zerrorHideStatusSoon();
        });
        rfb.addEventListener('disconnect', () => {
            zerrorShowStatus('连接断开，正在重连...');
        });
"""


def patch_vnc_html(page: Path) -> None:
    html = page.read_text("utf-8")
    if "zerror-tools" in html:
        print("already patched", page)
        return
    if "</body>" not in html:
        raise SystemExit(f"vnc.html has no </body> marker: {page}")
    page.write_text(html.replace("</body>", VNC_HTML_INJECT + "</body>", 1), "utf-8")
    print("patched", page)


def patch_vnc_lite(page: Path) -> None:
    html = page.read_text("utf-8")
    if "zerror-bar" in html:
        print("already patched", page)
        return
    if "<head>" not in html:
        raise SystemExit(f"vnc_lite.html has no <head>: {page}")
    html = html.replace("<head>", "<head>\n    <base href=\"__ZERROR_BASE__\">", 1)
    html = html.replace("readQueryVariable('path', 'websockify')",
                        "readQueryVariable('path', '__ZERROR_WS__')", 1)
    html = html.replace("</style>", LITE_CSS + "    </style>", 1)
    if "</script>" not in html:
        raise SystemExit(f"vnc_lite.html has no </script>: {page}")
    html = html.replace("</script>", LITE_JS + "    </script>", 1)
    html = html.replace("</body>", LITE_HTML + "</body>", 1)
    html = html.replace("<title>noVNC</title>", "<title>ZError</title>", 1)
    page.write_text(html, "utf-8")
    print("patched", page)


def main() -> int:
    if len(sys.argv) != 2:
        print("usage: patch-novnc.py <novnc-dir>", file=sys.stderr)
        return 2
    root = Path(sys.argv[1])
    patch_vnc_html(root / "vnc.html")
    patch_vnc_lite(root / "vnc_lite.html")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
