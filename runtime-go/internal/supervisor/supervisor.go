package supervisor

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"zerror-fnos/internal/config"
	"zerror-fnos/internal/logx"
)

// Supervisor owns every child process required to run ZError headlessly.
type Supervisor struct {
	cfg *config.Config
	log *logx.Logger

	display     int
	displayAddr string
	vncPort  int
	xvfb     *exec.Cmd
	x11vnc   *exec.Cmd

	mu       sync.Mutex
	app      *exec.Cmd
	stopping bool
	wg       sync.WaitGroup
}

// New builds a supervisor for cfg.
func New(cfg *config.Config, log *logx.Logger) *Supervisor {
	return &Supervisor{cfg: cfg, log: log}
}

// VNCAddr is the loopback address the gateway should proxy to.
func (s *Supervisor) VNCAddr() string {
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(s.vncPort))
}

// Boot prepares the data directory and starts every child process. It returns
// once the VNC server accepts connections, so the gateway can start serving.
func (s *Supervisor) Boot(ctx context.Context) error {
	if err := s.prepareDirs(); err != nil {
		return err
	}
	if err := s.ensureApp(); err != nil {
		return err
	}

	display, err := pickDisplay()
	if err != nil {
		return err
	}
	s.display = display
	unixOK := ensureX11SocketDir()
	if err := s.linkXkbcomp(); err != nil {
		s.log.Printf("warning: cannot link xkbcomp: %v", err)
	}
	if err := s.startXvfb(ctx, unixOK); err != nil {
		return err
	}
	s.startAppWatchdog(ctx)
	s.fitWindowWhenReady(ctx)

	if err := s.startX11vnc(ctx); err != nil {
		return err
	}
	return nil
}

