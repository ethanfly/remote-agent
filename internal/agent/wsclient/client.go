package wsclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/internal/agent/executor"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

const (
	pingInterval   = 20 * time.Second
	writeTimeout   = 15 * time.Second
	maxBackoff     = 30 * time.Second
	initialBackoff = 1 * time.Second
)

// Hooks lets the Windows tray UI observe connection state and pending approvals.
type Hooks struct {
	OnStatusChange     func(status string, paused bool)
	OnApprovalNotify   func(a proto.ApprovalNotifyPayload)
	OnApprovalResolved func(a proto.ApprovalResolvedPayload)
	OnRevoked          func(reason string)
	// OnRegistered fires after the server accepts the register frame so the
	// daemon can pin the server-provided update public key when it has none.
	OnRegistered func(reg proto.RegisteredPayload)
	// OnUpdateNotify fires when the server pushes a signed release; the daemon
	// should fetch /api/v1/agent/latest and self-update immediately.
	OnUpdateNotify func(u proto.UpdateNotifyPayload)
	// OnInputControlState lets the tray notify local user when remote input starts/stops.
	OnInputControlState func(active bool, by string, expiresAt int64, reason string)
	// OnScreenCapture lets the local desktop surface that someone is viewing
	// this screen (privacy transparency).
	OnScreenCapture func(call proto.ToolCallPayload)
	// ConfirmLocal optionally prompts the local desktop user when an unapproved
	// high-risk tool call arrives directly (defense-in-depth).
	ConfirmLocal func(call proto.ToolCallPayload, risk proto.RiskLevel, reason string) bool
}

type activeCall struct {
	cancel context.CancelFunc
	buf    *RingBuffer
	seq    atomic.Int64
}

type Client struct {
	terminals terminalSessions
	cfg       *config.Config
	token     string
	version   string
	guard     *guard.Guard
	exec      *executor.Executor
	hooks     Hooks
	logger    *slog.Logger
	startAt   time.Time

	paused    atomic.Bool
	revoked   atomic.Bool
	videoBusy atomic.Bool

	mu             sync.Mutex
	conn           *websocket.Conn
	writeMu        sync.Mutex
	active         map[string]*activeCall
	buffers        map[string]*RingBuffer // short-lived buffers for replay after completion
	order          []string
	pendingResults map[string]proto.Frame // completed result/error frames not yet acked by socket; resent on reconnect

	inputMu        sync.Mutex
	inputBy        string
	inputUserID    string
	inputExpiresAt int64
	inputTimer     *time.Timer

	dialMu               sync.Mutex
	lastGoodDirectIP     string
	directCooldownUntil  time.Time
	directShortFailCount int
	directTransport      *http.Transport
	lastConnDirect       atomic.Bool
}

func New(cfg *config.Config, token, version string, g *guard.Guard, ex *executor.Executor, hooks Hooks, logger *slog.Logger) *Client {
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{
		terminals: terminalSessions{localAll: g != nil && g.AllowAll()},
		cfg:       cfg,
		token:     token,
		version:   version,
		guard:     g,
		exec:      ex,
		hooks:     hooks,
		logger:    logger,
		startAt:   time.Now(),
		active:    make(map[string]*activeCall),
		buffers:   make(map[string]*RingBuffer),
	}
}

func (c *Client) SetPaused(paused bool) {
	c.paused.Store(paused)
	if paused {
		c.RevokeInputGrant("paused by local user (emergency stop)")
		c.CancelAll("agent paused by local user (emergency stop)")
	}
	if c.hooks.OnStatusChange != nil {
		c.hooks.OnStatusChange(c.currentStatus(), paused)
	}
	_ = c.sendHeartbeat(context.Background())
}

func (c *Client) IsPaused() bool {
	return c.paused.Load()
}

func (c *Client) currentStatus() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		return "online"
	}
	return "offline"
}

func (c *Client) CancelAll(reason string) {
	c.terminals.stopAll()
	c.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(c.active))
	for _, ac := range c.active {
		cancels = append(cancels, ac.cancel)
	}
	c.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	if reason != "" {
		c.logger.Warn("cancelled all active tool calls", "count", len(cancels), "reason", reason)
	}
}

