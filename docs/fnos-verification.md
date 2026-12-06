# 飞牛 fnOS 真机验证清单

> 本文用于在**真实飞牛设备**上验收 ZError 的 fnOS 安装包。
>
> ## 已经验证过的部分（不需要你再验）
>
> 在 Linux 上按 fpk 的真实布局（`TRIM_APPDEST` / `TRIM_PKGVAR` / `app.sock`）
> 跑过完整的应用生命周期，结论如下：
>
> | 项目 | 结果 |
> | --- | --- |
> | fpk 包结构 | `manifest` / `cmd/*` / `config/privilege` / `app.tgz` / `ui/` 齐全 |
> | `cmd/install_init` | 通过（含 x86_64 架构守卫） |
> | `cmd/install_callback` | 通过，AppImage 首次展开成功 |
> | `cmd/main start` | 通过，`app.sock` 创建、进程存活 |
> | 统一网关：带 `X-Trim-Userid` | `/app/zerror/` → 303 跳 `vnc_lite.html`（不再要登录） |
> | 统一网关：无 `X-Trim-Userid` | 403（被网关守卫挡住） |
> | `/app/zerror/vnc_lite.html` | 200 |
> | `/app/zerror/api/*` | 无头 401，有头 200 |
> | `/app/zerror/websockify` | WebSocket 握手 101 |
> | 路径穿越 `../../etc/passwd` | 404 |
> | `cmd/main stop` / `status` | 通过（停止后 socket 删除、status 返回 3） |
> | `cmd/main start`（重启） | 通过 |
> | `cmd/upgrade_init` + `upgrade_callback` | 通过，**数据完整保留** |
> | `cmd/config_callback` | 通过，重启后网关正常 |
> | `cmd/uninstall_init` | 通过，进程清零、socket 删除 |
> | `cmd/uninstall_callback` keep / delete | 均通过 |
> | 默认 VNC 模式界面 | noVNC 中完整渲染真实 ZError 桌面 UI（1440×900） |
> | Linux 一键包完整生命周期 | 安装 → 写入数据 → 升级保数据 → 卸载清干净 → `--purge` 全删 |
>
> ## 只有真机能验的部分
>
> 1. **应用中心安装**：fpk 的签名/校验、`os_min_version` 判定、磁盘配额检查
> 2. **桌面窗口**：飞牛桌面用 iframe 承载时，`X-Trim-*` 头是否由网关真实注入、
>    窗口尺寸与缩放、点击是否穿透
> 3. **系统集成**：应用中心里的图标、描述、更新提示、卸载向导是否正常显示
>
> 下面 10 步主要针对这三件事。任何一步不符合预期就把对应命令的输出发回来。

## 出问题时先跑自检

2.19.0 起内置 `doctor`，它把「路径权限 / 运行依赖 / X 显示 / 网关 socket /
Web 前端 / 题库与加密配置」逐项列出来，失败项直接给出原因：

```bash
# 飞牛上（用应用实际的 root 与数据目录）
sudo /var/apps/zerror/target/server/bin/zerror-fnos doctor \
  ZERROR_ROOT=/var/apps/zerror/target/server \
  ZERROR_WEB_DATA=/var/apps/zerror/var/web

# Linux 一键包
sudo /opt/zerror-web/bin/zerror-fnos doctor
```

输出示例：

```
路径与权限
  [ OK ] CPU 架构                 amd64
  [ OK ] 程序目录                   /opt/zerror-web（只读即可）
  [ OK ] 数据目录                   /var/lib/zerror-web
运行依赖
  [ OK ] Xvfb                   /opt/zerror-web/bin/Xvfb
  [ OK ] ZError 运行文件            /var/lib/zerror-web/app/AppRun（已展开）
  [WARN] Chrome/Chromium        未找到，browser_* 命令不可用（其他功能不受影响）
网关与端口
  [ OK ] 运行模式                   飞牛统一网关（只监听 Unix socket）
  [ OK ] 网关 socket              /var/apps/zerror/target/app.sock（应答 200）
```

