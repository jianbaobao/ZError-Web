package browser

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"zerror-fnos/internal/logx"
)

// Manager owns the headless Chrome instance and one page per browser id.
type Manager struct {
	log     *logx.Logger
	dataDir string

	mu       sync.Mutex
	proc     *chromeProcess
	conn     *cdpConn
	targets  map[string]*pageTarget // browser id -> CDP target + session
	state    map[string]*pageState
	starting bool

	// evMu guards the event-side maps below. It must never be held across a CDP
	// round-trip: the read loop calls into handleEvent, so blocking here would
	// stop responses from being delivered and deadlock every command.
	evMu          sync.RWMutex
	sessions      map[string]string        // flattened sessionID -> browser id
	frames        map[string]*frameBroker  // browser id -> screencast frames
	screencasting map[string]bool
	net           map[string]*netLog // browser id -> captured requests
}

// pageTarget keeps the DevTools target id (needed to close it) and the
// flattened session id (needed for every Page/Runtime call).
type pageTarget struct {
	targetID  string
	sessionID string
}

type pageState struct {
	id       string
	url      string
	title    string
	zoom     float64
	muted    bool
	created  time.Time
	lastUsed time.Time
}

// NewManager builds the manager; dataDir holds the Chrome profile.
func NewManager(log *logx.Logger, dataDir string) *Manager {
	return &Manager{
		log:      log,
		dataDir:  dataDir,
		targets:       map[string]*pageTarget{},
		state:         map[string]*pageState{},
		sessions:      map[string]string{},
		frames:        map[string]*frameBroker{},
		screencasting: map[string]bool{},
		net:           map[string]*netLog{},
	}
}

// Available reports whether a Chrome binary can be found.
func (m *Manager) Available() error {
	_, err := LocateBinary()
	return err
}

// ensureLocked starts Chrome and attaches to it. Caller holds m.mu.
func (m *Manager) ensureLocked() error {
	if m.conn != nil {
		return nil
	}
	if m.starting {
		return errors.New("浏览器正在启动，请稍后重试")
	}
	m.starting = true
	defer func() { m.starting = false }()

	binary, err := LocateBinary()
	if err != nil {
		return err
	}
	profile := filepath.Join(m.dataDir, "chrome-profile")
	proc, err := startChrome(binary, profile, m.logf)
	if err != nil {
		return err
	}
	conn, err := dialCDP(proc.wsURL)
	if err != nil {
		proc.stop()
		return err
	}
	m.proc = proc
	m.conn = conn
	conn.onEvent = m.handleEvent
	return nil
}

func (m *Manager) logf(format string, args ...any) {
	if m.log != nil {
		m.log.Printf(format, args...)
	}
}

// Open creates (or reuses) a page and navigates it.
func (m *Manager) Open(id, url string, hidden bool) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("%w: 浏览器 id 不能为空", ErrBadRequest)
	}
	if _, err := normalizeURL(url); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureLocked(); err != nil {
		return err
	}
	if _, exists := m.targets[id]; exists {
		if hidden {
			return nil
		}
		return m.navigateLocked(id, url)
	}
	target, err := m.createPageLocked()
	if err != nil {
		return err
	}
	m.targets[id] = target
	m.evMu.Lock()
	m.sessions[target.sessionID] = id
	if _, ok := m.net[id]; !ok {
		m.net[id] = newNetLog()
	}
	m.evMu.Unlock()
	m.state[id] = &pageState{id: id, url: url, zoom: 1, created: time.Now(), lastUsed: time.Now()}
	return m.navigateLocked(id, url)
}

