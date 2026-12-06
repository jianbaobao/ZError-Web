package browser

import (
	"encoding/json"
	"sync"
	"time"
)

// Network capture: keeps a small ring buffer of requests per page so the UI's
// browser_network_recent command can show what the page fetched.

// NetEntry is one captured request/response pair.
type NetEntry struct {
	RequestID string  `json:"requestId"`
	Method    string  `json:"method"`
	URL       string  `json:"url"`
	Status    int     `json:"status"`
	Type      string  `json:"type"`
	MimeType  string  `json:"mimeType"`
	At        int64   `json:"at"`
	Duration  int64   `json:"durationMs"`
	Failed    string  `json:"failed,omitempty"`
}

const maxNetEntries = 300

type netLog struct {
	mu      sync.Mutex
	order   []string
	entries map[string]*NetEntry
	started map[string]time.Time
}

func newNetLog() *netLog {
	return &netLog{
		entries: map[string]*NetEntry{},
		started: map[string]time.Time{},
	}
}

func (n *netLog) begin(requestID, method, url, resourceType string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, seen := n.entries[requestID]; !seen {
		n.order = append(n.order, requestID)
	}
	n.entries[requestID] = &NetEntry{
		RequestID: requestID,
		Method:    method,
		URL:       url,
		Type:      resourceType,
		At:        time.Now().UnixMilli(),
	}
	n.started[requestID] = time.Now()
	for len(n.order) > maxNetEntries {
		oldest := n.order[0]
		n.order = n.order[1:]
		delete(n.entries, oldest)
		delete(n.started, oldest)
	}
}

func (n *netLog) finish(requestID string, status int, mimeType string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	entry, ok := n.entries[requestID]
	if !ok {
		return
	}
	entry.Status = status
	if mimeType != "" {
		entry.MimeType = mimeType
	}
	if started, ok := n.started[requestID]; ok {
		entry.Duration = time.Since(started).Milliseconds()
	}
}

func (n *netLog) fail(requestID, reason string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if entry, ok := n.entries[requestID]; ok {
		entry.Failed = reason
	}
}

// recent returns the newest entries first.
func (n *netLog) recent(limit int) []NetEntry {
	n.mu.Lock()
	defer n.mu.Unlock()
	if limit <= 0 || limit > maxNetEntries {
		limit = maxNetEntries
	}
	out := make([]NetEntry, 0, limit)
	for i := len(n.order) - 1; i >= 0 && len(out) < limit; i-- {
		if entry, ok := n.entries[n.order[i]]; ok {
			out = append(out, *entry)
		}
	}
	return out
}

// handleNetEvent is called from the CDP dispatcher for Network.* events.
func (m *Manager) handleNetEvent(method string, params json.RawMessage, sessionID string) {
	// Called from the read loop: only the event mutex, never a CDP send.
	m.evMu.RLock()
	browserID := m.sessions[sessionID]
	log := m.net[browserID]
	m.evMu.RUnlock()
	if log == nil {
		return
	}
	switch method {
	case "Network.requestWillBeSent":
		var event struct {
			RequestID string `json:"requestId"`
			Type      string `json:"type"`
			Request   struct {
				Method string `json:"method"`
				URL    string `json:"url"`
			} `json:"request"`
		}
		if err := json.Unmarshal(params, &event); err != nil {
			return
		}
		log.begin(event.RequestID, event.Request.Method, event.Request.URL, event.Type)
	case "Network.responseReceived":
		var event struct {
			RequestID string `json:"requestId"`
			Response  struct {
				Status   int    `json:"status"`
				MimeType string `json:"mimeType"`
			} `json:"response"`
		}
		if err := json.Unmarshal(params, &event); err != nil {
			return
		}
		log.finish(event.RequestID, event.Response.Status, event.Response.MimeType)
	case "Network.loadingFailed":
		var event struct {
			RequestID   string `json:"requestId"`
			ErrorText   string `json:"errorText"`
			Canceled    bool   `json:"canceled"`
		}
		if err := json.Unmarshal(params, &event); err != nil {
			return
		}
		if !event.Canceled {
			log.fail(event.RequestID, event.ErrorText)
		}
	}
}

// RecentNetwork returns captured requests for one page.
func (m *Manager) RecentNetwork(id string, limit int) ([]NetEntry, error) {
	m.mu.Lock()
	_, open := m.targets[id]
	m.mu.Unlock()
	m.evMu.RLock()
	log := m.net[id]
	m.evMu.RUnlock()
	if !open {
		return nil, errPageMissing(id)
	}
	if log == nil {
		return []NetEntry{}, nil
	}
	return log.recent(limit), nil
}