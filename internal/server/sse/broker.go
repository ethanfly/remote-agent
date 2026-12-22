package sse

import (
	"encoding/json"
	"sync"
)

type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

func (e Event) Encode() []byte {
	b, _ := json.Marshal(e.Data)
	out := make([]byte, 0, len(e.Type)+len(b)+24)
	out = append(out, "event: "...)
	out = append(out, e.Type...)
	out = append(out, "\ndata: "...)
	out = append(out, b...)
	out = append(out, "\n\n"...)
	return out
}

// Broker fans out Server-Sent Events to mobile/desktop web subscribers scoped
// by session ID or user ID.
type Broker struct {
	mu       sync.RWMutex
	sessions map[string]map[chan Event]struct{}
	users    map[string]map[chan Event]struct{}
}

func NewBroker() *Broker {
	return &Broker{
		sessions: make(map[string]map[chan Event]struct{}),
		users:    make(map[string]map[chan Event]struct{}),
	}
}

func (b *Broker) SubscribeSession(sessionID string) (ch chan Event, unsub func()) {
	ch = make(chan Event, 64)
	b.mu.Lock()
	set := b.sessions[sessionID]
	if set == nil {
		set = make(map[chan Event]struct{})
		b.sessions[sessionID] = set
	}
	set[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if s := b.sessions[sessionID]; s != nil {
			delete(s, ch)
			if len(s) == 0 {
				delete(b.sessions, sessionID)
			}
		}
		b.mu.Unlock()
	}
}

func (b *Broker) PublishSession(sessionID, eventType string, data any) {
	ev := Event{Type: eventType, Data: data}
	b.mu.RLock()
	set := b.sessions[sessionID]
	for ch := range set {
		select {
		case ch <- ev:
		default:
			// Slow mobile client: drop non-fatal frame rather than blocking the hub.
		}
	}
	b.mu.RUnlock()
}

func (b *Broker) SubscribeUser(userID string) (ch chan Event, unsub func()) {
	ch = make(chan Event, 64)
	b.mu.Lock()
	set := b.users[userID]
	if set == nil {
		set = make(map[chan Event]struct{})
		b.users[userID] = set
	}
	set[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		if s := b.users[userID]; s != nil {
			delete(s, ch)
			if len(s) == 0 {
				delete(b.users, userID)
			}
		}
		b.mu.Unlock()
	}
}

func (b *Broker) PublishUser(userID, eventType string, data any) {
	ev := Event{Type: eventType, Data: data}
	b.mu.RLock()
	for ch := range b.users[userID] {
		select {
		case ch <- ev:
		default:
		}
	}
	b.mu.RUnlock()
}

func (b *Broker) BroadcastUsers(eventType string, data any) {
	ev := Event{Type: eventType, Data: data}
	b.mu.RLock()
	for _, set := range b.users {
		for ch := range set {
			select {
			case ch <- ev:
			default:
			}
		}
	}
	b.mu.RUnlock()
}