func (s *Supervisor) prepareDirs() error {
	// Reap leftovers from a previous instance that was killed without cleanup.
	if data, err := os.ReadFile(s.cfg.PIDFile()); err == nil {
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 1 && pid != os.Getpid() {
			if proc, err := os.FindProcess(pid); err == nil {
				_ = proc.Signal(syscall.SIGTERM)
				time.Sleep(500 * time.Millisecond)
				_ = proc.Signal(syscall.SIGKILL)
			}
		}
	}

	for _, dir := range []string{
		s.cfg.Data, s.cfg.Logs(), s.cfg.TmpDir(), s.cfg.Home(),
		s.cfg.Secure(), s.cfg.Uploads(), s.cfg.RunDir(),
		filepath.Join(s.cfg.Home(), ".local", "share"),
		filepath.Join(s.cfg.Home(), ".config"),
		filepath.Join(s.cfg.Home(), ".cache"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	_ = os.Chmod(s.cfg.Data, 0o700)
	_ = os.Chmod(s.cfg.RunDir(), 0o700)
	return nil
}

// ensureApp extracts the bundled AppImage exactly once.
func (s *Supervisor) ensureApp() error {
	if fileExists(filepath.Join(s.cfg.AppDir(), "AppRun")) {
		return nil
	}
	image := filepath.Join(s.cfg.Root, "App", "ZError.AppImage")
	if !fileExists(image) {
		return fmt.Errorf("missing AppImage: %s", image)
	}
	s.log.Printf("extracting ZError runtime (first start only)")
	cmd := exec.Command(image, "--appimage-extract")
	cmd.Dir = s.cfg.Data
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("cannot extract AppImage: %w", err)
	}
	extracted := filepath.Join(s.cfg.Data, "squashfs-root")
	if !fileExists(filepath.Join(extracted, "AppRun")) {
		return errors.New("extraction produced no AppRun")
	}
	_ = os.RemoveAll(s.cfg.AppDir())
	if err := os.Rename(extracted, s.cfg.AppDir()); err != nil {
		return err
	}
	return nil
}

// xkbSharedDir is where the bundled keymap compiler is exposed. Xvfb holds a
// fixed 8-byte path (patched from /usr/bin), so the directory has to stay
// short; it is created world-writable so any app user can (re)create the link.
const xkbSharedDir = "/tmp/.zx"

// linkXkbcomp exposes the bundled keymap compiler at the path the patched
// Xvfb binary looks for.
//
// The link is shared by every ZError installation on the host, and each bundle
// ships an identical xkbcomp. If another user's instance owns the link, reuse
// it instead of failing: replacing it would break the other instance.
func (s *Supervisor) linkXkbcomp() error {
	if err := os.MkdirAll(xkbSharedDir, 0o1777); err != nil {
		return err
	}
	_ = os.Chmod(xkbSharedDir, 0o1777)

	link := filepath.Join(xkbSharedDir, "xkbcomp")
	target := filepath.Join(s.cfg.Root, "bin", "xkbcomp")

	if info, err := os.Stat(link); err == nil && info.Mode()&0o111 != 0 {
		// An executable xkbcomp is already in place; it is compatible.
		return nil
	}
	_ = os.Remove(link)
	if err := os.Symlink(target, link); err != nil {
		return err
	}
	_ = os.Chmod(link, 0o755)
	return nil
}

// ensureX11SocketDir makes sure /tmp/.X11-unix exists and is world-writable
// with the sticky bit; Xvfb refuses to bind otherwise. Returns false when the
// directory cannot be fixed (not our own file), so the caller can fall back to
// a TCP display.
func ensureX11SocketDir() bool {
	const dir = "/tmp/.X11-unix"
	if err := os.MkdirAll(dir, 0o1777); err != nil {
		return false
	}
	if info, err := os.Stat(dir); err == nil && info.Mode().Perm() == 0o777 && info.Mode()&os.ModeSticky != 0 {
		return true
	}
	if err := os.Chmod(dir, 0o1777); err != nil {
		return false
	}
	info, err := os.Stat(dir)
	return err == nil && info.Mode()&os.ModeSticky != 0
}

func (s *Supervisor) startXvfb(ctx context.Context, unixOK bool) error {
	screen := s.cfg.Screen() + "x24"
	xkbdir := filepath.Join(s.cfg.Root, "share", "X11", "xkb")

	if unixOK {
		args := []string{
			fmt.Sprintf(":%d", s.display),
			"-screen", "0", screen,
			"-nolisten", "tcp",
			"-xkbdir", xkbdir,
		}
		ready := func() bool { return x11ProbeUnix(s.display) }
		if err := s.tryXvfb(ctx, args, fmt.Sprintf(":%d", s.display), fmt.Sprintf(":%d", s.display), ready); err == nil {
			return nil
		} else {
			s.log.Printf("unix display unavailable (%v), retrying over loopback TCP", err)
		}
	}

	// Fallback: loopback TCP display. Needed when /tmp/.X11-unix is not
	// writable by the app user (some minimal images ship it as 0777 root).
	// The X server always takes ":N"; clients connect via "127.0.0.1:N".
	port := 6000 + s.display
	if !portFree(port) {
		return fmt.Errorf("display port %d is already in use", port)
	}
	args := []string{
		fmt.Sprintf(":%d", s.display),
		"-screen", "0", screen,
		"-listen", "tcp", "-nolisten", "unix", "-ac",
		"-xkbdir", xkbdir,
	}
	ready := func() bool { return x11ProbeTCP(s.display) }
	return s.tryXvfb(ctx, args, fmt.Sprintf(":%d", s.display),
		fmt.Sprintf("127.0.0.1:%d", s.display), ready)
}

// portFree reports whether a loopback TCP port can be bound.
func portFree(port int) bool {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func (s *Supervisor) tryXvfb(ctx context.Context, args []string, serverDisplay, clientAddr string, ready func() bool) error {
	cmd := command(ctx, filepath.Join(s.cfg.Root, "bin", "Xvfb"), args...)
	cmd.Env = s.baseEnv()
	if err := s.attachLog(cmd, "xvfb.log"); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot start Xvfb: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-exited:
			return fmt.Errorf("Xvfb exited (%v)", err)
		default:
		}
		if ready() {
			s.xvfb = cmd
			s.displayAddr = clientAddr
			s.log.Printf("Xvfb %s %s", clientAddr, s.cfg.Screen())
			return nil
		}
		time.Sleep(120 * time.Millisecond)
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	return fmt.Errorf("Xvfb did not become ready")
}

// startAppWatchdog keeps ZError running: it restarts the app whenever it exits.
func (s *Supervisor) startAppWatchdog(ctx context.Context) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			s.mu.Lock()
			if s.stopping {
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()

			cmd := command(ctx, filepath.Join(s.cfg.AppDir(), "AppRun"))
			cmd.Env = s.appEnv()
			if err := s.attachLog(cmd, "app.log"); err != nil {
				s.log.Printf("cannot open app log: %v", err)
			}
			s.log.Printf("launching ZError with DISPLAY=%s LD_LIBRARY_PATH=%s", s.displayAddr, os.Getenv("LD_LIBRARY_PATH"))
			if err := cmd.Start(); err != nil {
				s.log.Printf("cannot start ZError: %v", err)
				if !sleepCtx(ctx, 2*time.Second) {
					return
				}
				continue
			}
			s.mu.Lock()
			s.app = cmd
			s.mu.Unlock()
			s.log.Printf("ZError started (pid %d)", cmd.Process.Pid)

			_ = cmd.Wait()

			s.mu.Lock()
			s.app = nil
			stopping := s.stopping
			s.mu.Unlock()
			if stopping {
				return
			}
			s.log.Printf("ZError exited, restarting in 2s")
			if !sleepCtx(ctx, 2*time.Second) {
				return
			}
		}
	}()
}

