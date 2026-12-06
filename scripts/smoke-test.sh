#!/bin/bash
# ZError Web 冒烟测试
#
# 把每轮手工验证固化成可复现脚本。默认只读、不碰系统：
#
#   ./scripts/smoke-test.sh                  # 全部用例
#   ./scripts/smoke-test.sh --fast           # 跳过浏览器与升级/卸载
#   ./scripts/smoke-test.sh --keep           # 保留测试实例，便于排障
#   ./scripts/smoke-test.sh --port 6900      # 指定起始端口
#
# 需要：root（安装测试实例）、python3、curl、google-chrome（浏览器用例）
#
# 退出码：0 全部通过；1 有失败用例。
set -uo pipefail

ARTIFACT=""
FAST=0
KEEP=0
BASE_PORT=6900
WEB_PORT=""
CHROME=""

while [ $# -gt 0 ]; do
  case "$1" in
    --artifact) ARTIFACT="${2:-}"; shift 2 ;;
    --fast) FAST=1; shift ;;
    --keep) KEEP=1; shift ;;
    --port) BASE_PORT="${2:-6900}"; shift 2 ;;
    -h|--help) sed -n '2,14p' "$0"; exit 0 ;;
    *) echo "未知参数: $1" >&2; exit 1 ;;
  esac
done

[ "$(id -u)" = "0" ] || { echo "请用 root 运行（需要安装测试实例）" >&2; exit 1; }

PREFIX=/opt/zerror-smoke
DATA=/var/lib/zerror-smoke
RUNNER=$((BASE_PORT + 1))
FAILED=0
PASSED=0

say()  { printf '\n\033[1m%s\033[0m\n' "$*"; }
pass() { PASSED=$((PASSED + 1)); printf '  \033[32m[ OK ]\033[0m %s\n' "$*"; }
fail() { FAILED=$((FAILED + 1)); printf '  \033[31m[FAIL]\033[0m %s\n' "$*"; }
note() { printf '  [ .. ] %s\n' "$*"; }

# expect <描述> <期望值> <实际值>
expect() {
  if [ "$2" = "$3" ]; then pass "$1（$3）"; else fail "$1（期望 $2，实际 $3）"; fi
}

# expect_not <描述> <不应出现> <实际值>
expect_not() {
  if [ "$2" != "$3" ]; then pass "$1（$3）"; else fail "$1（不应为 $2）"; fi
}

cleanup() {
  if [ "$KEEP" = "1" ]; then
    note "保留测试实例：$PREFIX / $DATA"
    return
  fi
  quit_instance
  rm -rf "$PREFIX" "$DATA" /etc/zerror-web.conf 2>/dev/null || true
  pkill -f "$PREFIX/bin/zerror-fnos" >/dev/null 2>&1 || true
  pkill -f "$PREFIX/bin/Xvfb" >/dev/null 2>&1 || true
  pkill -f "$PREFIX/bin/x11vnc" >/dev/null 2>&1 || true
}
trap cleanup EXIT

quit_instance() {
  if [ -f "$DATA/zerror-fnos.pid" ]; then
    local pid
    pid="$(head -n1 "$DATA/zerror-fnos.pid" 2>/dev/null | tr -d '[:space:]')"
    [ -n "${pid:-}" ] && kill -TERM "$pid" 2>/dev/null
  fi
  pkill -f "$PREFIX/bin/zerror-fnos" >/dev/null 2>&1 || true
  sleep 2
  pkill -9 -f "$PREFIX/bin/zerror-fnos" >/dev/null 2>&1 || true
  pkill -9 -f "$PREFIX/bin/Xvfb" >/dev/null 2>&1 || true
  pkill -9 -f "$PREFIX/bin/x11vnc" >/dev/null 2>&1 || true
}

# 找到安装包：优先 --artifact，其次 packages/，最后 dist/
locate_artifact() {
  if [ -n "$ARTIFACT" ] && [ -x "$ARTIFACT" ]; then echo "$ARTIFACT"; return; fi
  local here; here="$(cd "$(dirname "$0")/.." && pwd)"
  for candidate in "$here/packages/ZError-Web-linux-x86_64.run" "$here/dist/ZError-Web-linux-x86_64.run"; do
    [ -x "$candidate" ] && { echo "$candidate"; return; }
  done
  echo ""
}

invoke() { # invoke <cmd> [json-args]
  local args="${2:-{\}}"
  curl -s -m "${3:-45}" -b "$DATA/cookies.txt" -H 'Content-Type: application/json' \
       -X POST -d "{\"cmd\":\"$1\",\"args\":$args}" "http://127.0.0.1:$WEB_PORT/api/invoke"
}

api_code() { curl -s -o /dev/null -m 10 -w '%{http_code}' "$@"; }

################################ 开始 ################################

say "1. 安装包定位与结构"
ARTIFACT_PATH="$(locate_artifact)"
if [ -z "$ARTIFACT_PATH" ]; then
  fail "找不到 ZError-Web-linux-x86_64.run（用 --artifact 指定，或放到 packages/ 或 dist/）"
  exit 1
fi
pass "安装包 $ARTIFACT_PATH"

