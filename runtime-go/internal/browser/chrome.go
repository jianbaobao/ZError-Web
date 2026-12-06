package browser

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ErrUnavailable means no Chrome/Chromium binary was found on this host.
var ErrUnavailable = errors.New("未找到 Chrome/Chromium，无法使用内嵌浏览器功能")

// candidates lists the binaries we probe, in preference order.
func candidates() []string {
	if runtime.GOOS == "windows" {
		return []string{
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
			"chrome.exe", "msedge.exe",
		}
	}
	if runtime.GOOS == "darwin" {
		return []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	}
	return []string{
		"google-chrome", "google-chrome-stable", "chromium", "chromium-browser",
		"microsoft-edge", "microsoft-edge-stable", "headless_shell",
		"/usr/bin/google-chrome", "/usr/bin/chromium",
	}
}

// LocateBinary returns the Chrome executable to drive, honouring ZERROR_CHROME.
func LocateBinary() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("ZERROR_CHROME")); custom != "" {
		if _, err := os.Stat(custom); err == nil {
			return custom, nil
		}
		if path, err := exec.LookPath(custom); err == nil {
			return path, nil
		}
		return "", fmt.Errorf("%w（ZERROR_CHROME=%s 不可用）", ErrUnavailable, custom)
	}
	for _, name := range candidates() {
		if filepath.IsAbs(name) {
			if info, err := os.Stat(name); err == nil && !info.IsDir() {
				return name, nil
			}
			continue
		}
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", ErrUnavailable
}

// chromeProcess owns the browser process and reports the DevTools port.
type chromeProcess struct {
	cmd       *exec.Cmd
	port      int
	userData  string
	wsURL     string
	cancel    context.CancelFunc
}

// startChrome launches headless Chrome with remote debugging and waits for the
// DevTools endpoint to come up.
func startChrome(binary, userDataDir string, logf func(string, ...any)) (*chromeProcess, error) {
	if err := os.MkdirAll(userDataDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建浏览器数据目录失败: %w", err)
	}
	// A stale DevToolsActivePort would make us read the wrong port.
	_ = os.Remove(filepath.Join(userDataDir, "DevToolsActivePort"))

	ctx, cancel := context.WithCancel(context.Background())
	args := []string{
		"--headless=new",
		"--remote-debugging-port=0",
		"--user-data-dir=" + userDataDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--disable-dev-shm-usage",
		"--disable-gpu",
		"--hide-scrollbars",
		"--mute-audio",
		"--window-size=1440,900",
		"about:blank",
	}
	if os.Geteuid() == 0 {
		args = append([]string{"--no-sandbox"}, args...)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	// Chrome needs a writable HOME/XDG dirs; service units often run without one.
	env := os.Environ()
	crashDir := filepath.Join(userDataDir, "home")
	_ = os.MkdirAll(crashDir, 0o755)
	home := strings.TrimSpace(os.Getenv("HOME"))
	if home == "" || home == "/nonexistent" {
		env = append(env, "HOME="+crashDir)
	}
	env = append(env, "XDG_CONFIG_HOME="+filepath.Join(crashDir, ".config"),
		"XDG_CACHE_HOME="+filepath.Join(crashDir, ".cache"))
	cmd.Env = env
	logFile, logErr := os.Create(filepath.Join(userDataDir, "chrome.log"))
	if logErr == nil {
		cmd.Stdout = logFile
		cmd.Stderr = logFile
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("启动浏览器失败: %w", err)
	}

	portFile := filepath.Join(userDataDir, "DevToolsActivePort")
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(portFile); err == nil {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) >= 2 {
				var port int
				if _, err := fmt.Sscanf(strings.TrimSpace(lines[0]), "%d", &port); err == nil && port > 0 {
					proc := &chromeProcess{
						cmd:      cmd,
						port:     port,
						userData: userDataDir,
						wsURL:    fmt.Sprintf("ws://127.0.0.1:%d%s", port, strings.TrimSpace(lines[1])),
						cancel:   cancel,
					}
					if logf != nil {
						logf("browser: 已启动 %s（DevTools 端口 %d）", filepath.Base(binary), port)
					}
					return proc, nil
				}
			}
		}
		if cmd.ProcessState != nil && cmd.ProcessState.Exited() {
			cancel()
			return nil, errors.New("浏览器进程已退出")
		}
		time.Sleep(120 * time.Millisecond)
	}
	cancel()
	_ = cmd.Process.Kill()
	return nil, errors.New("浏览器启动超时（30 秒内未就绪）")
}

func (p *chromeProcess) stop() {
	if p == nil {
		return
	}
	if p.cancel != nil {
		p.cancel()
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
	}
}

// readDevToolsPort is used by tests to parse the port file content.
func readDevToolsPort(path string) (int, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	var port int
	line := 0
	var wsPath string
	for scanner.Scan() {
		line++
		text := strings.TrimSpace(scanner.Text())
		if line == 1 {
			if _, err := fmt.Sscanf(text, "%d", &port); err != nil {
				return 0, "", err
			}
		}
		if line == 2 {
			wsPath = text
		}
	}
	return port, wsPath, scanner.Err()
}