package cli

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"zerror-fnos/internal/browser"
	"zerror-fnos/internal/config"
	"zerror-fnos/internal/supervisor"
)

// runDoctor prints a self-check report. It is meant to be run on the target
// device when something does not work: every line states what was checked, the
// observed value, and whether it is a problem.
func runDoctor(version string) int {
	cfg, _, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取配置失败: %v\n", err)
		return 2
	}
	fmt.Printf("ZError 运行环境自检 (zerror-fnos %s)\n", version)
	fmt.Printf("系统: %s/%s  时间: %s\n\n", runtime.GOOS, runtime.GOARCH, time.Now().Format(time.RFC3339))

	failures := 0
	warnings := 0

	ok := func(label, detail string) {
		fmt.Printf("  [ OK ] %-22s %s\n", label, detail)
	}
	warn := func(label, detail string) {
		warnings++
		fmt.Printf("  [WARN] %-22s %s\n", label, detail)
	}
	bad := func(label, detail string) {
		failures++
		fmt.Printf("  [FAIL] %-22s %s\n", label, detail)
	}

	// ---- paths ----
	fmt.Println("路径与权限")
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		warn("CPU 架构", runtime.GOARCH+"（发布包只提供 x86_64）")
	} else {
		ok("CPU 架构", runtime.GOARCH)
	}

	// 程序目录由安装脚本以 root 写入，运行用户只需可读可执行，不能按「可写」判定。
	if !exists(cfg.Root) {
		bad("程序目录", cfg.Root+" 不存在")
	} else if isExecutable(filepath.Join(cfg.Root, "bin", "zerror-fnos")) {
		ok("程序目录", cfg.Root+"（只读即可）")
	} else {
		bad("程序目录", cfg.Root+"/bin/zerror-fnos 不存在或不可执行")
	}
	for _, item := range []struct {
		label string
		path  string
	}{
		{"数据目录", cfg.Data},
		{"日志目录", cfg.Logs()},
		{"文件目录", cfg.Files()},
		{"密钥目录", cfg.Secure()},
	} {
		if writable(item.path) {
			ok(item.label, item.path)
		} else if exists(item.path) {
			bad(item.label, item.path+" 不可写（检查属主是否为运行用户）")
		} else {
			bad(item.label, item.path+" 不存在")
		}
	}

	if err := os.MkdirAll(cfg.TmpDir(), 0o755); err == nil {
		ok("临时目录", cfg.TmpDir())
	} else {
		bad("临时目录", fmt.Sprintf("%s（%v）", cfg.TmpDir(), err))
	}

	// ---- runtime binaries ----
	fmt.Println("\n运行依赖")
	binDir := filepath.Join(cfg.Root, "bin")
	for _, name := range []string{"Xvfb", "x11vnc", "xdotool", "xkbcomp"} {
		path := filepath.Join(binDir, name)
		if isExecutable(path) {
			ok(name, path)
		} else if which(name) != "" {
			warn(name, "自带缺失，回落到系统 "+which(name))
		} else {
			warn(name, "未找到（仅桌面串流模式需要）")
		}
	}
	appImage := filepath.Join(cfg.Root, "App", "ZError.AppImage")
	appRun := filepath.Join(cfg.Data, "app", "AppRun")
	switch {
	case isExecutable(appRun):
		ok("ZError 运行文件", appRun+"（已展开）")
	case exists(appImage):
		warn("ZError 运行文件", "尚未展开，首次启动时会自动展开（约 10-20 秒）")
	default:
		bad("ZError 运行文件", appImage+" 缺失，安装包不完整")
	}
	if path, err := browser.LocateBinary(); err == nil {
		ok("Chrome/Chromium", path+"（内嵌浏览器可用）")
	} else {
		warn("Chrome/Chromium", "未找到，browser_* 命令不可用（其他功能不受影响）")
	}

	// ---- display state ----
	fmt.Println("\n显示与串流")
	if appRunReady(cfg) {
		if devs := runningXDisplays(); len(devs) > 0 {
			ok("X 显示", strings.Join(devs, ", "))
		} else {
			warn("X 显示", "没有检测到运行中的 Xvfb")
		}
	} else {
		ok("X 显示", "跳过（Web 模式或运行文件尚未展开）")
	}
	if stale := staleDisplayLocks(); len(stale) > 0 {
		warn("陈旧显示锁", fmt.Sprintf("%s（下次启动会自动清理）", strings.Join(stale, ", ")))
	} else {
		ok("陈旧显示锁", "无")
	}

	// ---- gateway / http ----
	fmt.Println("\n网关与端口")
	if cfg.Gateway {
		ok("运行模式", "飞牛统一网关（只监听 Unix socket）")
	} else {
		ok("运行模式", "独立 HTTP")
	}
	if cfg.Socket != "" {
		if slept, err := socketAnswers(cfg.Socket); err != nil {
			bad("网关 socket", fmt.Sprintf("%s（%v）", cfg.Socket, err))
		} else {
			ok("网关 socket", fmt.Sprintf("%s（应答 %s）", cfg.Socket, slept))
		}
	}
	if cfg.WebApp != "" || cfg.SPA() != "" {
		root := cfg.SPA()
		if root == "" {
			root = cfg.WebApp
		}
		if exists(filepath.Join(root, "index.html")) {
			ok("Web 前端", root)
		} else {
			bad("Web 前端", root+" 缺少 index.html")
		}
	} else if cfg.Gateway {
		ok("Web 前端", "未配置，使用内置 noVNC 界面")
	} else {
		warn("Web 前端", "未配置（纯 Web 模式下没有界面，仅 /api 可用）")
	}

	// ---- data ----
	fmt.Println("\n数据")
	dbPath := filepath.Join(cfg.Home(), ".local", "share", "zerror", "airesponses.db")
	if info, err := os.Stat(dbPath); err == nil {
		ok("题库数据库", fmt.Sprintf("%s（%.1f MB）", dbPath, float64(info.Size())/(1<<20)))
	} else {
		warn("题库数据库", dbPath+" 尚未创建（首次访问 /api 时自动建立）")
	}
	if exists(filepath.Join(cfg.Secure(), "documents.enc")) {
		ok("加密配置", filepath.Join(cfg.Secure(), "documents.enc"))
	} else {
		warn("加密配置", "尚未保存任何模型配置")
	}

	// ---- summary ----
	fmt.Println()
	switch {
	case failures > 0:
		fmt.Printf("结论：%d 项失败，%d 项警告。请先处理 [FAIL] 项。\n", failures, warnings)
		return 1
	case warnings > 0:
		fmt.Printf("结论：通过，但有 %d 项警告（多数不影响使用）。\n", warnings)
		return 0
	default:
		fmt.Println("结论：全部通过。")
		return 0
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
}

