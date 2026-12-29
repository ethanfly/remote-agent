package wsclient

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

func terminalClient(t *testing.T) *Client {
	p := proto.DefaultDevicePolicy()
	p.FullControl = true
	p.TerminalOwner = "alice"
	c := New(nil, "", "", guard.New([]string{"*"}, p), nil, Hooks{}, nil)
	t.Cleanup(c.terminals.stopAll)
	return c
}
func TestTerminalReplayTakeover(t *testing.T) {
	c := terminalClient(t)
	var audit bytes.Buffer
	c.logger = slog.New(slog.NewTextHandler(&audit, nil))
	s := &c.terminals
	open := func() (*terminalSession, error) {
		return c.confirmTerminal(t.Context(), "alice", "one", time.Minute, func() bool { return true })
	}
	session, err := open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = open(); err == nil {
		t.Fatal("duplicate grant")
	}
	first, err := s.attach("alice", "one", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.attach("bob", "one", true); err == nil {
		t.Fatal("wrong owner")
	}
	if _, err = s.attach("alice", "one", false); err == nil {
		t.Fatal("two writers")
	}
	if err = s.appendOutput("one", session, strings.Repeat("a", 4097)); err == nil {
		t.Fatal("oversize")
	}
	for range 66 {
		if err = s.appendOutput("one", session, "line"); err != nil {
			t.Fatal(err)
		}
	}
	second, err := s.attach("alice", "one", true)
	if err != nil || first.Err() == nil {
		t.Fatal("takeover")
	}
	s.detach("one", first, true)
	if _, _, err = s.replay("one", first, 0); err == nil {
		t.Fatal("stale connection")
	}
	frames, gap, err := s.replay("one", second, 0)
	if err != nil || !gap || len(frames) != 64 || frames[0].Seq != 3 {
		t.Fatal("replay window")
	}
	s.detach("one", second, false)
	next, err := s.attach("alice", "one", false)
	if err != nil {
		t.Fatal(err)
	}
	frames, gap, err = s.replay("one", next, 65)
	if err != nil || gap || len(frames) != 1 || frames[0].Seq != 66 {
		t.Fatal("resume cursor")
	}
	s.detach("one", next, true)
	for _, event := range []string{"granted", "attached", "takeover", "detached", "revoked"} {
		if !strings.Contains(audit.String(), "event="+event) {
			t.Fatalf("missing audit event %s", event)
		}
	}
	if session.output != nil || strings.Contains(audit.String(), "line") {
		t.Fatal("terminal output retained or logged")
	}
	if session.ctx.Err() == nil || next.Err() == nil {
		t.Fatal("revocation")
	}
}
func TestTerminalGrant(t *testing.T) {
	c := terminalClient(t)
	p := c.guard.Policy()
	p.RequireLocalHighRisk = true
	c.guard.SetPolicy(p)
	restricted := New(nil, "", "", guard.New([]string{t.TempDir()}, c.guard.Policy()), nil, Hooks{}, nil)
	restricted.guard.SetRoots([]string{"*"})
	if _, err := restricted.confirmTerminal(t.Context(), "alice", "test", time.Minute, func() bool { return true }); err == nil {
		t.Fatal("server policy broadened local roots")
	}
	for _, owner := range []string{"", "bob"} {
		policy := c.guard.Policy()
		policy.TerminalOwner = owner
		c.guard.SetPolicy(policy)
		_, err := c.confirmTerminal(t.Context(), "alice", "test", time.Minute, func() bool {
			t.Fatal("unexpected approval prompt")
			return true
		})
		if err == nil {
			t.Fatal("missing owner authorization")
		}
	}
	policy := c.guard.Policy()
	policy.TerminalOwner = "alice"
	policy.RequireLocalHighRisk = true
	c.guard.SetPolicy(policy)
	open := func(confirm func() bool) (*terminalSession, error) {
		return c.confirmTerminal(context.Background(), "alice", "one", 20*time.Millisecond, confirm)
	}
	yes := func() bool { return true }
	if _, err := open(nil); err == nil {
		t.Fatal("missing confirmation")
	}
	if _, err := open(func() bool { return false }); err == nil {
		t.Fatal("denied")
	}
	c.guard.SetRoots([]string{t.TempDir()})
	if _, err := open(yes); err == nil {
		t.Fatal("restricted root")
	}
	c.guard.SetRoots([]string{"*"})
	if _, err := open(func() bool { c.terminals.stopAll(); return true }); err == nil {
		t.Fatal("late confirmation")
	}
	session, err := open(yes)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-session.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("expiry")
	}
	if _, err := c.terminals.attach("alice", "one", true); err == nil {
		t.Fatal("expired")
	}
}

