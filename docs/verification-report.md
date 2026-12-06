# 验证记录

汇总整个重写过程中做过的验证与当时的结论。日期为执行当天。

## 自动化

| 命令 | 范围 | 结果 |
| --- | --- | --- |
| `sudo ./scripts/smoke-test.sh` | 安装包 → 安装 → 题库 → 科目图谱 → OCS → 文件代理 → doctor → 浏览器 → 升级卸载 | 41 通过 / 0 失败 |
| `sudo ./scripts/smoke-test.sh --fast` | 跳过浏览器与升级卸载 | 28 通过 / 0 失败 |
| `smoke-test.sh --artifact /nonexistent` | 失败路径 | 退出码 1，正确报「找不到安装包」 |

## fnOS 生命周期与统一网关

按 fpk 真实布局（`TRIM_APPDEST` / `TRIM_PKGVAR` / `app.sock`）执行：

| 步骤 | 结果 |
| --- | --- |
| `cmd/install_init` | 0 |
| `cmd/install_callback`（含 AppImage 展开） | 0 |
| `cmd/main start` | 0，`app.sock` 创建为 `srw-rw-rw-` |
| `/app/zerror/` 带 `X-Trim-Userid` | **303** → `vnc_lite.html`（不再要求登录） |
| `/app/zerror/` 无 Trim 头 | **403** |
| `/app/zerror/vnc_lite.html?path=app/zerror/websockify` | 200 |
| `/app/zerror/websockify` WebSocket 握手 | **101** |
| `/app/zerror/api/health` 带头 / 无头 | 200 / **401** |
| `/app/zerror/../../etc/passwd` | 404 |
| `cmd/main stop` | 0，进程清零，socket 删除 |
| `cmd/main status`（运行中 / 停止后） | 0 / 3 |
| `cmd/main start` 重启 | 0 |
| `cmd/upgrade_init` + `upgrade_callback` | 0，**题库与科目数据完整保留** |
| `cmd/config_callback` | 0，重启后网关正常 |
| `cmd/uninstall_init` | 0 |
| `cmd/uninstall_callback`（keep / delete） | 0 / 0，行为符合向导选择 |

## 包结构

| 项 | 结果 |
| --- | --- |
| `manifest` 关键字段 | `version=2.19.0`、`platform=x86`、`desktop_uidir=ui`、`desktop_applaunchname=zerror.main`、`ctl_stop=true`、`os_min_version=1.1.3100` |
| 必需文件 | `manifest` `ICON.PNG` `ICON_256.PNG` `app.tgz` `cmd/*`（9 个）`config/privilege` 齐全 |
| `install_dep_apps` | 已移除（曾导致 `Failed to fetch`） |
| `app.tgz` 解包后顶层 | `cmd/ config/ server/ ui/ wizard/` |
| `ui/config` | 合法 iframe 配置，`gatewayPrefix=/app/zerror`、`gatewaySocket=app.sock` |
| `ui/images/` | `icon_256.png`、`icon_64.png` 存在 |

> 注：`ui/` 位于 `app/ui/` 是 fnpack 的约定，打包进 `app.tgz`，
> 安装时解包到包根，与 `desktop_uidir=ui` 对应。曾误判为缺陷，
> 被 fnpack 的 `lstat app/ui` 报错纠正。

## 运行模式

| 模式 | 验证内容 | 结果 |
| --- | --- | --- |
| 默认（桌面串流） | Xvfb + ZError AppImage + x11vnc 启动；noVNC 中完整渲染真实 ZError 桌面 UI（1440×900） | 通过 |
| 纯 Web（`--web`） | 内置前端加载、`/api` 全量、无 Xvfb | 通过 |
| 飞牛网关 | 只监听 Unix socket，403/401 守卫、前缀路由、WebSocket | 通过 |

## 功能模块

