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
	ErrDeviceOffline        = errors.New("device is offline")
	ErrCallAborted          = errors.New("tool call aborted due to disconnect")
	ErrInputControlConflict = errors.New("remote input control is held by another operator")
	ErrInputControlDisabled = errors.New("remote input control is not allowed")
)

// OfflineGracePeriod is how long a dropped WebSocket may stay away before the
// server marks the device offline in DB and emits offline notifications.
// Short TCP reconnects within this window are completely invisible to users.
const OfflineGracePeriod = 15 * time.Second

// offlineGracePeriod is overridable in unit tests.
var offlineGracePeriod = OfflineGracePeriod

// InputGrant records an active time-boxed remote input control grant.
type InputGrant struct {
	DeviceID  string `json:"device_id"`
	UserID    string `json:"user_id"`
	By        string `json:"by"`
	GrantedAt int64  `json:"granted_at"`
	ExpiresAt int64  `json:"expires_at"`
	Active    bool   `json:"active"` // confirmed active by local daemon
	Message   string `json:"message,omitempty"`
}

// EventHooks are optional extra callbacks wired by the API/server layer.
type EventHooks struct {
	OnAgentRegistered    func(device *store.Device, reg proto.RegisterPayload)
	OnUpdateProgress     func(device *store.Device, p proto.UpdateProgressPayload)
	OnInputControlChange func(device *store.Device, grant *InputGrant) // nil grant = revoked
	OnPauseChanged       func(device *store.Device, paused bool)
	OnOfflineConfirmed   func(device *store.Device)
}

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
	terminals    map[string]*TerminalBridge
	store        *store.Store
	version      string
	logger       *slog.Logger
	onDecision   ApprovalDecisionHandler
	onStatus     DeviceEventHandler
	updatePubKey string // Ed25519 hex handed to daemons at registration

	mu            sync.RWMutex
	conns         map[string]*agentConn
	inflight      map[string]*inflight
	seqNum        int64
	offlineTimers map[string]*time.Timer
	inputGrants   map[string]*InputGrant
	hooks         EventHooks
}

func New(st *store.Store, serverVersion string, logger *slog.Logger) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	return &Hub{
		store:         st,
		version:       serverVersion,
		logger:        logger,
		conns:         make(map[string]*agentConn),
		inflight:      make(map[string]*inflight),
		offlineTimers: make(map[string]*time.Timer),
		inputGrants:   make(map[string]*InputGrant),
	}
}

func (h *Hub) SetHandlers(onDecision ApprovalDecisionHandler, onStatus DeviceEventHandler) {
	h.onDecision = onDecision
	h.onStatus = onStatus
}

// SetEventHooks registers optional callbacks for update progress, input grants,
// pending-update auto push, pause transitions and confirmed offline events.
func (h *Hub) SetEventHooks(hooks EventHooks) {
	h.mu.Lock()
	h.hooks = hooks
	h.mu.Unlock()
}

func (h *Hub) getHooks() EventHooks {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.hooks
}