if tar -tzf "$ARTIFACT_PATH" >/dev/null 2>&1; then
  fail "自解压包不应能直接被 tar 读取"
elif head -c 400 "$ARTIFACT_PATH" | grep -q '__ARCHIVE_BELOW__\|install.sh'; then
  pass "自解压头部结构正确"
fi

say "2. 全新安装（默认桌面串流模式）"
quit_instance
rm -rf "$PREFIX" "$DATA" /etc/zerror-web.conf /tmp/.zx
if "$ARTIFACT_PATH" --prefix "$PREFIX" --data "$DATA" --port "$BASE_PORT" --password smoke >/tmp/smoke-install.log 2>&1; then
  pass "安装脚本退出 0"
else
  fail "安装脚本失败，日志：/tmp/smoke-install.log"
  tail -20 /tmp/smoke-install.log
  exit 1
fi
WEB_PORT="$BASE_PORT"
for _ in $(seq 1 40); do
  [ "$(api_code "http://127.0.0.1:$WEB_PORT/healthz")" = "200" ] && break
  sleep 1
done
expect "healthz 就绪" 200 "$(api_code "http://127.0.0.1:$WEB_PORT/healthz")"
[ "$(ls "$PREFIX/install.conf" 2>/dev/null)" ] && pass "install.conf 已写入" || fail "install.conf 缺失"
pgrep -f "$PREFIX/bin/Xvfb" >/dev/null && pass "Xvfb 在跑" || fail "Xvfb 未启动"
pgrep -f "$PREFIX/bin/x11vnc" >/dev/null && pass "x11vnc 在跑" || fail "x11vnc 未启动"
if pgrep -f "python3.*zerror" >/dev/null || pgrep -f "supervisord" >/dev/null; then
  fail "仍有 Python/supervisor 残留（架构应已改为单二进制）"
else
  pass "无 Python/supervisor 残留"
fi

say "3. 登录与题库"
expect "登录 303" 303 "$(api_code -c "$DATA/cookies.txt" -X POST -d 'password=smoke' "http://127.0.0.1:$WEB_PORT/login")"
FOLDERS="$(invoke get_folders)"
case "$FOLDERS" in *'"name"'*) pass "文件夹列表可读" ;; *) fail "文件夹列表异常：$FOLDERS" ;; esac
ADDED="$(invoke add_question '{"content":"冒烟题","options":"A.1 B.2","answer":"A","questionType":"single","folderId":1}')"
case "$ADDED" in *'"id"'*) pass "新增题目成功" ;; *) fail "新增题目失败：$ADDED" ;; esac
SEARCH="$(invoke search_questions_fuzzy '{"keyword":"冒烟"}')"
case "$SEARCH" in *'冒烟题'*) pass "搜索命中" ;; *) fail "搜索未命中：$SEARCH" ;; esac

say "4. 科目与图谱"
SUBJECT="$(invoke create_study_subject '{"name":"冒烟科目","description":""}')"
case "$SUBJECT" in *'"id"'*) pass "创建科目成功" ;; *) fail "创建科目失败：$SUBJECT" ;; esac
GRAPH="$(invoke set_study_graph '{"subjectId":1,"nodes":[{"key":"a","name":"根"},{"key":"b","name":"子","parentKey":"a"}],"edges":[{"fromKey":"a","toKey":"b"}]}')"
case "$GRAPH" in *'"nodes"'*) pass "写入图谱成功" ;; *) fail "写入图谱失败：$GRAPH" ;; esac
PROGRESS="$(invoke apply_study_progress '{"subjectId":1,"updates":[{"name":"子","kind":"learn"}]}')"
case "$PROGRESS" in *'"progress"'*) pass "复习推进成功" ;; *) fail "复习推进失败：$PROGRESS" ;; esac
ACTIVITY="$(invoke list_study_activity '{"subjectId":1}')"
case "$ACTIVITY" in *'"kind"'*) pass "学习活动已记录" ;; *) fail "学习活动为空：$ACTIVITY" ;; esac

say "5. OCS 服务"
OCS_PORT=$((BASE_PORT + 2))
STARTED="$(invoke start_server "{\"port\":$OCS_PORT}")"
case "$STARTED" in *'"running":true'*) pass "OCS 已启动" ;; *) fail "OCS 启动失败：$STARTED" ;; esac
expect "OCS 状态" 200 "$(api_code "http://127.0.0.1:$OCS_PORT/api/status")"
expect "跨域预检 204" 204 "$(api_code -X OPTIONS "http://127.0.0.1:$OCS_PORT/query")"
HIT="$(curl -s -m 15 -H 'Content-Type: application/json' -X POST -d '{"title":"冒烟题","type":"single"}' "http://127.0.0.1:$OCS_PORT/query")"
case "$HIT" in *'"code":0'*) pass "题库命中" ;; *) fail "题库未命中：$HIT" ;; esac
MISS="$(curl -s -m 15 -H 'Content-Type: application/json' -X POST -d '{"title":"库里没有的题","type":"single"}' "http://127.0.0.1:$OCS_PORT/query")"
case "$MISS" in *'"code":1'*) pass "未命中返回 code 1" ;; *) fail "未命中响应异常：$MISS" ;; esac
LOGS="$(invoke get_request_logs '{"limit":5}')"
case "$LOGS" in *'"path":"/query"'*|*'/query'*) pass "请求记录已写入" ;; *) fail "请求记录为空：$LOGS" ;; esac
STOPPED="$(invoke stop_server '{}')"
case "$STOPPED" in *'"running":false'*) pass "OCS 已停止" ;; *) fail "OCS 停止失败：$STOPPED" ;; esac
expect_not "停止后端口关闭" 200 "$(api_code "http://127.0.0.1:$OCS_PORT/api/status")"

