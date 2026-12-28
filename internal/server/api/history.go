package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/go-chi/chi/v5"
)

func eventCursor(r *http.Request) string {
	if id := r.Header.Get("Last-Event-ID"); id != "" {
		return id
	}
	return r.URL.Query().Get("after")
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	cs, d, _, ok := s.loadSessionAccess(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	q := r.URL.Query()
	if q.Has("output") {
		key := q.Get("output")
		if len(key) > 128 || key == "" {
			writeError(w, 400, "invalid call")
			return
		}
		call, err := s.store.GetToolCall(r.Context(), key)
		if err != nil || call.SessionID != cs.ID {
			writeError(w, 404, "call not found")
			return
		}
		writeJSON(w, 200, map[string]string{"output_text": call.OutputText})
		return
	}
	var msgs []store.Message
	var calls []store.ToolCallRecord
	var err error
	next := ""
	if q.Has("limit") || q.Has("before") {
		limit, e := strconv.Atoi(q.Get("limit"))
		if e != nil || limit < 1 || limit > 100 {
			writeError(w, 400, "invalid limit")
			return
		}
		ts := int64(1<<63 - 1)
		key := ""
		if cursor := q.Get("before"); cursor != "" {
			var stamp string
			stamp, key, _ = strings.Cut(cursor, ":")
			ts, e = strconv.ParseInt(stamp, 10, 64)
			if e != nil || ts < 0 || key == "" || len(key) > 128 {
				writeError(w, 400, "invalid cursor")
				return
			}
		}
		msgs, calls, next, err = s.store.History(r.Context(), cs.ID, ts, key, limit)
	} else {
		msgs, err = s.store.ListMessages(r.Context(), cs.ID)
		if err == nil {
			calls, err = s.store.ListToolCallsBySession(r.Context(), cs.ID)
		}
	}
	if err != nil {
		writeError(w, 500, "history unavailable")
		return
	}
	if msgs == nil {
		msgs = []store.Message{}
	}
	if calls == nil {
		calls = []store.ToolCallRecord{}
	}
	if s.hub.IsOnline(d.ID) {
		d.Status = "online"
	} else if d.RevokedAt == 0 {
		d.Status = "offline"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session":        cs,
		"device":         d,
		"turn_active":    s.coord.TurnActive(cs.ID),
		"pending_inputs": s.coord.PendingInputs(cs.ID),
		"next_cursor":    next,
		"messages":       msgs,
		"tool_calls":     calls,
	})
}

func (s *Server) handleSessionSSE(w http.ResponseWriter, r *http.Request) {
	cs, _, _, ok := s.loadSessionAccess(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	ch, unsub := s.broker.SubscribeSession(cs.ID, eventCursor(r))
	defer unsub()
	s.streamSSE(w, r, ch)
}

func (s *Server) handleUserSSE(w http.ResponseWriter, r *http.Request) {
	ch, unsub := s.broker.SubscribeUser(currentUser(r).ID, eventCursor(r))
	defer unsub()
	s.streamSSE(w, r, ch)
}

func (s *Server) streamSSE(w http.ResponseWriter, r *http.Request, ch chan sse.Event) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	// Disable proxy buffering in Baota Nginx / Caddy so SSE chunks arrive instantly.
	w.Header().Set("X-Accel-Buffering", "no")
	_, _ = w.Write([]byte(": connected\n\n"))
	flusher.Flush()

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			if _, err := w.Write(ev.Encode()); err != nil {
				return
			}
			flusher.Flush()
		case <-ping.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
