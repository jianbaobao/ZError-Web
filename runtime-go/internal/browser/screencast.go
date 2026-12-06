package browser

import (
	"encoding/json"
	"sync"
)

// Screencast support: instead of polling Page.captureScreenshot we let Chrome
// push JPEG frames via Page.screencastFrame, which keeps the mirror smooth.
//
// IMPORTANT: this code runs on the CDP read loop. It must never block on the
// manager mutex nor issue a synchronous CDP command, otherwise responses can no
// longer be delivered and every command deadlocks.

// frameBroker fans frames for one browser page out to HTTP SSE subscribers.
type frameBroker struct {
	mu   sync.Mutex
	subs map[chan string]struct{}
	last string
}

func newFrameBroker() *frameBroker {
	return &frameBroker{subs: map[chan string]struct{}{}}
}

func (b *frameBroker) subscribe() (chan string, string) {
	ch := make(chan string, 8)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs[ch] = struct{}{}
	return ch, b.last
}

func (b *frameBroker) unsubscribe(ch chan string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.subs[ch]; ok {
		delete(b.subs, ch)
		close(ch)
	}
}

func (b *frameBroker) publish(frame string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.last = frame
	for ch := range b.subs {
		select {
		case ch <- frame:
		default: // drop frames for slow viewers instead of stalling Chrome
		}
	}
}

// handleEvent dispatches CDP events coming off the read loop.
func (m *Manager) handleEvent(method string, params json.RawMessage, sessionID string) {
	if len(method) > 8 && method[:8] == "Network." {
		m.handleNetEvent(method, params, sessionID)
		return
	}
	if method != "Page.screencastFrame" {
		return
	}
	var frame struct {
		Data      string `json:"data"`
		SessionID int64  `json:"sessionId"`
	}
	if err := json.Unmarshal(params, &frame); err != nil || frame.Data == "" {
		return
	}
	// Ack asynchronously: a synchronous send here would wait on the very read
	// loop that is executing this callback.
	go func(ackID int64) {
		_, _ = m.conn.send("Page.screencastFrameAck",
			map[string]any{"sessionId": ackID}, sessionID, 10e9)
	}(frame.SessionID)

	m.evMu.RLock()
	browserID := m.sessions[sessionID]
	broker := m.frames[browserID]
	m.evMu.RUnlock()
	if broker != nil {
		broker.publish("data:image/jpeg;base64," + frame.Data)
	}
}

// startScreencastLocked enables frame push for one page. Caller holds m.mu.
func (m *Manager) startScreencastLocked(id string) error {
	page, ok := m.targets[id]
	if !ok {
		return nil
	}
	if _, err := m.conn.send("Page.startScreencast", map[string]any{
		"format": "jpeg", "quality": 55, "maxWidth": 1440, "maxHeight": 900, "everyNthFrame": 1,
	}, page.sessionID, 15e9); err != nil {
		return err
	}
	m.evMu.Lock()
	m.screencasting[id] = true
	m.evMu.Unlock()
	return nil
}

func (m *Manager) stopScreencastLocked(id string) {
	page, ok := m.targets[id]
	if !ok {
		return
	}
	m.evMu.RLock()
	active := m.screencasting[id]
	m.evMu.RUnlock()
	if !active {
		return
	}
	if m.conn != nil {
		_, _ = m.conn.send("Page.stopScreencast", nil, page.sessionID, 10e9)
	}
	m.evMu.Lock()
	delete(m.screencasting, id)
	m.evMu.Unlock()
}

// SubscribeScreencast registers an SSE listener for a page, starting the
// screencast on first subscriber and stopping it when the last one leaves.
func (m *Manager) SubscribeScreencast(id string) (chan string, string, func(), error) {
	m.mu.Lock()
	if _, ok := m.targets[id]; !ok {
		m.mu.Unlock()
		return nil, "", nil, errPageMissing(id)
	}
	m.mu.Unlock()

	m.evMu.Lock()
	broker, ok := m.frames[id]
	if !ok {
		broker = newFrameBroker()
		m.frames[id] = broker
	}
	m.evMu.Unlock()

	// startScreencastLocked takes m.mu through targets access; call it via the
	// slow path so we never nest evMu inside m.mu incorrectly.
	if err := m.StartScreencast(id); err != nil {
		return nil, "", nil, err
	}

	ch, last := broker.subscribe()
	cancel := func() {
		broker.unsubscribe(ch)
		keep := false
		broker.mu.Lock()
		keep = len(broker.subs) > 0
		broker.mu.Unlock()
		if !keep {
			m.mu.Lock()
			m.evMu.Lock()
			stillOurs := m.frames[id] == broker
			if stillOurs {
				delete(m.frames, id)
			}
			m.evMu.Unlock()
			m.mu.Unlock()
			if stillOurs {
				m.StopScreencast(id)
			}
		}
	}
	return ch, last, cancel, nil
}

// StartScreencast is the lock-taking wrapper.
func (m *Manager) StartScreencast(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.startScreencastLocked(id)
}

// StopScreencast is the lock-taking wrapper.
func (m *Manager) StopScreencast(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopScreencastLocked(id)
}