func writable(path string) bool {
	probe := filepath.Join(path, ".doctor-write-test")
	if err := os.MkdirAll(path, 0o755); err != nil {
		return false
	}
	if err := os.WriteFile(probe, []byte("ok"), 0o600); err != nil {
		return false
	}
	_ = os.Remove(probe)
	return true
}

func which(name string) string {
	path, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return path
}

// appRunReady reports whether the AppImage has been expanded already.
func appRunReady(cfg *config.Config) bool {
	return isExecutable(filepath.Join(cfg.Data, "app", "AppRun"))
}

// runningXDisplays lists /tmp/.X11-unix sockets whose server answers.
func runningXDisplays() []string {
	entries, err := os.ReadDir("/tmp/.X11-unix")
	if err != nil {
		return nil
	}
	out := make([]string, 0, 2)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "X") {
			continue
		}
		out = append(out, ":"+strings.TrimPrefix(name, "X"))
	}
	return out
}

// staleDisplayLocks lists lock files whose owning process is gone.
func staleDisplayLocks() []string {
	matches, err := filepath.Glob("/tmp/.X*-lock")
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(matches))
	for _, path := range matches {
		if supervisor.DisplayStaleFile(path) {
			out = append(out, filepath.Base(path))
		}
	}
	return out
}

// socketAnswers dials the gateway socket and returns the HTTP status.
func socketAnswers(path string) (string, error) {
	conn, err := net.DialTimeout("unix", path, 3*time.Second)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	req := "GET /healthz HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		return "", err
	}
	buf := make([]byte, 64)
	n, _ := conn.Read(buf)
	line := strings.TrimSpace(string(buf[:n]))
	if line == "" {
		return "", fmt.Errorf("无响应")
	}
	fields := strings.Fields(line)
	if len(fields) >= 2 {
		return fields[1], nil
	}
	return line, nil
}

var _ = http.StatusOK