func TestTerminalLimit(t *testing.T) {
	c := terminalClient(t)
	defer c.terminals.stopAll()
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		_, err := c.confirmTerminal(t.Context(), "alice", id, time.Minute, func() bool { return true })
		if id == "e" && err != errTerminalLimit || id != "e" && err != nil {
			t.Fatal(id, err)
		}
	}
}

func TestTerminalEmergencyStop(t *testing.T) {
	c := terminalClient(t)
	open := func() (*terminalSession, error) {
		return c.confirmTerminal(t.Context(), "alice", "one", time.Minute, func() bool { return true })
	}
	old, err := open()
	if err != nil {
		t.Fatal(err)
	}
	controller, err := c.terminals.attach("alice", "one", false)
	if err != nil {
		t.Fatal(err)
	}
	c.paused.Store(true)
	c.CancelAll("")
	if controller.Err() == nil || old.ctx.Err() == nil {
		t.Fatal("emergency stop did not cancel")
	}
	if _, err = open(); err == nil {
		t.Fatal("opened while paused")
	}
	c.paused.Store(false)
	if _, err = open(); err != nil {
		t.Fatal(err)
	}
	if err = c.terminals.appendOutput("one", old, "late"); err == nil {
		t.Fatal("old process wrote to new session")
	}
	if _, _, err = c.terminals.replay("one", controller, 0); err == nil {
		t.Fatal("old controller regained access")
	}
}

func TestTerminalGrantWithoutLocalPrompt(t *testing.T) {
	c := terminalClient(t)
	p := c.guard.Policy()
	p.RequireLocalHighRisk = false
	p.MaxCommandTimeoutSec = 1 // per-command shell limit must not cap PTY lifetime
	c.guard.SetPolicy(p)

	// confirm callback is supplied but must NOT be invoked when policy waives local prompts.
	grant, err := c.confirmTerminal(context.Background(), "alice", "no-prompt", 30*time.Minute, func() bool {
		t.Fatal("local confirmation must be skipped when RequireLocalHighRisk is false")
		return false
	})
	if err != nil {
		t.Fatalf("expected direct owner grant without local prompt, got %v", err)
	}
	defer c.terminals.stopAll()
	deadline, ok := grant.ctx.Deadline()
	if !ok || time.Until(deadline) < 29*time.Minute {
		t.Fatalf("session lifetime should follow ttl (30m), not MaxCommandTimeoutSec: ok=%v remaining=%v", ok, time.Until(deadline))
	}
	c.terminals.stopAll()
	// Nil confirm is accepted without local prompt requirement.
	grant2, err := c.confirmTerminal(context.Background(), "alice", "no-prompt-2", time.Minute, nil)
	if err != nil || grant2 == nil {
		t.Fatalf("nil confirm should be accepted without local prompt requirement: %v", err)
	}
	c.terminals.stopAll()

	// Turning policy back on immediately restores local confirmation requirement.
	p.RequireLocalHighRisk = true
	c.guard.SetPolicy(p)
	if _, err := c.confirmTerminal(context.Background(), "alice", "needs-prompt", time.Minute, nil); err == nil {
		t.Fatal("nil confirm must be rejected when RequireLocalHighRisk is true")
	}
}
