package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

var (
	ErrDeviceOffline = errors.New("device is offline")
	ErrCallAborted   = errors.New("tool call aborted due to disconnect")
)

type ChunkHandler func(chunk proto.ToolChunkPayload)

type CallOutcome struct {
	Result *proto.ToolResultPayload
	Error  *proto.ToolErrorPayload
}

type ApprovalDecisionHandler func(device *store.Device, dec proto.ApprovalDecisionPayload)
type DeviceEventHandler func(deviceID, status string, paused bool)

type inflight struct {
	deviceID string
	onChunk  ChunkHandler
	lastSeq  int64
	done     chan CallOutcome
}

type agentConn struct {
	device       *store.Device
	conn         *websocket.Conn
	writeMu      sync.Mutex
	connID       string
	capabilities []string // guarded by Hub.mu
}

// Hub maintains active WSS connections from remote execution daemons and routes
// tool calls, cancellations, approvals, and policy updates by device_id.
type Hub struct {
	store        *store.Store
	version      string
	logger       *slog.Logger
	onDecision   ApprovalDecisionHandler
	onStatus     DeviceEventHandler
	updatePubKey string // Ed25519 hex handed to daemons at registration

	mu       sync.RWMutex
	conns    map[string]*agentConn
	inflight map[string]*inflight
	seqNum   int64
}

func New(st *store.Store, serverVersion string, logger *slog.Logger) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	return &Hub{
		store:    st,
		version:  serverVersion,
		logger:   logger,
		conns:    make(map[string]*agentConn),
		inflight: make(map[string]*inflight),
	}
}

func (h *Hub) SetHandlers(onDecision ApprovalDecisionHandler, onStatus DeviceEventHandler) {
	h.onDecision = onDecision
	h.onStatus = onStatus
}

// SetUpdatePubKey sets the Ed25519 public key daemons receive in the registered
// frame so they can verify self-updates. Safe to call at runtime.
func (h *Hub) SetUpdatePubKey(pubKeyHex string) {
	h.mu.Lock()
	h.updatePubKey = pubKeyHex
	h.mu.Unlock()
}

func (h *Hub) IsOnline(deviceID string) bool {
	h.mu.RLock()
	_, ok := h.conns[deviceID]
	h.mu.RUnlock()
	return ok
}

func (h *Hub) OnlineCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.conns)
}

// Capabilities returns the tools advertised by the connected daemon, or nil
// when the device is offline or has not (re)registered since the server started.
func (h *Hub) Capabilities(deviceID string) []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ac := h.conns[deviceID]
	if ac == nil || len(ac.capabilities) == 0 {
		return nil
	}
	out := make([]string, len(ac.capabilities))
	copy(out, ac.capabilities)
	return out
}

// SupportsTool reports whether the online daemon advertised the given tool.
func (h *Hub) SupportsTool(deviceID, tool string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ac := h.conns[deviceID]
	if ac == nil {
		return false
	}
	for _, c := range ac.capabilities {
		if c == tool {
			return true
		}
	}
	return false
}

// NotifyUpdate pushes a signed-release notification to one online daemon.
func (h *Hub) NotifyUpdate(ctx context.Context, deviceID string, payload proto.UpdateNotifyPayload) error {
	h.mu.RLock()
	ac := h.conns[deviceID]
	h.mu.RUnlock()
	if ac == nil {
		return ErrDeviceOffline
	}
	f, err := proto.NewFrame(proto.FrameUpdateNotify, "", "", 0, payload)
	if err != nil {
		return err
	}
	return h.writeFrame(ctx, ac, f)
}

