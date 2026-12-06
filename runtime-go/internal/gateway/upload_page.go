package gateway

// uploadPageTemplate is the file upload page. The Go handler replaces the
// __BASE__, __MESSAGE__, __UPLOAD_DIR__ and __LIST__ placeholders.
const uploadPageTemplate = `<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>ZError · 文件上传</title>
<style>
:root { color-scheme: light dark; }
* { box-sizing: border-box; }
body {
  margin: 0; min-height: 100vh; padding: 26px 16px;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC",
               "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans CJK SC", sans-serif;
  background: radial-gradient(circle at 10% 0%, #fff6df 0%, #f6f8fc 45%, #edf1f8 100%);
  color: #1f2937;
}
.wrap { width: min(860px, 100%); margin: 0 auto; }
.card {
  background: rgba(255,255,255,.94); border: 1px solid rgba(15,23,42,.08);
  border-radius: 18px; box-shadow: 0 18px 50px rgba(30,41,59,.10);
  padding: 22px 22px 18px; margin-bottom: 16px;
}
h1 { font-size: 18px; margin: 0 0 6px; }
.sub { color: #6b7280; font-size: 13px; margin: 0 0 16px; line-height: 1.7; }
.row { display: flex; gap: 10px; flex-wrap: wrap; align-items: center; }
input[type=file] { flex: 1; min-width: 220px; }
button, .btn {
  display: inline-block; padding: 9px 15px; border-radius: 10px; border: 0;
  background: linear-gradient(180deg,#ffc84d,#f2ab16); color: #3d2a00;
  font-weight: 700; font-size: 13px; cursor: pointer; text-decoration: none;
}
.btn.ghost { background: #fff; border: 1px solid #d9dee8; color: #374151; font-weight: 600; }
button:active { transform: translateY(1px); }
.path {
  margin-top: 14px; padding: 11px 13px; border-radius: 10px; background: #f8fafc;
  border: 1px dashed #cbd5e1; font-size: 12px; color: #475569; line-height: 1.8;
  word-break: break-all;
}
.path code { background: #eef2f7; padding: 2px 6px; border-radius: 6px; }
table { width: 100%; border-collapse: collapse; font-size: 13px; }
th, td { text-align: left; padding: 9px 8px; border-bottom: 1px solid #eef0f4; }
th { color: #6b7280; font-weight: 500; font-size: 12px; }
td.name { word-break: break-all; }
td.ops { white-space: nowrap; text-align: right; }
td.ops a, td.ops button { font-size: 12px; padding: 5px 9px; margin-left: 6px; }
.msg { padding: 9px 11px; border-radius: 10px; background: #ecfdf3; color: #067647; font-size: 13px; margin-bottom: 12px; }
.empty { color: #9aa3b2; font-size: 13px; padding: 14px 0; }
.topbar { display: flex; justify-content: space-between; align-items: center; gap: 10px; margin-bottom: 12px; }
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
    <span><a href="__BASE__">返回 ZError</a> · <a href="__BASE__logout">退出登录</a></span>
  </div>
  <div class="card">
    <h1>上传文件到 ZError</h1>
    <p class="sub">ZError 是运行在服务器上的桌面程序。导入题库或文档时先把文件上传到这里，
      再在 ZError 的文件选择窗口按 <b>Ctrl+L</b> 输入下方目录路径并选择文件。</p>
    __MESSAGE__
    <form method="post" action="__BASE__upload" enctype="multipart/form-data">
      <div class="row">
        <input type="file" name="files" multiple required>
        <button type="submit">上传</button>
      </div>
    </form>
    <div class="path">上传目录：<code>__UPLOAD_DIR__</code><br>
      单个文件最大 200 MB；上传后可在下方列表下载或删除。</div>
  </div>
  <div class="card">
    <table>
      <thead><tr><th>文件名</th><th>大小</th><th>时间</th><th></th></tr></thead>
      <tbody>__LIST__</tbody>
    </table>
  </div>
</div>
</body>
</html>
`
