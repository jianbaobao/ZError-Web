package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// cdpConn is a minimal Chrome DevTools Protocol client over one WebSocket.
// Every command is multiplexed by id; responses are matched back to callers and
// events are handed to onEvent.
type cdpConn struct {
	ws      *websocket.Conn
	wmu     sync.Mutex
	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan cdpMessage

	onEvent func(method string, params json.RawMessage, sessionID string)

	closed chan struct{}
	err    error
}

type cdpMessage struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *cdpError) Error() string { return fmt.Sprintf("cdp %d: %s", e.Code, e.Message) }

// dialCDP connects to a browser-level DevTools WebSocket URL.
func dialCDP(rawURL string) (*cdpConn, error) {
	conn, resp, err := websocket.DefaultDialer.Dial(rawURL, http.Header{})
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("连接 DevTools 失败（HTTP %d）: %w", resp.StatusCode, err)
		}
		return nil, fmt.Errorf("连接 DevTools 失败: %w", err)
	}
	conn.SetReadLimit(64 << 20)
	c := &cdpConn{
		ws:      conn,
		pending: make(map[int64]chan cdpMessage),
		closed:  make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *cdpConn) readLoop() {
	defer close(c.closed)
	for {
		_, data, err := c.ws.ReadMessage()
		if err != nil {
			c.mu.Lock()
			c.err = err
			for id, ch := range c.pending {
				close(ch)
				delete(c.pending, id)
			}
			c.mu.Unlock()
			return
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID != 0 {
			c.mu.Lock()
			ch, ok := c.pending[msg.ID]
			if ok {
				delete(c.pending, msg.ID)
			}
			c.mu.Unlock()
			if ok {
				ch <- msg
			}
			continue
		}
		if c.onEvent != nil && msg.Method != "" {
			c.onEvent(msg.Method, msg.Params, msg.SessionID)
		}
	}
}

// send issues one command and waits for its response.
func (c *cdpConn) send(method string, params any, sessionID string, timeout time.Duration) (json.RawMessage, error) {
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return nil, fmt.Errorf("DevTools 连接已断开: %w", err)
	}
	c.nextID++
	id := c.nextID
	ch := make(chan cdpMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	payload := map[string]any{"id": id, "method": method}
	if params != nil {
		payload["params"] = params
	}
	if sessionID != "" {
		payload["sessionId"] = sessionID
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	c.wmu.Lock()
	err = c.ws.WriteMessage(websocket.TextMessage, raw)
	c.wmu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("发送 CDP 命令失败: %w", err)
	}

	select {
	case msg, ok := <-ch:
		if !ok {
			return nil, errors.New("DevTools 连接已断开")
		}
		if msg.Error != nil {
			return nil, msg.Error
		}
		return msg.Result, nil
	case <-time.After(timeout):
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("CDP 命令超时（%s）", method)
	}
}

func (c *cdpConn) close() {
	if c.ws != nil {
		_ = c.ws.Close()
	}
}