// SendApprovalDecision sends a local tray approval decision to the server.
func (c *Client) SendApprovalDecision(approvalID, callID string, approved bool, note string) error {
	state := proto.ApprovalDenied
	if approved {
		state = proto.ApprovalApproved
	}
	frame, err := proto.NewFrame(proto.FrameApprovalDecision, "", callID, 0, proto.ApprovalDecisionPayload{
		ApprovalID: approvalID,
		CallID:     callID,
		State:      state,
		Note:       note,
	})
	if err != nil {
		return err
	}
	return c.writeFrame(context.Background(), frame)
}

// Run loops with exponential backoff + jitter until ctx is cancelled or revoked.
func (c *Client) Run(ctx context.Context) error {
	backoff := initialBackoff
	for {
		if c.revoked.Load() {
			return errors.New("device token revoked")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		start := time.Now()
		err := c.connectAndServe(ctx)
		c.noteDirectResult(c.lastConnDirect.Load(), time.Since(start))
		if c.revoked.Load() {
			return errors.New("device token revoked")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(start) > 30*time.Second {
			backoff = initialBackoff
		}
		jitter := time.Duration(rand.Int64N(int64(backoff/2 + 1)))
		sleepFor := backoff + jitter
		c.logger.Warn("disconnected from server, reconnecting", "err", err, "retry_in", sleepFor)
		if c.hooks.OnStatusChange != nil {
			c.hooks.OnStatusChange("offline", c.paused.Load())
		}

		select {
		case <-time.After(sleepFor):
		case <-ctx.Done():
			return ctx.Err()
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (c *Client) connectAndServe(ctx context.Context) error {
	wsURL := config.NormalizeWSURL(c.cfg.ServerURL)
	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+c.token)
	conn, resp, usedDirect, err := c.dialAgentWebSocket(dialCtx, wsURL, headers)
	c.lastConnDirect.Store(usedDirect)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			c.revoked.Store(true)
			if c.hooks.OnRevoked != nil {
				c.hooks.OnRevoked("server rejected device token (401)")
			}
			return errors.New("unauthorized: device token rejected")
		}
		return fmt.Errorf("dial %s: %w", wsURL, err)
	}
	conn.SetReadLimit(4 * 1024 * 1024)

	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.conn == conn {
			c.conn = nil
		}
		c.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "closing")
		c.closeDirectTransport()
	}()

	hostname, _ := os.Hostname()
	capabilities := c.exec.Capabilities()
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		capabilities = append(capabilities, proto.UnattendedInputCapability)
	}
	if c.terminals.localAll && (runtime.GOOS == "windows" || runtime.GOOS == "linux") {
		capabilities = append(capabilities, proto.TerminalCapability)
	}
	regFrame, err := proto.NewFrame(proto.FrameRegister, "", "", 0, proto.RegisterPayload{
		ProtocolVersion: proto.ProtocolVersion,
		AgentVersion:    c.version,
		Hostname:        hostname,
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		Shell:           c.exec.Shell().Name,
		AllowedRoots:    c.guard.Roots(),
		Capabilities:    capabilities,
		Paused:          c.paused.Load(),
	})
	if err != nil {
		return err
	}
	if err := c.writeFrame(ctx, regFrame); err != nil {
		return fmt.Errorf("send register: %w", err)
	}

	c.logger.Info("connected to control plane", "url", wsURL, "shell", c.exec.Shell().Name, "capabilities", c.exec.Capabilities())
	if c.hooks.OnStatusChange != nil {
		c.hooks.OnStatusChange("online", c.paused.Load())
	}

	hbCtx, hbCancel := context.WithCancel(ctx)
	defer c.terminals.stopAll()
	defer hbCancel()
	go c.heartbeatLoop(hbCtx, conn)

	for {
		// Read on the connection lifetime context: liveness is actively verified
		// by heartbeatLoop's 20s Ping (10s timeout closes dead sockets), so an
		// idle desktop with only control traffic never times out every 50s.
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var frame proto.Frame
		if err := json.Unmarshal(data, &frame); err != nil {
			c.logger.Warn("invalid frame json", "err", err)
			continue
		}
		if frame.Type == proto.FrameTerminal {
			c.handleTerminal(hbCtx, frame)
			continue
		}
		if frame.Type == proto.FrameScreenVideo {
			c.handleScreenVideo(hbCtx, frame)
			continue
		}
		c.handleFrame(ctx, frame)
	}
}

func (c *Client) heartbeatLoop(ctx context.Context, conn *websocket.Conn) {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(pCtx)
			cancel()
			if err != nil {
				c.logger.Warn("ping failed", "err", err)
				_ = conn.Close(websocket.StatusGoingAway, "ping timeout")
				return
			}
			_ = c.sendHeartbeat(ctx)
		}
	}
}

