package gateway

import (
	"fmt"
	"html"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"zerror-fnos/internal/auth"
	"zerror-fnos/internal/config"
	"zerror-fnos/internal/logx"
)

// Server is the HTTP layer shared by port mode and fnOS gateway mode.
type Server struct {
	cfg  *config.Config
	auth *auth.Store
	log  *logx.Logger

	mux        *http.ServeMux
	vncAddr    string
	webRoot    string
	uploadPath string
	api        http.Handler
}

// New builds the HTTP handler.
func New(cfg *config.Config, store *auth.Store, log *logx.Logger, vncAddr string) *Server {
	s := &Server{
		cfg:        cfg,
		auth:       store,
		log:        log,
		mux:        http.NewServeMux(),
		vncAddr:    vncAddr,
		webRoot:    cfg.WebRoot(),
		uploadPath: cfg.Uploads(),
	}
	s.routes()
	return s
}

// SetAPI attaches the JSON API handler (/api/*). It must be called before the
// server starts serving.
func (s *Server) SetAPI(h http.Handler) {
	s.api = h
	if h == nil {
		return
	}
	s.mux.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.gatewayRequest(r) && !s.authed(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	if s.cfg.Prefix != "" {
		s.mux.Handle(s.cfg.Prefix+"/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !s.gatewayRequest(r) && !s.authed(r) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			http.StripPrefix(s.cfg.Prefix, h).ServeHTTP(w, r)
		}))
	}
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	// Health probe: used by CLI start, fnOS status check and systemd.
	s.mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"ok":true}`)
	})

	s.mux.HandleFunc("/", s.handleRoot)
	s.mux.HandleFunc("/login", s.handleLogin)
	s.mux.HandleFunc("/logout", s.handleLogout)
	s.mux.HandleFunc("/upload", s.handleUpload)
	s.mux.HandleFunc("/upload/delete", s.handleUploadDelete)
	s.mux.HandleFunc("/uploads/", s.handleDownload)
	s.mux.HandleFunc("/websockify", s.handleVNCWebsocket)
	s.mux.HandleFunc("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(s.cfg.Root, "logo.png"))
	})
	s.mux.HandleFunc("/static/", s.handleStatic)

	// fnOS gateway: everything arrives under the configured prefix. The NAS
	// session has already been validated by fnOS, which forwards the user
	// identity in X-Trim-* headers.
	if s.cfg.Prefix != "" {
		s.mux.HandleFunc(s.cfg.Prefix+"/healthz", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, `{"ok":true}`)
		})
		s.mux.Handle(s.cfg.Prefix+"/", s.gatewayHandler())
	}
}

// gatewayHandler strips the fnOS prefix and serves the normal routes. Requests
// without the gateway identity header are rejected so the Unix socket cannot
// be abused by other local processes.
func (s *Server) gatewayHandler() http.Handler {
	stripped := http.StripPrefix(s.cfg.Prefix, s.mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.Gateway && r.Header.Get("X-Trim-Userid") == "" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		r.Header.Set("X-Zerror-Gateway", "1")
		stripped.ServeHTTP(w, r)
	})
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		if s.cfg.SPA() != "" && (s.authed(r) || s.gatewayRequest(r)) {
			s.serveSPA(w, r)
			return
		}
		s.serveStatic(w, r)
		return
	}
	gw := s.gatewayRequest(r)
	if gw || s.authed(r) {
		if s.cfg.SPA() != "" {
			s.serveSPA(w, r)
			return
		}
		page := "vnc.html"
		target := s.cfg.BaseURL() + page + "?autoconnect=1&resize=scale&reconnect=1&show_dot=1"
		if gw {
			page = "vnc_lite.html"
			target = s.cfg.BaseURL() + page
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	s.renderLogin(w, "")
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.renderLogin(w, "")
		return
	}
	client := clientIP(r)
	if !s.auth.AllowAttempt(client) {
		http.Error(w, "尝试次数过多，请 5 分钟后再试。", http.StatusTooManyRequests)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderLogin(w, "请求无效，请重试。")
		return
	}
	if !s.auth.Check(r.PostFormValue("password")) {
		s.auth.RecordFailure(client)
		s.renderLogin(w, "密码不正确。")
		return
	}
	s.auth.ResetFailures(client)
	http.SetCookie(w, &http.Cookie{
		Name:     "zerror_session",
		Value:    s.auth.IssueSession(),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(auth.SessionTTL.Seconds()),
	})
	http.Redirect(w, r, s.cfg.BaseURL(), http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: "zerror_session", Value: "", Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	http.Redirect(w, r, s.cfg.BaseURL(), http.StatusSeeOther)
}

func (s *Server) handleVNCWebsocket(w http.ResponseWriter, r *http.Request) {
	if !s.gatewayRequest(r) && !s.authed(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ServeWS(w, r, s.vncAddr, s.log)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/static/")
	s.serveFileNamed(w, r, name)
}

// serveSPA serves the built ZError web app (phase B). Unknown paths fall back
// to index.html so client-side routing keeps working.
func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	root := s.cfg.SPA()
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	clean := filepath.Clean("/" + name)
	full := filepath.Join(root, clean)
	if !strings.HasPrefix(full, root) {
		http.NotFound(w, r)
		return
	}
	if info, err := os.Stat(full); err == nil && !info.IsDir() {
		s.setCacheHeaders(w, clean)
		http.ServeFile(w, r, full)
		return
	}
	// SPA fallback.
	index := filepath.Join(root, "index.html")
	if _, err := os.Stat(index); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, index)
}

// setCacheHeaders marks Vite's fingerprinted assets as immutable while keeping
// entry documents revalidated.
func (s *Server) setCacheHeaders(w http.ResponseWriter, clean string) {
	if strings.HasPrefix(clean, "/assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "vnc.html"
	}
	if !s.gatewayRequest(r) && !s.authed(r) && name != "logo.png" {
		s.renderLogin(w, "登录已过期，请重新输入访问密码。")
		return
	}
	s.serveFileNamed(w, r, name)
}

// serveFileNamed serves a file from the noVNC root with template expansion for
// the embedded lite page.
func (s *Server) serveFileNamed(w http.ResponseWriter, r *http.Request, name string) {
	clean := filepath.Clean("/" + name)
	full := filepath.Join(s.webRoot, clean)
	if !strings.HasPrefix(full, s.webRoot) {
		http.NotFound(w, r)
		return
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	if filepath.Base(full) == "vnc_lite.html" {
		data, err := os.ReadFile(full)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		wsPath := "websockify"
		if s.cfg.Prefix != "" {
			wsPath = strings.TrimPrefix(s.cfg.Prefix, "/") + "/websockify"
		}
		body := strings.ReplaceAll(string(data), "__ZERROR_BASE__", s.cfg.BaseURL())
		body = strings.ReplaceAll(body, "__ZERROR_WS__", wsPath)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(body))
		return
	}
	http.ServeFile(w, r, full)
}

// ----------------------------- helpers -----------------------------------

func (s *Server) authed(r *http.Request) bool {
	cookie, err := r.Cookie("zerror_session")
	if err != nil {
		return false
	}
	return s.auth.ValidSession(cookie.Value)
}

func (s *Server) gatewayRequest(r *http.Request) bool {
	return r.Header.Get("X-Zerror-Gateway") == "1" || (s.cfg.Gateway && r.Header.Get("X-Trim-Userid") != "")
}

func clientIP(r *http.Request) string {
	if host, _, err := splitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func splitHostPort(addr string) (string, string, error) {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return addr, "", nil
	}
	return addr[:i], addr[i+1:], nil
}

func writeJSON(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(body))
}

func newVNCProxy(vncAddr string, log *logx.Logger) *httputil.ReverseProxy {
	target := &url.URL{Scheme: "http", Host: vncAddr}
	return &httputil.ReverseProxy{
		Director: func(req *http.Request) { req.URL.Scheme, req.URL.Host = target.Scheme, target.Host },
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("vnc proxy error: %v", err)
			http.Error(w, "vnc unavailable", http.StatusBadGateway)
		},
	}
}

// renderLogin writes the password form.
func (s *Server) renderLogin(w http.ResponseWriter, message string) {
	msg := ""
	if message != "" {
		msg = fmt.Sprintf(`<div class="error">%s</div>`, html.EscapeString(message))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(loginPage(s.cfg.BaseURL(), msg)))
}

func loginPage(base, message string) string {
	return `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ZError 登录</title>
