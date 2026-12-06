package api

import (
	"encoding/json"
	"net/http"

	"zerror-fnos/internal/proxy"
)

// handleProxy relays one outbound HTTP call for the browser frontend
// (phase B, batch B3). The page posts a description of the request and gets
// the response back; this bypasses CORS for AI providers and campus APIs.
func (h *Handler) handleProxy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 POST"})
		return
	}
	if h.relay == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "代理未启用"})
		return
	}
	var req proxy.Request
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, proxy.MaxRequest+1<<20))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "请求体不是合法 JSON"})
		return
	}
	if h.secrets != nil {
		for key, value := range req.Headers {
			if resolved, isToken := h.secrets.Resolve(value); isToken {
				req.Headers[key] = resolved
			}
		}
	}
	resp, err := h.relay.Do(r.Context(), req)
	if err != nil {
		code := http.StatusBadGateway
		if h.log != nil {
			h.log.Printf("proxy %s %s failed: %v", req.Method, req.URL, err)
		}
		writeJSON(w, code, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, resp)
}