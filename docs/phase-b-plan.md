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

## 已完成（2.5.0 / 2.6.0）

**B1 题库 + B2 文件** 已打通，Web 模式是可用状态。

### B1（2.5.0）

- `web/`：构建说明 + `zerror-web-bridge.js`（注入 `__TAURI_INTERNALS__`，
  把 `invoke` 转发到 `/api/invoke`，插件命令按 Web 能力降级）
- `runtime-go/internal/api`：`POST /api/invoke` 命令分发（题库 26 个命令）
- `runtime-go/internal/zdb`：纯 Go SQLite 数据层 + 数据库自举
- `runtime-go/internal/gateway`：SPA 静态服务（长缓存 + SPA 回退）
- `zerror-fnos run --web`：纯 Web 模式，不启动 Xvfb/ZError/x11vnc

### B2（2.6.0）

桌面端的「选文件 → 读路径 → 写路径」在浏览器里没有对应物，改为文件句柄 + 服务端存储：

- `runtime-go/internal/files`：用户文件存储（200 MiB 上限、安全文件名、
  20 字符随机 id、路径穿越防护）
- `GET/POST/DELETE /api/files`、`GET /api/files/{id}`（带 RFC 5987 中文文件名）
- 浏览器桥：
  - `plugin:dialog|open` → 页面内 `<input type=file>` → 上传 → 返回 `web-file://<id>`
  - `plugin:fs|read_file` / `read_text_file` → 取回字节
  - `plugin:dialog|save` → 返回 `web-save://<id>/<name>`
  - `plugin:fs|write_file` / `write_text_file` → 上传后触发浏览器下载
  - 其余 fs 操作（`read_dir` 等）明确抛错，由调用方降级

实测：浏览器里「添加题目」表单提交后题目落库并回显；
文件上传/下载/删除、UTF-8 文件名、鉴权、404/400 边界全部正确。

### B3（2.7.0）

浏览器直连第三方 API 会被 CORS 挡住（AI 服务商、校园接口基本都不发 CORS 头），
桌面端靠 Tauri 的 http 插件绕过。Web 版改为**服务端代发**：

- `POST /api/proxy` — 描述请求（url / method / headers / body）→ 返回
  `{status, headers, body}`，文本响应直接回字符串，二进制回 base64
- 浏览器桥的 `plugin:http|fetch` 改走代理，并补齐 `Response` 的
  `arrayBuffer/text/json/ok` 等接口，调用方无需改动
- 护栏：仅 http/https；回环地址放行（OCS 与本地模型需要）；其他内网网段拦截；
  请求 16 MiB、响应 32 MiB 上限；90 秒超时；最多 5 次重定向

实测：页面内直连 `https://www.baidu.com` 报 `Failed to fetch`（CORS），
经代理返回 200/227 字节；`https://api.deepseek.com/chat/completions`
返回 401 JSON（证明请求确实到达服务商），GitHub API 正常返回 JSON。

### B6（2.8.0）

模型配置在 Web 模式下可以保存了，但**没有去碰桌面端的 vault**。

原因：`secure/vault.enc` 的主密钥在系统密钥环里，两个进程同时写同一份密文，
一旦格式细节对不上就会毁掉用户已有配置。所以 Web 运行时用**自己的加密存储**：

```
$DATA/secure/store.key      32 字节随机密钥，0600
$DATA/secure/documents.enc  AES-256-GCM(JSON)，原子替换写入
```

- 文档结构沿用 ZError 的语义：API Key 存进 `secrets`，文档里只留
  `{{secret:model/<id>/apiKey}}` 令牌
- `secure_document_read/write`、`read_model_config`、`read_auth` 等命令全部接通
- `secure_api_key_length` 让界面能显示「已保存（N 位）」而不暴露明文
- **代理在转发前把令牌替换成真实密钥**，所以页面自始至终拿不到 API Key

实测：写入含 `sk-test-...` 的模型配置后，读回的是令牌；
`documents.enc` 里搜不到明文；带令牌的请求经 `/api/proxy` 出去后，
上游收到的是真实密钥（用 httpbin 回显头验证）。

### B7（2.9.0）

OCS 是 ZError 的对外答题接口：浏览器脚本把页面上的题发过来，服务端回答案。
桌面端在 Tauri 进程里跑 warp 服务；这里改由 Go 运行时承担。