`[FAIL]` 一定是真问题；`[WARN]` 多数不影响使用。
把 `doctor` 的完整输出贴给我，比贴日志更快定位。

## 0. 前置信息（请先记录）

```bash
# 在飞牛 SSH 里执行
uname -m                       # 必须是 x86_64
cat /etc/os-release | head -3
fnOS 版本（系统设置 → 关于）
```

安装包要求：`platform=x86`、`os_min_version=1.1.3100`（统一网关需要这个版本以上）。

## 1. 安装

应用中心 → 手动安装 → 选择 `zerror-fnos-x86-<版本>.fpk`。

**预期**：进度条走完，应用出现在「已安装」，图标可见，点击能打开一个窗口。

**如果失败**，请贴：

```bash
sudo appcenter-cli install-fpk /path/to/zerror-fnos-x86-<版本>.fpk
sudo tail -100 /var/log/trim_app_center.log
sudo journalctl -u trim_app_center -n 100 --no-pager
```

常见原因：`os_min_version` 低于设备版本、架构不是 x86、磁盘剩余空间不足
（包约 224 MB，安装后需要约 700 MB）。

## 2. 进程与端口

```bash
sudo systemctl status zerror --no-pager 2>/dev/null || true
ps aux | grep -E 'zerror|Xvfb|x11vnc' | grep -v grep
sudo ls -l /var/apps/zerror/target/app.sock
sudo ls -l /var/apps/zerror/target/server/bin/zerror-fnos
```

**预期**：一个 `zerror-fnos` + 一个 `Xvfb` + 一个 `x11vnc`；
`app.sock` 存在且属主为 `zerror`；
**不应**出现 `python3` 或 `supervisor` 之类的进程（架构已改为单二进制）。

日志：

```bash
sudo tail -50 /var/apps/zerror/var/web/logs/service.log
```

**预期**能看到：

```
[zerror] 启动 ZError（数据目录 /var/apps/zerror/var/web）
[zerror] 已启动（网关 socket /var/apps/zerror/target/app.sock）
```


## 3. 桌面窗口（iframe + 统一网关）

从桌面点开 ZError 图标。

**预期**：

- 窗口内直接显示 ZError 界面（**不是**新标签页，**没有**自己的登录页）
- 地址栏是飞牛的地址，路径形如 `/app/zerror/`
- 首次打开能正常看到题库 / 科目 / 设置等页面

**如果白屏或跳登录**，请在浏览器 F12 → Network 里看：

- 是否有 403（说明网关没拿到 `X-Trim-Userid`）
- 是否有 404（说明 `gatewayPrefix` 与实际路径不一致）

贴出：

```bash
sudo cat /var/apps/zerror/app/ui/config
sudo tail -50 /var/apps/zerror/var/web/logs/runtime.log
```

## 4. 题库功能

窗口内操作：新建文件夹 → 添加一道题 → 搜索 → 编辑 → 删除。

**预期**：全部即时生效，刷新页面后数据仍在。

数据位置：`/var/apps/zerror/var/web/home/.local/share/zerror/airesponses.db`

## 5. AI 模型配置

设置 → 模型 → 填一个 OpenAI 兼容平台（地址 + 密钥 + 模型名）→ 设为答题模型。

**预期**：保存成功，密钥输入框不显示明文，刷新后仍在。

> Web 版的密钥存在 `/var/apps/zerror/var/web/secure/documents.enc`（AES-256-GCM），
> **与桌面版互不相通**，这是刻意设计。

## 6. OCS 答题服务

首页 → 「启动服务」→ 若提示未选模型，点「仍然开启」。

**预期**：地址显示 `http://127.0.0.1:3000`，状态点变绿。

```bash
# 在飞牛本机
curl -s http://127.0.0.1:3000/api/status
curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"title":"1+1=?","type":"single"}' http://127.0.0.1:3000/query
```

**预期**：第一步返回 `{"success":true,...}`；
第二步返回 `code:0`（题库有这道题）或 `code:1` 且消息说明 AI 已作答/未配置模型。

