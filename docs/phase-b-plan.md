# 阶段 B 计划：把 Tauri 命令逐步改成 HTTP API（直接 Web 化）

> 阶段 A（Go 单二进制适配层）已完成并在 2.4.0 发布。
> 本文件规划阶段 B：不依赖 Xvfb/VNC，把 ZError 前端直接跑在浏览器里。

## 现状：前端对 Tauri 的依赖面

统计 `ZError/src/**`（69 个文件、134 处 `@tauri-apps/*` 导入）：

| 模块 | 次数 | 说明 | Web 化难度 |
| --- | --- | --- | --- |
| `api/core`（invoke） | 46 | 自定义 Rust 命令（题库、模型、服务器、browser_*） | 中 |
| `plugin-fs` | 35 | 读写本地文件（技能、配置、导入） | 高 |
| `api/event` | 13 | 前后端事件总线 | 低 |
| `plugin-http` | 9 | 绕过 CORS 的 HTTP | 低（走后端代理） |
| `plugin-clipboard-manager` | 7 | 剪贴板 | 低（navigator.clipboard） |
| `api/window` | 7 | 窗口控制 | 低（可禁用） |
| `plugin-opener` | 6 | 打开外链 | 低（window.open） |
| `plugin-dialog` | 3 | 文件选择框 | 中（input[type=file]） |
| `api/path` | 2 | 路径拼接 | 低 |
| `plugin-updater` / `process` / `app` / `webview` | 5 | 更新、进程、App、内嵌 webview | 高（浏览器无对应能力） |

`invoke` 命令按业务域归类：

- **题库**：`get_folders` `add_folder` `rename_folder` `delete_folder`
  `get_paginated_questions` `search_questions_page` `add_question`
  `update_question` `delete_question` `list_subject_questions` `read_excel_range`
- **服务**：`start_server` `stop_server` `get_server_status`
- **安全存储**：`read_auth` `write_auth` `secure_*`
- **内嵌浏览器**：`browser_*`（open/navigate/cdp/screenshot…，约 40 个）
- **平台**：`app_update_target` `clear_macos_quarantine` `segment_text` `stat_local_file`

## 已完成（2.4.1 / 2.4.2）

B1 **后端已全部落地**，前端只剩适配层：

- `internal/zdb`：纯 Go SQLite 数据层，读写 ZError 的 `airesponses.db`
  - 复用 ZError 数据库，写入后立即出现在 ZError 界面
  - 内置 ZError 的三个 SQL 标量函数（`ze_search_text` / `ze_match_title` / `ze_title_grams`），
    保证外部写入时 ZError 的搜索触发器仍在维护 FTS 索引
  - 惰性连接 + 建表检测：ZError 首次启动创建数据库后自动可用
- `internal/api`：`POST /api/invoke` 命令分发，`GET /api/health`
  - 2.4.1：REST 形式的 `/api/folders`、`/api/questions`
  - 2.4.2：改为与 Tauri 命令同名的 `/api/invoke`，参数兼容 camelCase/snake_case，
    返回 snake_case，前端可近乎 1:1 替换 `invoke()`
  - 已实现：文件夹 8 个命令、题目读取 10 个命令、题目写入 8 个命令
- 鉴权：端口模式走 Cookie 会话，fnOS 模式走统一网关身份头

已验证：通过 `/api/invoke` 完成建夹、加题、分页、搜索、统计、路径、改名、更新、
待修正、复制、移动、递归、批量删除、清空、删除文件夹全流程，
数据在 ZError 原生界面「题目管理器」中实时可见。

## 待办（后续批次）

| 批次 | 状态 | 说明 |
| --- | --- | --- |
| B1 数据层 + invoke 分发 | ✅ 已完成 | `/api/invoke` 覆盖题库命令 |
| B1 前端切换 | ⏳ 待做 | `PlatformAdapter` + `web.ts` 把 `invoke` 映射到 `/api/invoke` |
| B2 文件 API | ⏳ 待做 | fs/dialog → 服务端文件列表/读写/上传 |
| B3 网络与事件 | ⏳ 待做 | plugin-http 代理、event → SSE/WebSocket |
| B4 浏览器原生 | ⏳ 待做 | clipboard/opener/window/path |
| B5 内嵌浏览器 | ⏳ 待做 | browser_* → 服务端 headless Chromium（最大风险） |
| B6 收尾 | ⏳ 待做 | updater/process/webview |