- `internal/ocs`：独立监听器（默认 3000），`/query`（GET + POST）、`/api/status`、`/api/time`
- 题库匹配走 `QuestionSearchText` 的规范化文本：题干 + 选项精确匹配，
  选项对不上时退回仅题干匹配；全角标点、多余空格都能对上
- 响应结构与 ZError 一致：`{code, data:{id, question, answer, is_ai, is_pending_correction}, message}`
- 带 CORS 头，OCS 脚本可直接跨域调用
- 界面「启动服务 / 停止」按钮接通 `start_server` / `stop_server` / `get_server_status`

实测：界面点「启动服务」→ 弹出「未选择模型」提示 → 「仍然开启」→
地址栏显示 `http://127.0.0.1:3000`；`/query` 命中返回答案，
未命中返回 `code 1` 与说明；停止后端口关闭。

**当前范围**：只做题库命中。题库里没有的题不会调用 AI（返回 code 1 并说明），
因为 AI 答题链路涉及提示词、流式回传和存档策略，仍在桌面端。
请求记录列表也尚未写入数据库，界面显示 0 条。

### B8（2.10.0）

OCS 未命中题库时，现在会调用已配置的模型作答，并把答案写进题库。

- `internal/ai`：从 `model_settings` 选出答题模型（`selectedTextModels[0]`，
  取不到则回退到第一个可用的文本模型），密钥经 secret store 解析成明文后只在服务端使用
- 提示词与 ZError 一致（`build_model_query_prompt` 的原文），要求模型最后输出
  `{"answer": "..."}`；解析时取最后一个 JSON 对象，失败则回退到末行
- 支持 `openai-chat`（`/chat/completions`）与 `anthropic`（`/v1/messages`）
- 作答成功后以 `is_ai=true` 存入题库，下次同样的问题直接命中

实测（用本地 mock 模型服务）：

| 场景 | 结果 |
| --- | --- |
| 未命中 → AI 作答 | `code 0`，`is_ai=true`，答案「北京」 |
| 同样问题再问 | `message` 变成「题库命中」，不再调用模型 |
| 密钥错误 | `code 1`，`模型返回 401` |
| 未配置模型 | `code 1`，`尚未配置可用的答题模型` |
| 模型地址不通 | `code 1`，连接被拒绝的具体错误 |

### B9 + B10（2.11.0 / 2.11.1）

**B9 请求记录**：`/query` 每次调用都写入 `RequestLogs` 并累加 `DailyRequestCounts`。

- `internal/zdb/requestlog.go`：插入（含 1000 条上限裁剪）、按 LogId 倒序读取、清空、按天计数
- 字段名与前端映射一致（`request_body` / `response_time` / `user_agent` 等 snake_case，
  `timestamp` 为 RFC3339 字符串）
- 新增命令：`get_request_logs`、`clear_request_logs`、`get_daily_request_counts`
- 自举 schema 里补上这两张表，纯 Web 部署也有

**B9 补充：SSE 推送**（2.11.1）

前端不轮询，只靠 `EventSource` 收日志，所以补了 `GET /api/logs/stream`：

- 每次 `/query` 先推 `stage="started"`，处理完再推 `stage="completed"`
- 15 秒心跳注释防止中间设备断连，慢客户端直接丢弃不阻塞查询
- `Access-Control-Allow-Origin: *`，页面在另一个端口也能连

⚠️ **已修复（2.12.0）**：界面「请求记录」列表显示 0 条的根因是 **CORS 预检**。

浏览器跨域 `POST` + `Content-Type: application/json` 会先发 `OPTIONS` 预检，
而 OCS 的 `/query` 只处理 GET/POST，预检落到 `405` 且没有 CORS 头 →
浏览器直接拦掉真实请求 → 服务端根本没收到，自然也没有日志事件。

这不是「前端渲染问题」，而是**服务端缺预检**。这个问题在真实 OCS 场景同样存在
（userscript 与 ZError 不同源），属于线上会踩到的坑。

修法：`handleQuery` 最先处理 `OPTIONS` 返回 204 + CORS 头；`writeJSON` 对 `nil` 体
不再输出 `null`。修复后界面列表正常显示（时间 / 状态 / IP / 问题 / 响应时间）。

