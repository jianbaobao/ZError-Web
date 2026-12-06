// Package api exposes ZError's Tauri commands over HTTP.
//
// The single endpoint POST /api/invoke accepts {"cmd": "...", "args": {...}}
// and returns the same JSON the Rust command would return. Argument keys are
// accepted in either camelCase (what the JS frontend sends) or snake_case, and
// response objects use ZError's snake_case field names, so a web adapter can be
// a drop-in replacement for `invoke()` from @tauri-apps/api/core.
//
// GET /api/health reports whether the database is reachable yet.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"zerror-fnos/internal/files"
	"zerror-fnos/internal/logx"
	"zerror-fnos/internal/ocs"
	"zerror-fnos/internal/proxy"
	"zerror-fnos/internal/secret"
	"zerror-fnos/internal/browser"
	"zerror-fnos/internal/zdb"
)

// Handler serves the invoke API.
type Handler struct {
	browser *browser.Manager
	store   *zdb.Store
	files   *files.Store
	relay   *proxy.Client
	secrets *secret.Store
	ocs     *ocs.Server
	log     *logx.Logger
}

// New builds the API handler.
func New(store *zdb.Store, log *logx.Logger) *Handler {
	return &Handler{store: store, log: log}
}

// SetFiles attaches the user file store (phase B, B2). Without it the
// /api/files endpoints report 503.
func (h *Handler) SetFiles(store *files.Store) { h.files = store }

// SetProxy attaches the outbound HTTP relay (phase B, B3).
func (h *Handler) SetProxy(relay *proxy.Client) { h.relay = relay }

// SetSecrets attaches the encrypted document store (phase B, B6).
func (h *Handler) SetSecrets(store *secret.Store) { h.secrets = store }

// SetOCS attaches the OCS question service (phase B, B7).
func (h *Handler) SetOCS(server *ocs.Server) { h.ocs = server }

// SetBrowser attaches the headless browser manager (phase B, B5). Without it the
// browser_* commands report that the embedded browser is unavailable.
func (h *Handler) SetBrowser(manager *browser.Manager) { h.browser = manager }

// ServeHTTP routes /api/... requests (the gateway strips the fnOS prefix).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api"), "/")
	if path == "/browser/stream" {
		h.handleBrowserStream(w, r)
		return
	}
	if path == "/proxy" {
		h.handleProxy(w, r)
		return
	}
	if path == "/files" || strings.HasPrefix(path, "/files/") {
		h.handleFiles(w, r, strings.TrimPrefix(path, "/files"))
		return
	}
	switch path {
	case "", "/", "/health":
		h.handleHealth(w, r)
	case "/invoke":
		h.handleInvoke(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "未知接口"})
	}
}

func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	_, err := h.store.Get()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "db": err == nil})
}

func (h *Handler) handleInvoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 POST"})
		return
	}
	var req struct {
		Cmd  string         `json:"cmd"`
		Args map[string]any `json:"args"`
	}
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return
	}
	if req.Cmd == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少 cmd"})
		return
	}
	args := normalizeKeys(req.Args)

	db, err := h.store.Get()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "ZError 数据库尚未就绪，请先启动一次 ZError",
		})
		return
	}

	result, err := dispatch(h, db, req.Cmd, args)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, zdb.ErrInvalid) {
			code = http.StatusBadRequest
		}
		if h.log != nil {
			h.log.Printf("invoke %s failed: %v", req.Cmd, err)
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// normalizeKeys maps camelCase argument names to snake_case so handlers only
// need to know one spelling.
func normalizeKeys(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[camelToSnake(k)] = v
	}
	return out
}

func camelToSnake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(r + ('a' - 'A'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	data, err := json.Marshal(body)
	if err != nil {
		http.Error(w, "encoding error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(data)
}