func (h *Hub) cancelOfflineTimerLocked(deviceID string) {
	if t, ok := h.offlineTimers[deviceID]; ok {
		t.Stop()
		delete(h.offlineTimers, deviceID)
	}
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
	h.cancelOfflineTimerLocked(device.ID)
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
		for _, bridge := range h.terminals {
			if bridge.agent == ac {
				select {
				case <-bridge.done:
				default:
					close(bridge.done)
				}
			}
		}
		if cur, ok := h.conns[device.ID]; ok && cur.connID == cid {
			delete(h.conns, device.ID)
			// 15-second grace period: cancel immediately if the daemon reconnects.
			// During grace, IsOnline() already returns false (no live socket), while
			// DB status and SSE offline notifications stay stable so cards don't flicker.
			devCopy := *ac.device
			h.offlineTimers[device.ID] = time.AfterFunc(offlineGracePeriod, func() {
				h.fireOfflineConfirmed(device.ID, cid)
			})
			_ = devCopy
			h.mu.Unlock()
		} else {
			h.mu.Unlock()
		}
		_ = conn.Close(websocket.StatusNormalClosure, "bye")
	}()

	for {
		// Read on connection-lifetime ctx: heartbeats arrive every 20s from agents,
		// and WebSocket Ping/Pong frames keep the transport alive. Avoid per-read
		// wall-clock timeouts that close healthy connections.
		_, data, err := conn.Read(ctx)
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

func (h *Hub) fireOfflineConfirmed(deviceID, expectedConnID string) {
	h.mu.Lock()
	if _, online := h.conns[deviceID]; online {
		h.mu.Unlock()
		return
	}
	if t, ok := h.offlineTimers[deviceID]; !ok {
		h.mu.Unlock()
		return
	} else {
		_ = t
	}
	delete(h.offlineTimers, deviceID)
	dev := h.deviceSnapshotLocked(deviceID)
	grant := h.inputGrants[deviceID]
	if grant != nil && grant.ExpiresAt <= time.Now().UnixMilli() {
		delete(h.inputGrants, deviceID)
	}
	h.mu.Unlock()

	paused := false
	var devPtr *store.Device
	if dev != nil {
		paused = dev.Paused
		cp := *dev
		devPtr = &cp
	} else {
		// Reload from DB so alert recipients still get the device name.
		if d, err := h.store.GetDeviceByID(context.Background(), deviceID); err == nil {
			paused = d.Paused
			devPtr = d
		}
	}
	_ = expectedConnID
	_ = h.store.UpdateDeviceStatus(context.Background(), deviceID, "offline", paused, time.Now().UnixMilli())
	if h.onStatus != nil {
		h.onStatus(deviceID, "offline", paused)
	}
	if hooks := h.getHooks(); hooks.OnOfflineConfirmed != nil && devPtr != nil {
		hooks.OnOfflineConfirmed(devPtr)
	}
}

// deviceSnapshotLocked returns a shallow copy of the connected device's info,
// or nil if offline. Caller must hold h.mu.
func (h *Hub) deviceSnapshotLocked(deviceID string) *store.Device {
	if ac, ok := h.conns[deviceID]; ok && ac.device != nil {
		cp := *ac.device
		return &cp
	}
	return nil
}

func (h *Hub) handleFrame(ctx context.Context, ac *agentConn, f proto.Frame) {
	switch f.Type {
	case proto.FrameTerminalEvent:
		h.terminalEvent(ac, f)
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

		hooks := h.getHooks()
		if hooks.OnAgentRegistered != nil {
			cp := *ac.device
			go hooks.OnAgentRegistered(&cp, reg)
		}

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
		if changed && hb.Paused {
			// Local emergency stop immediately revokes any remote input grant.
			h.RevokeInputControl(context.Background(), ac.device.ID, "local daemon", "local emergency stop activated")
		}
		if changed {
			if hooks := h.getHooks(); hooks.OnPauseChanged != nil {
				cp := *ac.device
				hooks.OnPauseChanged(&cp, hb.Paused)
			}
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

	case proto.FrameInputControl:
		var p proto.InputControlPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return
		}
		h.handleAgentInputControl(ac.device, p)

	case proto.FrameUpdateProgress:
		var p proto.UpdateProgressPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return
		}
		if p.UpdatedAt == 0 {
			p.UpdatedAt = time.Now().UnixMilli()
		}
		cp := *ac.device
		go func(dev store.Device, prog proto.UpdateProgressPayload) {
			_ = h.store.SetDeviceUpdateState(context.Background(), dev.ID, &prog)
			if prog.Phase == proto.UpdatePhaseDone {
				_ = h.store.SetPendingUpdateVersion(context.Background(), dev.ID, "")
			}
			if hooks := h.getHooks(); hooks.OnUpdateProgress != nil {
				hooks.OnUpdateProgress(&dev, prog)
			}
		}(cp, p)
	}
}

