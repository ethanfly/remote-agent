package wsclient

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ethanfly/remote-agent/proto"
)

var errTerminalDenied = errors.New("终端授权已失效或连接已被接管")
var errTerminalLimit = errors.New("交互终端已达到并发上限")

type terminalSessions struct {
	links map[string]*terminalLink
	// Server policy changes cannot broaden the original local directory grant.
	localAll   bool
	mu         sync.Mutex
	generation uint64
	active     map[string]*terminalSession
}
type terminalSession struct {
	console    terminalIO
	allocated  bool
	logger     *slog.Logger
	owner      string
	ctx        context.Context
	cancel     context.CancelFunc
	controller context.Context
	disconnect context.CancelFunc
	output     *RingBuffer
	seq        int64
}

func (t *terminalSession) audit(event string) {
	if t.logger != nil {
		t.logger.Info("terminal session", "event", event)
	}
}

// Release buffered output even when a process still retains its session handle.
// The registry lock serializes cancellation and timer cleanup.
func (s *terminalSessions) closeLocked(id string, t *terminalSession, event string) {
	delete(s.active, id)
	t.cancel()
	t.output = nil
	t.audit(event)
}

func (s *terminalSessions) stopAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	for _, link := range s.links {
		link.cancel()
	}
	for id, session := range s.active {
		s.closeLocked(id, session, "stopped")
	}
}

// Local confirmation must not block emergency stop. Reject replies that
// predate a policy change, even if the device has since resumed.
func (c *Client) confirmTerminal(parent context.Context, owner, id string, ttl time.Duration, confirm func() bool) (*terminalSession, error) {
	s := &c.terminals
	eligible := func() bool {
		policy := c.guard.Policy()
		return s.localAll && !c.paused.Load() && !c.revoked.Load() && c.guard.AllowAll() && policy.FullControl &&
			policy.TerminalOwner == owner && parent.Err() == nil &&
			(!policy.TerminalNeedsLocalConfirmation() || confirm != nil)
	}
	if owner == "" || id == "" || len(id) > 128 || len(owner) > 128 || ttl <= 0 || ttl > 24*time.Hour {
		return nil, errTerminalDenied
	}
	s.mu.Lock()
	generation := s.generation
	s.mu.Unlock()
	if !eligible() {
		return nil, errTerminalDenied
	}
	if c.guard.Policy().TerminalNeedsLocalConfirmation() {
		if confirm == nil || !confirm() {
			return nil, errTerminalDenied
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation != s.generation || !eligible() || s.active[id] != nil {
		return nil, errTerminalDenied
	}
	if len(s.active) >= 4 {
		return nil, errTerminalLimit
	}
	if s.active == nil {
		s.active = make(map[string]*terminalSession)
	}
	// Interactive PTY lifetime is bounded by session ttl and policy/pause/revoke
	// revocation, not by the per-command MaxCommandTimeoutSec shell limit.
	ctx, cancel := context.WithTimeout(parent, ttl)
	session := &terminalSession{owner: owner, ctx: ctx, cancel: cancel, output: NewRingBuffer(64)}
	if c.logger != nil {
		session.logger = c.logger.With("owner", owner, "session", id)
	}
	s.active[id] = session
	session.audit("granted")
	context.AfterFunc(ctx, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.active[id] == session {
			event := "cancelled"
			if ctx.Err() == context.DeadlineExceeded {
				event = "expired"
			}
			s.closeLocked(id, session, event)
		}
	})
	return session, nil
}

func (s *terminalSessions) attach(owner, id string, takeover bool) (context.Context, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.active[id]
	if t == nil || t.owner != owner || t.ctx.Err() != nil {
		return nil, errTerminalDenied
	}
	event := "attached"
	if t.controller != nil && t.controller.Err() == nil {
		if !takeover {
			return nil, errTerminalDenied
		}
		t.disconnect()
		event = "takeover"
	}
	t.controller, t.disconnect = context.WithCancel(t.ctx)
	t.audit(event)
	return t.controller, nil
}

func (s *terminalSessions) detach(id string, controller context.Context, revoke bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.active[id]
	if t == nil || controller == nil || t.controller != controller || controller.Err() != nil {
		return
	}
	t.disconnect()
	if revoke {
		s.closeLocked(id, t, "revoked")
	} else {
		t.audit("detached")
	}
}

// Limit retained output to 64 frames of at most 4096 bytes per session.
func (s *terminalSessions) appendOutput(id string, source *terminalSession, data string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if source == nil || s.active[id] != source || source.ctx.Err() != nil || len(data) == 0 || len(data) > 4096 {
		return errTerminalDenied
	}
	source.seq++
	source.output.Push(proto.ToolChunkPayload{CallID: id, Seq: source.seq, Stream: "stdout", Data: strings.Clone(data)})
	return nil
}

func (s *terminalSessions) replay(id string, controller context.Context, after int64) ([]proto.ToolChunkPayload, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.active[id]
	if t == nil || controller == nil || t.controller != controller || controller.Err() != nil || after < 0 || after > t.seq {
		return nil, false, errTerminalDenied
	}
	frames := t.output.Since(after)
	gap := len(frames) > 0 && frames[0].Seq > after+1
	return frames, gap, nil
}