再从**局域网另一台机器**用飞牛 IP 访问同一个端口，确认 CORS 预检正常：

```bash
curl -s -o /dev/null -w '%{http_code}\n' -X OPTIONS http://<飞牛IP>:3000/query
# 预期 204
```

## 7. 请求记录

在 OCS 发几条请求后，回到窗口首页看「请求记录」。

**预期**：列表出现记录，含时间、状态码、IP、耗时。

若列表仍为空，请贴：

```bash
curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"title":"x"}' http://127.0.0.1:3000/query > /dev/null
sudo tail -30 /var/apps/zerror/var/web/logs/runtime.log | grep -i ocs
```

## 8. 科目与知识图谱

科目 → 新建科目 → 打开它。

**预期**：能进入科目页，图谱区域显示「让 Agent 绘制」提示，时间线为空。

## 9. 内嵌浏览器（可选）

Agent 对话里让它打开一个网页。

**预期**：浏览器面板出现画面，约 10–20 fps 刷新，点击能生效。

**如果面板空白**，先确认设备上有没有 Chrome：

```bash
which google-chrome chromium chromium-browser microsoft-edge
```

没有的话这个功能会明确报「未找到 Chrome/Chromium」，属于预期行为。

## 10. 停止 / 升级 / 卸载

```bash
# 停止
sudo systemctl stop zerror
ps aux | grep -E 'zerror|Xvfb|x11vnc' | grep -v grep     # 应该都消失了

# 升级：应用中心再次安装新版本，数据应保留
sudo ls -l /var/apps/zerror/var/web/home/.local/share/zerror/airesponses.db
sudo ls -l /var/apps/zerror/var/web/secure/

# 卸载：应用中心卸载，确认残留清理
sudo ls -l /var/apps/zerror 2>&1       # 应提示不存在
sudo ls -l /tmp/.zx 2>&1               # 应提示不存在
```

### 10.1 重启后能否自动恢复（重要）

`kill -9` / 升级 / `systemctl restart` 之后，Xvfb 会在 `/tmp` 留下
`.X<n>-lock`。**旧版本会因此启动失败**，日志是：

```
ERROR: cannot boot runtime: Xvfb did not become ready
```

2.18.2 起会检查锁文件里的 PID 是否还活着，僵尸或已退出的直接清理。
验证方法：

```bash
sudo systemctl stop zerror && sleep 2
sudo pkill -9 -x Xvfb || true          # 故意制造陈旧锁
sudo systemctl start zerror
sleep 15
sudo grep -E 'Xvfb|display' /var/apps/zerror/var/web/logs/runtime.log | tail -3
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:<端口>/healthz   # 期望 200
```

### 10.2 Linux 一键包的卸载

```bash
# 保留数据
sudo /opt/zerror-web/uninstall.sh

# 连数据一起删除
sudo /opt/zerror-web/uninstall.sh --purge

# 自定义安装位置（记录了 install.conf，也可以不写参数）
sudo /opt/zerror-web/uninstall.sh --prefix /opt/zerror-web --data /var/lib/zerror-web
```

安装时会把实际路径写进 `$PREFIX/install.conf` 并软链到
`/etc/zerror-web.conf`，卸载脚本据此定位。若 `userdel` 因用户仍有进程而失败，
手动 `sudo userdel zerror` 即可。

## 反馈模板

```
飞牛版本：
设备架构：
安装包版本：
卡在第几步：
该步实际输出：
（附上对应的日志片段）
```

## 已知的、非缺陷的行为

| 现象 | 说明 |
| --- | --- |
| Web 版模型配置与桌面版不共享 | 刻意设计，避免写坏桌面版的 vault |
| OCS 请求记录里「问题」列可能为空 | 只有 `/query` 写入日志，其他路径不记 |
| 内嵌浏览器镜像约 10–20 fps | 截图推流，不是真实视频流 |
| 浏览器网络面板部分条目耗时为 0 | 命中缓存或不发请求的资源 |
| 没有 Chrome 时内嵌浏览器不可用 | 会明确报错，不影响其他功能 |