## 详细拆解（B1 前端切换）

1. 新建 `src/services/platform/adapter.ts`：
   ```ts
   export interface PlatformAdapter {
     kind: 'tauri' | 'web'
     invoke<T>(cmd: string, args?: Record<string, unknown>): Promise<T>
     readFile(path: string): Promise<Uint8Array>
     writeFile(path: string, data: Uint8Array): Promise<void>
   }
   ```
2. `platform/tauri.ts` 用现有 `@tauri-apps/api/core`；
   `platform/web.ts`：
   ```ts
   async invoke(cmd, args) {
     const r = await fetch(new URL('api/invoke', document.baseURI), {
       method: 'POST',
       headers: {'Content-Type': 'application/json'},
       body: JSON.stringify({cmd, args}),
     })
     if (!r.ok) throw new Error((await r.json()).error)
     return r.json()
   }
   ```
3. 用 `VITE_PLATFORM=web` 构建浏览器版，验证题库 CRUD。

其他批次细节见上文「迁移策略」。

### 分层原则

1. **平台抽象层**：在 `ZError/src/services/platform/` 引入统一的 `PlatformAdapter` 接口，
   浏览器与 Tauri 各一份实现。业务代码只依赖接口。
2. **Rust 命令 → HTTP**：把 Rust 里已实现的业务逻辑（题库 SQLite、模型配置、题库解析）
   抽成 HTTP 路由，路径前缀 `/api/*`，由阶段 A 的 Go 网关或新增的 Go 业务服务承载。
   （Rust 侧已有 `warp` 依赖，可先由 Tauri 内嵌 HTTP 暴露，便于增量验证。）
3. **纯浏览器能力替换**：fs/dialog/clipboard/window/opener 等直接换 Web 实现，
   文件相关改为「上传到服务端目录 + 服务端读文件」。

### 分批次（每批可独立发布）

| 批次 | 范围 | 目标 | 风险 |
| --- | --- | --- | --- |
| B1 | `PlatformAdapter` 骨架 + `api/core` 的题库/服务命令 HTTP 化 | 题库增删改查、服务器启停走 HTTP | 低 |
| B2 | `plugin-fs` + `plugin-dialog` → 服务端文件 API（列表/读取/上传/删除） | 技能/配置/导入可用 | 中 |
| B3 | `plugin-http` + `api/event` → 后端代理 + SSE/WebSocket 事件 | 联网与实时状态可用 | 低 |
| B4 | `plugin-clipboard` `opener` `window` `path` → 浏览器原生 | 日常交互补齐 | 低 |
| B5 | `browser_*`（内嵌浏览器/CDP）→ 服务端 headless 浏览器（Chromium） | 网课自动化能力 | 高 |
| B6 | `plugin-updater` / `process` / `webview` → 服务端版本检查 + 禁用 | 收尾 | 中 |

### B1 详细拆解（首个可交付批次）

1. 新建 `src/services/platform/adapter.ts`，定义：
   ```ts
   export interface PlatformAdapter {
     kind: 'tauri' | 'web'
     invoke<T>(cmd: string, args?: Record<string, unknown>): Promise<T>
     readFile(path: string): Promise<Uint8Array>
     writeFile(path: string, data: Uint8Array): Promise<void>
     // …
   }
   ```
2. `platform/tauri.ts` 用现有 `@tauri-apps/api/core` 实现；
   `platform/web.ts` 把 `invoke('get_folders')` 映射为 `fetch('/api/folders')`。
3. Rust 侧新增 `warp` 路由 `/api/folders`、`/api/questions` 等，复用现有 DB 函数。
4. 用环境变量 `VITE_PLATFORM=web` 构建浏览器版本，先在 Linux 服务器验证题库 CRUD。

### 验收标准

- 浏览器打开即可管理题库、配置模型、启动 OCS 服务，**无需 Xvfb/VNC**。
- 题库数据与桌面版共用同一 SQLite（服务端）。
- 阶段 A 的 fnOS 打包方式随即可用（iframe + 统一网关 + `/api`）。

## 结论

- 阶段 B 是把 **Rust 后端逻辑 Web 服务化** 的过程，不是重写业务。
- 内嵌浏览器（`browser_*`，约 40 个命令）是最大风险项，放到 B5 单独处理；
  其余能力可较平滑迁移。
- 建议按 B1 → B2 → B3 → B4 → B5 → B6 顺序增量交付，每批保持可安装、可回归。