**B10 图片题**：OCS 的 `images` 字段现在会传给视觉模型。

- 模型选择：有图片时只在 `category=vision` 或 `hasVision=true` 的模型里挑，
  找不到给出「图片题需要视觉模型」的明确提示
- 内容编码：OpenAI 用 `image_url`（自动补 `data:image/png;base64,` 前缀），
  Anthropic 用 `image` 块（解析 media type）
- `ai` 包的匿名结构体改成了具名类型（`Platform` / `AIModel`），避免类型不兼容

实测（mock 服务按是否收到图片返回不同答案）：纯文本题走文本模型，图片题走视觉模型，
两者答案不同且都正确入库。

### B11（2.13.0）科目 / 知识图谱

「科目」页面之前是空的（`list_study_subjects` 返回 `[]`），现在接通了。

- `internal/zdb/study.go`
  - **移植了 ZError 的遗忘曲线模型**：`forgetting_strength_days`（0.5/1/2/4/7/15/30 天）、
    `lapse_forgetting`（逐级衰减 + `exp(-days/strength)`）、`node_retention`、
    `rolled_node_retention`（子节点留存率向上卷）、`progress_from_memory`，
    进度算法与桌面版一致
  - 科目：`ListStudySubjects` / `CreateStudySubject` / `RenameStudySubject` / `DeleteStudySubject`
  - 图谱：`GetStudyGraph`（subject + nodes + edges）
  - 题目关联：`ListQuestionKnowledge` / `LinkQuestionsToNode` /
    `UnlinkQuestionKnowledge` / `ListNodeQuestions` / `ListSubjectQuestions`
- 自举 schema 补上 `StudySubjects`、`StudyGraphNodes`、`StudyGraphEdges`、
  `StudyActivity`、`StudyTimelineSummary` 五张表
- 删除科目时级联清理节点、边、活动、时间线摘要与题目关联

实测：创建「高等数学」→ 改名 → 读图谱 → 删除，全部正确；
界面「科目」页显示真实科目列表（线性代数 / 概率论，各 0 个知识点）、
时间线面板与「让 Agent 绘制」提示。

**尚未接通**：图谱编辑（`set_study_graph` / `patch_study_graph`）、
学习活动与时间线（`list_study_activity` 等）、遗忘复习（`apply_study_progress`）。

### B12 + B13（2.14.0）图谱编辑与学习活动

科目页从「只能看」变成「能改」了。

**B12 图谱编辑**（`internal/zdb/study_edit.go`）

- `SetStudyGraph` / `PatchStudyGraph` 对应 ZError 的 `set_study_graph` / `patch_study_graph`
- `insertNodes` 原样移植了 ZError 的 key 生成规则：显式 key 优先，
  否则 `n{order}`，重名自动加 `_2`/`_3` 后缀；父节点可写 key 或写**节点名**
  （`name_to_key` 回退），一次最多 60 个节点
- patch 支持改名 / 摘要 / 掌握度 / 父节点 / 遗忘阶段 / 排序，
  删除节点时级联清理题目关联、相关边，并把子节点父指针置空

**B13 学习活动与时间线**

- `list_study_activity`（默认 80 条、上限 5000）
- `list_study_heatmap`（仅 `learn`/`review`，上限 8000）
- `list_study_timeline_summaries`、`list_study_activity_between`（epoch ms 窗口）
- `InsertStudyActivity` 对齐 ZError：非 practice 且名字为空则跳过，
  时间戳写 RFC3339 UTC

**顺手修的问题**：`list_study_activity_between` 最初用本地时间字符串比较，
ZError 存的是 RFC3339 UTC，导致窗口过滤只匹配到 1 条；改成 UTC 格式化后 3 条全中。

**camelCase 参数**：前端 `invoke` 传的是 `subjectId`，`normalizeKeys` 只转换顶层键，
patch 数组里的 `parentId`/`forgettingStage`/`sortOrder` 需要自己兼容两种写法，已补。

实测（curl + 界面）：

