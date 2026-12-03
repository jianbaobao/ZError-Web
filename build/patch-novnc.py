#!/usr/bin/env python3
"""Add small ZError-only controls to the noVNC page (upload / logout)."""
import sys
from pathlib import Path

INJECT = """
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


def main() -> int:
    if len(sys.argv) != 2:
        print("usage: patch-novnc.py <novnc-dir>", file=sys.stderr)
        return 2
    page = Path(sys.argv[1]) / "vnc.html"
    html = page.read_text("utf-8")
    if "zerror-tools" not in html:
        if "</body>" not in html:
            print("vnc.html has no </body> marker", file=sys.stderr)
            return 1
        html = html.replace("</body>", INJECT + "</body>", 1)
        page.write_text(html, "utf-8")
        print("patched", page)
    else:
        print("already patched", page)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
