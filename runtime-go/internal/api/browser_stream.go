package api

import (
	"fmt"
	"net/http"
	"time"
)

// handleBrowserStream streams live screencast frames for one page as SSE.
// Fallback for browsers that refuse EventSource: the shim can keep polling
// /api/invoke with browser_screenshot instead.
func (h *Handler) handleBrowserStream(w http.ResponseWriter, r *http.Request) {
	if h.browser == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "内嵌浏览器未启用"})
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "缺少 id"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "不支持流式响应"})
		return
	}

	frames, last, cancel, err := h.browser.SubscribeScreencast(id)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, ": connected\n\n")
	if last != "" {
		fmt.Fprintf(w, "data: %s\n\n", last)
	}
	flusher.Flush()

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case frame, open := <-frames:
			if !open {
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", frame)
			flusher.Flush()
		}
	}
}