package sse

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ethanfly/remote-agent/internal/store"
)

type Event struct {
	ID, Type string
	Data     json.RawMessage
	scope    string
}

func (e Event) Encode() []byte {
	return []byte(fmt.Sprintf("id: %s\nevent: %s\ndata: %s\n\n", e.ID, e.Type, e.Data))
}

type draft struct {
	store.Message
	text strings.Builder
}

type Broker struct {
	mu        sync.Mutex
	epoch     int64
	seq       uint64
	listeners map[chan Event]string
	history   []Event
	bytes     int
	drafts    map[string]*draft
}

func NewBroker() *Broker {
	return &Broker{epoch: time.Now().UnixNano(), listeners: make(map[chan Event]string), drafts: make(map[string]*draft)}
}

func (b *Broker) next() string {
	b.seq++
	return fmt.Sprintf("%x-%x", b.epoch, b.seq)
}

func (b *Broker) snapshot(scope string) Event {
	var current *store.Message
	if d := b.drafts[scope]; d != nil {
		m := d.Message
		m.Content = d.text.String()
		current = &m
	}
	raw, _ := json.Marshal(current)
	ev := Event{b.next(), "snapshot", raw, scope}
	// Keep only a cursor marker. Another subscriber's snapshot must never replay.
	b.remember(Event{ID: ev.ID, scope: scope})
	return ev
}

func (e Event) matches(scope string) bool {
	return e.scope == scope || e.scope == "u:" && strings.HasPrefix(scope, "u:")
}

// Register and replay under one lock to avoid gaps at handover.

func (b *Broker) subscribe(scope string, cursor []string) (chan Event, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := make(chan Event, 256)
	b.listeners[ch] = scope
	if len(cursor) > 0 {
		found := false
		for _, ev := range b.history {
			if !ev.matches(scope) {
				continue
			}
			if found && ev.Type != "" {
				ch <- ev
			}
			if ev.ID == cursor[0] {
				found = true
			}
		}
		if !found {
			ch <- b.snapshot(scope)
		}
	}
	return ch, func() { b.mu.Lock(); defer b.mu.Unlock(); delete(b.listeners, ch) }
}

func (b *Broker) SubscribeSession(id string, cursor ...string) (chan Event, func()) {
	return b.subscribe("s:"+id, cursor)
}

func (b *Broker) SubscribeUser(id string, cursor ...string) (chan Event, func()) {
	return b.subscribe("u:"+id, cursor)
}

func (b *Broker) PublishSession(id, kind string, data any) { b.publish("s:"+id, kind, data) }

func (b *Broker) PublishUser(id, kind string, data any) { b.publish("u:"+id, kind, data) }

func (b *Broker) BroadcastUsers(kind string, data any) { b.publish("u:", kind, data) }

func (b *Broker) publish(scope, kind string, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	ev := Event{b.next(), kind, raw, scope}
	switch kind {
	case "assistant_delta":
		var m store.Message
		if json.Unmarshal(raw, &m) == nil {
			d := b.drafts[scope]
			if d == nil || d.ID != m.ID {
				d = &draft{Message: m}
				b.drafts[scope] = d
			}
			if d.text.Len() < 1<<20 {
				d.text.WriteString(m.Content[:min(len(m.Content), 1<<20-d.text.Len())])
			}
		}
	case "agent_done", "agent_start":
		delete(b.drafts, scope)
	case "message":
		if draft := b.drafts[scope]; draft != nil {
			var m store.Message
			if json.Unmarshal(raw, &m) == nil && m.ID == draft.ID {
				delete(b.drafts, scope)
			}
		}
	}
	b.remember(ev)
	for ch, key := range b.listeners {
		if !ev.matches(key) {
			continue
		}
		select {
		case ch <- ev:
		default:
			// A snapshot supersedes every queued update, including terminal states.
		drain:
			for {
				select {
				case <-ch:
				default:
					break drain
				}
			}
			ch <- b.snapshot(key)
		}
	}
}

func (b *Broker) remember(ev Event) {
	b.history = append(b.history, ev)
	b.bytes += len(ev.Data)
	for len(b.history) > 192 || b.bytes > 8<<20 {
		b.bytes -= len(b.history[0].Data)
		b.history[0] = Event{}
		b.history = b.history[1:]
	}
}