| 场景 | 结果 |
| --- | --- |
| `set_study_graph` 3 节点 1 边 | 树结构、父子关系正确 |
| `patch` 增/改/删 | 节点增减与字段更新正确 |
| 掌握度更新后进度 | 0.5，与遗忘曲线一致 |
| 题目关联/反查 | 双向都对 |
| 活动 / 热力图 / 时间线 | 3 条活动、3 个点、1 条摘要 |
| 界面科目页 | **完整渲染图谱**：节点、连线、热力图、时间线摘要、50% 进度 |

### B14 + B15（2.15.0）复习推进与科目合并拆分

学习模块补完了。

**B14 复习推进**（`internal/zdb/study_review.go`）

- `apply_study_progress`：写回掌握度、遗忘阶段、复习时间，并记录 learn/review 活动
- 移植了 ZError 的 `next_forgetting_stage`：答错降一级；答对且留存率 <0.3 也降；
  「太早复习」（间隔 < 0.35×强度且 <0.75 天）且留存率 >0.85 时不再升级，避免刷次数
- `effective_mastery` / `mastery_for_stage` 也一并移植，掌握度按留存率落到 1/2/3
- 质量档位（good/fair/poor，含「差」「一般」「不会」等中文）→ 回填不同的复习时间，
  差评会把 `LastReviewedAt` 往前挪，让留存率算得更低
- 节点解析：id 优先，否则按名字精确匹配；模糊匹配只在唯一且名字 ≥4 字时命中
- 一次最多 24 个知识点；有子节点的节点不写掌握度（与 ZError 一致）
- 活动名会向上折叠：所有兄弟节点都学过就合并成父节点名

**B15 科目合并 / 拆分**

- `merge_study_subjects`：把源科目的节点、父子关系、题目关联搬到目标科目，
  节点 key 冲突自动改名，随后删除源科目
- `split_study_subject`：把指定节点连同其子树移到新科目，留下悬空的父指针会置空；
  原科目空了就一并删除

实测：

| 场景 | 结果 |
| --- | --- |
| 学完两个子节点 | 活动名折叠成父节点「第一章」，进度 ≈1.0 |
| 答得差（poor） | 复习时间回填到过去，掌握度与阶段按模型变化 |
| 超 24 个知识点 | 返回「一次不要超过 24 个知识点」 |
| 合并 2 个科目 | 节点合入目标，题目关联跟随，源科目消失 |
| 拆分节点 | 新科目含该节点，原科目剩 6 个 |
| 2.15.0 全新安装 | 复习/合并/拆分/OCS 全通 |

### B5（2.16.0）内嵌浏览器

`browser_*` 共 40 个命令，桌面版靠 Tauri 子 webview 实现。Web 版没有原生
webview 覆盖层，改用**服务端 headless Chrome + CDP**，界面按截图显示。

**服务端**（`internal/browser`）

- `chrome.go`：探测 Chrome/Chromium（`ZERROR_CHROME` 可覆盖），
  `--headless=new --remote-debugging-port=0` 启动，从 `DevToolsActivePort`
  文件读回真实端口。**关键坑**：服务以 zerror 用户运行时 `$HOME` 不可写，
  Chrome 会静默卡死 —— 现在显式注入 `HOME`/`XDG_CONFIG_HOME`/`XDG_CACHE_HOME`
  到 `$DATA/` 下，并把 stdout/stderr 落到 `chrome.log`
- `cdp.go`：手写的 CDP WebSocket 客户端（用的是 gorilla/websocket），按 id 多路复用
- `manager.go`：页面池。**关键坑**：`Target.attachToTarget{flatten:true}` 之后
  Page/Runtime 命令必须带 **sessionId**，不能再用 targetId；一开始两者混用，
  报 `Session with given id not found`
- `url.go`：只放行 http/https（`about:blank` 例外），挡掉 `file:` / `chrome:` 等

**前端**（`web/zerror-browser-shim.js`）

纯 Web 版没有 webview 覆盖层，所以注入一个 shim：

- 轮询 `browser_screenshot`，把画面画进 `.browser-host`
- 点击/滚轮按图片实际显示尺寸换算回页面坐标，转发
  `browser_cdp_click_at` / `browser_cdp_scroll`
- 捕获 `browser_open` / `browser_close` 自动挂载与卸载
- `browser_engine` 返回 `cef`，让前端走 CDP 代码路径；
  `browser_capabilities` 返回 `snapshotViaScript` / `pageScriptActions` / `cdpInput` 为真

