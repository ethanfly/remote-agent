package wsclient

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ethanfly/remote-agent/proto"
)

type terminalIO interface {
	apply(context.Context, proto.TerminalAction) error
}
type terminalLink struct {
	controller     context.Context
	revoked        bool
	cancel         context.CancelFunc
	session, owner string
	actions        chan proto.TerminalAction
}

func (c *Client) handleTerminal(parent context.Context, f proto.Frame) {
	var r proto.TerminalRequest
	if len(f.Payload) > 32768 || len(f.ID) > 64 || f.ID == "" || json.Unmarshal(f.Payload, &r) != nil || c.cfg == nil || r.Device != c.cfg.DeviceID || r.Session == "" || len(r.Session) > 64 || r.Owner == "" {
		return
	}
	s := &c.terminals
	s.mu.Lock()
	defer s.mu.Unlock()
	if link := s.links[f.ID]; link != nil {
		if link.session != r.Session || link.owner != r.Owner {
			return
		}
		if r.Action.Op == "detach" || r.Action.Op == "revoke" {
			// Never queue revocation behind writes to a blocked PTY.
			if t := s.active[r.Session]; t != nil && link.controller != nil && link.controller == t.controller {
				if r.Action.Op == "revoke" {
					link.revoked = true
					s.closeLocked(r.Session, t, "revoked")
					return
				}
				t.disconnect()
			}
			link.cancel()
			return
		}
		if !r.Action.Valid(false) {
			return
		}
		select {
		case link.actions <- r.Action:
		default:
			if t := s.active[r.Session]; t != nil && link.controller != nil && t.controller == link.controller {
				s.closeLocked(r.Session, t, "overload")
			}
			link.cancel()
		}
		return
	}
	if !r.Action.Valid(true) || (r.Action.Op != "open" && r.Action.Session != r.Session) || len(s.links) >= 8 || c.guard.Policy().TerminalOwner != r.Owner {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	link := &terminalLink{cancel: cancel, session: r.Session, owner: r.Owner, actions: make(chan proto.TerminalAction, 64)}
	if s.links == nil {
		s.links = make(map[string]*terminalLink)
	}
	s.links[f.ID] = link
	go func() {
		defer cancel()
		defer func() { s.mu.Lock(); delete(s.links, f.ID); s.mu.Unlock() }()
		c.runTerminal(parent, ctx, link, f.ID, r)
	}()
}

func (c *Client) runTerminal(parent, ctx context.Context, link *terminalLink, id string, r proto.TerminalRequest) {
	s := &c.terminals
	reason := ""
	send := func(state string, seq int64, data []byte) bool {
		frame, err := proto.NewFrame(proto.FrameTerminalEvent, id, "", 0, proto.TerminalEvent{State: state, Reason: reason, Session: r.Session, Seq: seq, Data: data})
		return err == nil && ctx.Err() == nil && c.writeFrame(parent, frame) == nil
	}
	end := func(reason string) { send(reason, 0, nil) }
	a := r.Action
	if a.Op == "open" {
		var confirm func() bool
		if c.guard.Policy().TerminalNeedsLocalConfirmation() {
			args, _ := json.Marshal(map[string]string{"owner": r.Owner, "session": r.Session})
			deadline := time.Now().Add(time.Minute)
			confirm = func() bool {
				// Policy may relax while the prompt is pending; never require a
				// local click when the current policy no longer asks for one.
				if !c.guard.Policy().TerminalNeedsLocalConfirmation() {
					return ctx.Err() == nil
				}
				if ctx.Err() != nil || c.hooks.ConfirmLocal == nil || c.HasActiveInputGrant() {
					return false
				}
				call := proto.ToolCallPayload{CallID: r.Session, RequesterID: r.Owner, Tool: proto.TerminalCapability, Args: args, RiskLevel: proto.RiskCritical}
				return c.hooks.ConfirmLocal(call, proto.RiskCritical, "允许设备所有者使用不限制目录的交互终端？最长 2 小时，可在本机急停。") && !c.HasActiveInputGrant() && ctx.Err() == nil && time.Now().Before(deadline)
			}
		}
		grant, err := c.confirmTerminal(parent, r.Owner, r.Session, 2*time.Hour, confirm)
		if err != nil {
			reason = "policy"
			if err == errTerminalLimit {
				reason = "limit"
			}
			end("denied")
			return
		}
		if ctx.Err() != nil {
			grant.cancel()
			return
		}
	}
	control, err := s.attach(r.Owner, r.Session, a.Op == "takeover")
	if err != nil {
		reason = "attach"
		end("denied")
		return
	}
	defer s.detach(r.Session, control, false)
	s.mu.Lock()
	session := s.active[r.Session]
	var console terminalIO
	if session != nil {
		console = session.console
	}
	s.mu.Unlock()
	if session == nil || control.Err() != nil {
		reason = "expired"
		end("denied")
		return
	}
	if a.Op == "open" {
		console, err = s.startConsole(r.Session, control, a.Cols, a.Rows)
		if err != nil {
			reason = "pty"
			session.cancel()
			end("denied")
			return
		}
		s.mu.Lock()
		session.console = console
		s.mu.Unlock()
	}
	s.mu.Lock()
	link.controller = control
	s.mu.Unlock()
	if console == nil || ctx.Err() != nil || !send("ready", 0, nil) {
		if a.Op == "open" {
			session.cancel()
		}
		return
	}
	cursor := a.After
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-control.Done():
			s.mu.Lock()
			revoked := link.revoked
			s.mu.Unlock()
			if revoked {
				end("revoked")
				return
			}
			switch session.ctx.Err() {
			case context.DeadlineExceeded:
				end("expired")
			case nil:
				end("taken")
			default:
				end("ended")
			}
			return
		case input := <-link.actions:
			if console.apply(control, input) != nil {
				if control.Err() != nil {
					continue
				}
				s.detach(r.Session, control, true)
				end("ended")
				return
			}
		case <-ticker.C:
			frames, _, err := s.replay(r.Session, control, cursor)
			if err != nil {
				if control.Err() != nil {
					continue
				}
				reason = "replay"
				end("denied")
				return
			}
			for _, chunk := range frames {
				if control.Err() != nil {
					break
				}
				if !send("output", chunk.Seq, []byte(chunk.Data)) {
					return
				}
				cursor = chunk.Seq
			}
		}
	}
}