// ---------- Remote Input Control Grants ----------

func (h *Hub) handleAgentInputControl(dev *store.Device, p proto.InputControlPayload) {
	h.mu.Lock()
	switch p.State {
	case proto.InputControlActive:
		g := h.inputGrants[dev.ID]
		// A delayed acknowledgement must never recreate a revoked grant.
		// After a server restart the operator needs to request a fresh window.
		if g == nil || g.ExpiresAt <= time.Now().UnixMilli() || p.UserID == "" || g.UserID != p.UserID ||
			(p.ExpiresAt != 0 && g.ExpiresAt != p.ExpiresAt) {
			h.mu.Unlock()
			return
		}
		g.Active = true
		if p.By != "" {
			g.By = p.By
		}
		cp := *g
		h.mu.Unlock()
		if hooks := h.getHooks(); hooks.OnInputControlChange != nil {
			hooks.OnInputControlChange(dev, &cp)
		}
		return
	case proto.InputControlRevoked:
		_, existed := h.inputGrants[dev.ID]
		delete(h.inputGrants, dev.ID)
		h.mu.Unlock()
		if existed {
			if hooks := h.getHooks(); hooks.OnInputControlChange != nil {
				hooks.OnInputControlChange(dev, nil)
			}
		}
		return
	}
	h.mu.Unlock()
}

// GetInputGrant returns a copy of the current unexpired grant for deviceID (or nil).
func (h *Hub) GetInputGrant(deviceID string) *InputGrant {
	h.mu.Lock()
	defer h.mu.Unlock()
	g := h.inputGrants[deviceID]
	if g == nil {
		return nil
	}
	if g.ExpiresAt <= time.Now().UnixMilli() {
		delete(h.inputGrants, deviceID)
		return nil
	}
	cp := *g
	return &cp
}

// HasValidInputGrant reports whether userID currently holds a live grant on deviceID.
func (h *Hub) HasValidInputGrant(deviceID, userID string) bool {
	g := h.GetInputGrant(deviceID)
	return g != nil && g.UserID == userID
}

// BeginScreenVideo binds the invitation to the exact daemon connection and
// confirmed grant. Reconnecting or re-granting to the same user ends the stream.
func (h *Hub) BeginScreenVideo(ctx context.Context, id string, req proto.VideoRequest, grantedAt int64) (func() bool, error) {
	h.mu.RLock()
	ac, grant := h.conns[req.DeviceID], h.inputGrants[req.DeviceID]
	h.mu.RUnlock()
	valid := func() bool {
		h.mu.RLock()
		defer h.mu.RUnlock()
		return ac != nil && ac == h.conns[req.DeviceID] && grant != nil && grant == h.inputGrants[req.DeviceID] &&
			grant.Active && grant.UserID == req.UserID && grant.GrantedAt == grantedAt && grant.ExpiresAt == req.ExpiresAt && grant.ExpiresAt > time.Now().UnixMilli()
	}
	if !req.Valid() || !h.SupportsTool(req.DeviceID, proto.ScreenVideoCapability) || !valid() {
		return nil, ErrInputControlDisabled
	}
	f, err := proto.NewFrame(proto.FrameScreenVideo, id, "", 0, req)
	if err != nil {
		return nil, err
	}
	return valid, h.writeFrame(ctx, ac, f)
}