实测（curl + 浏览器内）：

| 场景 | 结果 |
| --- | --- |
| `browser_open` + `get_state` | 标题 `Example Domain`、URL 正确 |
| `browser_eval` | 返回 `document.title` |
| `browser_screenshot` | 104 KB PNG，多语言页面渲染正确 |
| `browser_cdp_fill` + 校验 | 输入框与 textarea 均写入成功 |
| `browser_cdp_click_text` | 命中 BUTTON，`onclick` 生效 |
| `browser_cdp_click` 链接 | 跳转 `next.html`，`go_back` 可回退 |
| `browser_cdp_snapshot` / `locate` / `find_wait` | 元素坐标与文本正确 |
| Cookie / 缩放 / 刷新 / 按键 / 滚动 | 均返回成功 |
| **界面镜像 + 点击转发** | 画面正常渲染，`browser_cdp_click_at(379,192)` 到达后端 |
| 2.16.0 全新安装 | 浏览器 / 科目 / OCS 全通 |

**限制**：截图镜像约 0.7 秒刷新一次，输入延迟体感明显；
`browser_network_*` 与 `browser_cdp_stats` 目前返回空集（未装网络抓包）。
网课自动化这类长流程建议仍在桌面版执行。

### B16 + B17（2.17.0）网络面板与镜像提速

**B17 镜像延迟**：0.7 秒一轮的截图轮询在输入时体感很差，改成两条通道。

- 新增 CDP **screencast** 推流：`Page.startScreencast` → 事件回调 → SSE
  通道 `GET /api/browser/stream?id=<页 id>`；前端 shim 优先用 `EventSource`
  订阅，断流或 1.6 秒没首帧就自动退回截图轮询
- 截图格式从 PNG 换成 **JPEG(q70)**，单帧从 ~105 KB 降到 ~17 KB；
  轮询间隔从 700 ms 降到 180 ms
- 实测：推流 **3 秒 60 帧（约 20 fps）**，界面端 4 秒 60 帧（约 15 fps）；
  改前只有约 1.4–4.5 fps

**B16 网络面板**：`browser_network_recent` / `browser_network_watch` /
`browser_cdp_stats` 之前返回空集，现在有真实数据。

- `internal/browser/network.go`：订阅 `Network.requestWillBeSent` /
  `responseReceived` / `loadingFailed`，每页保留最近 300 条的环形缓冲
- `browser_cdp_stats` 汇总总数、失败数与平均耗时
- 实测：打开页面后能查到 `GET 200 /clock.html` 与 `GET 404 /favicon.ico`

**踩到的死锁（重要）**：事件回调运行在 CDP 的 read loop 里，
最初在回调中同步 `send()`（等自己的响应）和抢 `m.mu`，直接把 read loop 堵死，
表现为 `browser_open` 报 `CDP 命令超时（Page.navigate）`。修法是：

1. `screencastFrameAck` 改成 `go func(){}` 异步发送
2. 事件侧数据改用独立的 `evMu sync.RWMutex`，绝不与 CDP 往返嵌套

**另一个坑**：shim 里 `new URL('api/...', '/')` 会抛
`Invalid base URL`，`document.baseURI` 才是绝对地址 —— 用错会导致
推流静默不生效、只能退回轮询。

### B4（2.18.0）浏览器原生能力收尾

剩下的是剪贴板、文件选择、外链打开这些「浏览器原生」命令。

- **剪贴板写入**：`navigator.clipboard` 只在**安全上下文**存在。飞牛/局域网用
  `http://<ip>:<port>` 打开时它是 `undefined`，之前的实现会静默什么都不做 ——
  现在改成：安全上下文优先用 `navigator.clipboard`，失败或不可用都回落到
  `textarea + document.execCommand('copy')`（保留原选区），两者都失败时抛出
  「复制失败」的具体原因，不再静默
- **剪贴板读取**：非安全上下文读不到，返回空串让调用方按「无内容」处理
- **文件选择 / 保存**：`dialog.open` 走页面内 `<input type=file>` → 上传到
  `/api/files` → 得到 `web-file://<id>` 句柄；`dialog.save` 返回 `web-save://`，
  写入时 POST 到 `/api/files` 再触发下载。这条链早已可用
- **外链打开**：`opener.open_url` → `window.open`