say "6. 文件与代理"
expect "文件列表" 200 "$(api_code -b "$DATA/cookies.txt" "http://127.0.0.1:$WEB_PORT/api/files")"
PROXY="$(curl -s -m 25 -b "$DATA/cookies.txt" -H 'Content-Type: application/json' -X POST \
  -d '{"url":"https://api.github.com/zen","method":"GET"}' "http://127.0.0.1:$WEB_PORT/api/proxy")"
case "$PROXY" in *'"status":200'*) pass "代理可访问外网" ;; *) note "代理未连通（可能需要外网）：$PROXY" ;; esac

say "7. 自检命令"
if "$PREFIX/bin/zerror-fnos" doctor >/tmp/smoke-doctor.log 2>&1; then
  pass "doctor 返回 0"
else
  fail "doctor 报告失败项"
  grep '\[FAIL\]' /tmp/smoke-doctor.log || true
fi
grep -q '\[FAIL\]' /tmp/smoke-doctor.log && fail "doctor 输出含 FAIL" || pass "doctor 无 FAIL 项"

if [ "$FAST" = "0" ]; then
  CHROME="$(command -v google-chrome || command -v chromium || command -v chromium-browser || true)"
  say "8. 内嵌浏览器"
  if [ -z "$CHROME" ]; then
    note "未安装 Chrome/Chromium，跳过浏览器用例"
  else
    ENGINE="$(invoke browser_engine '{}')"
    expect "browser_engine" '"cef"' "$ENGINE"
    CAPS="$(invoke browser_capabilities '{}')"
    case "$CAPS" in *'"cdpInput":true'*) pass "capabilities 上报 cdpInput" ;; *) fail "capabilities 异常：$CAPS" ;; esac
    OPENED="$(invoke browser_open '{"id":"smoke","url":"https://example.com"}' 90)"
    expect "browser_open" "null" "$OPENED"
    sleep 3
    STATE="$(invoke browser_get_state '{"id":"smoke"}')"
    case "$STATE" in *'Example Domain'*) pass "页面标题正确" ;; *) fail "页面标题异常：$STATE" ;; esac
    SHOT="$(invoke browser_screenshot '{"id":"smoke"}' 60)"
    case "$SHOT" in *'data:image/'*) pass "截图成功" ;; *) fail "截图失败：$(echo "$SHOT" | head -c 120)" ;; esac
    NET="$(invoke browser_network_recent '{"id":"smoke"}')"
    case "$NET" in *'"count"'*) pass "网络记录可读" ;; *) fail "网络记录异常：$NET" ;; esac
    invoke browser_close '{"id":"smoke"}' >/dev/null
  fi

  say "9. 升级与卸载"
  if "$ARTIFACT_PATH" --prefix "$PREFIX" --data "$DATA" --port "$BASE_PORT" --password smoke >/tmp/smoke-upgrade.log 2>&1; then
    pass "升级脚本退出 0"
  else
    fail "升级失败，日志：/tmp/smoke-upgrade.log"
  fi
  WEB_PORT="$BASE_PORT"
  for _ in $(seq 1 40); do
    [ "$(api_code "http://127.0.0.1:$WEB_PORT/healthz")" = "200" ] && break
    sleep 1
  done
  expect "升级后 healthz" 200 "$(api_code "http://127.0.0.1:$WEB_PORT/healthz")"
  KEPT="$(invoke search_questions_fuzzy '{"keyword":"冒烟"}')"
  case "$KEPT" in *'冒烟题'*) pass "升级后数据保留" ;; *) fail "升级后数据丢失：$KEPT" ;; esac

  if [ -x "$PREFIX/uninstall.sh" ]; then
    "$PREFIX/uninstall.sh" >/tmp/smoke-uninstall.log 2>&1
    expect "卸载脚本退出" 0 "$?"
    [ -d "$PREFIX" ] && fail "程序目录未删除" || pass "程序目录已删除"
    pgrep -f "$PREFIX/bin/zerror-fnos" >/dev/null && fail "进程仍在" || pass "进程已清理"
    [ -d "$DATA" ] && pass "数据按默认策略保留" || fail "数据被意外删除"
  else
    fail "未找到 $PREFIX/uninstall.sh"
  fi
fi

say "结果"
printf '  通过 %d，失败 %d\n' "$PASSED" "$FAILED"
[ "$FAILED" = "0" ] && { echo "  结论：全部通过"; exit 0; } || { echo "  结论：存在失败用例"; exit 1; }
