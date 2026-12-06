package cli

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"zerror-fnos/internal/api"
	"zerror-fnos/internal/auth"
	"zerror-fnos/internal/config"
	"zerror-fnos/internal/files"
	"zerror-fnos/internal/gateway"
	"zerror-fnos/internal/logx"
	"zerror-fnos/internal/browser"
	"zerror-fnos/internal/ocs"
	"zerror-fnos/internal/proxy"
	"zerror-fnos/internal/secret"
	"zerror-fnos/internal/supervisor"
	"zerror-fnos/internal/zdb"
)

// Run dispatches the command line. It always returns a process exit code.
func Run(version string, args []string) int {
	if len(args) == 0 {
		args = []string{"run"}
	}
	switch args[0] {
	case "run", "start":
		// Web 模式：只跑 HTTP 层（内置 Web 前端 + /api），不启动
		// Xvfb/ZError/x11vnc。由 ZERROR_WEB_APP 或 --web 触发。
		if hasWebFlag(args[1:]) || os.Getenv("ZERROR_WEB_APP") != "" {
			return runServeOnly(nil)
		}
		return runService(version)
	case "web":
		return runServeOnly(args[1:])
	case "serve": // internal: HTTP only, used by tests
		return runServeOnly(args[1:])
	case "passwd", "password":
		return runPasswd(args[1:])
	case "url":
		return runURL()
	case "doctor", "check":
		return runDoctor(version)
	case "version", "--version", "-v":
		fmt.Println("zerror-fnos", version)
		return 0
	case "help", "--help", "-h":
		printHelp(version)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", args[0])
		printHelp(version)
		return 2
	}
}

// hasWebFlag reports whether the caller asked for the pure-web runtime.
func hasWebFlag(args []string) bool {
	for _, a := range args {
		if a == "--web" || a == "-web" {
			return true
		}
	}
	return false
}

func printHelp(version string) {
	fmt.Printf(`zerror-fnos %s — ZError 原生运行时（飞牛 fnOS / Linux）

用法:
  zerror-fnos run            启动完整服务（默认，桌面串流模式）
  zerror-fnos run --web      纯 Web 模式（内置前端，不需要虚拟屏幕）
  zerror-fnos serve          只启动 HTTP 网关（调试用）
  zerror-fnos passwd [密码]  设置网页访问密码
  zerror-fnos url            显示访问地址
  zerror-fnos doctor         运行环境自检（路径/依赖/网关/数据）
  zerror-fnos version        显示版本

环境变量:
  ZERROR_WEB_DATA    数据目录        (默认 <root>/data)
  ZERROR_WEB_PORT    HTTP 端口       (默认 6080，0 表示只用 Unix Socket)
  ZERROR_WEB_BIND    监听地址        (默认 0.0.0.0)
  ZERROR_WEB_SOCKET  fnOS 网关 Socket (设置后进入网关模式)
  ZERROR_WEB_PREFIX  网关前缀        (默认 /app/zerror)
  ZERROR_SCREEN      虚拟屏幕        (默认 1440x900)
  ZERROR_WEB_APP     内置 Web 前端目录（设置后进入纯 Web 模式）
`, version)
}

