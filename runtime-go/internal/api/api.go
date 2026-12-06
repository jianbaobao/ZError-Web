// Package api exposes ZError's question bank over plain HTTP so the web
// frontend can drop Tauri's `invoke` bridge (phase B, batch B1).
//
// Endpoints (also reachable under the fnOS prefix /app/zerror):
//
//	GET    /api/health
//	GET    /api/folders
//	POST   /api/folders            {name, parentId}
//	PATCH  /api/folders/{id}       {name}
//	DELETE /api/folders/{id}
//	GET    /api/questions?folderId=&search=&page=&pageSize=
//	POST   /api/questions          {question, options, type, answer, folderId, ...}
//	PATCH  /api/questions/{id}
//	DELETE /api/questions/{id}
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"zerror-fnos/internal/logx"
	"zerror-fnos/internal/zdb"
)

// Handler serves the JSON API. A nil DB makes every data endpoint return 503,
// which keeps the service usable even before ZError has created its database.
type Handler struct {
	store *zdb.Store
	log   *logx.Logger
}

// New builds the API handler.
func New(store *zdb.Store, log *logx.Logger) *Handler {
	return &Handler{store: store, log: log}
}

// ServeHTTP routes /api/... requests.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api")
	path = strings.TrimSuffix(path, "/")
	if path == "" {
		path = "/"
	}

	switch {
	case path == "/health":
		_, dbErr := h.store.Get()
		h.writeJSON(w, http.StatusOK, map[string]any{"ok": true, "db": dbErr == nil})
	case path == "/folders":
		h.folders(w, r)
	case strings.HasPrefix(path, "/folders/"):
		h.folderByID(w, r, strings.TrimPrefix(path, "/folders/"))
	case path == "/questions":
		h.questions(w, r)
	case strings.HasPrefix(path, "/questions/"):
		h.questionByID(w, r, strings.TrimPrefix(path, "/questions/"))
	default:
		h.writeJSON(w, http.StatusNotFound, map[string]any{"error": "未知接口"})
	}
}

func (h *Handler) requireDB(w http.ResponseWriter) (*zdb.DB, bool) {
	db, err := h.store.Get()
	if err != nil {
		h.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "ZError 数据库尚未就绪，请先启动一次 ZError",
		})
		return nil, false
	}
	return db, true
}

func (h *Handler) folders(w http.ResponseWriter, r *http.Request) {
	db, ok := h.requireDB(w)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		items, err := db.ListFolders()
		if err != nil {
			h.fail(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"items": items})
	case http.MethodPost:
		var body struct {
			Name     string `json:"name"`
			ParentID int64  `json:"parentId"`
		}
		if !h.decode(w, r, &body) {
			return
		}
		id, err := db.AddFolder(body.Name, body.ParentID)
		if err != nil {
			h.fail(w, err)
			return
		}
		h.writeJSON(w, http.StatusCreated, map[string]any{"id": id})
	default:
		h.methodNotAllowed(w)
	}
}

func (h *Handler) folderByID(w http.ResponseWriter, r *http.Request, raw string) {
	db, ok := h.requireDB(w)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		h.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的文件夹 id"})
		return
	}
	switch r.Method {
	case http.MethodPatch, http.MethodPut:
		var body struct {
			Name string `json:"name"`
		}
		if !h.decode(w, r, &body) {
			return
		}
		if err := db.RenameFolder(id, body.Name); err != nil {
			h.fail(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case http.MethodDelete:
		if err := db.DeleteFolder(id); err != nil {
			h.fail(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		h.methodNotAllowed(w)
	}
}

func (h *Handler) questions(w http.ResponseWriter, r *http.Request) {
	db, ok := h.requireDB(w)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		folderID, _ := strconv.ParseInt(q.Get("folderId"), 10, 64)
		page, _ := strconv.Atoi(q.Get("page"))
		pageSize, _ := strconv.Atoi(q.Get("pageSize"))
		result, err := db.ListQuestions(folderID, q.Get("search"), page, pageSize)
		if err != nil {
			h.fail(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, result)
	case http.MethodPost:
		var body zdb.Question
		if !h.decode(w, r, &body) {
			return
		}
		id, err := db.AddQuestion(body)
		if err != nil {
			h.fail(w, err)
			return
		}
		h.writeJSON(w, http.StatusCreated, map[string]any{"id": id})
	default:
		h.methodNotAllowed(w)
	}
}

func (h *Handler) questionByID(w http.ResponseWriter, r *http.Request, raw string) {
	db, ok := h.requireDB(w)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		h.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "无效的题目 id"})
		return
	}
	switch r.Method {
	case http.MethodPatch, http.MethodPut:
		var body zdb.Question
		if !h.decode(w, r, &body) {
			return
		}
		if err := db.UpdateQuestion(id, body); err != nil {
			h.fail(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case http.MethodDelete:
		if err := db.DeleteQuestion(id); err != nil {
			h.fail(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		h.methodNotAllowed(w)
	}
}

// ----------------------------- helpers -----------------------------------

func (h *Handler) decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
	if err := dec.Decode(dst); err != nil {
		h.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return false
	}
	return true
}

func (h *Handler) writeJSON(w http.ResponseWriter, code int, body any) {
	data, err := json.Marshal(body)
	if err != nil {
		http.Error(w, "encoding error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(data)
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	if h.log != nil {
		h.log.Printf("api error: %v", err)
	}
	code := http.StatusInternalServerError
	if errors.Is(err, zdb.ErrInvalid) {
		code = http.StatusBadRequest
	}
	h.writeJSON(w, code, map[string]any{"error": err.Error()})
}

func (h *Handler) methodNotAllowed(w http.ResponseWriter) {
	h.writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "不支持的方法"})
}