// BroadcastUpdate pushes the notification to every online daemon passing filter
// and returns the device IDs that were reached.
func (h *Hub) BroadcastUpdate(ctx context.Context, payload proto.UpdateNotifyPayload, filter func(device *store.Device) bool) []string {
	h.mu.RLock()
	targets := make([]*agentConn, 0, len(h.conns))
	for _, ac := range h.conns {
		if filter == nil || filter(ac.device) {
			targets = append(targets, ac)
		}
	}
	h.mu.RUnlock()
	var reached []string
	for _, ac := range targets {
		f, err := proto.NewFrame(proto.FrameUpdateNotify, "", "", 0, payload)
		if err != nil {
			continue
		}
		if err := h.writeFrame(ctx, ac, f); err == nil {
			reached = append(reached, ac.device.ID)
		} else {
			h.logger.Warn("push update failed", "device_id", ac.device.ID, "err", err)
		}
	}
	return reached
}

// ServeConn owns a single authenticated /ws/agent WebSocket connection.
func (h *Hub) ServeConn(ctx context.Context, device *store.Device, conn *websocket.Conn) {
	conn.SetReadLimit(4 * 1024 * 1024)
	h.mu.Lock()
	h.seqNum++
	cid := fmt.Sprintf("conn_%d", h.seqNum)
	ac := &agentConn{device: device, conn: conn, connID: cid}
	if prev, ok := h.conns[device.ID]; ok {
		go func(old *websocket.Conn) {
			_ = old.Close(websocket.StatusGoingAway, "replaced by newer connection")
		}(prev.conn)
	}
	h.conns[device.ID] = ac
	h.mu.Unlock()

	now := time.Now().UnixMilli()
	_ = h.store.UpdateDeviceStatus(ctx, device.ID, "online", device.Paused, now)
	if h.onStatus != nil {
		h.onStatus(device.ID, "online", device.Paused)
	}

	defer func() {
		h.mu.Lock()
		if cur, ok := h.conns[device.ID]; ok && cur.connID == cid {
			delete(h.conns, device.ID)
			h.mu.Unlock()
			_ = h.store.UpdateDeviceStatus(context.Background(), device.ID, "offline", device.Paused, time.Now().UnixMilli())
			if h.onStatus != nil {
				h.onStatus(device.ID, "offline", device.Paused)
			}
		} else {
			h.mu.Unlock()
		}
		_ = conn.Close(websocket.StatusNormalClosure, "bye")
	}()

	for {
		rCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		_, data, err := conn.Read(rCtx)
		cancel()
		if err != nil {
			h.logger.Info("agent websocket closed", "device_id", device.ID, "err", err)
			return
		}
		var frame proto.Frame
		if err := json.Unmarshal(data, &frame); err != nil {
			h.logger.Warn("bad frame from agent", "device_id", device.ID, "err", err)
			continue
		}
		h.handleFrame(ctx, ac, frame)
	}
}

