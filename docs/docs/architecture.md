# ZError Web 架构说明（2.4.0）

## 总览

```
                 ┌──────────────────────────────────────────────┐
                 │            zerror-fnos（Go 单二进制）           │
  浏览器 / 飞牛窗口│                                              │
        │  HTTP   │  gateway: 路由 / 静态 / 上传 / WebSocket⇄RFB  │
        │  + WS   │  auth:    PBKDF2 密码 + HMAC Cookie 会话       │
        └────────►│  logx:    带轮转的日志                         │
                 │  config:  环境变量与路径解析                    │
                 │  supervisor: 子进程守护 + 窗口自适应           │
                 └───────────────┬──────────────────────────────┘
                                 │ fork/exec
        ┌────────────────────────┼────────────────────────┐
        ▼                        ▼                        ▼
     Xvfb :N              ZError AppImage             x11vnc
  (虚拟屏幕 1440x900)   (Tauri/WebKitGTK 原版)      (127.0.0.1:59xx)
```

## 目录（runtime-go/）

| 包 | 职责 |
| --- | --- |
| `main.go` | 进程入口，注入版本号 |
| `internal/config` | 解析 `ZERROR_*` 环境变量，推导路径，校验屏幕尺寸 |
| `internal/logx` | 时间戳日志，5 MiB 轮转为 `.1` |
| `internal/auth` | PBKDF2-HMAC-SHA256（150k 轮）+ HMAC-SHA256 会话 Cookie + 登录限流 |
| `internal/supervisor` | 提取 AppImage、启动/守护 Xvfb → ZError → x11vnc、X11 握手探测、窗口自适应 |
| `internal/gateway` | HTTP 路由、noVNC 静态与模板注入、WebSocket⇄RFB 桥、上传/下载/删除 |
| `internal/cli` | `run` / `serve` / `passwd` / `url` / `version` 子命令 |

## 两种运行模式

### 1. 独立端口模式（Linux 服务器）

- 监听 `0.0.0.0:PORT`（默认 6080）
- 自带密码登录页 + Cookie 会话
- `systemd` 托管，`Restart=always`

### 2. fnOS 统一网关模式

- 只监听应用目录下的 Unix Socket：`${TRIM_APPDEST}/app.sock`
- URL 前缀 `/app/zerror`
- 请求由飞牛网关校验 NAS 登录态后转发，携带 `X-Trim-Userid` 等身份头
- 缺少身份头的本地直连请求一律 403
- 桌面入口 `type=iframe`，在飞牛桌面窗口内打开

## 关键实现细节

- **进程守护**：ZError 退出后 2 秒自动重启；`shutdown` 按 app → x11vnc → Xvfb 顺序终止进程组。
- **不用 `Pdeathsig`**：Go 会销毁重建线程，`Pdeathsig` 绑在线程上会误杀正常子进程。
- **显示探测**：用真实的 X11 连接握手（发送 setup、读成功字节）判断 Xvfb 就绪，
  避免把残留监听误判为可用显示。
- **TCP 回退**：若 `/tmp/.X11-unix` 不可写，自动改用 `127.0.0.1:N` 的 loopback TCP 显示，
  并给 x11vnc 加 `-noshm`。
- **xkbcomp**：Xvfb 被改写为在 `/tmp/.zx` 下查找 `xkbcomp`（8 字符路径），启动时自动创建软链。
- **窗口自适应**：启动后 2 分钟内每秒尝试把最大的可见窗口调整为 1440x900 并聚焦。
- **WebSocket⇄RFB**：手写 RFC 6455 服务端帧编解码，与 x11vnc 的裸 RFB 字节流双向转发。

## 与旧版（≤2.3.3）对比

| 项 | 旧版 | 2.4.0 |
| --- | --- | --- |
| 运行时依赖 | Python 3 + shell | 无（静态二进制） |
| 网关进程 | `server.py` | `zerror-fnos` |
| 启动脚本 | `launch.sh` | 内置 supervisor |
| CLI | `zerror-web` shell | `zerror-fnos` 子命令 |
| 包体 | Python 脚本 + 解释器 | 单个 5.4 MB 二进制 |