func (c *Client) sendHeartbeat(ctx context.Context) error {
	c.mu.Lock()
	activeIDs := make([]string, 0, len(c.active))
	for id := range c.active {
		activeIDs = append(activeIDs, id)
	}
	c.mu.Unlock()
	f, err := proto.NewFrame(proto.FrameHeartbeat, "", "", 0, proto.HeartbeatPayload{
		Paused:      c.paused.Load(),
		ActiveCalls: activeIDs,
		UptimeSec:   int64(time.Since(c.startAt).Seconds()),
	})
	if err != nil {
		return err
	}
	return c.writeFrame(ctx, f)
}

func (c *Client) writeFrame(ctx context.Context, f proto.Frame) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return errors.New("not connected")
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	wCtx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return conn.Write(wCtx, websocket.MessageText, b)
}

func (c *Client) handleFrame(ctx context.Context, f proto.Frame) {
	switch f.Type {
	case proto.FrameRegistered:
		var reg proto.RegisteredPayload
		if err := json.Unmarshal(f.Payload, &reg); err == nil {
			c.applyDevicePolicy(reg.Policy)
			c.terminals.stopAll()
			// Only narrow or adopt server roots if local config had none; never let
			// a compromised server silently expand empty roots to "/" or "C:\".
			if len(c.guard.Roots()) == 0 && len(reg.AllowedRoots) > 0 {
				c.guard.SetRoots(reg.AllowedRoots)
			}
			c.logger.Info("registered device", "device_id", reg.DeviceID, "server", reg.ServerVersion)
			if c.hooks.OnRegistered != nil {
				c.hooks.OnRegistered(reg)
			}
			c.flushPendingResults()
			c.SyncInputStateAfterConnect()
		}

	case proto.FrameInputControl:
		c.handleInputControlFrame(f.Payload)

	case proto.FrameUpdateNotify:
		var u proto.UpdateNotifyPayload
		if err := json.Unmarshal(f.Payload, &u); err != nil {
			return
		}
		c.logger.Info("server pushed agent update", "version", u.Version, "by", u.By)
		if c.hooks.OnUpdateNotify != nil {
			go c.hooks.OnUpdateNotify(u)
		}

	case proto.FramePolicyUpdate:
		var upd proto.PolicyUpdatePayload
		if err := json.Unmarshal(f.Payload, &upd); err != nil {
			return
		}
		c.applyDevicePolicy(upd.Policy)
		// Allow server-initiated policy updates; log roots changes clearly.
		if len(upd.AllowedRoots) > 0 {
			c.guard.SetRoots(upd.AllowedRoots)
			c.logger.Info("updated allowed roots from server", "roots", upd.AllowedRoots)
		}
		c.terminals.stopAll()
		ack, _ := proto.NewFrame(proto.FramePolicyAck, f.ID, "", 0, map[string]bool{"ok": true})
		_ = c.writeFrame(ctx, ack)

	case proto.FrameToolCall:
		var call proto.ToolCallPayload
		if err := json.Unmarshal(f.Payload, &call); err != nil {
			c.logger.Warn("bad tool_call payload", "err", err)
			return
		}
		go c.executeToolCall(ctx, call)

	case proto.FrameToolCancel:
		var cancelReq proto.ToolCancelPayload
		if err := json.Unmarshal(f.Payload, &cancelReq); err != nil {
			return
		}
		c.mu.Lock()
		ac := c.active[cancelReq.CallID]
		c.mu.Unlock()
		if ac != nil {
			c.logger.Info("cancelling tool call", "call_id", cancelReq.CallID, "reason", cancelReq.Reason)
			ac.cancel()
		}

	case proto.FrameReplayReq:
		var req proto.ReplayReqPayload
		if err := json.Unmarshal(f.Payload, &req); err != nil {
			return
		}
		c.replayChunks(ctx, req)

	case proto.FrameApprovalNotify:
		var a proto.ApprovalNotifyPayload
		if err := json.Unmarshal(f.Payload, &a); err == nil && c.hooks.OnApprovalNotify != nil {
			c.hooks.OnApprovalNotify(a)
		}

	case proto.FrameApprovalResolved:
		var a proto.ApprovalResolvedPayload
		if err := json.Unmarshal(f.Payload, &a); err == nil && c.hooks.OnApprovalResolved != nil {
			c.hooks.OnApprovalResolved(a)
		}

	case proto.FrameRevoke:
		var rev proto.RevokePayload
		_ = json.Unmarshal(f.Payload, &rev)
		c.revoked.Store(true)
		c.RevokeInputGrant("device revoked: " + rev.Reason)
		c.CancelAll("device revoked")
		if c.hooks.OnRevoked != nil {
			c.hooks.OnRevoked(rev.Reason)
		}
		c.mu.Lock()
		if c.conn != nil {
			_ = c.conn.Close(websocket.StatusPolicyViolation, "revoked")
		}
		c.mu.Unlock()
	}
}