实测：受限于无头 Chrome 没有剪贴板权限，`execCommand('copy')` 返回 false，
此时命令给出 `复制失败：浏览器拒绝了复制操作` —— 说明兜底链路确实被执行，
且失败有明确反馈。真实浏览器在 http 源下 `execCommand` 是可用路径。

同时修掉一个自己造成的返工：`dist/index.html` 因反复注入 shim 累积了 3 份
`installBrowserShim` 定义与调用，把 `__TAURI_INTERNALS__` 弄没了（页面白是白在
"没有报错"上）。现在清理为单份，并在注入前用 `node --check` 校验可解析。

## 飞牛真机验证

代码侧验证全部是 Linux 上用 Unix socket 模拟网关完成的。
**真机上的应用中心安装、桌面窗口、统一网关前缀转发无法在开发机验证。**

已产出 [fnos-verification.md](fnos-verification.md)：10 步清单
（安装 → 进程端口 → 桌面窗口 → 题库 → 模型 → OCS → 请求记录 → 科目 →
内嵌浏览器 → 停止/升级/卸载），每步都给了预期结果、失败时要贴的命令与日志，
并附「已知的非缺陷行为」表。

## 待办（后续批次）

| 批次 | 状态 | 说明 |
| --- | --- | --- |
| B1–B3、B6 模型 | ✅ 2.5–2.8 | 题库/文件/网络/模型 |
| B7 OCS 题库、B8 AI 兜底 | ✅ 2.9 / 2.10 | |
| B9 请求记录、B10 图片题 | ✅ 2.11 / 2.12 | |
| B11–B13 科目/图谱/活动 | ✅ 2.13 / 2.14 | |
| B14–B15 复习/合并拆分 | ✅ 2.15.0 | |
| B5 内嵌浏览器 | ✅ 2.16.0 | headless Chrome + CDP |
| B16 网络面板、B17 镜像提速 | ✅ 2.17.0 | 环形缓冲 + screencast 推流 |
| B4 浏览器原生细节 | ✅ 2.18.0 | 剪贴板兜底、文件桥、外链 |
| **真机验证** | ⏳ 待你执行 | 见 [fnos-verification.md](fnos-verification.md) |

## 与桌面版的差异（有意为之）

Web 运行时的配置存在 `$DATA/secure/documents.enc`，桌面版存在 `~/.local/share/zerror/secure/vault.enc`，
**两边不互通**。这是安全边界上的取舍：宁可让用户分别在两处配置，也不要冒写坏 vault 的风险。
如果以后要打通，正确做法是在桌面端提供「导出配置」再由 Web 端导入，而不是让两个进程抢同一份密文。

## B6 勘察结论（下一轮可直接实施）

ZError 的配置存放在 `secure/vault.enc`，格式已经完全摸清，**Go 可以原样实现**：

```
文件内容 = "zerror-secure-v1:" + base64( nonce[12] || AES-256-GCM(明文) + tag[16] )
AAD      = 文档名（vault 本身用 "vault"）
密钥     = 32 字节，Linux 下由 secret-tool 保管：
           secret-tool lookup application cc.zerror.credentials key vault-master-v1
           （值是 base64 编码的 32 字节）
```

待处理的两个细节：

1. `protect_document` 会把 API key 从文档里抽出、替换成引用（`secrets` 表与
   `DEEPSEEK_KEY_ID = "search/deepseekApiKey"` 等），需要照着实现双向映射。
2. 写回必须先写 `.tmp` 再 rename（源码里的 `atomic_write`），并且目录 0700、文件 0600。

风险：写错会破坏用户已有的 `vault.enc`。实施时必须先备份原文件、只在新文件上重建，
并在失败时回滚。

## 为什么模型 / OCS 还没迁

- 模型配置存放在 `secure/vault.enc`（ring AEAD + 系统密钥环），
  Go 侧要以相同密钥派生和 AEAD 参数实现才能读写，写错会损坏用户配置。
- OCS 是 Rust 里的 warp 服务，涉及请求转发、浏览器会话与鉴权，
  需要单独立项而不是顺手改。

两者在 Web 模式下返回「类型正确的空值」，界面按「未配置/未启动」处理，
不会报错；需要这两项功能时用默认的桌面串流模式即可。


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
