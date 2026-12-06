package api

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"zerror-fnos/internal/files"
)

// fileRoutes serves the user file store used by the web UI's import/export.
//
//	GET    /api/files        list
//	POST   /api/files?name=  upload (raw body)
//	GET    /api/files/{id}   download
//	DELETE /api/files/{id}   delete
func (h *Handler) handleFiles(w http.ResponseWriter, r *http.Request, rest string) {
	if h.files == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "文件服务未启用"})
		return
	}
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		switch r.Method {
		case http.MethodGet:
			items, err := h.files.List()
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"items": items})
		case http.MethodPost:
			h.uploadFile(w, r)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "不支持的方法"})
		}
		return
	}

	id := rest
	switch r.Method {
	case http.MethodGet:
		f, meta, err := h.files.Open(id)
		if err != nil {
			h.fileError(w, err)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", files.ContentType(meta.Name))
		w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+escapeHeader(meta.Name))
		w.Header().Set("Cache-Control", "no-store")
		_, _ = copyStream(w, f)
	case http.MethodDelete:
		if err := h.files.Delete(id); err != nil {
			h.fileError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "不支持的方法"})
	}
}

func (h *Handler) uploadFile(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" {
		name = r.Header.Get("X-Zerror-Filename")
	}
	defer r.Body.Close()
	body := http.MaxBytesReader(w, r.Body, files.MaxSize)
	meta, err := h.files.Save(name, body)
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, files.ErrInvalidName) {
			code = http.StatusBadRequest
		}
		if strings.Contains(err.Error(), "上限") {
			code = http.StatusRequestEntityTooLarge
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	if h.log != nil {
		h.log.Printf("files: 已上传 %s (%d 字节)", meta.Name, meta.Size)
	}
	writeJSON(w, http.StatusCreated, meta)
}

func (h *Handler) fileError(w http.ResponseWriter, err error) {
	if errors.Is(err, files.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "文件不存在"})
		return
	}
	if errors.Is(err, files.ErrInvalidName) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
}

// copyStream pipes a file to the response.
func copyStream(w http.ResponseWriter, r io.Reader) (int64, error) {
	return io.Copy(w, r)
}

// escapeHeader percent-encodes a filename for RFC 5987 Content-Disposition.
func escapeHeader(name string) string {
	return strings.ReplaceAll(url.QueryEscape(name), "+", "%20")
}