// GrantInputControl authorizes userID to control deviceID's mouse/keyboard for ttl.
// Only one operator may hold a device's grant at a time unless force is true.
func (h *Hub) GrantInputControl(ctx context.Context, device *store.Device, userID, by string, ttl time.Duration, force bool) (*InputGrant, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if ttl < 30*time.Second {
		ttl = 30 * time.Second
	}
	if ttl > 15*time.Minute {
		ttl = 15 * time.Minute
	}
	h.mu.RLock()
	ac := h.conns[device.ID]
	h.mu.RUnlock()
	if ac == nil {
		return nil, ErrDeviceOffline
	}

	h.mu.Lock()
	h.cancelOfflineTimerLocked(device.ID)
	now := time.Now()
	if existing := h.inputGrants[device.ID]; existing != nil && existing.ExpiresAt > now.UnixMilli() && existing.UserID != userID && !force {
		curBy := existing.By
		h.mu.Unlock()
		return nil, fmt.Errorf("%w (%s)", ErrInputControlConflict, curBy)
	}
	g := &InputGrant{
		DeviceID:  device.ID,
		UserID:    userID,
		By:        by,
		GrantedAt: now.UnixMilli(),
		ExpiresAt: now.Add(ttl).UnixMilli(),
		Active:    false,
	}
	h.inputGrants[device.ID] = g
	cp := *g
	h.mu.Unlock()

	f, err := proto.NewFrame(proto.FrameInputControl, "", "", 0, proto.InputControlPayload{
		State:     proto.InputControlGranted,
		By:        by,
		UserID:    userID,
		ExpiresAt: cp.ExpiresAt,
	})
	if err != nil {
		return nil, err
	}
	if err := h.writeFrame(ctx, ac, f); err != nil {
		h.mu.Lock()
		if h.inputGrants[device.ID] == g {
			delete(h.inputGrants, device.ID)
		}
		h.mu.Unlock()
		return nil, fmt.Errorf("%w: %v", ErrDeviceOffline, err)
	}
	if hooks := h.getHooks(); hooks.OnInputControlChange != nil {
		devCopy := *device
		hooks.OnInputControlChange(&devCopy, &cp)
	}
	// Garbage-collect expired grant in memory later so hub state stays tidy.
	go func(devID, owner string, exp time.Time) {
		d := time.Until(exp)
		if d > 0 {
			t := time.NewTimer(d)
			<-t.C
		}
		h.mu.Lock()
		if cur := h.inputGrants[devID]; cur != nil && cur.UserID == owner && cur.ExpiresAt <= time.Now().UnixMilli() {
			delete(h.inputGrants, devID)
		}
		h.mu.Unlock()
	}(device.ID, userID, now.Add(ttl))
	return &cp, nil
}

// RevokeInputControl clears any grant on deviceID and tells the daemon to stop.
func (h *Hub) RevokeInputControl(ctx context.Context, deviceID, by, reason string) {
	h.mu.Lock()
	_, existed := h.inputGrants[deviceID]
	delete(h.inputGrants, deviceID)
	ac := h.conns[deviceID]
	h.mu.Unlock()

	f, _ := proto.NewFrame(proto.FrameInputControl, "", "", 0, proto.InputControlPayload{
		State:   proto.InputControlRevoked,
		By:      by,
		Message: reason,
	})
	if ac != nil {
		_ = h.writeFrame(ctx, ac, f)
	}
	if hooks := h.getHooks(); hooks.OnInputControlChange != nil {
		dev := h.deviceSnapshotByID(context.Background(), deviceID)
		if dev != nil {
			hooks.OnInputControlChange(dev, nil)
		}
	}
	_ = existed
}

func (h *Hub) deviceSnapshotByID(ctx context.Context, deviceID string) *store.Device {
	h.mu.RLock()
	if ac := h.conns[deviceID]; ac != nil && ac.device != nil {
		cp := *ac.device
		h.mu.RUnlock()
		return &cp
	}
	h.mu.RUnlock()
	d, err := h.store.GetDeviceByID(ctx, deviceID)
	if err != nil {
		return nil
	}
	return d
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
	h.cancelOfflineTimerLocked(deviceID)
	delete(h.inputGrants, deviceID)
	h.mu.Unlock()
	if ac == nil {
		return
	}
	f, _ := proto.NewFrame(proto.FrameRevoke, "", "", 0, proto.RevokePayload{Reason: reason})
	_ = h.writeFrame(ctx, ac, f)
	_ = ac.conn.Close(websocket.StatusPolicyViolation, reason)
}