<style>
 body{margin:0;min-height:100vh;display:grid;place-items:center;
  font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;
  background:radial-gradient(circle at 12% 0%,#fff7e2 0%,#f4f7fc 46%,#e9eef7 100%);color:#1f2937}
 .card{width:min(380px,92vw);background:#fff;border:1px solid rgba(15,23,42,.08);
  border-radius:18px;padding:28px 26px;box-shadow:0 18px 50px rgba(30,41,59,.14)}
 h1{font-size:19px;margin:0 0 6px}
 p{color:#6b7280;font-size:13px;margin:0 0 18px;line-height:1.7}
 input{width:100%;box-sizing:border-box;padding:11px 13px;border-radius:10px;
  border:1px solid #d7dce5;font-size:14px;outline:none}
 input:focus{border-color:#f0ac1c;box-shadow:0 0 0 3px rgba(240,172,28,.16)}
 button{width:100%;margin-top:12px;padding:11px;border:0;border-radius:10px;
  background:linear-gradient(180deg,#ffc84d,#f2ab16);color:#3d2a00;font-weight:700;font-size:14px;cursor:pointer}
 .error{margin-bottom:12px;padding:9px 11px;border-radius:9px;background:#fef2f2;color:#b42318;font-size:13px}
</style></head><body><form class="card" method="post" action="` + base + `login">
 <h1>ZError 题库</h1>
 <p>请输入访问密码。</p>` + message + `
 <input type="password" name="password" autofocus autocomplete="current-password" placeholder="访问密码">
 <button type="submit">登录</button>
</form></body></html>`
}