// createPageLocked opens a fresh target and attaches a flattened session.
// Page-level commands must use the session id, not the target id.
func (m *Manager) createPageLocked() (*pageTarget, error) {
	raw, err := m.conn.send("Target.createTarget", map[string]any{"url": "about:blank"}, "", 20*time.Second)
	if err != nil {
		return nil, err
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		return nil, err
	}
	if created.TargetID == "" {
		return nil, errors.New("创建页面失败")
	}
	attachRaw, err := m.conn.send("Target.attachToTarget",
		map[string]any{"targetId": created.TargetID, "flatten": true}, "", 20*time.Second)
	if err != nil {
		return nil, err
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(attachRaw, &attached); err != nil {
		return nil, err
	}
	if attached.SessionID == "" {
		return nil, errors.New("附加页面会话失败")
	}
	target := &pageTarget{targetID: created.TargetID, sessionID: attached.SessionID}
	_, _ = m.conn.send("Page.enable", nil, target.sessionID, 10*time.Second)
	_, _ = m.conn.send("Runtime.enable", nil, target.sessionID, 10*time.Second)
	_, _ = m.conn.send("Network.enable", nil, target.sessionID, 10*time.Second)
	_, _ = m.conn.send("Emulation.setDeviceMetricsOverride", map[string]any{
		"width": 1440, "height": 900, "deviceScaleFactor": 1, "mobile": false,
	}, target.sessionID, 10*time.Second)
	return target, nil
}

func (m *Manager) navigateLocked(id, url string) error {
	page, ok := m.targets[id]
	if !ok {
		return fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
	}
	target, err := normalizeURL(url)
	if err != nil {
		return err
	}
	if _, err := m.conn.send("Page.navigate", map[string]any{"url": target}, page.sessionID, 30*time.Second); err != nil {
		return err
	}
	if st, ok := m.state[id]; ok {
		st.url = target
		st.lastUsed = time.Now()
	}
	return nil
}

// Navigate goes to a URL in an existing page.
func (m *Manager) Navigate(id, url string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.navigateLocked(id, url)
}

// Close disposes one page.
func (m *Manager) Close(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	page, ok := m.targets[id]
	if !ok {
		return nil
	}
	if m.conn != nil {
		_, _ = m.conn.send("Target.closeTarget", map[string]any{"targetId": page.targetID}, "", 15*time.Second)
	}
	if page, ok := m.targets[id]; ok {
		m.evMu.Lock()
		delete(m.sessions, page.sessionID)
		delete(m.screencasting, id)
		delete(m.frames, id)
		delete(m.net, id)
		m.evMu.Unlock()
	}
	delete(m.targets, id)
	delete(m.state, id)
	return nil
}

// CloseAll disposes every page.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.targets))
	for id := range m.targets {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.Close(id)
	}
}

// Shutdown stops Chrome entirely.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	conn := m.conn
	proc := m.proc
	m.conn = nil
	m.proc = nil
	m.targets = map[string]*pageTarget{}
	m.state = map[string]*pageState{}
	m.mu.Unlock()
	if conn != nil {
		_, _ = conn.send("Browser.close", nil, "", 3*time.Second)
		conn.close()
	}
	if proc != nil {
		proc.stop()
	}
}

// State returns the page url/title.
func (m *Manager) State(id string) (map[string]any, error) {
	m.mu.Lock()
	page, ok := m.targets[id]
	st := m.state[id]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
	}
	url, title := "", ""
	if st != nil {
		url, title = st.url, st.title
	}
	if result, err := m.eval(id, "location.href", page.sessionID); err == nil {
		if s, ok := result.(string); ok && s != "" {
			url = s
		}
	}
	if result, err := m.eval(id, "document.title", page.sessionID); err == nil {
		if s, ok := result.(string); ok {
			title = s
		}
	}
	return map[string]any{"id": id, "url": url, "title": title}, nil
}

// Eval runs a script in the page and returns its value.
func (m *Manager) Eval(id, script string) (any, error) {
	m.mu.Lock()
	page, ok := m.targets[id]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
	}
	return m.eval(id, script, page.sessionID)
}

