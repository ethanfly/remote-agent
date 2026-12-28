package sse

import (
	"github.com/ethanfly/remote-agent/internal/store"
	"strings"
	"testing"
)

func TestReplay(t *testing.T) {
	b := NewBroker()
	ch, stop := b.SubscribeSession("a", "")
	first := <-ch
	stop()
	b.PublishSession("b", "private", 1)
	b.PublishSession("a", "assistant_delta", store.Message{ID: "id", Content: "abc"})
	replay, closeReplay := b.SubscribeSession("a", first.ID)
	defer closeReplay()
	if len(replay) != 1 {
		t.Fatal(len(replay))
	}
	part := <-replay
	if part.Type != "assistant_delta" || !strings.HasPrefix(string(part.Encode()), "id: "+part.ID) {
		t.Fatal(part)
	}
	resumed, closeResumed := b.SubscribeSession("a", part.ID)
	defer closeResumed()
	if len(resumed) != 0 {
		t.Fatal("duplicate")
	}
	for i := 0; i < 257; i++ {
		b.PublishSession("a", "tool_chunk", i)
	}
	ev := <-resumed
	if ev.Type != "snapshot" || !strings.Contains(string(ev.Data), "abc") {
		t.Fatal(ev)
	}
	b.PublishSession("a", "agent_done", true)
	if (<-resumed).Type != "agent_done" {
		t.Fatal("missing terminal event")
	}
	expired, cancel := b.SubscribeSession("a", part.ID)
	defer cancel()
	if ev := <-expired; ev.Type != "snapshot" || string(ev.Data) != "null" {
		t.Fatal(ev)
	}
}
func TestUserReplay(t *testing.T) {
	b := NewBroker()
	a, stop := b.SubscribeUser("a", "")
	id := (<-a).ID
	stop()
	b.PublishUser("b", "private", 1)
	b.BroadcastUsers("device_status", 2)
	a, stop = b.SubscribeUser("a", id)
	defer stop()
	if len(a) != 1 || (<-a).Type != "device_status" {
		t.Fatal("wrong scope")
	}
}
