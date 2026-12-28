package agent

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/sse"
)

func runningEvent(t *testing.T, ch <-chan sse.Event, want string, running bool) {
	t.Helper()
	select {
	case ev := <-ch:
		if ev.Type != "session_running" {
			t.Fatalf("event type %q, want session_running", ev.Type)
		}
		var payload struct {
			SessionID string `json:"session_id"`
			Running   bool   `json:"running"`
		}
		if json.Unmarshal(ev.Data, &payload) != nil || payload.SessionID != want || payload.Running != running {
			t.Fatalf("unexpected payload %s", ev.Data)
		}
	case <-time.After(time.Second):
		t.Fatalf("missing session_running %v for %s", running, want)
	}
}

func TestSessionRunningExcludesConfigAndDeleteLocks(t *testing.T) {
	broker := sse.NewBroker()
	c := NewCoordinator(&config.Config{}, nil, nil, broker)
	alice, stopAlice := broker.SubscribeUser("alice")
	defer stopAlice()
	bob, stopBob := broker.SubscribeUser("bob")
	defer stopBob()

	// Configuration and deletion only hold the lock; they must not look like a run.
	_, finish := c.BeginTurn("chat-a")
	if finish == nil || c.TurnActive("chat-a") {
		t.Fatal("lock must block without reporting a running turn")
	}
	if c.StopTurn("chat-a") {
		t.Fatal("config/delete lock must not accept a stop as a running turn")
	}
	finish()
	// Starting a run on a missing lock fails without emitting anything.
	if c.StartRun("chat-a", "alice") {
		t.Fatal("missing lock started")
	}
	// Holding the lock again for config/delete still produces no running event.
	_, finish = c.BeginTurn("chat-a")
	finish()
	select {
	case ev := <-alice:
		t.Fatalf("unexpected event %+v", ev)
	case ev := <-bob:
		t.Fatalf("unexpected event %+v", ev)
	default:
	}
}

func TestSessionRunningEventsAreOwnerScopedAndOrdered(t *testing.T) {
	broker := sse.NewBroker()
	c := NewCoordinator(&config.Config{}, nil, nil, broker)
	alice, stopAlice := broker.SubscribeUser("alice")
	defer stopAlice()
	bob, stopBob := broker.SubscribeUser("bob")
	defer stopBob()

	ctx, finish := c.BeginTurn("chat-a")
	if ctx == nil || c.TurnActive("chat-a") {
		t.Fatal("lock is not running yet")
	}
	if !c.StartRun("chat-a", "alice") || !c.TurnActive("chat-a") {
		t.Fatal("run not started")
	}
	if c.StartRun("chat-a", "alice") {
		t.Fatal("duplicate StartRun")
	}
	if next, nextFinish := c.BeginTurn("chat-a"); next != nil || nextFinish != nil {
		t.Fatal("concurrent lock acquired during run")
	}
	runningEvent(t, alice, "chat-a", true)
	select {
	case ev := <-bob:
		t.Fatalf("owner event leaked to another user: %+v", ev)
	default:
	}

	// Cancel only signals the turn; loading clears when the turn actually finishes.
	if !c.StopTurn("chat-a") || ctx.Err() == nil || !c.TurnActive("chat-a") {
		t.Fatal("stop must cancel the running context")
	}
	finish()

	// Re-acquire immediately: the idle event must precede the next start event.
	_, nextFinish := c.BeginTurn("chat-a")
	if !c.StartRun("chat-a", "alice") {
		t.Fatal("restart failed")
	}
	runningEvent(t, alice, "chat-a", false)
	runningEvent(t, alice, "chat-a", true)
	nextFinish()
	runningEvent(t, alice, "chat-a", false)
	if c.TurnActive("chat-a") {
		t.Fatal("turn still active after finish")
	}
	if c.StopTurn("chat-a") {
		t.Fatal("stopped a finished turn")
	}
}
