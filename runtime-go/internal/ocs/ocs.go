// Package ocs serves the OCS userscript, which the app calls "让 OCS 连接题库".
//
// The desktop app runs a warp server inside the Tauri process. Here the same
// endpoint is served by the Go runtime so the web deployment can answer OCS
// queries from the question bank.
//
// Scope: the bank lookup path is implemented (title + options match, answer
// returned in OCS's shape). Questions that are not in the bank return
// code 1 with an explanatory message instead of calling a model; the AI
// answering pipeline still lives in the desktop app.
package ocs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"zerror-fnos/internal/logx"
	"zerror-fnos/internal/zdb"
)

// DefaultPort is ZError's default OCS port.
const DefaultPort = 3000

// Status mirrors the ServerInfo struct the UI expects.
type Status struct {
	Running bool    `json:"running"`
	Port    *uint16 `json:"port"`
	URL     *string `json:"url"`
}

// Server owns the OCS listener lifecycle.
type Server struct {
	store  *zdb.Store
	log    *logx.Logger
	answer QuestionAnswerer // optional AI fallback; nil disables it

	mu     sync.Mutex
	srv    *http.Server
	port   int
	broker *broker
}

// QuestionAnswerer answers a question with the configured model and optionally
// stores it. Implemented by AIAnswerer.
type QuestionAnswerer interface {
	Answer(ctx context.Context, title, options, queryType string, images []string) (answer string, savedID int64, err error)
}

// New builds the OCS server bound to the question-bank store.
func New(store *zdb.Store, log *logx.Logger) *Server {
	return &Server{store: store, log: log, broker: newBroker()}
}

// SetAnswerer enables the model fallback for questions missing from the bank.
func (s *Server) SetAnswerer(a QuestionAnswerer) { s.answer = a }

// Start binds the listener and serves in the background.
func (s *Server) Start(port int) (Status, error) {
	if port <= 0 || port > 65535 {
		port = DefaultPort
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv != nil {
		return s.statusLocked(), nil
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return Status{}, fmt.Errorf("端口 %d 启动失败: %w", port, err)
	}
	srv := &http.Server{Handler: s.routes(), ReadHeaderTimeout: 20 * time.Second}
	s.srv = srv
	s.port = port

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			if s.log != nil {
				s.log.Printf("ocs: 服务异常退出: %v", err)
			}
		}
	}()
	if s.log != nil {
		s.log.Printf("ocs: 已监听 0.0.0.0:%d", port)
	}
	return s.statusLocked(), nil
}

// Stop shuts the listener down.
func (s *Server) Stop() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv == nil {
		return Status{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.srv.Shutdown(ctx)
	s.srv = nil
	s.port = 0
	if s.log != nil {
		s.log.Printf("ocs: 已停止")
	}
	return Status{}
}

// Status reports the current listener state.
func (s *Server) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *Server) statusLocked() Status {
	if s.srv == nil {
		return Status{Running: false}
	}
	port := uint16(s.port)
	url := fmt.Sprintf("http://127.0.0.1:%d", s.port)
	return Status{Running: true, Port: &port, URL: &url}
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/query", s.handleQuery)
	mux.HandleFunc("/api/logs/stream", s.handleLogSSE)
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"message": "ZError Web OCS 服务运行中",
			"port":    s.port,
		})
	})
	mux.HandleFunc("/api/time", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"time": time.Now().Format(time.RFC3339)})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><title>ZError OCS</title>
