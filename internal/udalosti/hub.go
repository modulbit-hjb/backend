// Package udalosti fans out change notifications to SSE clients: the nurse
// station and each paired tablet. Events only say what changed; clients
// re-fetch the data, so a dropped or missed event costs nothing beyond a
// reconnect (clients re-fetch everything on (re)connect).
package udalosti

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

const (
	KanalSestra = "sestra"
	buffer      = 32
	heartbeat   = 25 * time.Second // below Cloudflare's 100 s idle timeout
)

func KanalPacienta(pacientID string) string { return "pacient:" + pacientID }

type Udalost struct {
	Typ  string `json:"typ"`
	Data any    `json:"data,omitempty"`
}

type Hub struct {
	mu   sync.Mutex
	subs map[string]map[chan Udalost]struct{}
}

func NewHub() *Hub { return &Hub{subs: map[string]map[chan Udalost]struct{}{}} }

// Odebirej subscribes to a channel. The returned channel is closed when the
// subscriber falls behind or cancel is called.
func (h *Hub) Odebirej(kanal string) (<-chan Udalost, func()) {
	ch := make(chan Udalost, buffer)
	h.mu.Lock()
	if h.subs[kanal] == nil {
		h.subs[kanal] = map[chan Udalost]struct{}{}
	}
	h.subs[kanal][ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() { h.odeber(kanal, ch) }
}

func (h *Hub) odeber(kanal string, ch chan Udalost) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[kanal][ch]; ok {
		delete(h.subs[kanal], ch)
		close(ch)
		if len(h.subs[kanal]) == 0 {
			delete(h.subs, kanal)
		}
	}
}

// Posli never blocks: a subscriber whose buffer is full is dropped, its
// client reconnects and re-fetches.
func (h *Hub) Posli(kanal string, u Udalost) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[kanal] {
		select {
		case ch <- u:
		default:
			delete(h.subs[kanal], ch)
			close(ch)
		}
	}
}

// Pocet returns the number of subscribers of a channel (for tests and status).
func (h *Hub) Pocet(kanal string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs[kanal])
}

// Stream serves a channel as Server-Sent Events until the client leaves,
// done is closed (server shutdown) or check fails (e.g. session revoked).
// The first event is "pripojeno": clients should re-fetch state on it.
func (h *Hub) Stream(w http.ResponseWriter, r *http.Request, kanal string, done <-chan struct{}, check func() bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch, cancel := h.Odebirej(kanal)
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if napis(w, Udalost{Typ: "pripojeno"}) != nil {
		return
	}
	flusher.Flush()

	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-done:
			return
		case u, ok := <-ch:
			if !ok {
				return // dropped as too slow; the client reconnects
			}
			if napis(w, u) != nil {
				return
			}
			flusher.Flush()
		case <-tick.C:
			if check != nil && !check() {
				return
			}
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func napis(w http.ResponseWriter, u Udalost) error {
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", u.Typ, b)
	return err
}