// fitWindowWhenReady waits for the main window and keeps it filling the
// virtual screen. The app restores its own size shortly after start, so the
// loop runs for two minutes.
func (s *Supervisor) fitWindowWhenReady(ctx context.Context) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		var win string
		for i := 0; i < 25; i++ {
			if win = s.findWindow(); win != "" {
				break
			}
			if !sleepCtx(ctx, time.Second) {
				return
			}
		}
		if win == "" {
			s.log.Printf("warning: ZError window not detected yet")
			return
		}
		s.resize(win)
		s.log.Printf("window %s resized to %s", win, s.cfg.Screen())
		for i := 0; i < 120; i++ {
			if !sleepCtx(ctx, time.Second) {
				return
			}
			if w := s.findWindow(); w != "" {
				s.resize(w)
			}
		}
	}()
}

// findWindow looks for the largest visible window that belongs to ZError.
func (s *Supervisor) findWindow() string {
	queries := [][]string{
		{"search", "--name", "ZError"},
		{"search", "--onlyvisible", "--class", "zerror"},
		{"search", "--onlyvisible", "--class", "."},
	}
	for _, q := range queries {
		out, err := s.xdo(q...).Output()
		if err != nil {
			continue
		}
		for _, id := range strings.Fields(string(out)) {
			w, h, ok := s.windowSize(id)
			if ok && w >= 640 && h >= 480 {
				return id
			}
		}
	}
	return ""
}

// xdo builds an xdotool command bound to our private display.
func (s *Supervisor) xdo(args ...string) *exec.Cmd {
	cmd := exec.Command(filepath.Join(s.cfg.Root, "bin", "xdotool"), args...)
	cmd.Env = s.baseEnv()
	return cmd
}

func (s *Supervisor) windowSize(id string) (int, int, bool) {
	out, err := s.xdo("getwindowgeometry", "--shell", id).Output()
	if err != nil {
		return 0, 0, false
	}
	var w, h int
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			continue
		}
		switch k {
		case "WIDTH":
			w = n
		case "HEIGHT":
			h = n
		}
	}
	return w, h, w > 0 && h > 0
}

func (s *Supervisor) resize(id string) {
	_ = s.xdo("windowmove", id, "0", "0").Run()
	_ = s.xdo("windowsize", id,
		strconv.Itoa(s.cfg.ScreenW), strconv.Itoa(s.cfg.ScreenH)).Run()
	_ = s.xdo("windowfocus", id).Run()
}