func (h *Hub) handleFrame(ctx context.Context, ac *agentConn, f proto.Frame) {
	switch f.Type {
	case proto.FrameRegister:
		var reg proto.RegisterPayload
		if err := json.Unmarshal(f.Payload, &reg); err != nil {
			return
		}
		// Reload latest device record from DB to deliver authoritative policy.
		latest, err := h.store.GetDeviceByID(ctx, ac.device.ID)
		if err == nil {
			ac.device = latest
		}
		roots := ac.device.AllowedRoots
		if len(roots) == 0 && len(reg.AllowedRoots) > 0 {
			roots = reg.AllowedRoots
		}
		_ = h.store.UpdateDeviceRuntime(ctx, ac.device.ID, reg.Hostname, reg.OS, reg.Arch, reg.AgentVersion, reg.Shell, "online", reg.Paused, time.Now().UnixMilli())
		ac.device.Hostname = reg.Hostname
		ac.device.OS = reg.OS
		ac.device.Arch = reg.Arch
		ac.device.Version = reg.AgentVersion
		ac.device.Shell = reg.Shell
		ac.device.Paused = reg.Paused
		h.mu.Lock()
		ac.capabilities = append([]string(nil), reg.Capabilities...)
		h.mu.Unlock()
		if h.onStatus != nil {
			h.onStatus(ac.device.ID, "online", reg.Paused)
		}

		h.mu.RLock()
		pubKey := h.updatePubKey
		h.mu.RUnlock()
		resp, _ := proto.NewFrame(proto.FrameRegistered, "", "", 0, proto.RegisteredPayload{
			DeviceID:        ac.device.ID,
			DeviceName:      ac.device.Name,
			ServerVersion:   h.version,
			ProtocolVersion: proto.ProtocolVersion,
			AllowedRoots:    roots,
			Policy:          ac.device.Policy,
			UpdatePubKey:    pubKey,
		})
		_ = h.writeFrame(ctx, ac, resp)

		// Ask agent to replay any missed chunks for in-flight calls targeting this device.
		h.requestReplays(ctx, ac)

	case proto.FrameHeartbeat:
		var hb proto.HeartbeatPayload
		if err := json.Unmarshal(f.Payload, &hb); err != nil {
			return
		}
		changed := ac.device.Paused != hb.Paused
		ac.device.Paused = hb.Paused
		_ = h.store.UpdateDeviceStatus(ctx, ac.device.ID, "online", hb.Paused, time.Now().UnixMilli())
		if changed && h.onStatus != nil {
			h.onStatus(ac.device.ID, "online", hb.Paused)
		}

	case proto.FrameToolChunk:
		var ch proto.ToolChunkPayload
		if err := json.Unmarshal(f.Payload, &ch); err != nil {
			return
		}
		h.mu.Lock()
		inf := h.inflight[ch.CallID]
		var cb ChunkHandler
		if inf != nil && inf.deviceID == ac.device.ID && ch.Seq > inf.lastSeq {
			inf.lastSeq = ch.Seq
			cb = inf.onChunk
		}
		h.mu.Unlock()
		if cb != nil {
			cb(ch)
		}

	case proto.FrameToolResult:
		var res proto.ToolResultPayload
		if err := json.Unmarshal(f.Payload, &res); err != nil {
			return
		}
		h.resolveCall(ac.device.ID, res.CallID, CallOutcome{Result: &res})

	case proto.FrameToolError:
		var te proto.ToolErrorPayload
		if err := json.Unmarshal(f.Payload, &te); err != nil {
			return
		}
		h.resolveCall(ac.device.ID, te.CallID, CallOutcome{Error: &te})

	case proto.FrameApprovalDecision:
		var dec proto.ApprovalDecisionPayload
		if err := json.Unmarshal(f.Payload, &dec); err != nil {
			return
		}
		if h.onDecision != nil {
			go h.onDecision(ac.device, dec)
		}
	}
}

func (h *Hub) requestReplays(ctx context.Context, ac *agentConn) {
	h.mu.RLock()
	var reqs []proto.ReplayReqPayload
	for callID, inf := range h.inflight {
		if inf.deviceID == ac.device.ID {
			reqs = append(reqs, proto.ReplayReqPayload{CallID: callID, LastSeq: inf.lastSeq})
		}
	}
	h.mu.RUnlock()
	for _, r := range reqs {
		f, _ := proto.NewFrame(proto.FrameReplayReq, "", r.CallID, 0, r)
		_ = h.writeFrame(ctx, ac, f)
	}
}

func (h *Hub) resolveCall(deviceID, callID string, out CallOutcome) {
	h.mu.Lock()
	inf, ok := h.inflight[callID]
	if ok && inf.deviceID == deviceID {
		delete(h.inflight, callID)
	} else {
		inf = nil
	}
	h.mu.Unlock()
	if inf != nil {
		select {
		case inf.done <- out:
		default:
		}
	}
}

func (h *Hub) writeFrame(ctx context.Context, ac *agentConn, f proto.Frame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	ac.writeMu.Lock()
	defer ac.writeMu.Unlock()
	wCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return ac.conn.Write(wCtx, websocket.MessageText, b)
}

