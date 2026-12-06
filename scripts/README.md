# 冒烟测试

`scripts/smoke-test.sh` 把发布前的验证固化成一个可重复执行的脚本，
覆盖安装 → 网关 → 题库 → 科目/图谱 → OCS → 文件/代理 → 自检 → 浏览器 → 升级/卸载。

## 用法

```bash
# 全量（推荐发布前跑）
sudo ./scripts/smoke-test.sh --artifact dist/ZError-Web-linux-x86_64.run

# 跳过浏览器与升级/卸载（没有 Chrome 或想快一点）
sudo ./scripts/smoke-test.sh --fast

# 失败时保留测试实例便于排障
sudo ./scripts/smoke-test.sh --keep

# 指定起始端口（默认 6900，会占用 6900/6901/6902）
sudo ./scripts/smoke-test.sh --port 7000
```

不传 `--artifact` 时，会依次查找 `packages/ZError-Web-linux-x86_64.run`
与 `dist/ZError-Web-linux-x86_64.run`。

## 依赖

- root（要装一个临时实例到 `/opt/zerror-smoke`、`/var/lib/zerror-smoke`）
- `curl`、`python3`
- `google-chrome` / `chromium`（仅浏览器用例；没有就自动跳过）

## 用例分组

| 分组 | 内容 |
| --- | --- |
| 1. 安装包 | 定位包、自解压头部结构 |
| 2. 全新安装 | 退出码、healthz、install.conf、Xvfb/x11vnc 存活、无 Python 残留 |
| 3. 登录与题库 | 登录 303、文件夹、新增题目、模糊搜索 |
| 4. 科目与图谱 | 创建科目、写图谱、复习推进、学习活动 |
| 5. OCS | 启停、`/api/status`、**跨域预检 204**、命中、未命中、请求记录 |
| 6. 文件与代理 | `/api/files`、`/api/proxy` 出网 |
| 7. 自检 | `doctor` 退出码与无 FAIL 项 |
| 8. 内嵌浏览器 | engine、capabilities、打开、标题、截图、网络记录 |
| 9. 升级与卸载 | 升级退出码、升级后数据保留、卸载清程序留数据 |

## 退出码

- `0` 全部通过
- `1` 有失败用例（或安装包缺失）

## 清理行为

默认结束时删除 `/opt/zerror-smoke`、`/var/lib/zerror-smoke`、`/etc/zerror-web.conf`
并杀掉测试进程；`--keep` 会保留它们，方便手动进去看。

## 与真机验证的关系

这个脚本验证的是**代码与打包**，跑在 Linux 上。
飞牛特有的三件事（应用中心安装、桌面 iframe 承载、系统集成显示）它覆盖不到，
见 [docs/fnos-verification.md](../docs/fnos-verification.md)。