<body style="font-family:system-ui;padding:40px">
<h2>ZError 题库服务已就绪</h2>
<p>把下面的地址填入 OCS 的接口设置：</p>
<pre style="background:#f4f4f5;padding:12px;border-radius:8px">http://本机IP:` + fmt.Sprint(s.port) + `/query</pre>
<p>支持 POST JSON：<code>{"title":"题干","options":"A. … B. …","type":"single"}</code></p>
</body>`))
	})
	return mux
}

// QueryRequest is the subset of OCS's payload this server uses.
type QueryRequest struct {
	Title   string   `json:"title"`
	Options string   `json:"options"`
	Type    string   `json:"type"`
	Images  []string `json:"images"`
}

func (s *Server) handleQuery(w http.ResponseWriter, r *http.Request) {
	// Browsers send a CORS preflight for cross-origin JSON posts (the OCS
	// userscript runs on another origin), so answer it before anything else.
	if r.Method == http.MethodOptions {
		writeJSON(w, http.StatusNoContent, nil)
		return
	}
	var req QueryRequest
	switch r.Method {
	case http.MethodPost:
		defer r.Body.Close()
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20))
		if err := dec.Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"code": 1, "message": "请求格式错误"})
			return
		}
	case http.MethodGet:
		q := r.URL.Query()
		req.Title = q.Get("title")
		req.Options = q.Get("options")
		req.Type = q.Get("type")
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"code": 1, "message": "只支持 GET / POST"})
		return
	}

	started := time.Now()
	requestID := newRequestID()
	ip, userAgent := clientInfo(r)
	rawBody, _ := json.Marshal(req)
	s.broker.publish(map[string]any{
		"id":             requestID,
		"timestamp":      started.UTC().Format(time.RFC3339),
		"method":         r.Method,
		"path":           "/query",
		"status":         nil,
		"response_time":  nil,
		"request_body":   string(rawBody),
		"response_body":  nil,
		"headers":        nil,
		"ip":             ip,
		"user_agent":     userAgent,
		"stage":          "started",
	})
	logQuery := func(status int, response any) {
		body, _ := json.Marshal(response)
		if db, dbErr := s.store.Get(); dbErr == nil {
			_ = db.InsertRequestLog(zdb.LogEntry{
				ID:           requestID,
				Method:       r.Method,
				Path:         "/query",
				Status:       status,
				ResponseTime: time.Since(started).Milliseconds(),
				RequestBody:  string(rawBody),
				ResponseBody: string(body),
				IP:           ip,
				UserAgent:    userAgent,
				Stage:        "completed",
			})
			_ = db.IncrementDailyRequestCount()
		}
		s.broker.publish(map[string]any{
			"id":            requestID,
			"timestamp":     started.UTC().Format(time.RFC3339),
			"method":        r.Method,
			"path":          "/query",
			"status":        status,
			"response_time": time.Since(started).Milliseconds(),
			"request_body":  string(rawBody),
			"response_body": string(body),
			"headers":       nil,
			"ip":            ip,
			"user_agent":    userAgent,
			"stage":         "completed",
		})
	}

	if strings.TrimSpace(req.Title) == "" {
		payload := map[string]any{"code": 1, "message": "题干为空"}
		logQuery(http.StatusOK, payload)
		writeJSON(w, http.StatusOK, payload)
		return
	}

	logAndWrite := func(payload map[string]any) {
		logQuery(http.StatusOK, payload)
		writeJSON(w, http.StatusOK, payload)
	}

	db, err := s.store.Get()
	if err != nil {
		logAndWrite(map[string]any{"code": 1, "message": "题库尚未就绪，请稍后重试"})
		return
	}
	hits, err := db.FindByQuestion(req.Title, req.Options)
	if err != nil {
		if s.log != nil {
			s.log.Printf("ocs: 查询失败: %v", err)
		}
		logAndWrite(map[string]any{"code": 1, "message": "题库查询失败"})
		return
	}
	if len(hits) == 0 {
		if s.answer == nil {
			logAndWrite(map[string]any{"code": 1, "message": "题库中没有这道题"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 150*time.Second)
		defer cancel()
		answer, savedID, err := s.answer.Answer(ctx, req.Title, req.Options, req.Type, req.Images)
		if err != nil {
			if s.log != nil {
				s.log.Printf("ocs: AI 作答失败: %v", err)
			}
			logAndWrite(map[string]any{"code": 1, "message": "AI 作答失败：" + err.Error()})
			return
		}
		if strings.TrimSpace(answer) == "" {
			logAndWrite(map[string]any{"code": 1, "message": "AI 没有给出答案"})
			return
		}
		logAndWrite(map[string]any{
			"code": 0,
			"data": map[string]any{
				"id":                    savedID,
				"question":              req.Title,
				"answer":                answer,
				"is_ai":                 true,
				"is_pending_correction": false,
			},
			"message": "AI 作答",
		})
		return
	}

	best := hits[0]
	answer := ""
	if best.Answer != nil {
		answer = strings.TrimSpace(*best.Answer)
	}
	data := map[string]any{
		"id":                    best.ID,
		"question":              best.Question,
		"answer":                answer,
		"is_ai":                 best.IsAI,
		"is_pending_correction": best.IsPendingCorrection,
	}
	logAndWrite(map[string]any{
		"code":    0,
		"data":    data,
		"message": fmt.Sprintf("题库命中（共 %d 条）", len(hits)),
	})
}

// newRequestID returns a random id for one logged request.
func newRequestID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("req-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

// clientInfo extracts the caller's address for the log row.
func clientInfo(r *http.Request) (string, string) {
	ip := r.Header.Get("X-Forwarded-For")
	if ip == "" {
		ip = r.Header.Get("X-Real-Ip")
	}
	if ip == "" {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err == nil {
			ip = host
		} else {
			ip = r.RemoteAddr
		}
	}
	if idx := strings.Index(ip, ","); idx >= 0 {
		ip = strings.TrimSpace(ip[:idx])
	}
	return ip, r.UserAgent()
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Headers", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.WriteHeader(code)
	if body == nil {
		return
	}
	data, err := json.Marshal(body)
	if err != nil {
		_, _ = w.Write([]byte(`{"code":1,"message":"encoding error"}`))
		return
	}
	_, _ = w.Write(data)
}