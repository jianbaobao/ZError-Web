# 构建内置 Web 前端（阶段 B）

`share/webapp` 里的前端由 **ZError 上游源码**构建，只做三处改动，不碰业务代码。

## 前置

- Node.js 18+（实测 24.16）、pnpm
- 网络可访问 npm registry

## 步骤

```bash
# 1. 取 ZError 源码（与桌面版同一份）
git clone https://github.com/Miaozeqiu/ZError.git zerror-src
cd zerror-src

# 2. 安装依赖（上游 lockfile 较旧，需要放开 frozen）
pnpm install --no-frozen-lockfile

# 3. 固定 mermaid 版本并补上两个被 pnpm 严格模式挡住的直接依赖
#    上游 vite.config.ts 会直接读 node_modules/@mermaid-js/parser 与 @lezer/highlight
pnpm add mermaid@11.16.1
pnpm add -D @mermaid-js/parser@^1.2.0 @lezer/highlight@^1

# 4. 版本号来源：src/services/app/versionCheck.ts 会 import tauri.conf.json
mkdir -p src-tauri && cp <zerror-src>/src-tauri/tauri.conf.json src-tauri/

# 5. 注入 Web 桥（见 web/zerror-web-bridge.js）：在 index.html 的
#    <script type="module" src="/src/main.ts"> 之前插入一段内联 <script>

# 6. 构建
npx vite build --logLevel error
# 产物在 dist/
```

把 `dist/` 拷到安装包的 `share/webapp/`，用 `zerror-fnos run --web` 启动即可。

## Web 桥做了什么

`zerror-web-bridge.js` 在纯浏览器环境里补一个 `window.__TAURI_INTERNALS__`：

| 能力 | 实现 |
| --- | --- |
| `invoke(cmd, args)` | `POST /api/invoke`，与 Tauri 命令同名同参 |
| `plugin:event\|*` | 注册即成功（纯 Web 没有后端事件源） |
| `plugin:window\|*` | 用 `window.*` 的尺寸/状态回答 |
| `plugin:http\|fetch` | 走浏览器 fetch |
| `plugin:clipboard-manager\|*` | `navigator.clipboard` |
| `plugin:opener\|open_url` | `window.open` |
| `plugin:dialog\|*` | 返回 null（文件选择改由页面内 `<input type=file>`） |
| `plugin:fs\|*` | 明确抛错，由调用方降级 |

`window.__TAURI_EVENT_PLUGIN_INTERNALS__.unregisterListener` 也要补，否则
`@tauri-apps/api/event` 会在注销监听时报错。

## 路径前缀

桥会根据 `<base href>` 或当前路径推导 API 地址，因此
`/`（端口模式）与 `/app/zerror/`（飞牛网关）都能用。

## 内嵌浏览器（B5）

`browser_*` 命令由服务端 headless Chrome + CDP 承接，前端拿到的是截图。
纯 Web 版没有原生 webview 覆盖层，所以 `index.html` 里额外注入
`web/zerror-browser-shim.js`（在 `__TAURI_INTERNALS__` 之后调用
`installBrowserShim(invoke)`）：

- 轮询 `browser_screenshot`，把画面画进 `.browser-host`
- 点击按图片实际显示尺寸换算回页面坐标，转发 `browser_cdp_click_at`
- 滚轮转发 `browser_cdp_scroll`
- 捕获 `browser_open` / `browser_close` 自动挂载/卸载

因此 `browser_engine` 返回 `cef`（前端走 CDP 代码路径），
`browser_capabilities` 返回 `snapshotViaScript` / `pageScriptActions` / `cdpInput` 为真。