// runService is the production entry point: it boots the supervisor, starts
// the HTTP gateway (TCP and/or Unix socket) and waits for a signal.
func runService(version string) int {
	cfg, warnings, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "配置错误: %v\n", err)
		return 1
	}

	log := logx.New(filepath.Join(cfg.Logs(), "runtime.log"))
	defer log.Close()
	for _, w := range warnings {
		log.Printf("config warning: %s", w)
	}
	log.Printf("zerror-fnos %s starting (root=%s data=%s)", version, cfg.Root, cfg.Data)

	if err := os.WriteFile(cfg.PIDFile(), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		log.Printf("warning: cannot write pid file: %v", err)
	}

	store, err := auth.New(cfg.Secure())
	if err != nil {
		log.Printf("ERROR: cannot init auth store: %v", err)
		return 1
	}
	if !store.HasPassword() {
		if pw := os.Getenv("ZERROR_INIT_PASSWORD"); pw != "" {
			if err := store.SetPassword(pw); err == nil {
				log.Printf("initial password applied")
			}
		}
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	sup := supervisor.New(cfg, log)
	if err := sup.Boot(ctx); err != nil {
		log.Printf("ERROR: cannot boot runtime: %v", err)
		sup.Shutdown()
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
		return 1
	}

	handler := gateway.New(cfg, store, log, sup.VNCAddr())
	zstore := zdb.NewStore(cfg.Home())
	apiHandler := api.New(zstore, log)
	if fstore, ferr := files.New(cfg.Files()); ferr != nil {
		log.Printf("files: 用户文件目录不可用（%v）", ferr)
	} else {
		apiHandler.SetFiles(fstore)
		log.Printf("files: %s", fstore.Root)
	}
	apiHandler.SetProxy(proxy.New())
	browserMgr := browser.NewManager(log, cfg.Data)
	if err := browserMgr.Available(); err != nil {
		log.Printf("browser: %v（browser_* 命令将不可用）", err)
	} else {
		log.Printf("browser: 内嵌浏览器就绪（按需启动 Chrome）")
	}
	apiHandler.SetBrowser(browserMgr)
	defer browserMgr.Shutdown()
	var sstore *secret.Store
	if opened, serr := secret.New(filepath.Join(cfg.Data, "secure")); serr != nil {
		log.Printf("secret: 配置存储不可用（%v）", serr)
	} else {
		sstore = opened
		apiHandler.SetSecrets(sstore)
		log.Printf("secret: %s", filepath.Join(cfg.Data, "secure"))
	}
	ocsServer := ocs.New(zstore, log)
	if sstore != nil {
		ocsServer.SetAnswerer(ocs.NewAnswerer(zstore, sstore, true))
	}
	apiHandler.SetOCS(ocsServer)
	if ocsPort := os.Getenv("ZERROR_OCS_PORT"); ocsPort != "" {
		if n, convErr := strconv.Atoi(ocsPort); convErr == nil {
			if _, startErr := ocsServer.Start(n); startErr != nil {
				log.Printf("ocs: 启动失败（%v）", startErr)
			}
		}
	}
	defer ocsServer.Stop()
	handler.SetAPI(apiHandler)
	defer zstore.Close()
	log.Printf("api: 已挂载 /api（数据库 %s，首次访问时自动打开）", zstore.Path())
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 20 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 2)
	listeners := 0

	if cfg.Socket != "" {
		ln, err := gateway.ListenUnix(cfg.Socket)
		if err != nil {
			log.Printf("ERROR: cannot listen on socket %s: %v", cfg.Socket, err)
			sup.Shutdown()
			return 1
		}
		defer os.Remove(cfg.Socket)
		log.Printf("gateway socket %s (prefix %s)", cfg.Socket, cfg.Prefix)
		go func() { errCh <- srv.Serve(ln) }()
		listeners++
	}
	if cfg.Port > 0 {
		addr := net.JoinHostPort(cfg.Bind, strconv.Itoa(cfg.Port))
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			log.Printf("ERROR: cannot listen on %s: %v", addr, err)
			if listeners == 0 {
				sup.Shutdown()
				return 1
			}
		} else {
			log.Printf("http listening on %s", addr)
			go func() { errCh <- srv.Serve(ln) }()
			listeners++
		}
	}
	if listeners == 0 {
		log.Printf("ERROR: no listener configured")
		sup.Shutdown()
		return 1
	}

	select {
	case <-ctx.Done():
		log.Printf("signal received, shutting down")
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("server error: %v", err)
		}
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	_ = srv.Shutdown(shutdownCtx)
	sup.Shutdown()
	return 0
}