func (c *Client) replayChunks(ctx context.Context, req proto.ReplayReqPayload) {
	c.mu.Lock()
	var buf *RingBuffer
	if ac, ok := c.active[req.CallID]; ok {
		buf = ac.buf
	} else {
		buf = c.buffers[req.CallID]
	}
	c.mu.Unlock()
	if buf == nil {
		return
	}
	for _, ch := range buf.Since(req.LastSeq) {
		f, _ := proto.NewFrame(proto.FrameToolChunk, "", ch.CallID, ch.Seq, ch)
		_ = c.writeFrame(ctx, f)
	}
}

func (c *Client) executeToolCall(parentCtx context.Context, call proto.ToolCallPayload) {
	start := time.Now()
	sendErr := func(code, msg string, exit *int) {
		f, _ := proto.NewFrame(proto.FrameToolError, "", call.CallID, 0, proto.ToolErrorPayload{
			CallID:     call.CallID,
			Code:       code,
			Message:    msg,
			ExitCode:   exit,
			DurationMS: time.Since(start).Milliseconds(),
		})
		c.sendOrDefer(f, call.CallID)
	}

	if c.paused.Load() {
		sendErr("paused", "local daemon is paused (emergency stop active)", nil)
		return
	}

	// Independent local defense-in-depth verification: verify args_hash matches
	// what the server said and verify risk level locally.
	expectedHash, err := proto.ComputeArgsHash(call.CallID, c.cfg.DeviceID, call.Tool, call.Args)
	if err != nil {
		sendErr("invalid_args", err.Error(), nil)
		return
	}
	if call.ArgsHash != "" && call.ArgsHash != expectedHash {
		sendErr("denied", "args_hash mismatch detected locally", nil)
		return
	}

	if call.Workspace != nil && call.Workspace.Device != c.cfg.DeviceID {
		sendErr("denied", "wrong project device", nil)
		return
	}
	if call.Tool == proto.AgentPreview || call.Tool == proto.AgentInstall || call.Tool == proto.AgentHistory || call.Tool == proto.AgentChat {
		var scope struct{ Device string }
		if json.Unmarshal(call.Args, &scope) != nil || scope.Device != c.cfg.DeviceID {
			sendErr("denied", "wrong device", nil)
			return
		}
	}
	var callCtx context.Context
	var cancel context.CancelFunc
	if call.TimeoutMS > 0 {
		// Bound local execution to timeout + grace even if a non-shell tool stalls.
		callCtx, cancel = context.WithTimeout(parentCtx, time.Duration(call.TimeoutMS)*time.Millisecond+15*time.Second)
	} else {
		callCtx, cancel = context.WithCancel(parentCtx)
	}
	capacity := 512
	if call.Tool == proto.AgentChat {
		capacity = 1
	} // Native chunks are complete snapshots.
	buf := NewRingBuffer(capacity)
	ac := &activeCall{cancel: cancel, buf: buf}

	c.mu.Lock()
	c.active[call.CallID] = ac
	c.buffers[call.CallID] = buf
	c.order = append(c.order, call.CallID)
	if len(c.order) > 32 {
		evict := c.order[0]
		c.order = c.order[1:]
		if _, running := c.active[evict]; !running {
			delete(c.buffers, evict)
		}
	}
	c.mu.Unlock()
	defer func() {
		cancel()
		c.mu.Lock()
		delete(c.active, call.CallID)
		c.mu.Unlock()
	}()

	localRisk, reason := guard.ClassifyRisk(call.Tool, call.Args)
	needsApproval, requireLocal := guard.NeedsApproval(call.Tool, localRisk, c.guard.Policy())
	if call.Tool == proto.ToolInputControl {
		// Defense-in-depth: never execute mouse/keyboard without a valid local
		// time-boxed grant, regardless of approval_token or full_control policy.
		if !c.matchesInputGrant(call.RequesterID, call.InputGrantExpiresAt) {
			sendErr("denied", "remote input.control denied: no active local control grant (start control from screen preview; may be expired or emergency-stopped)", nil)
			return
		}
	} else if call.Tool == proto.AgentInstall || call.Tool == proto.AgentChat && c.guard.Policy().AgentChatNeedsLocalConfirmation() || requireLocal && (localRisk == proto.RiskHigh || localRisk == proto.RiskCritical) {
		if c.hooks.ConfirmLocal == nil || !c.hooks.ConfirmLocal(call, localRisk, reason) {
			sendErr("denied", "local policy requires on-device confirmation for "+string(localRisk)+" operation: "+reason, nil)
			return
		}
	} else if needsApproval && call.ApprovalToken == "" {
		if c.hooks.ConfirmLocal == nil || !c.hooks.ConfirmLocal(call, localRisk, reason) {
			sendErr("denied", "local policy denied unapproved "+string(localRisk)+" operation: "+reason, nil)
			return
		}
	}

	if callCtx.Err() != nil || c.paused.Load() {
		sendErr("cancelled", "cancelled before execution", nil)
		return
	}
	onChunk := func(stream, data string) {
		seq := ac.seq.Add(1)
		payload := proto.ToolChunkPayload{
			CallID: call.CallID,
			Stream: stream,
			Data:   data,
			Seq:    seq,
		}
		buf.Push(payload)
		f, _ := proto.NewFrame(proto.FrameToolChunk, "", call.CallID, seq, payload)
		_ = c.writeFrame(parentCtx, f)
	}

	if call.Tool == proto.ToolScreenCapture && c.hooks.OnScreenCapture != nil {
		c.hooks.OnScreenCapture(call)
	}

	out, exit, truncated, runErr := c.exec.Run(callCtx, call, onChunk)
	if runErr != nil {
		var te *executor.ToolError
		if errors.As(runErr, &te) {
			sendErr(te.Code, te.Message, te.ExitCode)
			return
		}
		sendErr("exec_error", runErr.Error(), exit)
		return
	}

	f, _ := proto.NewFrame(proto.FrameToolResult, "", call.CallID, 0, proto.ToolResultPayload{
		CallID:     call.CallID,
		Output:     out,
		ExitCode:   exit,
		DurationMS: time.Since(start).Milliseconds(),
		Truncated:  truncated,
	})
	c.sendOrDefer(f, call.CallID)
}

