#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""ZError Web gateway.

Serves a password protected login page, the noVNC client and a WebSocket to
RFB proxy.  Only the Python standard library is used so the program runs on
the Python runtime shipped with fnOS (python312) and on any Debian/Ubuntu
server with python3.

Layout expected next to this file:
    ../share/novnc      noVNC static files
    ../share/logo.png   application icon
"""

import argparse
import asyncio
import base64
import hashlib
import hmac
import html
import json
import mimetypes
import os
import re
import secrets
import signal
import socket
import stat
import sys
import time
from pathlib import Path
from urllib.parse import parse_qs, quote

APP_NAME = "ZError"
APP_VERSION = "2.3.1"
COOKIE_NAME = "zerror_session"
COOKIE_MAX_AGE = 30 * 24 * 3600
PBKDF2_ROUNDS = 150_000
MAX_WS_PAYLOAD = 16 * 1024 * 1024
MAX_UPLOAD_BYTES = 200 * 1024 * 1024
STATIC_TYPES = {
    ".html": "text/html; charset=utf-8",
    ".htm": "text/html; charset=utf-8",
    ".js": "text/javascript; charset=utf-8",
    ".mjs": "text/javascript; charset=utf-8",
    ".css": "text/css; charset=utf-8",
    ".json": "application/json; charset=utf-8",
    ".map": "application/json; charset=utf-8",
    ".svg": "image/svg+xml",
    ".png": "image/png",
    ".jpg": "image/jpeg",
    ".jpeg": "image/jpeg",
    ".gif": "image/gif",
    ".webp": "image/webp",
    ".ico": "image/x-icon",
    ".woff": "font/woff",
    ".woff2": "font/woff2",
    ".ttf": "font/ttf",
    ".wasm": "application/wasm",
    ".txt": "text/plain; charset=utf-8",
}


def log(message: str) -> None:
    stamp = time.strftime("%Y-%m-%d %H:%M:%S")
    print(f"[{stamp}] {message}", flush=True)


def hash_password(password: str, salt_hex: str = "") -> tuple:
    salt = bytes.fromhex(salt_hex) if salt_hex else secrets.token_bytes(16)
    digest = hashlib.pbkdf2_hmac("sha256", password.encode("utf-8"), salt, PBKDF2_ROUNDS)
    return salt.hex(), digest.hex()


def password_matches(password: str, salt_hex: str, expected_hex: str) -> bool:
    _, digest = hash_password(password, salt_hex)
    return hmac.compare_digest(digest, expected_hex)


class State:
    """Persistent login state."""

    def __init__(self, data_dir: Path):
        self.data_dir = data_dir
        self.data_dir.mkdir(parents=True, exist_ok=True)
        self.path = data_dir / "web.json"
        self.data = {}
        if self.path.exists():
            try:
                self.data = json.loads(self.path.read_text("utf-8"))
            except Exception as error:  # noqa: BLE001 - keep running with defaults
                log(f"warning: cannot read {self.path}: {error}")
                self.data = {}
        if not self.data.get("secret"):
            self.data["secret"] = secrets.token_hex(32)
        if not self.data.get("salt") or not self.data.get("hash"):
            self.set_password(os.environ.get("ZERROR_WEB_PASSWORD") or "zerror")
        self.save()

    def save(self) -> None:
        tmp = self.path.with_suffix(".tmp")
        tmp.write_text(json.dumps(self.data, indent=2), "utf-8")
        os.chmod(tmp, stat.S_IRUSR | stat.S_IWUSR)
        tmp.replace(self.path)

    def set_password(self, password: str) -> None:
        salt, digest = hash_password(password)
        self.data["salt"] = salt
        self.data["hash"] = digest
        self.data["updated_at"] = int(time.time())
        try:
            self.save()
            secret_file = self.data_dir / "password.txt"
            secret_file.write_text(password + "\n", "utf-8")
            os.chmod(secret_file, stat.S_IRUSR | stat.S_IWUSR)
        except OSError as error:
            log(f"warning: cannot persist password: {error}")

    @property
    def secret(self) -> bytes:
        return bytes.fromhex(self.data["secret"])

    def verify(self, password: str) -> bool:
        return password_matches(password, self.data["salt"], self.data["hash"])

    def cookie_value(self) -> str:
        expires = int(time.time()) + COOKIE_MAX_AGE
        signature = hmac.new(self.secret, str(expires).encode("ascii"), hashlib.sha256).hexdigest()
        return f"{expires}.{signature}"

    def cookie_valid(self, value: str) -> bool:
        try:
            expires_text, signature = value.split(".", 1)
            expires = int(expires_text)
        except (ValueError, AttributeError):
            return False
        if expires < time.time():
            return False
        expected = hmac.new(self.secret, expires_text.encode("ascii"), hashlib.sha256).hexdigest()
        return hmac.compare_digest(signature, expected)


LOGIN_PAGE = """<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{app_name} · 访问验证</title>
<style>
:root {{ color-scheme: light dark; }}
* {{ box-sizing: border-box; }}
body {{
  margin: 0; min-height: 100vh; display: grid; place-items: center;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC",
               "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC", sans-serif;
  background: radial-gradient(circle at 15% 10%, #fff6df 0%, #f7f8fb 42%, #eef1f8 100%);
  color: #1f2937; padding: 24px;
}}
.card {{
  width: min(420px, 100%); background: rgba(255,255,255,.92);
  border: 1px solid rgba(15,23,42,.08); border-radius: 22px;
  box-shadow: 0 24px 70px rgba(30,41,59,.16); padding: 34px 32px 28px;
  backdrop-filter: blur(14px);
}}
.brand {{ display: flex; align-items: center; gap: 12px; margin-bottom: 22px; }}
.logo {{
  width: 46px; height: 46px; border-radius: 13px; background: #f8b62d;
  display: grid; place-items: center; font-weight: 800; font-size: 22px; color: #fff;
  box-shadow: inset 0 1px 0 rgba(255,255,255,.5);
}}
h1 {{ font-size: 20px; margin: 0; letter-spacing: .2px; }}
.sub {{ margin: 4px 0 0; color: #6b7280; font-size: 13px; }}
label {{ display: block; font-size: 13px; color: #4b5563; margin: 18px 0 8px; }}
input[type=password] {{
  width: 100%; padding: 13px 14px; border-radius: 12px; border: 1px solid #d7dce5;
  background: #fff; font-size: 15px; outline: none; transition: border-color .15s, box-shadow .15s;
}}
input[type=password]:focus {{ border-color: #f0ac1c; box-shadow: 0 0 0 4px rgba(240,172,28,.16); }}
button {{
  width: 100%; margin-top: 20px; padding: 13px 16px; border: 0; border-radius: 12px;
  background: linear-gradient(180deg, #ffc84d, #f2ab16); color: #3d2a00;
  font-size: 15px; font-weight: 700; cursor: pointer; box-shadow: 0 8px 20px rgba(242,171,22,.28);
}}
button:active {{ transform: translateY(1px); }}
.error {{
  margin-top: 14px; padding: 10px 12px; border-radius: 10px;
  background: #fff1f0; color: #b42318; font-size: 13px;
}}
.tip {{ margin-top: 18px; color: #8a93a3; font-size: 12px; line-height: 1.7; }}
.foot {{ margin-top: 24px; padding-top: 16px; border-top: 1px solid #eef0f4; color: #9aa3b2; font-size: 12px; display:flex; justify-content:space-between; }}
@media (prefers-color-scheme: dark) {{
  body {{ background: radial-gradient(circle at 15% 10%, #2a2418 0%, #111827 48%, #0b1220 100%); color: #e5e7eb; }}
  .card {{ background: rgba(17,24,39,.88); border-color: rgba(148,163,184,.18); }}
  .sub, label {{ color: #9ca3af; }}
  input[type=password] {{ background:#0f172a; border-color:#334155; color:#e5e7eb; }}
  .foot {{ border-color:#1f2937; color:#6b7280; }}
}}
</style>
</head>
<body>
  <main class="card">
    <div class="brand">
      <div class="logo">Z</div>
      <div>
        <h1>{app_name} 题库</h1>
        <p class="sub">本地部署 · Web 控制台</p>
      </div>
    </div>
    <form method="post" action="login">
      <label for="password">访问密码</label>
      <input id="password" name="password" type="password" autocomplete="current-password"
             placeholder="请输入访问密码" autofocus required>
      {error}
      <button type="submit">进入 ZError</button>
    </form>
    <p class="tip">首次使用请查看部署说明中的初始密码。登录状态会保留 30 天，可在服务器上运行
      <code>zerror-web passwd</code> 修改密码。</p>
    <div class="foot"><span>{app_name} {version}</span><span>Powered by noVNC</span></div>
  </main>
</body>
</html>
"""


UPLOAD_PAGE = """<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>ZError · 文件上传</title>
<style>
:root { color-scheme: light dark; }
* { box-sizing: border-box; }
body {
  margin: 0; min-height: 100vh; padding: 28px 18px;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC",
               "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC", sans-serif;
  background: radial-gradient(circle at 10% 0%, #fff6df 0%, #f6f8fc 45%, #edf1f8 100%);
  color: #1f2937;
}
.wrap { width: min(860px, 100%); margin: 0 auto; }
.card {
  background: rgba(255,255,255,.94); border: 1px solid rgba(15,23,42,.08);
  border-radius: 20px; box-shadow: 0 20px 60px rgba(30,41,59,.12);
  padding: 26px 26px 22px; margin-bottom: 18px;
}
h1 { font-size: 20px; margin: 0 0 6px; }
.sub { color: #6b7280; font-size: 13px; margin: 0 0 20px; line-height: 1.7; }
.row { display: flex; gap: 10px; flex-wrap: wrap; align-items: center; }
input[type=file] { flex: 1; min-width: 220px; }
button, .btn {
  display: inline-block; padding: 10px 16px; border-radius: 10px; border: 0;
  background: linear-gradient(180deg,#ffc84d,#f2ab16); color: #3d2a00;
  font-weight: 700; font-size: 14px; cursor: pointer; text-decoration: none;
}
.btn.ghost { background: #fff; border: 1px solid #d9dee8; color: #374151; font-weight: 600; }
button:active { transform: translateY(1px); }
.path {
  margin-top: 16px; padding: 12px 14px; border-radius: 10px; background: #f8fafc;
  border: 1px dashed #cbd5e1; font-size: 12px; color: #475569; line-height: 1.8;
  word-break: break-all;
}
.path code { background: #eef2f7; padding: 2px 6px; border-radius: 6px; }
table { width: 100%; border-collapse: collapse; font-size: 14px; }
th, td { text-align: left; padding: 10px 8px; border-bottom: 1px solid #eef0f4; }
th { color: #6b7280; font-weight: 500; font-size: 12px; }
td.name { word-break: break-all; }
td.ops { white-space: nowrap; text-align: right; }
td.ops a, td.ops button { font-size: 12px; padding: 6px 10px; margin-left: 6px; }
.message { padding: 10px 12px; border-radius: 10px; background: #ecfdf3; color: #067647; font-size: 13px; margin-bottom: 14px; }
.empty { color: #9aa3b2; font-size: 13px; padding: 14px 0; }
.topbar { display: flex; justify-content: space-between; align-items: center; gap: 10px; margin-bottom: 14px; }
a { color: #b77900; }
@media (prefers-color-scheme: dark) {
  body { background: radial-gradient(circle at 10% 0%, #2a2418 0%, #111827 48%, #0b1220 100%); color: #e5e7eb; }
  .card { background: rgba(17,24,39,.9); border-color: rgba(148,163,184,.18); }
  .sub, th { color: #9ca3af; }
  .btn.ghost { background:#0f172a; border-color:#334155; color:#e5e7eb; }
  .path { background:#0f172a; border-color:#334155; color:#cbd5e1; }
  th, td { border-color:#1f2937; }
}
</style>
</head>
<body>
<div class="wrap">
  <div class="topbar">
    <strong>ZError 文件上传</strong>
    <span><a href="__VNC__">返回 ZError</a> · <a href="__LOGOUT__">退出登录</a></span>
  </div>
  <div class="card">
    <h1>上传文件到 ZError 服务器</h1>
    <p class="sub">ZError 是运行在服务器上的桌面程序，导入题库或文档时请先把文件上传到这里，
      再在 ZError 的文件选择窗口按 <b>Ctrl+L</b> 输入下方目录路径并选择文件。</p>
    __MESSAGE__
    <form method="post" action="__UPLOAD__" enctype="multipart/form-data">
      <div class="row">
        <input type="file" name="files" multiple required>
        <button type="submit">上传</button>
      </div>
    </form>
    <div class="path">上传目录：<code>__UPLOAD_DIR__</code><br>
      提示：单个文件最大 200 MB；上传后文件保存在服务器上，可在下方列表下载或删除。</div>
  </div>
  <div class="card">
    <table>
      <thead><tr><th>文件</th><th>大小</th><th style="text-align:right">操作</th></tr></thead>
      <tbody>__LIST__</tbody>
    </table>
  </div>
</div>
</body>
</html>
"""


class Gateway:
    def __init__(self, args):
        self.args = args
        self.root = Path(args.root).resolve()
        self.data_dir = Path(args.data).resolve()
        self.state = State(self.data_dir)
        self.vnc_host = args.vnc_host
        self.vnc_port = args.vnc_port
        self.prefix = (args.prefix or "").rstrip("/")
        self.gateway = bool(args.gateway)
        self.unix_socket = args.unix_socket or ""
        self.uploads = self.data_dir / "uploads"
        self.uploads.mkdir(parents=True, exist_ok=True)
        os.chmod(self.uploads, stat.S_IRWXU)
        self.failures = {}
        self.sessions = 0

    # ---------------------------- HTTP helpers ----------------------------
    @staticmethod
    def header_block(status: str, headers: dict) -> bytes:
        lines = [f"HTTP/1.1 {status}"]
        for key, value in headers.items():
            lines.append(f"{key}: {value}")
        return ("\r\n".join(lines) + "\r\n\r\n").encode("utf-8")

    async def send(self, writer, status, body=b"", content_type="text/plain; charset=utf-8", extra=None):
        headers = {
            "Content-Type": content_type,
            "Content-Length": str(len(body)),
            "Cache-Control": "no-store",
            "X-Content-Type-Options": "nosniff",
            "Referrer-Policy": "no-referrer",
            "Connection": "close",
        }
        if extra:
            headers.update(extra)
        writer.write(self.header_block(status, headers))
        if body:
            writer.write(body)
        try:
            await writer.drain()
        except (ConnectionError, OSError):
            pass
        writer.close()

    async def send_file(self, writer, path: Path, head=False):
        try:
            data = path.read_bytes()
        except OSError:
            await self.send(writer, "404 Not Found", b"Not found")
            return
        content_type = STATIC_TYPES.get(path.suffix.lower())
        if not content_type:
            content_type = mimetypes.guess_type(str(path))[0] or "application/octet-stream"
        if path.name == "vnc_lite.html":
            try:
                text = data.decode("utf-8")
                text = text.replace("__ZERROR_BASE__", self.base_url())
                ws_path = (self.prefix + "/websockify").lstrip("/") if self.prefix else "websockify"
                text = text.replace("__ZERROR_WS__", ws_path)
                data = text.encode("utf-8")
            except UnicodeDecodeError:
                pass
        await self.send(writer, "200 OK", b"" if head else data, content_type)

    def read_cookie(self, headers) -> str:
        raw = headers.get("cookie", "")
        for part in raw.split(";"):
            key, _, value = part.strip().partition("=")
            if key == COOKIE_NAME:
                return value
        return ""

    def base_url(self) -> str:
        return (self.prefix + "/") if self.prefix else "/"

    def page_url(self, name: str) -> str:
        return self.base_url() + name.lstrip("/")

    def authed(self, headers, from_unix: bool = False) -> bool:
        if self.gateway and from_unix:
            return True
        return self.state.cookie_valid(self.read_cookie(headers))

    def login_page(self, error: str = "") -> bytes:
        error_html = f'<div class="error">{html.escape(error)}</div>' if error else ""
        return LOGIN_PAGE.format(app_name=APP_NAME, version=APP_VERSION, error=error_html).encode("utf-8")

    def upload_page(self, message: str = "") -> bytes:
        rows = []
        try:
            files = sorted(
                [item for item in self.uploads.iterdir() if item.is_file()],
                key=lambda item: item.stat().st_mtime,
                reverse=True,
            )
        except OSError:
            files = []
        for item in files:
            try:
                size = item.stat().st_size
            except OSError:
                continue
            name = item.name
            size_text = f"{size / 1024 / 1024:.1f} MB" if size >= 1024 * 1024 else f"{size / 1024:.0f} KB"
            base = self.base_url()
            rows.append(
                "<tr><td class=\"name\">{}</td><td>{}</td><td class=\"ops\">"
                "<a class=\"btn ghost\" href=\"{}uploads/{}\">下载</a>"
                "<form method=\"post\" action=\"{}upload/delete\" style=\"display:inline\">"
                "<input type=\"hidden\" name=\"name\" value=\"{}\">"
                "<button class=\"btn ghost\" type=\"submit\">删除</button></form></td></tr>".format(
                    html.escape(name), size_text, base, quote(name), base, html.escape(name, quote=True)
                )
            )
        if not rows:
            rows.append('<tr><td colspan="3" class="empty">还没有上传文件。</td></tr>')
        message_html = f'<div class="message">{html.escape(message)}</div>' if message else ""
        return (
            UPLOAD_PAGE.replace("__MESSAGE__", message_html)
            .replace("__UPLOAD_DIR__", html.escape(str(self.uploads)))
            .replace("__VNC__", self.page_url("vnc_lite.html" if self.gateway else "vnc.html"))
            .replace("__LOGOUT__", self.page_url("logout"))
            .replace("__UPLOAD__", self.page_url("upload"))
            .replace("__LIST__", "\n".join(rows))
            .encode("utf-8")
        )

    # ------------------------------ routing -------------------------------
    async def handle(self, reader, writer):
        peer = writer.get_extra_info("peername")
        client = peer[0] if peer else "?"
        try:
            raw = await asyncio.wait_for(reader.readuntil(b"\r\n\r\n"), timeout=20)
        except (asyncio.IncompleteReadError, asyncio.LimitOverrunError, asyncio.TimeoutError, ConnectionError):
            writer.close()
            return
        try:
            head = raw.decode("latin-1")
            lines = head.split("\r\n")
            method, target, _version = lines[0].split(" ", 2)
        except (ValueError, IndexError):
            await self.send(writer, "400 Bad Request", b"Bad request")
            return
        headers = {}
        for line in lines[1:]:
            key, _, value = line.partition(":")
            if key:
                headers[key.strip().lower()] = value.strip()

        path = target.split("?", 1)[0]
        query = parse_qs(target.split("?", 1)[1]) if "?" in target else {}
        peer_info = writer.get_extra_info("peername")
        from_unix = not isinstance(peer_info, tuple)

        health_path = (self.prefix + "/healthz") if self.prefix else "/healthz"
        if path in ("/healthz", health_path):
            await self.send(writer, "200 OK", b'{"ok":true}', "application/json")
            return

        if self.prefix:
            if path == self.prefix or path == self.prefix + "/":
                path = "/"
            elif path.startswith(self.prefix + "/"):
                path = path[len(self.prefix):]
            # fnOS 网关通常保留前缀；若某个版本已经剥掉前缀，也按无前缀路径处理。

        if headers.get("upgrade", "").lower() == "websocket":
            await self.handle_websocket(reader, writer, headers, path, client, from_unix)
            return

        if method == "POST" and path in ("/login", "/login/"):
            await self.handle_login(reader, writer, headers, client)
            return

        if method == "POST" and path == "/upload":
            if not self.authed(headers, from_unix):
                await self.send(writer, "401 Unauthorized", self.login_page("登录已过期，请重新输入访问密码。"), "text/html; charset=utf-8")
                return
            await self.handle_upload(reader, writer, headers)
            return

        if method == "POST" and path == "/upload/delete":
            if not self.authed(headers, from_unix):
                await self.send(writer, "401 Unauthorized", self.login_page("登录已过期，请重新输入访问密码。"), "text/html; charset=utf-8")
                return
            await self.handle_upload_delete(reader, writer, headers)
            return

        if method not in ("GET", "HEAD"):
            await self.send(writer, "405 Method Not Allowed", b"Method not allowed")
            return

        if path in ("/", "/index.html"):
            if self.gateway and from_unix:
                await self.redirect(
                    writer,
                    self.page_url("vnc_lite.html?path=" + (self.prefix + "/websockify").lstrip("/") + "&scale=true"),
                )
            elif self.authed(headers, from_unix):
                await self.redirect(writer, self.page_url("vnc.html?autoconnect=1&resize=scale&reconnect=1&show_dot=1"))
            else:
                await self.send(writer, "200 OK", self.login_page(), "text/html; charset=utf-8")
            return

        if path == "/logout":
            await self.send(
                writer, "303 See Other", b"",
                extra={"Location": self.base_url(), "Set-Cookie": f"{COOKIE_NAME}=; Max-Age=0; Path=/; HttpOnly; SameSite=Lax"},
            )
            return

        if path == "/logo.png":
            await self.send_file(writer, self.root.parent / "logo.png", method == "HEAD")
            return

        if not self.authed(headers, from_unix):
            await self.send(writer, "401 Unauthorized", self.login_page("登录已过期，请重新输入访问密码。"), "text/html; charset=utf-8")
            return

        if path in ("/upload", "/upload/"):
            params = parse_qs(target.split("?", 1)[1]) if "?" in target else {}
            message = "上传成功。" if params.get("ok") else ""
            await self.send(writer, "200 OK", self.upload_page(message), "text/html; charset=utf-8")
            return

        if path.startswith("/uploads/"):
            name = path[len("/uploads/"):]
            await self.serve_upload(writer, name, method == "HEAD")
            return

        relative = path.lstrip("/")
        if not relative:
            relative = "vnc.html"
        candidate = (self.root / relative).resolve()
        try:
            candidate.relative_to(self.root)
        except ValueError:
            await self.send(writer, "403 Forbidden", b"Forbidden")
            return
        if not candidate.is_file():
            await self.send(writer, "404 Not Found", b"Not found")
            return
        await self.send_file(writer, candidate, method == "HEAD")

    async def redirect(self, writer, location: str):
        await self.send(writer, "303 See Other", b"", extra={"Location": location})

    async def handle_login(self, reader, writer, headers, client):
        now = time.time()
        attempts = [stamp for stamp in self.failures.get(client, []) if now - stamp < 300]
        if len(attempts) >= 10:
            self.failures[client] = attempts
            await self.send(writer, "429 Too Many Requests", self.login_page("尝试次数过多，请 5 分钟后再试。"), "text/html; charset=utf-8")
            return
        try:
            length = min(int(headers.get("content-length", "0")), 4096)
        except ValueError:
            length = 0
        body = b""
        if length:
            try:
                body = await asyncio.wait_for(reader.readexactly(length), timeout=10)
            except (asyncio.IncompleteReadError, asyncio.TimeoutError):
                body = b""
        form = parse_qs(body.decode("utf-8", "replace"))
        password = (form.get("password") or [""])[0]
        if self.state.verify(password):
            self.failures.pop(client, None)
            cookie = (
                f"{COOKIE_NAME}={self.state.cookie_value()}; Max-Age={COOKIE_MAX_AGE}; "
                "Path=/; HttpOnly; SameSite=Lax"
            )
            await self.send(
                writer, "303 See Other", b"",
                extra={
                    "Location": "/vnc.html?autoconnect=1&resize=scale&reconnect=1&show_dot=1",
                    "Set-Cookie": cookie,
                },
            )
            log(f"login ok from {client}")
            return
        attempts.append(now)
        self.failures[client] = attempts
        log(f"login failed from {client}")
        await self.send(writer, "401 Unauthorized", self.login_page("密码不正确，请重试。"), "text/html; charset=utf-8")

    # ------------------------------- uploads ------------------------------
    @staticmethod
    def sanitize_name(name: str) -> str:
        name = Path(name.replace("\\", "/")).name
        name = re.sub(r'[\\/:*?"<>|\x00-\x1f]', "_", name).strip().strip(".")
        if not name:
            name = "file"
        if len(name) > 120:
            stem = Path(name).stem[:80]
            suffix = Path(name).suffix[:20]
            name = stem + suffix
        return name

    def unique_path(self, name: str) -> Path:
        candidate = self.uploads / name
        if not candidate.exists():
            return candidate
        stem = candidate.stem
        suffix = candidate.suffix
        for index in range(1, 1000):
            alternative = self.uploads / f"{stem}-{index}{suffix}"
            if not alternative.exists():
                return alternative
        return self.uploads / (stem + "-" + secrets.token_hex(4) + suffix)

    async def handle_upload(self, reader, writer, headers):
        content_type = headers.get("content-type", "")
        if "multipart/form-data" not in content_type or "boundary=" not in content_type:
            await self.send(writer, "400 Bad Request", b"Expected multipart/form-data")
            return
        try:
            length = int(headers.get("content-length", "0"))
        except ValueError:
            length = 0
        if length <= 0:
            await self.send(writer, "400 Bad Request", b"Empty upload")
            return
        if length > MAX_UPLOAD_BYTES + 2 * 1024 * 1024:
            await self.send(writer, "413 Payload Too Large", b"Upload too large")
            return
        try:
            body = await asyncio.wait_for(reader.readexactly(length), timeout=180)
        except (asyncio.IncompleteReadError, asyncio.TimeoutError):
            await self.send(writer, "400 Bad Request", b"Incomplete upload")
            return
        boundary = content_type.split("boundary=", 1)[1].strip().strip('"')
        delimiter = b"--" + boundary.encode("latin-1")
        saved = []
        for part in body.split(delimiter):
            if part in (b"", b"--", b"--\r\n"):
                continue
            if part.startswith(b"\r\n"):
                part = part[2:]
            if part.endswith(b"\r\n"):
                part = part[:-2]
            head, separator, data = part.partition(b"\r\n\r\n")
            if not separator:
                continue
            disposition = b""
            for line in head.split(b"\r\n"):
                if line.lower().startswith(b"content-disposition:"):
                    disposition = line
                    break
            match = re.search(rb'filename\*?=(?:UTF-8\'\')?"?([^";]+)"?', disposition)
            if not match:
                continue
            filename = match.group(1).decode("utf-8", "replace")
            filename = self.sanitize_name(filename)
            if not filename:
                continue
            target = self.unique_path(filename)
            try:
                with open(target, "wb") as handle:
                    handle.write(data)
                os.chmod(target, stat.S_IRUSR | stat.S_IWUSR)
                saved.append(target.name)
            except OSError as error:
                log(f"upload failed: {error}")
                await self.send(writer, "500 Internal Server Error", b"Cannot save upload")
                return
        if not saved:
            await self.send(writer, "400 Bad Request", self.upload_page("没有收到文件，请重新选择。"), "text/html; charset=utf-8")
            return
        log(f"uploaded {len(saved)} file(s): {', '.join(saved)}")
        await self.redirect(writer, "/upload?ok=1")

    async def handle_upload_delete(self, reader, writer, headers):
        try:
            length = min(int(headers.get("content-length", "0")), 8192)
        except ValueError:
            length = 0
        body = b""
        if length:
            try:
                body = await asyncio.wait_for(reader.readexactly(length), timeout=10)
            except (asyncio.IncompleteReadError, asyncio.TimeoutError):
                body = b""
        form = parse_qs(body.decode("utf-8", "replace"))
        name = (form.get("name") or [""])[0]
        candidate = (self.uploads / Path(name).name).resolve()
        try:
            candidate.relative_to(self.uploads)
        except ValueError:
            await self.send(writer, "400 Bad Request", b"Bad file name")
            return
        try:
            if candidate.is_file():
                candidate.unlink()
        except OSError as error:
            log(f"delete failed: {error}")
        await self.redirect(writer, "/upload")

    async def serve_upload(self, writer, name: str, head=False):
        candidate = (self.uploads / Path(name).name).resolve()
        try:
            candidate.relative_to(self.uploads)
        except ValueError:
            await self.send(writer, "403 Forbidden", b"Forbidden")
            return
        if not candidate.is_file():
            await self.send(writer, "404 Not Found", b"Not found")
            return
        try:
            data = candidate.read_bytes()
        except OSError:
            await self.send(writer, "404 Not Found", b"Not found")
            return
        disposition = "attachment; filename*=UTF-8''" + quote(candidate.name)
        await self.send(
            writer, "200 OK", b"" if head else data, "application/octet-stream",
            extra={"Content-Disposition": disposition},
        )

    # ---------------------------- WebSocket -------------------------------
    async def handle_websocket(self, reader, writer, headers, path, client, from_unix=False):
        if not self.authed(headers, from_unix):
            await self.send(writer, "401 Unauthorized", b"Unauthorized")
            return
        key = headers.get("sec-websocket-key")
        if not key:
            await self.send(writer, "400 Bad Request", b"Missing Sec-WebSocket-Key")
            return
        accept = base64.b64encode(
            hashlib.sha1((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode("ascii")).digest()
        ).decode("ascii")
        response = [
            "HTTP/1.1 101 Switching Protocols",
            "Upgrade: websocket",
            "Connection: Upgrade",
            f"Sec-WebSocket-Accept: {accept}",
        ]
        protocol = headers.get("sec-websocket-protocol")
        if protocol:
            response.append(f"Sec-WebSocket-Protocol: {protocol.split(',')[0].strip()}")
        writer.write(("\r\n".join(response) + "\r\n\r\n").encode("ascii"))
        await writer.drain()

        try:
            tcp_reader, tcp_writer = await asyncio.wait_for(
                asyncio.open_connection(self.vnc_host, self.vnc_port), timeout=10
            )
        except (OSError, asyncio.TimeoutError) as error:
            log(f"websocket: cannot connect to VNC {self.vnc_host}:{self.vnc_port}: {error}")
            await self.ws_close(writer, 1011, "VNC unavailable")
            return

        self.sessions += 1
        log(f"websocket open from {client} ({self.sessions} active)")
        write_lock = asyncio.Lock()

        async def ws_send(data: bytes, opcode: int = 0x2):
            frame = self.ws_frame(data, opcode)
            async with write_lock:
                writer.write(frame)
                await writer.drain()

        async def ws_to_tcp():
            fragmented = bytearray()
            frag_opcode = 0
            while True:
                first, second = await reader.readexactly(2)
                fin = first & 0x80
                opcode = first & 0x0F
                masked = second & 0x80
                length = second & 0x7F
                if length == 126:
                    length = int.from_bytes(await reader.readexactly(2), "big")
                elif length == 127:
                    length = int.from_bytes(await reader.readexactly(8), "big")
                if length > MAX_WS_PAYLOAD:
                    raise ValueError("frame too large")
                mask = await reader.readexactly(4) if masked else b""
                payload = await reader.readexactly(length)
                if mask:
                    payload = bytes(byte ^ mask[index % 4] for index, byte in enumerate(payload))
                if opcode == 0x8:
                    return
                if opcode == 0x9:
                    await ws_send(payload, 0xA)
                    continue
                if opcode == 0xA:
                    continue
                if opcode in (0x1, 0x2):
                    frag_opcode = opcode
                    fragmented = bytearray(payload)
                elif opcode == 0x0:
                    fragmented.extend(payload)
                else:
                    continue
                if fin:
                    tcp_writer.write(bytes(fragmented))
                    await tcp_writer.drain()
                    fragmented = bytearray()
                    frag_opcode = 0

        async def tcp_to_ws():
            while True:
                data = await tcp_reader.read(65536)
                if not data:
                    return
                await ws_send(data)

        tasks = [asyncio.create_task(ws_to_tcp()), asyncio.create_task(tcp_to_ws())]
        try:
            done, pending = await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
            for task in pending:
                task.cancel()
            for task in done:
                exception = task.exception()
                if exception and not isinstance(exception, (asyncio.IncompleteReadError, ConnectionError)):
                    log(f"websocket closed: {exception!r}")
        finally:
            for task in tasks:
                task.cancel()
            tcp_writer.close()
            try:
                await tcp_writer.wait_closed()
            except Exception:  # noqa: BLE001
                pass
            try:
                writer.close()
            except Exception:  # noqa: BLE001
                pass
            self.sessions -= 1
            log(f"websocket closed from {client} ({self.sessions} active)")

    @staticmethod
    def ws_frame(data: bytes, opcode: int = 0x2) -> bytes:
        header = bytearray([0x80 | opcode])
        length = len(data)
        if length < 126:
            header.append(length)
        elif length < 65536:
            header.append(126)
            header.extend(length.to_bytes(2, "big"))
        else:
            header.append(127)
            header.extend(length.to_bytes(8, "big"))
        return bytes(header) + data

    async def ws_close(self, writer, code: int, reason: str):
        payload = code.to_bytes(2, "big") + reason.encode("utf-8")
        try:
            writer.write(self.ws_frame(payload, 0x8))
            await writer.drain()
            writer.close()
        except Exception:  # noqa: BLE001
            pass

    # ------------------------------ server --------------------------------
    async def serve(self):
        servers = []
        labels = []
        if self.unix_socket:
            socket_path = Path(self.unix_socket)
            socket_path.parent.mkdir(parents=True, exist_ok=True)
            try:
                if socket_path.exists() or socket_path.is_socket():
                    socket_path.unlink()
            except OSError:
                pass
            servers.append(await asyncio.start_unix_server(self.handle, path=str(socket_path), backlog=128))
            try:
                os.chmod(socket_path, 0o660)
            except OSError:
                pass
            labels.append(f"unix:{socket_path}")
        if self.args.port and self.args.port > 0:
            try:
                servers.append(await asyncio.start_server(
                    self.handle, self.args.bind, self.args.port, reuse_address=True, backlog=128
                ))
                labels.append(f"{self.args.bind}:{self.args.port}")
            except OSError as exc:
                log(f"tcp listen {self.args.bind}:{self.args.port} skipped: {exc}")
        if not servers:
            raise RuntimeError("no listen address")
        log(f"listening on {', '.join(labels)}, prefix={self.prefix or '/'}, VNC target {self.vnc_host}:{self.vnc_port}")
        try:
            await asyncio.gather(*(server.serve_forever() for server in servers))
        finally:
            for server in servers:
                server.close()


def build_parser():
    parser = argparse.ArgumentParser(description="ZError web gateway")
    parser.add_argument("--bind", default="0.0.0.0", help="HTTP listen address")
    parser.add_argument("--port", type=int, default=6080, help="HTTP listen port")
    parser.add_argument("--vnc-host", default="127.0.0.1", help="x11vnc host")
    parser.add_argument("--vnc-port", type=int, default=5900, help="x11vnc port")
    parser.add_argument("--root", default=str(Path(__file__).resolve().parent / "share" / "novnc"), help="noVNC directory")
    parser.add_argument("--data", default=str(Path(__file__).resolve().parent / "data"), help="state directory")
    parser.add_argument("--unix-socket", default="", help="fnOS gateway Unix socket path")
    parser.add_argument("--prefix", default="", help="fnOS gateway URL prefix, e.g. /app/zerror")
    parser.add_argument("--gateway", action="store_true", help="trust fnOS gateway headers on the Unix socket")
    parser.add_argument("--set-password", metavar="PASSWORD", help="set the web password and exit")
    return parser


def main():
    args = build_parser().parse_args()
    data_dir = Path(args.data)
    if args.set_password is not None:
        state = State(data_dir)
        state.set_password(args.set_password)
        print("password updated")
        return 0
    try:
        asyncio.run(Gateway(args).serve())
    except KeyboardInterrupt:
        return 0
    return 0


if __name__ == "__main__":
    sys.exit(main())