| 模块 | 关键用例 | 结果 |
| --- | --- | --- |
| 题库 | 文件夹、题目增删改查、模糊搜索、分页、统计 | 通过 |
| 文件 | `/api/files` 上传/列举/下载 | 通过 |
| 网络代理 | `/api/proxy` 出网（`https://api.github.com/zen` 返回 200） | 通过 |
| 模型配置 | 加密存储、密钥令牌化（浏览器不接触明文） | 通过 |
| OCS 题库 | `/query` 命中、未命中 code 1、GET/POST、CORS 预检 204 | 通过 |
| OCS AI | 未命中调用模型作答并入库；401/未配置/连不通均有明确错误 | 通过 |
| 请求记录 | `/query` 写入日志、每日计数、SSE 推送 | 通过 |
| 图片题 | 按 `hasVision`/`category` 选视觉模型，OpenAI/Anthropic 两种编码 | 通过 |
| 科目/图谱 | 科目 CRUD、图谱读写、题目关联、遗忘曲线进度 | 通过 |
| 学习活动 | 活动、热力图、时间线、复习推进、合并/拆分 | 通过 |
| 内嵌浏览器 | 40 个 `browser_*`、截图镜像（screencast 约 20 fps）、网络记录 | 通过 |

## 生命周期（Linux 一键包）

| 步骤 | 结果 |
| --- | --- |
| 全新安装 | 0，healthz 200，Xvfb + x11vnc 各 1 进程 |
| 写入数据 | 题库 1 条、科目 1 个 |
| 升级（同 `--data` 重装） | 0，healthz 200，**数据保留** |
| 卸载（无参数，靠 `install.conf`） | 0，程序目录/进程/`/tmp/.zx` 全清，数据保留 |
| `--purge` | 0，数据目录一并删除 |

## 自检命令

`zerror-fnos doctor` 在两种模式下均无 `[FAIL]`：

- 独立 HTTP 模式：3 项 WARN（陈旧显示锁、无 Web 前端、未配置模型）
- 飞牛网关模式：2 项 WARN（陈旧显示锁、未配置模型），网关 socket 应答 200

## 缺陷修复记录

开发过程中发现并修复的真实缺陷（均在本仓库提交历史中）：

| 版本 | 缺陷 | 影响 |
| --- | --- | --- |
| 2.10 | `update_question` 因 `json.Number` 断言失效 | 编辑题目无效果 |
| 2.12 | OCS 未处理 CORS 预检 | **浏览器跨域请求根本到不了服务端**，界面请求记录为空 |
| 2.14 | `activity_between` 用本地时间比较 | 时间窗过滤结果不对 |
| 2.16 | Chrome 子进程缺 `HOME`/`XDG` | 内嵌浏览器静默卡死 |
| 2.16 | CDP 用 targetId 而非 sessionId | `Session with given id not found` |
| 2.17 | 事件回调在 read loop 内同步 send/加锁 | **CDP 死锁**，所有命令超时 |
| 2.17 | shim 用 `'/'` 作 URL base | 推流静默失效，只能轮询 |
| 2.18 | Xvfb 陈旧锁未按 PID 判活 | **升级/重启起不来** |
| 2.18 | 卸载脚本写死默认路径 | 自定义安装后卸不干净 |
| 2.18 | `chown -R` 遇不可 stat 的 XDG 条目中止 | 升级失败 |
| 2.18 | `dist/index.html` 重复注入 shim | `__TAURI_INTERNALS__` 丢失，页面空白**且无报错** |

## 未验证项

以下三项**必须**在真实飞牛设备上验证，开发机无法覆盖：

1. 应用中心安装：fpk 签名/校验、`os_min_version` 判定、磁盘配额
2. 桌面窗口：飞牛网关是否真实注入 `X-Trim-*`、iframe 尺寸缩放、点击穿透
3. 系统集成：应用中心内的图标、描述、更新提示、卸载向导显示

清单与操作步骤见 [fnos-verification.md](fnos-verification.md)。