func (m *Manager) eval(id, script, sessionID string) (any, error) {
	raw, err := m.conn.send("Runtime.evaluate", map[string]any{
		"expression":            script,
		"returnByValue":         true,
		"awaitPromise":          true,
		"userGesture":           true,
		"allowUnsafeEvalBlockedByCSP": true,
	}, sessionID, 45*time.Second)
	if err != nil {
		return nil, err
	}
	var result struct {
		Result struct {
			Type   string          `json:"type"`
			Value  json.RawMessage `json:"value"`
			UnserializableValue string `json:"unserializableValue"`
			Description string     `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	if result.ExceptionDetails != nil {
		detail := result.ExceptionDetails.Exception.Description
		if detail == "" {
			detail = result.ExceptionDetails.Text
		}
		return nil, errors.New(detail)
	}
	if len(result.Result.Value) > 0 {
		var value any
		if err := json.Unmarshal(result.Result.Value, &value); err == nil {
			return value, nil
		}
		return string(result.Result.Value), nil
	}
	if result.Result.UnserializableValue != "" {
		return result.Result.UnserializableValue, nil
	}
	if result.Result.Description != "" {
		return result.Result.Description, nil
	}
	return nil, nil
}

// Screenshot captures the page as a data URL.
func (m *Manager) Screenshot(id string) (map[string]any, error) {
	m.mu.Lock()
	page, ok := m.targets[id]
	st := m.state[id]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
	}
	if st != nil {
		st.lastUsed = time.Now()
	}
	// JPEG keeps the payload small enough to mirror at ~5 fps; PNG is only used
	// when the caller explicitly asks for it.
	raw, err := m.conn.send("Page.captureScreenshot",
		map[string]any{"format": "jpeg", "quality": 70, "captureBeyondViewport": false}, page.sessionID, 60*time.Second)
	if err != nil {
		return nil, err
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &shot); err != nil {
		return nil, err
	}
	if shot.Data == "" {
		return map[string]any{"error": "截图内容为空"}, nil
	}
	url := ""
	if st != nil {
		url = st.url
	}
	return map[string]any{
		"url":   url,
		"image": "data:image/jpeg;base64," + shot.Data,
	}, nil
}

// DOMHTML returns the document markup.
func (m *Manager) DOMHTML(id string) (string, error) {
	value, err := m.Eval(id, "document.documentElement.outerHTML")
	if err != nil {
		return "", err
	}
	text, _ := value.(string)
	return text, nil
}

// SetZoom applies a CSS zoom factor.
func (m *Manager) SetZoom(id string, zoom float64) error {
	if zoom < 0.5 {
		zoom = 0.5
	}
	if zoom > 2 {
		zoom = 2
	}
	for _, target := range m.iterateTargets(id) {
		if _, err := m.conn.send("Emulation.setPageScaleFactor",
			map[string]any{"pageScaleFactor": zoom}, target, 10*time.Second); err == nil {
			break
		}
		if _, err := m.Eval(id, fmt.Sprintf("document.body && (document.body.style.zoom='%g')", zoom)); err == nil {
			break
		}
	}
	m.mu.Lock()
	if st, ok := m.state[id]; ok {
		st.zoom = zoom
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) iterateTargets(id string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if page, ok := m.targets[id]; ok {
		return []string{page.sessionID}
	}
	return nil
}

// Cookies reads cookies for a URL (or the current page).
func (m *Manager) Cookies(id, url string) ([]map[string]any, error) {
	m.mu.Lock()
	page, ok := m.targets[id]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
	}
	params := map[string]any{}
	if strings.TrimSpace(url) != "" {
		params["urls"] = []string{url}
	}
	raw, err := m.conn.send("Network.getCookies", params, page.sessionID, 15*time.Second)
	if err != nil {
		return nil, err
	}
	var result struct {
		Cookies []map[string]any `json:"cookies"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return result.Cookies, nil
}

// SetCookies installs cookies.
func (m *Manager) SetCookies(id string, cookies []map[string]any) error {
	m.mu.Lock()
	page, ok := m.targets[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
	}
	if len(cookies) == 0 {
		return nil
	}
	_, err := m.conn.send("Network.setCookies", map[string]any{"cookies": cookies}, page.sessionID, 15*time.Second)
	return err
}

// ClearCookies wipes all cookies.
func (m *Manager) ClearCookies(id string) error {
	m.mu.Lock()
	page, ok := m.targets[id]
	m.mu.Unlock()
	if !ok {
		return nil
	}
	_, err := m.conn.send("Network.clearBrowserCookies", nil, page.sessionID, 15*time.Second)
	return err
}

// PressKey dispatches a key event.
func (m *Manager) PressKey(id, key string) error {
	m.mu.Lock()
	page, ok := m.targets[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
	}
	code, keyCode := keyMeta(key)
	_, err := m.conn.send("Input.dispatchKeyEvent", map[string]any{
		"type": "keyDown", "key": key, "code": code,
		"windowsVirtualKeyCode": keyCode, "nativeVirtualKeyCode": keyCode,
	}, page.sessionID, 10*time.Second)
	if err != nil {
		return err
	}
	_, err = m.conn.send("Input.dispatchKeyEvent", map[string]any{
		"type": "keyUp", "key": key, "code": code,
		"windowsVirtualKeyCode": keyCode, "nativeVirtualKeyCode": keyCode,
	}, page.sessionID, 10*time.Second)
	return err
}

// ClickAt clicks a viewport coordinate.
func (m *Manager) ClickAt(id string, x, y float64) error {
	m.mu.Lock()
	page, ok := m.targets[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
	}
	for _, kind := range []string{"mousePressed", "mouseReleased"} {
		if _, err := m.conn.send("Input.dispatchMouseEvent", map[string]any{
			"type": kind, "x": x, "y": y, "button": "left", "clickCount": 1,
		}, page.sessionID, 10*time.Second); err != nil {
			return err
		}
	}
	return nil
}

// Hover moves the mouse over a coordinate.
func (m *Manager) Hover(id string, x, y float64) error {
	m.mu.Lock()
	page, ok := m.targets[id]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
	}
	_, err := m.conn.send("Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved", "x": x, "y": y, "button": "none",
	}, page.sessionID, 10*time.Second)
	return err
}