// runServeOnly starts the HTTP layer without Xvfb/ZError; useful for tests and
// for serving against an external VNC server.
// runServeOnly runs the HTTP layer without the Xvfb/ZError/x11vnc supervisor.
// It serves the built web app plus /api, and is also used as a debugging mode.
func runServeOnly(args []string) int {
	cfg, _, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "配置错误: %v\n", err)
		return 1
	}
	vnc := os.Getenv("ZERROR_VNC_ADDR")
	if vnc == "" {
		vnc = "127.0.0.1:5900"
	}
	port := 0
	bind := cfg.Bind
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--vnc":
			vnc = args[i+1]
		case "--port":
			if n, convErr := strconv.Atoi(args[i+1]); convErr == nil {
				port = n
			}
		case "--bind":
			bind = args[i+1]
		}
	}
	log := logx.New(filepath.Join(cfg.Logs(), "serve.log"))
	defer log.Close()
	store, err := auth.New(cfg.Secure())
	if err != nil {
		fmt.Fprintf(os.Stderr, "auth: %v\n", err)
		return 1
	}
	handler := gateway.New(cfg, store, log, vnc)
	zstore := zdb.NewStore(cfg.Home())
	apiHandler := api.New(zstore, log)
	if fstore, ferr := files.New(cfg.Files()); ferr != nil {
		log.Printf("files: 用户文件目录不可用（%v）", ferr)
	} else {
		apiHandler.SetFiles(fstore)
		log.Printf("files: %s", fstore.Root)
	}
	apiHandler.SetProxy(proxy.New())
	browserMgr := browser.NewManager(log, cfg.Data)
	if err := browserMgr.Available(); err != nil {
		log.Printf("browser: %v（browser_* 命令将不可用）", err)
	} else {
		log.Printf("browser: 内嵌浏览器就绪（按需启动 Chrome）")
	}
	apiHandler.SetBrowser(browserMgr)
	defer browserMgr.Shutdown()
	var sstore *secret.Store
	if opened, serr := secret.New(filepath.Join(cfg.Data, "secure")); serr != nil {
		log.Printf("secret: 配置存储不可用（%v）", serr)
	} else {
		sstore = opened
		apiHandler.SetSecrets(sstore)
		log.Printf("secret: %s", filepath.Join(cfg.Data, "secure"))
	}
	ocsServer := ocs.New(zstore, log)
	if sstore != nil {
		ocsServer.SetAnswerer(ocs.NewAnswerer(zstore, sstore, true))
	}
	apiHandler.SetOCS(ocsServer)
	if ocsPort := os.Getenv("ZERROR_OCS_PORT"); ocsPort != "" {
		if n, convErr := strconv.Atoi(ocsPort); convErr == nil {
			if _, startErr := ocsServer.Start(n); startErr != nil {
				log.Printf("ocs: 启动失败（%v）", startErr)
			}
		}
	}
	defer ocsServer.Stop()
	handler.SetAPI(apiHandler)
	defer zstore.Close()
	log.Printf("api: %s", zstore.Path())
	if cfg.SPA() != "" {
		log.Printf("web app: %s", cfg.SPA())
	}

	var ln net.Listener
	if cfg.Socket != "" {
		ln, err = gateway.ListenUnix(cfg.Socket)
		if err != nil {
			fmt.Fprintf(os.Stderr, "socket: %v\n", err)
			return 1
		}
		defer os.Remove(cfg.Socket)
		log.Printf("serve-only on unix:%s (vnc %s)", cfg.Socket, vnc)
	} else {
		if port == 0 {
			port = cfg.Port
		}
		if bind == "" {
			bind = cfg.Bind
		}
		ln, err = net.Listen("tcp", net.JoinHostPort(bind, strconv.Itoa(port)))
		if err != nil {
			fmt.Fprintf(os.Stderr, "listen: %v\n", err)
			return 1
		}
		log.Printf("serve-only on http://%s:%d (vnc %s)", bind, port, vnc)
	}

	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 20 * time.Second}
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return 1
	}
	return 0
}

func runPasswd(args []string) int {
	cfg, _, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "配置错误: %v\n", err)
		return 1
	}
	store, err := auth.New(cfg.Secure())
	if err != nil {
		fmt.Fprintf(os.Stderr, "密码库不可用: %v\n", err)
		return 1
	}
	var pw string
	if len(args) > 0 {
		pw = args[0]
	} else {
		fmt.Print("新密码: ")
		var line string
		if _, err := fmt.Scanln(&line); err != nil {
			fmt.Fprintf(os.Stderr, "读取密码失败: %v\n", err)
			return 1
		}
		pw = line
	}
	if pw == "" {
		fmt.Fprintln(os.Stderr, "密码不能为空")
		return 1
	}
	if err := store.SetPassword(pw); err != nil {
		fmt.Fprintf(os.Stderr, "保存密码失败: %v\n", err)
		return 1
	}
	fmt.Println("密码已更新")
	return 0
}

func runURL() int {
	cfg, _, err := config.Load()
	if err != nil {
		return 1
	}
	if cfg.Socket != "" {
		fmt.Printf("fnOS 网关地址: https://<NAS>/app/zerror\n")
		return 0
	}
	fmt.Printf("http://<服务器IP>:%d/\n", cfg.Port)
	return 0
}
