package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
	"github.com/go-chi/chi/v5"
)

var terminalID = regexp.MustCompile("^term_[a-f0-9]{24}$")

func (s *Server) handleTerminalSessions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := currentUser(r).ID
	d, _, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !terminalAllowed(d, owner) {
		writeError(w, 403, "交互终端未授权")
		return
	}
	writeJSON(w, 200, s.hub.TerminalSessions(d.ID, owner))
}

func terminalAllowed(d *store.Device, owner string) bool {
	return d != nil && owner != "" && d.OwnerID == owner && d.Policy.TerminalOwner == owner && d.Policy.FullControl && len(d.AllowedRoots) == 1 && d.AllowedRoots[0] == "*" && !d.Paused && d.RevokedAt == 0
}

func readTerminalAction(ctx context.Context, conn *websocket.Conn, first bool) (proto.TerminalAction, bool) {
	var a proto.TerminalAction
	kind, data, err := conn.Read(ctx)
	if err != nil || kind != websocket.MessageText {
		return a, false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	ok := dec.Decode(&a) == nil && dec.Decode(new(any)) == io.EOF && a.Valid(first) && (a.Session == "" || terminalID.MatchString(a.Session))
	return a, ok
}

func (s *Server) handleTerminal(w http.ResponseWriter, r *http.Request) {
	owner := currentUser(r).ID
	d, _, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if r.Header.Get("Origin") == "" || !terminalAllowed(d, owner) {
		writeError(w, 403, "交互终端未授权")
		return
	}
	if !s.hub.SupportsTool(d.ID, proto.TerminalCapability) {
		writeError(w, 409, "设备离线或不支持交互终端")
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(32768)
	// Lifetime is governed by disconnect, explicit revoke, policy revocation and
	// ping keepalive (checked every second below), not a fixed 6-minute timer.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	hash, _ := ctx.Value(ctxSessionHashKey).(string)
	authorized := func() bool {
		user, _, err := s.store.GetUserBySessionTokenHash(ctx, hash, time.Now().UnixMilli())
		if err != nil || user.ID != owner {
			return false
		}
		current, err := s.store.GetDeviceByID(ctx, d.ID)
		return err == nil && terminalAllowed(current, owner) && s.hub.SupportsTool(d.ID, proto.TerminalCapability)
	}
	firstCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	action, ok := readTerminalAction(firstCtx, conn, true)
	stop()
	if !ok || !authorized() {
		return
	}
	session := action.Session
	if session == "" {
		session = auth.NewID("term")
	}
	bridge, err := s.hub.BindTerminal(d.ID, owner, session)
	if err != nil {
		return
	}
	defer bridge.Close()
	audit := func(event string) error {
		auditCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer finish()
		now := time.Now().UnixMilli()
		args, _ := json.Marshal(map[string]string{"event": event, "session": session})
		row := &store.ToolCallRecord{ID: auth.NewID("call"), UserID: owner, DeviceID: d.ID, Tool: "terminal.session", Args: args, RiskLevel: proto.RiskCritical, Status: proto.CallStatusSucceeded, StartedAt: now, FinishedAt: now, CreatedAt: now}
		row.ArgsHash, _ = proto.ComputeArgsHash(row.ID, d.ID, row.Tool, args)
		if event == "denied" {
			row.Status = proto.CallStatusDenied
		}
		return s.store.CreateToolCall(auditCtx, row)
	}
	if audit(action.Op+"_requested") != nil || bridge.Send(ctx, action) != nil {
		return
	}
	defer audit("disconnected")
	go func() {
		ping := time.NewTicker(10 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ping.C:
				probe, finish := context.WithTimeout(ctx, 4*time.Second)
				err := conn.Ping(probe)
				finish()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	incoming := make(chan proto.TerminalAction)
	go func() {
		defer close(incoming)
		for {
			a, ok := readTerminalAction(ctx, conn, false)
			if !ok {
				return
			}
			select {
			case incoming <- a:
			case <-ctx.Done():
				return
			}
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	ready := false
	opening := time.NewTimer(65 * time.Second)
	defer opening.Stop()
	revoking := false
	budget := 128
	for {
		select {
		case <-ctx.Done():
			return
		case <-opening.C:
			return
		case <-bridge.Done():
			return
		case <-tick.C:
			budget = 128
			if !authorized() {
				_ = bridge.Send(ctx, proto.TerminalAction{Op: "revoke"})
				return
			}
		case a, ok := <-incoming:
			if !ok || !ready {
				return
			}
			if !authorized() || budget <= 0 && a.Op != "revoke" {
				_ = bridge.Send(ctx, proto.TerminalAction{Op: "revoke"})
				return
			}
			budget--
			if a.Op == "revoke" {
				ready = false
				revoking = true
				_ = audit("revoke_requested")
			}
			if bridge.Send(ctx, a) != nil {
				return
			}
		case e := <-bridge.Events():
			final := false
			switch e.State {
			case "ready":
				opening.Stop()
				if ready || !authorized() || audit("ready") != nil {
					_ = bridge.Send(ctx, proto.TerminalAction{Op: "revoke"})
					return
				}
				ready = true
			case "output", "gap":
				if revoking {
					continue
				}
				if !ready || !authorized() {
					_ = bridge.Send(ctx, proto.TerminalAction{Op: "revoke"})
					return
				}
			case "denied", "expired", "revoked", "ended", "taken":
				_ = audit(e.State)
				final = true
			default:
				return
			}
			sendCtx, finish := context.WithTimeout(ctx, 3*time.Second)
			err := wsjson.Write(sendCtx, conn, e)
			finish()
			if err != nil || final {
				return
			}
		}
	}
}
