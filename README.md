# ZError 题库 · Web 部署版

把 [ZError](https://github.com/Miaozeqiu/ZError)（Tauri + Vue 的 AI 题库桌面程序）封装成
**浏览器可用**的安装包，支持：

- **飞牛 fnOS**：标准 `.fpk` 应用，应用中心手动安装；桌面图标在**飞牛窗口内**打开，
  走飞牛统一网关（NAS 登录态），不再弹单独的网页登录页
- **Debian / Ubuntu Linux 服务器**：一条命令安装成 systemd 服务，浏览器密码登录
- 完整的 ZError 界面（模型配置、题库管理、OCS 答题服务、Agent 等）
- 内置中文界面、文件上传、开机自启、崩溃自动重启

> 原理：在服务器上以无头方式运行原版 ZError（Xvfb + x11vnc），再由轻量网关把真实窗口
> 串流到浏览器/fnOS 窗口。因此 UI、点击、滚动、文件选择、剪贴板都与桌面版一致，
> 不需要修改 ZError 源码。fnOS 下使用统一网关和 iframe 窗口，视觉与操作就是飞牛应用。

---

## 一、快速安装

### 方式 1：Linux 服务器（Debian 11/12、Ubuntu 20.04/22.04/24.04，x86_64）

```bash
curl -fsSL https://github.com/jianbaobao/ZError-Web/releases/latest/download/install-remote.sh | sudo bash
```

安装完成后会输出：

```
访问地址: http://<服务器IP>:6080/
访问密码: <随机密码>
```

也可以先下载再安装：

```bash
wget https://github.com/jianbaobao/ZError-Web/releases/latest/download/ZError-Web-linux-x86_64.run
chmod +x ZError-Web-linux-x86_64.run
sudo ./ZError-Web-linux-x86_64.run --port 6080 --password 你的密码
```

常用参数：

| 参数 | 说明 |
| --- | --- |
| `--port 6080` | 网页端口 |
| `--password xxx` | 网页访问密码；不填则随机生成 |
| `--prefix /opt/zerror-web` | 程序目录 |
| `--data /var/lib/zerror-web` | 数据目录（题库、模型配置、登录状态） |

管理命令：

```bash
sudo systemctl status zerror-web     # 状态
sudo systemctl restart zerror-web    # 重启
sudo zerror-web passwd               # 修改网页密码
sudo zerror-web logs                 # 查看日志
sudo zerror-web stop|start           # 手动启停
```

卸载：

```bash
sudo /opt/zerror-web/uninstall.sh          # 保留数据
sudo /opt/zerror-web/uninstall.sh --purge  # 删除数据
```

### 方式 2：飞牛 fnOS（标准应用，飞牛窗口内打开）

![fnOS 窗口内运行](screenshots/fnos-window.png)

1. 从 [Releases](https://github.com/jianbaobao/ZError-Web/releases) 下载
   `zerror-fnos-x86-2.19.0.fpk`
2. 打开飞牛「应用中心 → 手动安装」，选择该 `.fpk`
3. 安装完成后点击桌面上的「ZError 题库」图标
4. 首次启动需要展开运行文件，约 10–20 秒；之后秒开
5. 应用在飞牛桌面窗口内打开，使用飞牛统一网关和登录态，不再跳浏览器标签页、
   也没有单独的网页登录页

> 这是标准 fnOS 原生应用结构：`type=iframe` 桌面入口 + `gatewayPrefix=/app/zerror`
> + `gatewaySocket=app.sock`，由飞牛网关校验 NAS 登录态后转发到应用。界面里只保留
> 右下角「粘贴 / 上传 / 全屏」三个小按钮，没有 noVNC 工具栏。
> 需要 fnOS 1.1.3100 或更高版本（统一网关的最低版本）。
>
> 飞牛应用使用应用专用用户运行，数据保存在 `/vol1/@appdata/zerror/web`，
> 卸载时默认保留，重新安装后可继续使用。

---

## 二、首次使用

1. 浏览器打开 `http://NAS或服务器IP:6080/`，输入访问密码
2. 进入 ZError 后，在「设置 → 模型设置」里填写 AI 平台的 API Key（如 DeepSeek、阿里云百炼）
3. 在首页点击「启动」启动本地答题服务
4. 如需让局域网内的 OCS 访问：
   - 打开 ZError「设置 → 常规设置 → 局域网访问」
   - 默认端口 `3000`（可修改）
   - 在 OCS 题库配置里填写 `http://NAS或服务器IP:3000/query`
   - 确保飞牛/服务器防火墙放行 `3000` 端口
5. 导入题库文件时，先点页面右下角「上传文件」，把文件传到服务器，
   再在 ZError 的文件选择窗口按 `Ctrl+L` 输入页面显示的上传目录并选择文件

### 输入中文

浏览器远程桌面默认把键盘按键发给服务器，服务器上没有中文输入法。需要输入中文时：

- 在本地复制中文，点击 noVNC 左侧工具栏的「剪贴板」，粘贴后发送到服务器；
- 或在 ZError 输入框里按 `Ctrl+V` 粘贴。

API Key、端口、网址等 ASCII 内容可以直接键盘输入。

---

## 三、安全建议

- 只在**可信局域网**使用；不要把 `6080` 直接暴露到公网。
- 需要公网访问时，请用 Nginx/Caddy 做 HTTPS 反向代理并加访问控制，或使用 VPN。
- 网页登录密码保存在 `/var/lib/zerror-web/password.txt`（仅服务用户可读）；
  修改密码：`sudo zerror-web passwd`。
- ZError 的模型 API Key 由程序用本机密钥加密保存在数据目录；本封装用
  `secret-tool` 兼容层把主密钥存为 `0600` 文件，没有系统密钥环也能正常保存。
- 远程桌面协议只监听 `127.0.0.1`，外部只能通过带密码的网页网关访问。

---

## 四、常见问题

**打不开 / 一直转圈**

```bash
sudo zerror-web logs
sudo journalctl -u zerror-web -n 100 --no-pager
```

**端口被占用**：安装时换一个端口，例如 `--port 6081`；飞牛应用在 manifest 里固定 `6080`，
如冲突请先停掉占用程序。

**页面能打开但黑屏**：应用首次启动需要 10–20 秒展开；等待后刷新。仍黑屏看
`/var/lib/zerror-web/logs/app.log` 是否缺少图形库。

**飞牛上无法启动**：确认设备是 x86_64；2.19.0 起运行时为静态 Go 二进制，**不依赖任何
Python 运行时**（旧版声明 `python312` 是 `Failed to fetch` 的原因之一，已移除）。若应用中心
仍提示 `Failed to fetch`：

1. 确认下载的是 `zerror-fnos-x86-2.19.0.fpk`（不是旧包）；
2. 应用中心网络异常时，可直接 SSH 安装（绕过应用中心）：

```bash
curl -fL https://github.com/jianbaobao/ZError-Web/releases/latest/download/ZError-Web-linux-x86_64.run -o /tmp/z.run
sudo bash /tmp/z.run --port 6080 --password 你的密码
```

3. 或在 SSH 中执行 `sudo appcenter-cli install-fpk /path/to/zerror-fnos-x86-2.19.0.fpk`，
   把输出和 `/vol1/@appdata/.../trim_app_center/error.log` 发出来排查。

**修改密码**：

```bash
sudo zerror-web passwd
```

**数据在哪里**：

- Linux：`/var/lib/zerror-web`（`home/` 下是 ZError 的数据库与配置）
- 飞牛：`/vol1/@appdata/zerror/web`

**升级**：重新下载最新 `.run`/`.fpk` 覆盖安装即可，数据目录会保留。

---

## 五、技术结构

```
浏览器 / 飞牛窗口
      │ HTTP + WebSocket
      ▼
zerror-fnos（Go 单二进制，静态链接）
      │
      ├── 进程守护：Xvfb → ZError AppImage → x11vnc
      ├── 窗口自适应：把 ZError 主窗口铺满虚拟屏
      ├── 双入口：fnOS 统一网关（Unix Socket）/ 独立端口（密码登录）
      ├── noVNC 静态资源 + WebSocket ⇄ RFB 桥
      └── 文件上传 / 下载 / 删除
```

- 运行**原版 ZError AppImage**，不修改任何业务代码
- Xvfb 提供虚拟显示，x11vnc 只监听 `127.0.0.1`
- 全部运行时逻辑集中在 `runtime-go/`（Go 1.21，零第三方依赖）：
  - `internal/config` 环境变量与路径解析
  - `internal/supervisor` Xvfb / ZError / x11vnc 守护、窗口自适应
  - `internal/gateway` HTTP 路由、noVNC 静态、WebSocket ⇄ RFB、上传
  - `internal/auth` PBKDF2 密码与 HMAC Cookie 会话（标准库实现）
  - `internal/logx` 带轮转的日志
- 2.19.0 起不再需要 Python 与 Shell 胶水脚本，主机上无需安装任何解释器
- 无 Node.js、无数据库、无外部依赖
- 内置 Mesa 软件渲染、fontconfig、Noto CJK 字体与 XKB 数据，尽量做到开箱即用

更多设计细节见 [docs/architecture.md](docs/architecture.md)，
后续「直接 Web 化」的迁移计划见 [docs/phase-b-plan.md](docs/phase-b-plan.md)。

---

## 六、构建（可选）

Release 中的 `.run` / `.fpk` 由 Ubuntu 22.04 x86_64 构建。自行构建时大致步骤：

1. 安装 Go 1.21+，在 `runtime-go/` 执行
   `GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o zerror-fnos .`
2. 下载上游 `ZError_2.3.1_amd64.AppImage` 到 `bundle/App/ZError.AppImage`
3. 下载 noVNC 1.7.0 到 `bundle/share/novnc/`
4. 安装构建依赖：`xvfb x11vnc xdotool x11-xkb-utils libgl1-mesa-dri libegl-mesa0 libglx-mesa0 fonts-noto-cjk`
5. 组装 `bundle/`：`bin/` 放 Xvfb/x11vnc/xdotool/xkbcomp/secret-tool 与编译好的 `zerror-fnos`，
   `lib/` 放运行库（glibc 以外），`share/` 放 noVNC、字体、xkb 数据，`etc/` 放 fontconfig/glvnd 配置
6. 用 `build/patch-novnc.py` 给 noVNC 页面添加内嵌 UI（粘贴/上传/全屏）
7. 运行 `linux/install.sh --bundle bundle` 测试，再用 `tar` 与 fnpack 打包

> 注意：`bundle/bin/Xvfb` 需把内嵌的 `/usr/bin` 路径改写为 8 字符的 `/tmp/.zx`，
> 并把 `-R` 改成 `-I`，否则最小化系统里找不到 `xkbcomp` 和键位表。`runtime-go` 会在启动时
> 自动创建 `/tmp/.zx/xkbcomp` 软链。

构建产物不在仓库中；请参考 Releases 资产结构。

---

## 六、验证

发布前请跑一遍冒烟测试（覆盖安装 → 网关 → 题库 → 科目图谱 → OCS → 文件代理 →
自检 → 浏览器 → 升级/卸载，共 40+ 用例）：

```bash
sudo ./scripts/smoke-test.sh --artifact dist/ZError-Web-linux-x86_64.run
```

用法与用例分组见 [scripts/README.md](scripts/README.md)。

历史验证结论汇总见 [docs/verification-report.md](docs/verification-report.md)。\n\n飞牛设备上请另按 [docs/fnos-verification.md](docs/fnos-verification.md) 验收，
脚本验证不到的三件事（应用中心安装、桌面 iframe 承载、系统集成显示）都在那里。
出问题先跑 `zerror-fnos doctor` 并把输出贴回来。

---

## 七、许可

- ZError 本体：MIT，见上游仓库
- noVNC：MPL-2.0
- Xvfb / x11vnc / xdotool：各自的开源许可证
- Noto Sans CJK：SIL Open Font License 1.1
- 本封装脚本：MIT

详见 `THIRD_PARTY_NOTICES.md`。

> 免责声明：本封装仅用于个人学习与自建题库，请遵守 ZError、OCS 及各网课平台的使用条款。