// sendOrDefer sends a final result/error frame or queues it for retransmission
// after reconnect when the socket dropped mid-execution.
func (c *Client) sendOrDefer(f proto.Frame, callID string) {
	if err := c.writeFrame(context.Background(), f); err != nil {
		c.mu.Lock()
		if c.pendingResults == nil {
			c.pendingResults = make(map[string]proto.Frame)
		}
		// Bound memory to most recent 32 unfinished calls.
		if len(c.pendingResults) >= 32 {
			for k := range c.pendingResults {
				delete(c.pendingResults, k)
				break
			}
		}
		c.pendingResults[callID] = f
		c.mu.Unlock()
		c.logger.Warn("socket unavailable; queued tool result for reconnect delivery", "call_id", callID)
	}
}

func (c *Client) flushPendingResults() {
	for {
		c.mu.Lock()
		var id string
		var f proto.Frame
		for k, v := range c.pendingResults {
			id, f = k, v
			break
		}
		c.mu.Unlock()
		if id == "" {
			return
		}
		if err := c.writeFrame(context.Background(), f); err != nil {
			return
		}
		c.mu.Lock()
		delete(c.pendingResults, id)
		c.mu.Unlock()
		c.logger.Info("delivered deferred tool result after reconnect", "call_id", id)
	}
}

// ReportUpdateProgress sends an update_progress frame to the server (best effort).
func (c *Client) ReportUpdateProgress(p proto.UpdateProgressPayload) {
	if p.UpdatedAt == 0 {
		p.UpdatedAt = time.Now().UnixMilli()
	}
	f, err := proto.NewFrame(proto.FrameUpdateProgress, "", "", 0, p)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.writeFrame(ctx, f); err != nil {
		c.logger.Debug("could not report update progress", "phase", p.Phase, "err", err)
	}
}