func (s *Supervisor) startX11vnc(ctx context.Context) error {
	port, err := pickPort(5900, 5940)
	if err != nil {
		return err
	}
	s.vncPort = port
	args := []string{
		"-display", s.displayAddr,
		"-rfbport", strconv.Itoa(port),
		"-localhost", "-forever", "-shared", "-nopw",
		"-noxdamage", "-repeat", "-wait", "30", "-defer", "30",
		"-speeds", "lan", "-ncache", "0",
	}
	// A TCP display is treated as "remote" by x11vnc, which then aborts on
	// MIT-SHM; disabling shared memory keeps the TCP fallback usable.
	if !strings.HasPrefix(s.displayAddr, ":") {
		args = append(args, "-noshm")
	}
	cmd := command(ctx, filepath.Join(s.cfg.Root, "bin", "x11vnc"), args...)
	cmd.Env = s.baseEnv()
	if err := s.attachLog(cmd, "x11vnc.log"); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot start x11vnc: %w", err)
	}
	s.x11vnc = cmd
	s.log.Printf("x11vnc on 127.0.0.1:%d", port)
	return waitFor(20*time.Second, 150*time.Millisecond, func() bool {
		conn, err := net.DialTimeout("tcp", s.VNCAddr(), 300*time.Millisecond)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	})
}

// Shutdown stops all children, app first, then the display server.
func (s *Supervisor) Shutdown() {
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	s.stopping = true
	app := s.app
	s.mu.Unlock()

	s.log.Printf("stopping children")
	terminate(app)
	terminate(s.x11vnc)
	terminate(s.xvfb)
	s.wg.Wait()
	_ = os.Remove(fmt.Sprintf("/tmp/.X%d-lock", s.display))
	_ = os.Remove(s.cfg.PIDFile())
	s.log.Printf("stopped")
}