func (h *Hub) CallTool(ctx context.Context, deviceID string, call proto.ToolCallPayload, onChunk ChunkHandler) (CallOutcome, error) {
	h.mu.Lock()
	ac := h.conns[deviceID]
	if ac == nil {
		h.mu.Unlock()
		return CallOutcome{}, ErrDeviceOffline
	}
	inf := &inflight{
		deviceID: deviceID,
		onChunk:  onChunk,
		done:     make(chan CallOutcome, 1),
	}
	h.inflight[call.CallID] = inf
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.inflight, call.CallID)
		h.mu.Unlock()
	}()

	frame, err := proto.NewFrame(proto.FrameToolCall, "", call.CallID, 0, call)
	if err != nil {
		return CallOutcome{}, err
	}
	if err := h.writeFrame(ctx, ac, frame); err != nil {
		return CallOutcome{}, fmt.Errorf("%w: %v", ErrDeviceOffline, err)
	}

	select {
	case out := <-inf.done:
		return out, nil
	case <-ctx.Done():
		_ = h.CancelCall(context.Background(), deviceID, call.CallID, "cancelled by caller")
		return CallOutcome{
			Error: &proto.ToolErrorPayload{
				CallID:  call.CallID,
				Code:    "cancelled",
				Message: "cancelled",
			},
		}, nil
	}
}

func (h *Hub) CancelCall(ctx context.Context, deviceID, callID, reason string) error {
	h.mu.RLock()
	ac := h.conns[deviceID]
	h.mu.RUnlock()
	if ac == nil {
		return ErrDeviceOffline
	}
	f, _ := proto.NewFrame(proto.FrameToolCancel, "", callID, 0, proto.ToolCancelPayload{
		CallID: callID,
		Reason: reason,
	})
	return h.writeFrame(ctx, ac, f)
}

func (h *Hub) NotifyApproval(ctx context.Context, deviceID string, payload proto.ApprovalNotifyPayload) error {
	h.mu.RLock()
	ac := h.conns[deviceID]
	h.mu.RUnlock()
	if ac == nil {
		return ErrDeviceOffline
	}
	f, _ := proto.NewFrame(proto.FrameApprovalNotify, "", payload.CallID, 0, payload)
	return h.writeFrame(ctx, ac, f)
}

func (h *Hub) ResolveApproval(ctx context.Context, deviceID string, payload proto.ApprovalResolvedPayload) error {
	h.mu.RLock()
	ac := h.conns[deviceID]
	h.mu.RUnlock()
	if ac == nil {
		return ErrDeviceOffline
	}
	f, _ := proto.NewFrame(proto.FrameApprovalResolved, "", payload.CallID, 0, payload)
	return h.writeFrame(ctx, ac, f)
}

func (h *Hub) PushPolicy(ctx context.Context, deviceID string, allowedRoots []string, policy proto.DevicePolicy) error {
	h.mu.RLock()
	ac := h.conns[deviceID]
	h.mu.RUnlock()
	if ac == nil {
		return nil
	}
	ac.device.AllowedRoots = allowedRoots
	ac.device.Policy = policy
	f, _ := proto.NewFrame(proto.FramePolicyUpdate, "", "", 0, proto.PolicyUpdatePayload{
		AllowedRoots: allowedRoots,
		Policy:       policy,
	})
	return h.writeFrame(ctx, ac, f)
}

func (h *Hub) RevokeDevice(ctx context.Context, deviceID, reason string) {
	h.mu.Lock()
	ac := h.conns[deviceID]
	delete(h.conns, deviceID)
	h.mu.Unlock()
	if ac == nil {
		return
	}
	f, _ := proto.NewFrame(proto.FrameRevoke, "", "", 0, proto.RevokePayload{Reason: reason})
	_ = h.writeFrame(ctx, ac, f)
	_ = ac.conn.Close(websocket.StatusPolicyViolation, reason)
}
