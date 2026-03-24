package eventstream

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Event is a single SSE message published by the control loop.
type Event struct {
	Type string      `json:"type"`
	Time string      `json:"time"`
	Data interface{} `json:"data"`
}

// Hub manages SSE client connections and broadcasts events.
type Hub struct {
	clients  map[chan Event]struct{}
	mu       sync.RWMutex
	history  []Event
	histSize int
}

// NewHub creates a new SSE hub.
func NewHub(historySize int) *Hub {
	return &Hub{
		clients:  make(map[chan Event]struct{}),
		histSize: historySize,
	}
}

// Publish sends an event to all connected SSE clients.
func (h *Hub) Publish(typ string, data interface{}) {
	evt := Event{
		Type: typ,
		Time: time.Now().Format("15:04:05"),
		Data: data,
	}
	h.mu.Lock()
	h.history = append(h.history, evt)
	if len(h.history) > h.histSize {
		h.history = h.history[len(h.history)-h.histSize:]
	}
	for ch := range h.clients {
		select {
		case ch <- evt:
		default: // slow client, drop
		}
	}
	h.mu.Unlock()
}

// ServeHTTP is the SSE endpoint handler.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// Subscribe
	ch := make(chan Event, 128)

	h.mu.Lock()
	// Send recent history to new client
	for _, evt := range h.history {
		writeSSE(w, flusher, evt)
	}
	h.clients[ch] = struct{}{}
	h.mu.Unlock()

	// Unsubscribe on disconnect
	defer func() {
		h.mu.Lock()
		delete(h.clients, ch)
		h.mu.Unlock()
	}()

	// Stream events
	for {
		select {
		case evt := <-ch:
			writeSSE(w, flusher, evt)
		case <-r.Context().Done():
			return
		}
	}
}

// ClientCount returns the number of connected SSE clients.
func (h *Hub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

func writeSSE(w http.ResponseWriter, f http.Flusher, evt Event) {
	data, _ := json.Marshal(evt)
	fmt.Fprintf(w, "data: %s\n\n", data)
	f.Flush()
}