func terminate(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	done := make(chan struct{})
	go func() { _, _ = cmd.Process.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// baseEnv is the shared environment for Xvfb/x11vnc. Wayland variables must be
// stripped: if they are inherited, x11vnc refuses to start ("Wayland display
// server detected") and WebKit tries to use the wrong backend.
func (s *Supervisor) baseEnv() []string {
	blocked := map[string]bool{
		"WAYLAND_DISPLAY":  true,
		"XDG_SESSION_TYPE": true,
		"XDG_SESSION_DESKTOP": true,
		"XDG_CURRENT_DESKTOP": true,
		"GDK_BACKEND":      true, // re-set explicitly for the app
		"DISPLAY":          true,
		"HOME":             true,
		"TMPDIR":           true,
		"PATH":             true,
	}
	env := make([]string, 0, len(os.Environ())+8)
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 && blocked[kv[:i]] {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"DISPLAY="+s.displayAddr,
		"HOME="+s.cfg.Home(),
		"TMPDIR="+s.cfg.TmpDir(),
		"PATH="+filepath.Join(s.cfg.Root, "bin")+":"+os.Getenv("PATH"),
	)
	return env
}

// appEnv is the full environment required by the ZError WebKit window.
func (s *Supervisor) appEnv() []string {
	root, data := s.cfg.Root, s.cfg.Data
	appDir := s.cfg.AppDir()
	home := s.cfg.Home()
	env := s.baseEnv()
	env = append(env,
		"XDG_DATA_HOME="+filepath.Join(home, ".local", "share"),
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
		"XDG_RUNTIME_DIR="+s.cfg.RunDir(),
		"XDG_DATA_DIRS="+filepath.Join(root, "share")+":/usr/share",
		"LD_LIBRARY_PATH="+strings.Join([]string{
			filepath.Join(root, "lib"),
			filepath.Join(appDir, "usr", "lib"),
			filepath.Join(appDir, "usr", "lib", "x86_64-linux-gnu"),
		}, ":"),
		"FONTCONFIG_PATH="+filepath.Join(root, "etc", "fonts"),
		"FONTCONFIG_FILE="+filepath.Join(root, "etc", "fonts", "fonts.conf"),
		"XKB_CONFIG_ROOT="+filepath.Join(root, "share", "X11", "xkb"),
		"LIBGL_ALWAYS_SOFTWARE=1",
		"MESA_LOADER_DRIVER_OVERRIDE=swrast",
		"GALLIUM_DRIVER=llvmpipe",
		"EGL_PLATFORM=x11",
		"LIBGL_DRIVERS_PATH="+filepath.Join(root, "lib", "dri"),
		"__EGL_VENDOR_LIBRARY_FILENAMES="+filepath.Join(root, "etc", "glvnd", "egl_vendor.d", "50_mesa.json"),
		"__GLX_VENDOR_LIBRARY_NAME=mesa",
		"WEBKIT_DISABLE_COMPOSITING_MODE=1",
		"WEBKIT_DISABLE_DMABUF_RENDERER=1",
		"GDK_BACKEND=x11",
		"NO_AT_BRIDGE=1",
		"GTK_USE_PORTAL=0",
		"GSETTINGS_BACKEND=memory",
		"MALLOC_ARENA_MAX=2",
		"ZERROR_WEB_DATA="+data,
	)
	if os.Getenv("LANG") == "" {
		env = append(env, "LANG=C.UTF-8")
	}
	return env
}

func (s *Supervisor) attachLog(cmd *exec.Cmd, name string) error {
	f, err := os.OpenFile(filepath.Join(s.cfg.Logs(), name),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = f, f
	return nil
}

// command builds an exec.Cmd that owns a new process group, so Shutdown and
// the watchdog can signal the whole child tree.
//
// Pdeathsig is deliberately NOT used: Go destroys and recreates OS threads, and
// a Pdeathsig attached by a thread that later exits kills healthy children
// (observed as Xvfb dying right after start). Children are stopped explicitly.
func command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// pickDisplay returns a free X display number.
//
// Xvfb refuses to start when /tmp/.X<n>-lock exists, even if the process that
// created it is long gone. A `kill -9` (systemd restart, upgrade, pkill) always
// leaves that lock behind, so without cleanup the service fails to come back
// after a hard stop — the display range eventually runs out and the runtime
// reports "Xvfb did not become ready".
func pickDisplay() (int, error) {
	for n := 99; n <= 160; n++ {
		lockPath := fmt.Sprintf("/tmp/.X%d-lock", n)
		socketPath := fmt.Sprintf("/tmp/.X11-unix/X%d", n)
		if fileExists(lockPath) || fileExists(socketPath) {
			if !displayStale(lockPath, socketPath) {
				continue
			}
			// Stale artifacts from a killed server: remove so Xvfb can bind.
			_ = os.Remove(lockPath)
			_ = os.Remove(socketPath)
			if fileExists(lockPath) || fileExists(socketPath) {
				continue
			}
		}
		// Skip numbers whose loopback TCP port is taken: the TCP fallback would
		// collide, and a busy port usually means another X server is around.
		if !portFree(6000 + n) {
			continue
		}
		return n, nil
	}
	return 0, errors.New("no free X display")
}

// displayStale reports whether a display's lock/socket belong to a dead server.
// The lock file holds the owning PID as its first line.
func displayStale(lockPath, socketPath string) bool {
	if raw, err := os.ReadFile(lockPath); err == nil {
		text := strings.TrimSpace(string(raw))
		if pid, convErr := strconv.Atoi(text); convErr == nil && pid > 0 {
			return !processAlive(pid)
		}
		// Unparseable lock content: assume stale.
		return true
	}
	if fileExists(socketPath) {
		// Socket without a lock file: probe it; if nothing answers, it is stale.
		return !x11ProbeUnixPath(socketPath)
	}
	return true
}

// DisplayStaleFile reports whether an X lock file belongs to a dead server.
// Exported so the doctor command can report stale locks without importing the
// probe internals.
func DisplayStaleFile(lockPath string) bool {
	raw, err := os.ReadFile(lockPath)
	if err != nil {
		return false
	}
	text := strings.TrimSpace(string(raw))
	if pid, convErr := strconv.Atoi(text); convErr == nil && pid > 0 {
		return !processAlive(pid)
	}
	return true
}

// processAlive reports whether a PID is running and not a zombie.
func processAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	if runtime.GOOS != "linux" {
		return true
	}
	// signal 0 probes existence; a zombie still answers, so also check state.
	if err := proc.Signal(syscall.Signal(0)); err != nil {
		return false
	}
	statPath := fmt.Sprintf("/proc/%d/stat", pid)
	raw, err := os.ReadFile(statPath)
	if err != nil {
		return true
	}
	fields := strings.Fields(string(raw))
	if len(fields) >= 3 && fields[2] == "Z" {
		return false
	}
	return true
}

func pickPort(from, to int) (int, error) {
	for p := from; p <= to; p++ {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err == nil {
			_ = ln.Close()
			return p, nil
		}
	}
	return 0, errors.New("no free VNC port")
}

func waitFor(timeout, interval time.Duration, cond func() bool) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return nil
		}
		time.Sleep(interval)
	}
	return errors.New("timeout")
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
