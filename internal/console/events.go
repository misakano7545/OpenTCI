package console

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

func (s *Server) broadcast(event string, data any) {
	b, _ := json.Marshal(data)
	msg := fmt.Sprintf("event: %s\ndata: %s\n\n", event, string(b))
	// Console SSE subscribers.
	s.sseMu.Lock()
	for ch := range s.sseConns {
		select {
		case ch <- msg:
		default:
		}
	}
	s.sseMu.Unlock()
	// Persistent event broker for internal consumers.
	s.eventMu.Lock()
	for ch := range s.eventBroker {
		select {
		case ch <- msg:
		default:
		}
	}
	s.eventMu.Unlock()
}

// handleSSE streams events to a console client until it disconnects.
func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		common.Fail(w, http.StatusInternalServerError, "500000", fmt.Errorf("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	ch := make(chan string, 32)
	s.sseMu.Lock()
	s.sseConns[ch] = struct{}{}
	s.sseMu.Unlock()
	defer func() {
		s.sseMu.Lock()
		delete(s.sseConns, ch)
		s.sseMu.Unlock()
	}()
	fmt.Fprintf(w, "event: hello\ndata: {\"version\":%q}\n\n", common.BuildVersion)
	flusher.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			fmt.Fprint(w, msg)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) registerSSE() {
	s.handle("GET", "/sse", func(w http.ResponseWriter, r *http.Request, c *Ctx) { s.handleSSE(w, r) })
}