// Scroll scrolls the page.
func (m *Manager) Scroll(id string, deltaY float64) error {
	_, err := m.Eval(id, fmt.Sprintf("window.scrollBy(0, %g)", deltaY))
	return err
}

// Reload reloads the page.
func (m *Manager) Reload(id string) error {
	target := m.iterateTargets(id)
	if len(target) == 0 {
		return fmt.Errorf("%w: 浏览器 %s 未打开", ErrBadRequest, id)
	}
	_, err := m.conn.send("Page.reload", map[string]any{}, target[0], 30*time.Second)
	return err
}

// GoBack/GoForward use history.
func (m *Manager) History(id string, back bool) error {
	expr := "history.back()"
	if !back {
		expr = "history.forward()"
	}
	_, err := m.Eval(id, expr)
	return err
}

// SaveScreenshotFile writes a PNG into dir and returns its path.
func SaveScreenshotFile(dir, name string, dataURL string) (string, error) {
	payload := dataURL
	if idx := strings.Index(dataURL, "base64,"); idx >= 0 {
		payload = dataURL[idx+len("base64,"):]
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	return path, os.WriteFile(path, raw, 0o644)
}

func keyMeta(key string) (string, int) {
	switch strings.ToLower(key) {
	case "enter", "return":
		return "Enter", 13
	case "tab":
		return "Tab", 9
	case "escape", "esc":
		return "Escape", 27
	case "backspace":
		return "Backspace", 8
	case "delete":
		return "Delete", 46
	case "arrowup", "up":
		return "ArrowUp", 38
	case "arrowdown", "down":
		return "ArrowDown", 40
	case "arrowleft", "left":
		return "ArrowLeft", 37
	case "arrowright", "right":
		return "ArrowRight", 39
	case "space", " ":
		return "Space", 32
	default:
		if len(key) == 1 {
			return "Key" + strings.ToUpper(key), int(strings.ToUpper(key)[0])
		}
		return key, 0
	}
}