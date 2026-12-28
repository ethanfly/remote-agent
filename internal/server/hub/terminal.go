package hub

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/proto"
)

// A bridge belongs to one authenticated daemon connection. Replacing the
// daemon must never redirect an already approved browser's input.
type TerminalBridge struct {
	ready   bool
	hub     *Hub
	agent   *agentConn
	id      string
	request proto.TerminalRequest
	events  chan proto.TerminalEvent
	done    chan struct{}
}

func (h *Hub) TerminalSessions(device, owner string) []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ids := []string{}
	for _, b := range h.terminals {
		if b.ready && b.request.Owner == owner && b.request.Device == device && b.agent == h.conns[device] {
			ids = append(ids, b.request.Session)
		}
	}
	return ids
}

func (h *Hub) BindTerminal(device, owner, session string) (*TerminalBridge, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ac := h.conns[device]
	if ac == nil || ac.device.OwnerID != owner {
		return nil, ErrDeviceOffline
	}
	count := 0
	for _, b := range h.terminals {
		if b.agent == ac {
			count++
		}
	}
	if count >= 8 {
		return nil, ErrCallAborted
	}
	b := &TerminalBridge{hub: h, agent: ac, id: auth.NewID("link"), request: proto.TerminalRequest{Owner: owner, Device: device, Session: session}, events: make(chan proto.TerminalEvent, 80), done: make(chan struct{})}
	if h.terminals == nil {
		h.terminals = make(map[string]*TerminalBridge)
	}
	h.terminals[b.id] = b
	return b, nil
}

func (b *TerminalBridge) Events() <-chan proto.TerminalEvent { return b.events }
func (b *TerminalBridge) Done() <-chan struct{}              { return b.done }
func (b *TerminalBridge) Send(ctx context.Context, a proto.TerminalAction) error {
	b.hub.mu.RLock()
	current := b.hub.conns[b.request.Device] == b.agent && b.hub.terminals[b.id] == b
	b.hub.mu.RUnlock()
	if !current {
		return ErrDeviceOffline
	}
	request := b.request
	request.Action = a
	frame, err := proto.NewFrame(proto.FrameTerminal, b.id, "", 0, request)
	if err != nil {
		return err
	}
	return b.hub.writeFrame(ctx, b.agent, frame)
}

func (b *TerminalBridge) Close() {
	h := b.hub
	h.mu.Lock()
	if h.terminals[b.id] != b {
		h.mu.Unlock()
		return
	}
	delete(h.terminals, b.id)
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	request := b.request
	request.Action.Op = "detach"
	frame, _ := proto.NewFrame(proto.FrameTerminal, b.id, "", 0, request)
	_ = h.writeFrame(ctx, b.agent, frame)
}

func (h *Hub) terminalEvent(ac *agentConn, f proto.Frame) {
	h.mu.Lock()
	defer h.mu.Unlock()
	b := h.terminals[f.ID]
	if b == nil || b.agent != ac || h.conns[b.request.Device] != ac {
		return
	}
	var event proto.TerminalEvent
	if len(f.Payload) > 8192 || json.Unmarshal(f.Payload, &event) != nil || event.Session != b.request.Session || len(event.Data) > 4096 {
		return
	}
	if event.State == "ready" {
		b.ready = true
	}
	select {
	case <-b.done:
	case b.events <- event:
	default:
		close(b.done) // Force cursor-based reconnect on congestion.
	}
}
