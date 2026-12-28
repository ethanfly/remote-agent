// Package agent coordinates the shared tool execution pipeline (risk grading,
// phone/local-tray approvals, live SSE streaming, cancellation, and audit logging)
// plus an OpenAI/vLLM-compatible multi-turn LLM tool-calling loop.
package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/mcp"
	"github.com/ethanfly/remote-agent/internal/server/memory"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
	"log/slog"
)

// ResolvedLLM represents the active vLLM / OpenAI-compatible model config for a turn.
type ResolvedLLM struct {
	ReasoningEffort string
	ProfileID       string
	Name            string
	Provider        string
	BaseURL         string
	APIKey          string
	Model           string
	Temperature     float64
	MaxTokens       int
	SystemPrompt    string
	Source          string // "db" | "env"
}

type sessionTurn struct {
	cancel  context.CancelFunc
	running bool
	chain   bool
	stopped bool
	owner   string
}

type Coordinator struct {
	ApprovalNotice func(owner, id string)
	skills         map[string]skillEntry
	recallHealth   map[string]circuit
	health         map[string]circuit
	cfg            *config.Config
	store          *store.Store
	hub            *hub.Hub
	broker         *sse.Broker
	httpC          *http.Client

	// OutputSink lets the API layer take ownership of bulky binary tool outputs
	// (e.g. screen.capture JPEG payloads) and replace what gets persisted in the
	// audit row and broadcast over SSE with a compact summary. Returning an
	// empty summary keeps the original output untouched.
	OutputSink func(user *store.User, device *store.Device, sessionID, tool string, output json.RawMessage) (summary string, err error)

	mu       sync.Mutex
	waiters  map[string]chan approvalResult
	turns    map[string]*sessionTurn
	inboxes  map[string]*sessionInbox
	cancels  map[string]context.CancelFunc
	mcpCache map[string]mcpCacheEntry

	fhMu sync.Mutex
	fh   *freeHandManager
}

type mcpCacheEntry struct {
	tools     []mcp.ToolInfo
	fetchedAt time.Time
}

type approvalResult struct {
	state   proto.ApprovalState
	channel string
	by      string
}

func NewCoordinator(cfg *config.Config, st *store.Store, h *hub.Hub, broker *sse.Broker) *Coordinator {
	return &Coordinator{
		cfg:      cfg,
		store:    st,
		hub:      h,
		broker:   broker,
		httpC:    modelClient(),
		turns:    make(map[string]*sessionTurn),
		inboxes:  make(map[string]*sessionInbox),
		waiters:  make(map[string]chan approvalResult),
		cancels:  make(map[string]context.CancelFunc),
		mcpCache: make(map[string]mcpCacheEntry),
	}
}

func (c *Coordinator) InvalidateMCPCache(serverID string) {
	c.mu.Lock()
	if serverID == "" {
		c.mcpCache = make(map[string]mcpCacheEntry)
	} else {
		for key := range c.mcpCache {
			if strings.HasPrefix(key, serverID+"/") {
				delete(c.mcpCache, key)
			}
		}
	}
	c.mu.Unlock()
}

// ResolveModel selects the requested DB profile, or the default DB profile, or .env fallback.
func (c *Coordinator) ResolveModel(ctx context.Context, modelID string) (*ResolvedLLM, error) {
	if strings.TrimSpace(modelID) != "" {
		mp, err := c.store.GetModelProfile(ctx, strings.TrimSpace(modelID))
		if err != nil {
			return nil, err
		}
		return c.profileToResolved(mp), nil
	}
	if mp, err := c.store.GetDefaultModelProfile(ctx); err == nil && mp != nil {
		return c.profileToResolved(mp), nil
	}
	if c.cfg.LLMConfigured() {
		return &ResolvedLLM{
			Name:            c.cfg.OpenAIModel,
			Provider:        "openai",
			BaseURL:         strings.TrimRight(c.cfg.OpenAIBaseURL, "/"),
			APIKey:          c.cfg.OpenAIAPIKey,
			Model:           c.cfg.OpenAIModel,
			ReasoningEffort: AutoEffort(c.cfg.OpenAIModel, ""),
			Source:          "env",
		}, nil
	}
	return nil, nil
}

func (c *Coordinator) profileToResolved(mp *store.ModelProfile) *ResolvedLLM {
	key, _ := auth.DecryptSecret(c.cfg.SecretKey, mp.APIKeyEnc)
	return &ResolvedLLM{
		ProfileID:       mp.ID,
		Name:            mp.Name,
		Provider:        mp.Provider,
		BaseURL:         strings.TrimRight(strings.TrimSpace(mp.BaseURL), "/"),
		APIKey:          key,
		Model:           mp.Model,
		ReasoningEffort: EffectiveEffort(mp.Model, mp.ReasoningEffort, mp.ReasoningHint),
		Temperature:     mp.Temperature,
		MaxTokens:       mp.MaxTokens,
		SystemPrompt:    mp.SystemPrompt,
		Source:          "db",
	}
}

func (c *Coordinator) CancelCall(callID string) bool {
	c.mu.Lock()
	fn := c.cancels[callID]
	c.mu.Unlock()
	if fn != nil {
		fn()
		return true
	}
	return false
}

// ResolveApproval atomically records a decision (from phone/web or local Windows
// tray) and wakes any waiting tool call goroutine.
func (c *Coordinator) ResolveApproval(ctx context.Context, approvalID string, decision proto.ApprovalState, decidedBy, channel string) (*store.Approval, error) {
	if decision != proto.ApprovalApproved && decision != proto.ApprovalDenied {
		return nil, errors.New("decision must be approved or denied")
	}
	a, err := c.store.GetApproval(ctx, approvalID)
	if err != nil {
		return nil, err
	}
	if a.RequireLocal && decision == proto.ApprovalApproved && channel != "local_tray" {
		return nil, errors.New("this device requires local confirmation on the Windows tray for high-risk actions")
	}
	ok, err := c.store.DecideApproval(ctx, approvalID, decision, decidedBy, channel, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, store.ErrConflict
	}
	updated, err := c.store.GetApproval(ctx, approvalID)
	if err != nil {
		return nil, err
	}

	_ = c.hub.ResolveApproval(ctx, a.DeviceID, proto.ApprovalResolvedPayload{
		ApprovalID: approvalID,
		CallID:     a.CallID,
		State:      decision,
		Channel:    channel,
	})
	c.broker.PublishSession(a.SessionID, "approval_resolved", updated)
	c.broker.BroadcastUsers("approval_resolved", map[string]string{"id": updated.ID})

	c.mu.Lock()
	ch := c.waiters[approvalID]
	c.mu.Unlock()
	if ch != nil {
		select {
		case ch <- approvalResult{state: decision, channel: channel, by: decidedBy}:
		default:
		}
	}
	return updated, nil
}

// ExecuteTool runs a single tool call through policy grading, optional approval,
// WSS dispatch, live chunk streaming, and audit persistence.
func (c *Coordinator) ExecuteTool(parentCtx context.Context, user *store.User, device *store.Device, sessionID, tool string, args json.RawMessage) (*store.ToolCallRecord, error) {
	return c.ExecuteToolWithID(parentCtx, user, device, sessionID, tool, args, "")
}

// ExecuteToolWithID is ExecuteTool with an optional caller-supplied callID (so
// UI callers such as the file manager can render a Cancel button before the
// synchronous run request returns).
func (c *Coordinator) ExecuteToolWithID(parentCtx context.Context, user *store.User, device *store.Device, sessionID, tool string, args json.RawMessage, callID string) (*store.ToolCallRecord, error) {
	if !proto.IsValidTool(tool) {
		return nil, fmt.Errorf("unsupported tool: %s", tool)
	}
	return c.executeValidated(parentCtx, user, device, sessionID, tool, args, callID)
}

type taskScope struct{}

func WithTask(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, taskScope{}, id)
}

type nativeStream struct{}

func (c *Coordinator) InstallAgent(ctx context.Context, u *store.User, d *store.Device, args json.RawMessage, apply bool, emit func(string)) (*store.ToolCallRecord, error) {
	tool := proto.AgentPreview
	if apply {
		tool = proto.AgentInstall
	}
	return c.executeValidated(context.WithValue(ctx, nativeStream{}, emit), u, d, "", tool, args, "")
}
func agentTool(tool string) bool {
	return tool == proto.AgentPreview || tool == proto.AgentInstall || tool == proto.AgentProbe || tool == proto.AgentHistory || tool == proto.AgentChat
}
func (c *Coordinator) AgentChat(ctx context.Context, u *store.User, d *store.Device, args json.RawMessage, id string, emit func(string)) (*store.ToolCallRecord, error) {
	return c.executeValidated(context.WithValue(ctx, nativeStream{}, emit), u, d, "", proto.AgentChat, args, id)
}
func (c *Coordinator) AgentHistory(ctx context.Context, user *store.User, device *store.Device, args json.RawMessage) (*store.ToolCallRecord, error) {
	return c.executeValidated(ctx, user, device, "", proto.AgentHistory, args, "")
}

func (c *Coordinator) ProbeAgents(ctx context.Context, user *store.User, device *store.Device) (*store.ToolCallRecord, error) {
	return c.executeValidated(ctx, user, device, "", proto.AgentProbe, json.RawMessage("{}"), "")
}

func (c *Coordinator) executeValidated(parentCtx context.Context, user *store.User, device *store.Device, sessionID, tool string, args json.RawMessage, callID string) (*store.ToolCallRecord, error) {
	// Refresh device policy from store so live changes (e.g. full_control) apply mid-turn.
	if latest, err := c.store.GetDeviceByID(parentCtx, device.ID); err == nil && latest != nil {
		device = latest
	} else if agentTool(tool) {
		return nil, errors.New("cannot verify device")
	} else if parentCtx.Value(wechatApproval{}) != nil {
		return nil, errors.New("无法核验微信设备权限")
	}
	if user == nil {
		return nil, errors.New("user is required")
	}
	wechat := parentCtx.Value(wechatApproval{}) != nil
	if wechat && (device.OwnerID != user.ID || device.RevokedAt != 0 || device.Status == "revoked" || device.Paused) {
		return nil, errors.New("微信设备授权已失效")
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if callID == "" {
		callID = auth.NewID("call")
	}
	var scope *proto.ProjectScope
	workbench := tool == proto.ToolProjectRead || tool == proto.ToolProjectChange
	if sessionID != "" {
		cs, err := c.store.GetChatSession(parentCtx, sessionID)
		if err != nil {
			return nil, err
		}
		if cs.Project != nil && (cs.UserID != user.ID || cs.DeviceID != device.ID) {
			return nil, errors.New("项目会话不匹配")
		}
		if p := cs.Project; p != nil {
			task, _ := parentCtx.Value(taskScope{}).(string)
			scope = &proto.ProjectScope{User: user.ID, Device: device.ID, Project: p.ID, Root: p.Root, Session: sessionID, Task: task}
		}
		args, err = cs.Project.ToolArgs(device, tool, args)
		if err != nil {
			return nil, err
		}
	}
	if workbench && scope == nil {
		return nil, errors.New("project required")
	}
	argsHash, err := proto.ComputeArgsHash(callID, device.ID, tool, args)
	if err != nil {
		return nil, err
	}

	risk, reason := guard.ClassifyRisk(tool, args)
	if wechat {
		reason = "个人微信 · " + reason
	}
	needsApproval, requireLocal := guard.NeedsApproval(tool, risk, device.Policy)

	// Hard policy gates (cannot be bypassed by FullControl or approval tokens).
	policyDeny := ""
	var inputGrantExpiresAt int64
	switch tool {
	case proto.AgentProbe, proto.AgentHistory, proto.AgentChat, proto.AgentPreview, proto.AgentInstall:
		if device.OwnerID != user.ID || device.Policy.AgentCenterOwner != user.ID || device.RevokedAt != 0 || device.Paused {
			policyDeny = "agent center disabled"
		}
	case proto.ToolScreenCapture:
		if device.Policy.BlockScreenCapture {
			policyDeny = "screen capture is blocked by device policy (block_screen_capture)"
		} else if device.Policy.ScreenCaptureOwnerOnly && user.ID != device.OwnerID && user.Role != "admin" {
			policyDeny = "screen capture is restricted to the device owner only (screen_capture_owner_only)"
		}
	case proto.ToolInputControl:
		if !device.Policy.AllowRemoteInput {
			policyDeny = "remote mouse/keyboard control is disabled by device policy (allow_remote_input)"
		} else if grant := c.hub.GetInputGrant(device.ID); grant == nil || !grant.Active || grant.UserID != user.ID {
			policyDeny = "no active remote input control grant for this operator; start control from screen preview first"
		} else {
			// Holding a valid time-boxed grant replaces per-event approval; local
			// daemon still independently verifies its own grant and policy.
			inputGrantExpiresAt = grant.ExpiresAt
			needsApproval = false
			requireLocal = false
		}
	}

	// Hard execution deadline so a wedged connection or agent can never hang a
	// caller forever on context.Background(). Approval wait has its own TTL below.
	maxSec := device.Policy.Normalize().MaxCommandTimeoutSec
	hardTimeout := time.Duration(maxSec)*time.Second + 45*time.Second
	switch tool {
	case proto.ToolScreenCapture:
		hardTimeout = 60 * time.Second
	case proto.ToolInputControl:
		hardTimeout = 30 * time.Second
	}
	if needsApproval {
		approvalBudget := time.Duration(device.Policy.Normalize().ApprovalTTLSec)*time.Second + hardTimeout + 15*time.Second
		if approvalBudget > hardTimeout {
			hardTimeout = approvalBudget
		}
	}

	callCtx, cancel := context.WithTimeout(parentCtx, hardTimeout)
	c.mu.Lock()
	c.cancels[callID] = cancel
	c.mu.Unlock()
	defer func() {
		cancel()
		c.mu.Lock()
		delete(c.cancels, callID)
		c.mu.Unlock()
	}()

	initialStatus := proto.CallStatusQueued
	if needsApproval {
		initialStatus = proto.CallStatusPendingApproval
	}
	auditArgs := compactAuditArgs(tool, args)
	if workbench {
		var meta struct{ Path, Action, ID string }
		_ = json.Unmarshal(args, &meta)
		auditArgs, _ = json.Marshal(meta)
	}
	if tool == proto.AgentChat {
		auditArgs = json.RawMessage("{}")
	}
	rec := &store.ToolCallRecord{
		ID:         callID,
		SessionID:  sessionID,
		DeviceID:   device.ID,
		DeviceName: device.Name,
		UserID:     user.ID,
		Username:   user.Username,
		Tool:       tool,
		Args:       auditArgs,
		ArgsHash:   argsHash,
		RiskLevel:  risk,
		Status:     initialStatus,
		CreatedAt:  time.Now().UnixMilli(),
	}
	if err := c.store.CreateToolCall(context.Background(), rec); err != nil {
		return nil, err
	}
	c.broker.PublishSession(sessionID, "tool_created", rec)
	if policyDeny != "" {
		now := time.Now().UnixMilli()
		rec.Status = proto.CallStatusDenied
		rec.ErrorText = policyDeny
		rec.StartedAt = now
		rec.FinishedAt = now
		_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusDenied, "", policyDeny, nil, now, now)
		c.broker.PublishSession(sessionID, "tool_done", rec)
		return rec, nil
	}

	var approvalID, approvalToken string
	if needsApproval {
		ttl := time.Duration(device.Policy.Normalize().ApprovalTTLSec) * time.Second
		expiresAt := time.Now().Add(ttl)
		approvalID = auth.NewID("apr")
		ap := &store.Approval{
			ID:            approvalID,
			CallID:        callID,
			SessionID:     sessionID,
			DeviceID:      device.ID,
			DeviceName:    device.Name,
			RequestedBy:   user.ID,
			RequesterName: user.Username,
			Tool:          tool,
			Args:          auditArgs,
			ArgsHash:      argsHash,
			RiskLevel:     risk,
			Reason:        reason,
			RequireLocal:  requireLocal,
			State:         proto.ApprovalPending,
			ExpiresAt:     expiresAt.UnixMilli(),
			CreatedAt:     time.Now().UnixMilli(),
		}
		if err := c.store.CreateApproval(context.Background(), ap); err != nil {
			return nil, err
		}
		_ = c.store.SetToolCallApproval(context.Background(), callID, approvalID)
		rec.ApprovalID = approvalID

		waitCh := make(chan approvalResult, 1)
		c.mu.Lock()
		c.waiters[approvalID] = waitCh
		c.mu.Unlock()
		defer func() {
			c.mu.Lock()
			delete(c.waiters, approvalID)
			c.mu.Unlock()
		}()

		c.broker.PublishSession(sessionID, "approval_created", ap)
		if c.ApprovalNotice != nil {
			c.ApprovalNotice(user.ID, approvalID)
		}
		c.broker.BroadcastUsers("approval_created", map[string]string{"id": ap.ID})
		_ = c.hub.NotifyApproval(context.Background(), device.ID, proto.ApprovalNotifyPayload{
			ApprovalID:   ap.ID,
			CallID:       callID,
			DeviceID:     device.ID,
			DeviceName:   device.Name,
			RequestedBy:  user.Username,
			Tool:         tool,
			Args:         auditArgs,
			ArgsHash:     argsHash,
			RiskLevel:    risk,
			Reason:       reason,
			RequireLocal: requireLocal,
			ExpiresAt:    ap.ExpiresAt,
		})

		timer := time.NewTimer(ttl)
		defer timer.Stop()
		select {
		case res := <-waitCh:
			if res.state != proto.ApprovalApproved {
				now := time.Now().UnixMilli()
				_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusDenied, "", "denied by "+res.channel, nil, 0, now)
				rec.Status = proto.CallStatusDenied
				rec.ErrorText = "denied by " + res.channel
				rec.FinishedAt = now
				c.broker.PublishSession(sessionID, "tool_done", rec)
				return rec, nil
			}
			approvalToken = auth.SignApprovalToken(c.cfg.SecretKey, callID, device.ID, argsHash, time.Now().Add(2*time.Minute).Unix())
		case <-timer.C:
			_, _ = c.store.ExpirePendingApprovals(context.Background(), time.Now().UnixMilli())
			now := time.Now().UnixMilli()
			_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusDenied, "", "approval expired", nil, 0, now)
			rec.Status = proto.CallStatusDenied
			rec.ErrorText = "approval expired"
			rec.FinishedAt = now
			c.broker.PublishSession(sessionID, "tool_done", rec)
			return rec, nil
		case <-callCtx.Done():
			_, _ = c.ResolveApproval(context.Background(), ap.ID, proto.ApprovalDenied, "system", "cancelled")
			now := time.Now().UnixMilli()
			_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusCancelled, "", "cancelled while awaiting approval", nil, 0, now)
			rec.Status = proto.CallStatusCancelled
			rec.ErrorText = "cancelled while awaiting approval"
			rec.FinishedAt = now
			c.broker.PublishSession(sessionID, "tool_done", rec)
			return rec, nil
		}
	}

	if wechat {
		// The owner can pause a device, revoke a project or change policy while an approval is pending.
		latest, err := c.store.GetDeviceByID(callCtx, device.ID)
		valid := err == nil && latest != nil && latest.OwnerID == user.ID && latest.RevokedAt == 0 && latest.Status != "revoked" && !latest.Paused && latest.Policy == device.Policy
		check, _ := parentCtx.Value(wechatApproval{}).(func(context.Context) bool)
		valid = valid && check != nil && check(callCtx)
		if !valid {
			rec.Status, rec.ErrorText, rec.FinishedAt = proto.CallStatusDenied, "微信设备或项目授权已变更，请重新发起", time.Now().UnixMilli()
			_ = c.store.UpdateToolCallStatus(context.Background(), callID, rec.Status, "", rec.ErrorText, nil, 0, rec.FinishedAt)
			c.broker.PublishSession(sessionID, "tool_done", rec)
			return rec, nil
		}
	}
	startedAt := time.Now().UnixMilli()
	rec.Status = proto.CallStatusRunning
	rec.StartedAt = startedAt
	_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusRunning, "", "", nil, startedAt, 0)
	c.broker.PublishSession(sessionID, "tool_start", rec)

	var chunkMu sync.Mutex
	var liveOut strings.Builder
	onChunk := func(ch proto.ToolChunkPayload) {
		if tool == proto.AgentChat || tool == proto.AgentInstall || tool == proto.AgentPreview {
			if emit, ok := parentCtx.Value(nativeStream{}).(func(string)); ok {
				emit(ch.Data)
			}
			return
		}
		if agentTool(tool) {
			return
		}
		chunkMu.Lock()
		if liveOut.Len() < 512*1024 {
			liveOut.WriteString(ch.Data)
		}
		chunkMu.Unlock()
		c.broker.PublishSession(sessionID, "tool_chunk", ch)
	}

	timeoutMS := device.Policy.Normalize().MaxCommandTimeoutSec * 1000
	if tool == proto.ToolScreenCapture && timeoutMS > 55000 {
		timeoutMS = 55000
	}
	if tool == proto.ToolInputControl && timeoutMS > 25000 {
		timeoutMS = 25000
	}
	var requesterID string
	if agentTool(tool) || tool == proto.ToolInputControl {
		requesterID = user.ID
	}
	outcome, err := c.hub.CallTool(callCtx, device.ID, proto.ToolCallPayload{
		InputGrantExpiresAt: inputGrantExpiresAt,
		Workspace:           scope, RequesterID: requesterID,
		CallID:        callID,
		Tool:          tool,
		Args:          args,
		ArgsHash:      argsHash,
		TimeoutMS:     timeoutMS,
		RiskLevel:     risk,
		ApprovalID:    approvalID,
		ApprovalToken: approvalToken,
		RequestedBy:   user.Username,
	}, onChunk)

	finishedAt := time.Now().UnixMilli()
	if err != nil {
		rec.Status = proto.CallStatusFailed
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			rec.Status = proto.CallStatusTimeout
		} else if errors.Is(callCtx.Err(), context.Canceled) {
			rec.Status = proto.CallStatusCancelled
		}
		rec.ErrorText = err.Error()
		rec.FinishedAt = finishedAt
		_ = c.store.UpdateToolCallStatus(context.Background(), callID, rec.Status, liveOut.String(), rec.ErrorText, nil, startedAt, finishedAt)
		c.broker.PublishSession(sessionID, "tool_done", rec)
		return rec, err
	}

	if outcome.Error != nil {
		status := proto.CallStatusFailed
		switch outcome.Error.Code {
		case "cancelled":
			status = proto.CallStatusCancelled
		case "timeout":
			status = proto.CallStatusTimeout
		case "denied", "path_denied", "paused", "screen_locked":
			status = proto.CallStatusDenied
		}
		rec.Status = status
		rec.OutputText = liveOut.String()
		rec.ExitCode = outcome.Error.ExitCode
		rec.ErrorText = outcome.Error.Message
		if agentTool(tool) {
			rec.ErrorText = "agent probe failed"
		}
		rec.FinishedAt = finishedAt
		_ = c.store.UpdateToolCallStatus(context.Background(), callID, status, rec.OutputText, rec.ErrorText, rec.ExitCode, startedAt, finishedAt)
		c.broker.PublishSession(sessionID, "tool_done", rec)
		return rec, nil
	}

	rec.RawOutput = outcome.Result.Output
	outputStr := string(outcome.Result.Output)
	if workbench {
		outputStr = "project files checked"
	} else if agentTool(tool) {
		outputStr = "agent inventory checked"
		if tool == proto.AgentInstall || tool == proto.AgentPreview {
			outputStr = "agent package checked"
		}
		if tool == proto.AgentChat {
			outputStr = "native chat completed"
		}
		if tool == proto.AgentHistory {
			outputStr = "agent history checked"
		}
	} else if c.OutputSink != nil {
		if summary, sinkErr := c.OutputSink(user, device, sessionID, tool, outcome.Result.Output); sinkErr == nil && summary != "" {
			outputStr = summary
		} else if sinkErr != nil {
			c.broker.PublishSession(sessionID, "notice", map[string]string{"level": "warn", "text": "output sink failed: " + sinkErr.Error()})
		}
	}
	rec.Status = proto.CallStatusSucceeded
	if tool == proto.AgentInstall || tool == proto.AgentPreview {
		var result struct{ Status string }
		_ = json.Unmarshal(rec.RawOutput, &result)
		switch result.Status {
		case "ready", "installed", "unconfigured", "integrity", "busy", "denied", "changed", "storage", "occupied", "dependency", "home":
			outputStr = "agent package: " + result.Status
		default:
			outputStr = "invalid package response"
		}
		if tool == proto.AgentInstall && result.Status != "installed" {
			rec.Status = proto.CallStatusFailed
		}
	}
	rec.OutputText = outputStr
	rec.ExitCode = outcome.Result.ExitCode
	rec.FinishedAt = finishedAt

	// Unchanged screen frames: drop the audit row so periodic auto-refresh does
	// not flood the audit log with identical "screen unchanged" entries.
	if tool == proto.ToolScreenCapture && isUnchangedScreenOutput(outcome.Result.Output) {
		_ = c.store.DeleteToolCall(context.Background(), callID)
		c.broker.PublishSession(sessionID, "tool_done", rec)
		return rec, nil
	}

	_ = c.store.UpdateToolCallStatus(context.Background(), callID, rec.Status, outputStr, "", rec.ExitCode, startedAt, finishedAt)
	c.broker.PublishSession(sessionID, "tool_done", rec)
	return rec, nil
}

// compactAuditArgs strips bulky base64 file bodies from audit DB rows, approval
// records, and SSE events while preserving hashes computed over the real args.
func compactAuditArgs(tool string, args json.RawMessage) json.RawMessage {
	if tool == proto.ToolInputControl {
		var a proto.InputControlArgs
		if json.Unmarshal(args, &a) != nil {
			return json.RawMessage("{}")
		}
		if a.Text != "" {
			a.Text = "[redacted]"
		}
		b, _ := json.Marshal(a)
		return b
	}
	if tool != proto.ToolFSWriteBase64 {
		return args
	}
	var m map[string]any
	if err := json.Unmarshal(args, &m); err != nil {
		return args
	}
	if b64, ok := m["content_base64"].(string); ok && len(b64) > 0 {
		m["content_base64"] = fmt.Sprintf("<omitted base64 payload: %d chars>", len(b64))
	}
	b, err := json.Marshal(m)
	if err != nil {
		return args
	}
	return b
}

func isUnchangedScreenOutput(raw json.RawMessage) bool {
	var probe struct {
		Unchanged bool `json:"unchanged"`
	}
	return json.Unmarshal(raw, &probe) == nil && probe.Unchanged
}

// ---------- OpenAI / vLLM-compatible Agent Loop ----------

type chatMsg struct {
	Role       string     `json:"role"`
	Content    any        `json:"content,omitempty"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

func (m *chatMsg) UnmarshalJSON(data []byte) error {
	var raw struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		ToolCalls  []toolCall      `json:"tool_calls"`
		ToolCallID string          `json:"tool_call_id"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	m.Role = raw.Role
	m.ToolCalls = raw.ToolCalls
	m.ToolCallID = raw.ToolCallID
	if len(raw.Content) == 0 || string(raw.Content) == "null" {
		m.Content = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(raw.Content, &s); err == nil {
		m.Content = s
		return nil
	}
	// Multimodal array response: concatenate text parts.
	var parts []map[string]any
	if err := json.Unmarshal(raw.Content, &parts); err == nil {
		var texts []string
		for _, p := range parts {
			if t, ok := p["text"].(string); ok {
				texts = append(texts, t)
			}
		}
		m.Content = strings.Join(texts, "\n")
		return nil
	}
	m.Content = string(raw.Content)
	return nil
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatCompletionReq struct {
	ReasoningOptions
	MaxCompletionTokens int              `json:"max_completion_tokens,omitempty"`
	StreamOptions       map[string]bool  `json:"stream_options,omitempty"`
	Stream              bool             `json:"stream,omitempty"`
	Model               string           `json:"model"`
	Messages            []chatMsg        `json:"messages"`
	Tools               []map[string]any `json:"tools,omitempty"`
	Temperature         *float64         `json:"temperature,omitempty"`
	MaxTokens           int              `json:"max_tokens,omitempty"`
}

type chatCompletionResp struct {
	Usage   *modelUsage
	Choices []struct {
		Message      chatMsg `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Detail any `json:"detail,omitempty"`
}

func openAIToolsSchema() []map[string]any {
	fn := func(name, desc string, props map[string]any, req []string) map[string]any {
		return map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        name,
				"description": desc,
				"parameters": map[string]any{
					"type":       "object",
					"properties": props,
					"required":   req,
				},
			},
		}
	}
	return []map[string]any{
		fn("fs_read", "Read a text file inside the device workspace with 1-based line paging.", map[string]any{
			"path":   map[string]any{"type": "string"},
			"offset": map[string]any{"type": "integer"},
			"limit":  map[string]any{"type": "integer"},
		}, []string{"path"}),
		fn("fs_write", "Create or overwrite a text file inside the device workspace.", map[string]any{
			"path":    map[string]any{"type": "string"},
			"content": map[string]any{"type": "string"},
		}, []string{"path", "content"}),
		fn("fs_edit", "Replace exact text inside a file while preserving line endings.", map[string]any{
			"path":        map[string]any{"type": "string"},
			"old_string":  map[string]any{"type": "string"},
			"new_string":  map[string]any{"type": "string"},
			"replace_all": map[string]any{"type": "boolean"},
		}, []string{"path", "old_string", "new_string"}),
		fn("fs_write_base64", "Write binary or text file bytes (base64 encoded) to a file inside the device workspace.", map[string]any{
			"path":           map[string]any{"type": "string"},
			"content_base64": map[string]any{"type": "string"},
			"overwrite":      map[string]any{"type": "boolean"},
		}, []string{"path", "content_base64"}),
		fn("fs_list", "List files and directories inside the device workspace.", map[string]any{
			"path":      map[string]any{"type": "string"},
			"max_depth": map[string]any{"type": "integer"},
		}, []string{"path"}),
		fn("search_glob", "Find files matching a glob pattern (supports **).", map[string]any{
			"pattern": map[string]any{"type": "string"},
			"path":    map[string]any{"type": "string"},
			"limit":   map[string]any{"type": "integer"},
		}, []string{"pattern"}),
		fn("search_grep", "Search file contents with regex or literal text.", map[string]any{
			"pattern":        map[string]any{"type": "string"},
			"path":           map[string]any{"type": "string"},
			"glob":           map[string]any{"type": "string"},
			"literal":        map[string]any{"type": "boolean"},
			"case_sensitive": map[string]any{"type": "boolean"},
			"limit":          map[string]any{"type": "integer"},
		}, []string{"pattern"}),
		fn("shell_exec", "Run a shell command (PowerShell on Windows) in the device workspace.", map[string]any{
			"command":    map[string]any{"type": "string"},
			"cwd":        map[string]any{"type": "string"},
			"timeout_ms": map[string]any{"type": "integer"},
		}, []string{"command"}),
	}
}

var builtinToolMap = map[string]string{
	"fs_read":         proto.ToolFSRead,
	"fs_write":        proto.ToolFSWrite,
	"fs_write_base64": proto.ToolFSWriteBase64,
	"fs_edit":         proto.ToolFSEdit,
	"fs_list":         proto.ToolFSList,
	"search_glob":     proto.ToolSearchGlob,
	"search_grep":     proto.ToolSearchGrep,
	"shell_exec":      proto.ToolShellExec,
}

var nonToolCharRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func sanitizeToolSegment(s string) string {
	s = nonToolCharRe.ReplaceAllString(strings.TrimSpace(s), "_")
	s = strings.Trim(s, "_-")
	if s == "" {
		return "tool"
	}
	return s
}

func makeMCPToolLLMName(serverName, toolName string, used map[string]bool) string {
	base := "mcp__" + sanitizeToolSegment(serverName) + "__" + sanitizeToolSegment(toolName)
	if len(base) <= 64 && !used[base] {
		used[base] = true
		return base
	}
	h := sha256.Sum256([]byte(serverName + "\x00" + toolName))
	suffix := "_" + hex.EncodeToString(h[:3])
	maxBase := 64 - len(suffix)
	if len(base) > maxBase {
		base = base[:maxBase]
	}
	candidate := base + suffix
	for i := 2; used[candidate]; i++ {
		extra := fmt.Sprintf("_%d", i)
		trim := 64 - len(extra)
		if len(base)+len(suffix) > trim {
			candidate = base[:trim-len(suffix)] + suffix + extra
		} else {
			candidate = base + suffix + extra
		}
	}
	used[candidate] = true
	return candidate
}

type mcpToolTarget struct {
	cfg        mcp.ServerConfig
	serverID   string
	serverName string
	toolName   string
}

const mcpCacheTTL = 5 * time.Minute

func (c *Coordinator) buildMCPConfig(srv *store.MCPServer) mcp.ServerConfig {
	cfg := mcp.ServerConfig{
		ID:        srv.ID,
		Name:      srv.Name,
		Transport: srv.Transport,
		URL:       srv.URL,
		Command:   srv.Command,
		Args:      srv.Args,
		Headers:   map[string]string{},
		Env:       map[string]string{},
	}
	if srv.HeadersEnc != "" {
		if plain, err := auth.DecryptSecret(c.cfg.SecretKey, srv.HeadersEnc); err == nil && plain != "" {
			_ = json.Unmarshal([]byte(plain), &cfg.Headers)
		}
	}
	if srv.EnvEnc != "" {
		if plain, err := auth.DecryptSecret(c.cfg.SecretKey, srv.EnvEnc); err == nil && plain != "" {
			_ = json.Unmarshal([]byte(plain), &cfg.Env)
		}
	}
	return cfg
}

func (c *Coordinator) discoverMCPTools(ctx context.Context, scope string, status *string) ([]map[string]any, map[string]mcpToolTarget) {
	servers, err := c.store.ListEnabledMCPServers(ctx)
	if err != nil {
		*status = "MCP 读取失败"
	}
	if err != nil || len(servers) == 0 {
		return nil, nil
	}
	var schemas []map[string]any
	dispatch := make(map[string]mcpToolTarget)
	used := make(map[string]bool)
	for k := range builtinToolMap {
		used[k] = true
	}

	for i := range servers {
		srv := &servers[i]
		cfg := c.buildMCPConfig(srv)
		key := srv.ID + "/" + scope + "/" + fingerprint(cfg)

		c.mu.Lock()
		entry, ok := c.mcpCache[key]
		c.mu.Unlock()

		var tools []mcp.ToolInfo
		if ok && time.Since(entry.fetchedAt) < mcpCacheTTL {
			tools = entry.tools
			*status += " · " + srv.Name + " 缓存"
		} else {
			tCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			discovered, dErr := mcp.ListTools(tCtx, cfg)
			cancel()
			now := time.Now().UnixMilli()
			if dErr != nil {
				slog.Warn("mcp discover failed", "server", srv.Name, "err", dErr)
				_ = c.store.UpdateMCPServerStatus(context.Background(), srv.ID, srv.ToolCount, "error", truncateStr(dErr.Error(), 300), now)
				*status += " · " + srv.Name + " 不可用"
				continue
			} else {
				*status += " · " + srv.Name + " 已刷新"
				tools = discovered
				c.mu.Lock()
				if len(c.mcpCache) >= 512 {
					clear(c.mcpCache)
				}
				c.mcpCache[key] = mcpCacheEntry{tools: discovered, fetchedAt: time.Now()}
				c.mu.Unlock()
				_ = c.store.UpdateMCPServerStatus(context.Background(), srv.ID, len(discovered), "ok", "", now)
			}
		}

		for _, t := range tools {
			llmName := makeMCPToolLLMName(srv.Name, t.Name, used)
			schema := t.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			} else if _, hasType := schema["type"]; !hasType {
				copied := make(map[string]any, len(schema)+1)
				for k, v := range schema {
					copied[k] = v
				}
				copied["type"] = "object"
				schema = copied
			}
			desc := strings.TrimSpace(t.Description)
			if desc == "" {
				desc = fmt.Sprintf("MCP tool %s on server %s", t.Name, srv.Name)
			} else {
				desc = fmt.Sprintf("[MCP: %s] %s", srv.Name, desc)
			}
			schemas = append(schemas, map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        llmName,
					"description": desc,
					"parameters":  schema,
				},
			})
			dispatch[llmName] = mcpToolTarget{
				cfg:        cfg,
				serverID:   srv.ID,
				serverName: srv.Name,
				toolName:   t.Name,
			}
		}
	}
	return schemas, dispatch
}

func (c *Coordinator) executeMCPTool(ctx context.Context, user *store.User, device *store.Device, sessionID string, target mcpToolTarget, args json.RawMessage) (*store.ToolCallRecord, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	callID := auth.NewID("call")
	toolLabel := fmt.Sprintf("mcp.%s.%s", target.serverName, target.toolName)
	argsHashBytes := sha256.Sum256(append([]byte(callID+"\x00"+toolLabel+"\x00"), args...))
	startedAt := time.Now().UnixMilli()
	rec := &store.ToolCallRecord{
		ID:         callID,
		SessionID:  sessionID,
		DeviceID:   device.ID,
		DeviceName: "MCP/" + target.serverName,
		UserID:     user.ID,
		Username:   user.Username,
		Tool:       toolLabel,
		Args:       args,
		ArgsHash:   hex.EncodeToString(argsHashBytes[:]),
		RiskLevel:  proto.RiskLow,
		Status:     proto.CallStatusRunning,
		StartedAt:  startedAt,
		CreatedAt:  startedAt,
	}
	_ = c.store.CreateToolCall(context.Background(), rec)
	c.broker.PublishSession(sessionID, "tool_created", rec)
	c.broker.PublishSession(sessionID, "tool_start", rec)

	tCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	out, isErr, err := mcp.CallTool(tCtx, target.cfg, target.toolName, args)
	finishedAt := time.Now().UnixMilli()
	rec.FinishedAt = finishedAt
	if ctx.Err() != nil {
		rec.Status = proto.CallStatusCancelled
		rec.ErrorText = errStopped.Error()
		rec.OutputText = out
	} else if err != nil {
		rec.Status = proto.CallStatusFailed
		rec.ErrorText = err.Error()
		rec.OutputText = out
	} else if isErr {
		rec.Status = proto.CallStatusFailed
		rec.ErrorText = truncateStr(out, 1000)
		rec.OutputText = out
	} else {
		rec.Status = proto.CallStatusSucceeded
		rec.OutputText = out
	}
	_ = c.store.UpdateToolCallStatus(context.Background(), callID, rec.Status, rec.OutputText, rec.ErrorText, nil, startedAt, finishedAt)
	c.broker.PublishSession(sessionID, "tool_done", rec)
	return rec, err
}

func (c *Coordinator) buildSkillsPrompt(ctx context.Context, scope string, status *string) string {
	skills, err := c.store.ListEnabledAgentSkills(ctx)
	if err != nil {
		*status = "Skills 读取失败"
		return ""
	}
	ovAllowed := c.openVikingSkillPromptAllowed(ctx)
	if !ovAllowed && len(skills) > 0 {
		filtered := make([]store.AgentSkill, 0, len(skills))
		for _, sk := range skills {
			if sk.Name != ExperienceSkillName {
				filtered = append(filtered, sk)
			}
		}
		skills = filtered
	}
	key := fmt.Sprintf("%t:%s", ovAllowed, fingerprint(skills))
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(skills) == 0 {
		delete(c.skills, scope)
		return ""
	}
	if cached := c.skills[scope]; cached.key == key {
		*status = "Skills 缓存"
		return cached.body
	}
	*status = "Skills 已刷新"
	var b strings.Builder
	b.WriteString("## Enabled Server Agent Skills\n")
	b.WriteString("Follow these skills when relevant to the user's task:\n\n")
	const maxPerSkill = 6000
	const maxTotal = 24000
	used := 0
	for _, sk := range skills {
		if used >= maxTotal {
			break
		}
		header := fmt.Sprintf("### Skill: %s", sk.Name)
		if strings.TrimSpace(sk.Description) != "" {
			header += " — " + strings.TrimSpace(sk.Description)
		}
		body := strings.TrimSpace(sk.Content)
		if len(body) > maxPerSkill {
			body = body[:maxPerSkill] + "\n... (skill truncated)"
		}
		remaining := maxTotal - used
		if len(body) > remaining {
			body = body[:remaining] + "\n... (truncated)"
		}
		used += len(body)
		b.WriteString(header)
		b.WriteString("\n")
		if body != "" {
			b.WriteString(body)
			b.WriteString("\n\n")
		} else {
			b.WriteString("\n")
		}
	}
	body := strings.TrimSpace(b.String())
	if c.skills == nil || len(c.skills) >= 256 {
		c.skills = map[string]skillEntry{}
	}
	c.skills[scope] = skillEntry{key, body}
	return body
}

func (c *Coordinator) buildMemoryClient(mc *store.MemoryConfig) *memory.Client {
	if mc == nil || !mc.Enabled || strings.TrimSpace(mc.BaseURL) == "" {
		return nil
	}
	apiKey := ""
	if mc.APIKeyEnc != "" {
		apiKey, _ = auth.DecryptSecret(c.cfg.SecretKey, mc.APIKeyEnc)
	}
	return memory.NewClient(mc.BaseURL, apiKey, mc.Account)
}

func (c *Coordinator) RunAgentTurn(ctx context.Context, user *store.User, device *store.Device, session *store.ChatSession, userPrompt, modelID string) {
	c.RunAgentTurnWithAttachments(ctx, user, device, session, userPrompt, modelID, nil)
}

type wechatApproval struct{}

func WechatContext(ctx context.Context, check func(context.Context) bool) context.Context {
	return context.WithValue(ctx, wechatApproval{}, check)
}

// RunAgentTurnWithAttachments runs one agent turn including uploaded images and files.
// RunAgentTurnWithAttachments runs exactly one turn (external callers such as WeChat,
// schedules and multi-step tasks rely on single-turn semantics). Queued follow-up
// chaining for web turns is driven by RunWebTurnChain.
func (c *Coordinator) RunAgentTurnWithAttachments(ctx context.Context, user *store.User, device *store.Device, session *store.ChatSession, userPrompt, modelID string, attachments []store.Attachment, routes ...Route) (success bool) {
	return c.runSingleTurn(ctx, user, device, session, userPrompt, modelID, attachments, routes...)
}

func (c *Coordinator) runSingleTurn(ctx context.Context, user *store.User, device *store.Device, session *store.ChatSession, userPrompt, modelID string, attachments []store.Attachment, routes ...Route) (success bool) {
	if c.SessionAgentEngine(session) == EngineFreeHand {
		return c.RunFreeHandTurnWithAttachments(ctx, user, device, session, userPrompt, modelID, attachments, routes...)
	}
	started := time.Now()
	route := Route{}
	if len(routes) > 0 {
		route = routes[0]
	}
	publishDone := func(payload any) {
		cont := ctx.Err() == nil && c.hasAnyPendingItems(session.ID)
		payload = withContinuedPayload(payload, cont)
		if route.onDoneCont != nil {
			route.onDoneCont(cont)
		}
		c.broker.PublishSession(session.ID, "agent_done", payload)
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Error("agent turn panic", "session_id", session.ID, "panic", r)
			errMsg := &store.Message{
				ID:        auth.NewID("msg"),
				SessionID: session.ID,
				Role:      "assistant",
				Content:   fmt.Sprintf("本轮执行发生意外错误：%v", r),
				CreatedAt: time.Now().UnixMilli(),
			}
			_ = c.store.AppendMessage(context.Background(), errMsg)
			c.broker.PublishSession(session.ID, "message", errMsg)
			publishDone(map[string]any{"ok": false, "error": fmt.Sprint(r)})
		}
	}()

	uMsg := &store.Message{
		ID:          auth.NewID("msg"),
		SessionID:   session.ID,
		Role:        "user",
		Content:     userPrompt,
		Attachments: attachments,
		CreatedAt:   time.Now().UnixMilli(),
	}
	if !route.Resume {
		_ = c.store.AppendMessage(context.WithoutCancel(ctx), uMsg)
		c.broker.PublishSession(session.ID, "message", uMsg)

		// Auto-title placeholder sessions from the first real instruction.
		if strings.HasPrefix(session.Title, "会话 ·") || session.Title == "新对话" || strings.TrimSpace(session.Title) == "" {
			candidate := strings.TrimSpace(strings.Join(strings.Fields(userPrompt), " "))
			if candidate != "" {
				runes := []rune(candidate)
				if len(runes) > 26 {
					candidate = string(runes[:26]) + "…"
				}
				if err := c.store.UpdateChatSessionTitle(ctx, session.ID, candidate); err == nil {
					session.Title = candidate
					c.broker.PublishSession(session.ID, "session_updated", session)
				}
			}
		}

		// Default prompt when the user only sends attachments without text.
		if strings.TrimSpace(userPrompt) == "" {
			hasImg := false
			for _, a := range attachments {
				if a.Kind == "image" {
					hasImg = true
					break
				}
			}
			if hasImg {
				userPrompt = "请查看我上传的图片，并结合图片内容帮助我分析或处理任务。"
			} else {
				userPrompt = "请查看并分析我上传的文件。"
			}
		}

	}
	command := !route.Resume && len(attachments) == 0 && isCommand(userPrompt)
	llm := route.Primary
	var err error
	if llm == nil {
		llm, err = c.ResolveModel(ctx, modelID)
		route.Primary = llm
	}
	if ctx.Err() != nil {
		publishDone(map[string]bool{"ok": false, "cancelled": true})
		return
	}
	if command && llm == nil {
		llm = &ResolvedLLM{}
		route.Primary = llm
		err = nil
	}
	if err != nil || llm == nil {
		text := "尚未配置大模型。请前往「模型」页面添加你的 vLLM 或 OpenAI 兼容模型地址（支持无 Key 的本地 vLLM），也可以在输入框上方切换到「直连工具」直接执行命令。"
		if err != nil {
			text = "加载所选模型失败：" + err.Error()
		}
		reply := &store.Message{
			ID:        auth.NewID("msg"),
			SessionID: session.ID,
			Role:      "assistant",
			Content:   text,
			CreatedAt: time.Now().UnixMilli(),
		}
		_ = c.store.AppendMessage(ctx, reply)
		c.broker.PublishSession(session.ID, "message", reply)
		publishDone(map[string]any{"ok": false})
		return
	}

	c.broker.PublishSession(session.ID, "agent_start", map[string]any{
		"model_id":   llm.ProfileID,
		"model_name": llm.Name,
		"model":      llm.Model,
		"provider":   llm.Provider,
	})

	history, historyErr := c.store.ListMessages(ctx, session.ID)
	if historyErr != nil {
		publishDone(map[string]bool{"ok": false})
		return
	}
	lastCreated := int64(0)
	if len(history) > 0 {
		lastCreated = history[len(history)-1].CreatedAt
	}
	history = activeHistory(history)
	scope := fingerprint([]string{user.ID, device.ID})
	memCfg, memErr := c.store.GetMemoryConfig(ctx)
	memClient := c.buildMemoryClient(memCfg)
	if session.Project != nil {
		memClient = nil
		scope = fingerprint([]string{user.ID, device.ID, session.Project.ID})
	}
	memStatus := "记忆未启用"
	if memErr != nil {
		memStatus = "记忆配置不可用"
	}
	memoryText := ""
	var recall sync.WaitGroup
	if !command && !route.Resume && memClient != nil && memCfg.AutoRecall {
		key := scope + fingerprint(*memCfg)
		if !c.recallAllowed(key, time.Now()) {
			memStatus = "记忆熔断中"
		} else {
			recall.Go(func() {
				rCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
				defer cancel()
				entries, e := memClient.RecallContext(rCtx, userPrompt, memCfg.RecallLimit, memCfg.RecallMaxTokens)
				if ctx.Err() != nil {
					return
				}
				c.recordRecall(key, e != nil, time.Now())
				if e != nil {
					memStatus = "记忆不可用，已降级"
					return
				}
				memStatus = fmt.Sprintf("记忆召回 %d 条", len(entries))
				if len(entries) > 0 {
					memoryText = "\n\n" + memory.FormatContextMarkdown(entries)
					c.broker.PublishSession(session.ID, "memory_recalled", map[string]any{"count": len(entries), "entries": entries})
				}
			})
		}
	}
	rootsDesc := strings.Join(device.AllowedRoots, ", ")
	if rootsDesc == "*" {
		rootsDesc = "all drives/folders (*)"
	}
	policyHint := "Standard approval policy is active."
	if device.Policy.FullControl {
		policyHint = "Full-control mode is enabled on this device. Commands run directly; device and project restrictions still apply."
	}
	sysPrompt := fmt.Sprintf(
		"You are Remote Agent, an engineering assistant operating the user's remote %s/%s device %q (shell: %s, allowed roots: %s). %s Use the provided tools carefully and summarize results clearly in concise GitHub-Flavored Markdown (tables, code blocks, lists) using the user's language. Do not escape asterisks or put HTML <br> tags unnecessarily unless inside table cells.",
		device.OS, device.Arch, device.Name, device.Shell, rootsDesc, policyHint,
	)
	if strings.TrimSpace(llm.SystemPrompt) != "" {
		sysPrompt += "\n\n" + strings.TrimSpace(llm.SystemPrompt)
	}
	skillStatus, mcpStatus := "Skills 未启用", "MCP"
	if p := session.Project; p != nil {
		config, _ := json.Marshal(p)
		sysPrompt += "\n当前项目配置（Branch 是预期分支，执行前核实；Env 只引用变量名，禁止输出变量值）：" + string(config)
		skillStatus = "项目 Skills"
	} else if skillsBlock := c.buildSkillsPrompt(ctx, scope, &skillStatus); skillsBlock != "" {
		sysPrompt += "\n\n" + skillsBlock
	}

	// Build current turn's attachment parts first (priority for vision budget & device sync),
	// then include downsized historical images within remaining budget without re-pushing files.
	prevImageBudget := 12
	attachBlockByMsg := make(map[string][]map[string]any)
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		if command || m.Role != "user" || len(m.Attachments) == 0 {
			continue
		}
		isCurrent := m.ID == uMsg.ID
		attachBlockByMsg[m.ID] = c.buildAttachmentLLMParts(ctx, m.Attachments, &prevImageBudget, device, user, session, isCurrent)
	}

	msgs := []chatMsg{{Role: "system", Content: sysPrompt}}
	for _, m := range history {
		cm := chatMsg{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
		if len(m.ToolCalls) > 0 {
			_ = json.Unmarshal(m.ToolCalls, &cm.ToolCalls)
		}
		if parts, ok := attachBlockByMsg[m.ID]; ok && len(parts) > 0 {
			textVal := m.Content
			if m.ID == uMsg.ID {
				textVal = userPrompt
			}
			if strings.TrimSpace(textVal) == "" {
				textVal = "请查看以下附件内容。"
			}
			contentArr := []map[string]any{{"type": "text", "text": textVal}}
			contentArr = append(contentArr, parts...)
			cm.Content = contentArr
		} else if m.ID == uMsg.ID {
			cm.Content = userPrompt
		}
		msgs = append(msgs, cm)
	}

	tools := openAIToolsSchema()
	var mcpDispatch map[string]mcpToolTarget
	ovToolsOn := c.openVikingToolsAllowedForTurn(ctx, session, route, command) && memClient != nil
	if route.Resume {
		tools = nil
		msgs = append(msgs, chatMsg{Role: "user", Content: "根据已有结果和部分回答继续作答。仅输出文字，不执行任何操作。"})
	} else if !command && ctx.Value(wechatApproval{}) == nil {
		var mcpSchemas []map[string]any
		mcpSchemas, mcpDispatch = c.discoverMCPTools(ctx, scope, &mcpStatus)
		if len(mcpSchemas) > 0 {
			tools = append(tools, mcpSchemas...)
		}
		if ovToolsOn {
			tools = append(tools, openVikingToolSchemas()...)
		}

	}
	recall.Wait()
	msgs[0].Content = sysPrompt + memoryText
	limit := inputBudget(route)
	if command {
		marker := contextMarker{Command: userPrompt}
		total := 0
		for _, m := range msgs[1:] {
			total += cost(m)
		}
		reply := fmt.Sprintf("历史文本及工具约 %d Token，模型输入预算 %d Token（含系统提示、附件和工具定义）。", total, limit)
		switch userPrompt {
		case "/compact":
			marker.Summary = summary(msgs[1:])
			reply = "历史已压缩为摘要，原件保留。\n\n" + marker.Summary
		case "/clear":
			reply = "会话上下文已清空，原件保留。"
		}
		trace, _ := json.Marshal(marker)
		m := &store.Message{ID: auth.NewID("msg"), SessionID: session.ID, Role: "assistant", Content: reply, Trace: trace, CreatedAt: max(time.Now().UnixMilli(), lastCreated+1)}
		e := c.store.AppendMessage(ctx, m)
		if e == nil {
			c.broker.PublishSession(session.ID, "message", m)
		}
		publishDone(map[string]bool{"ok": e == nil})
		success = e == nil
		return
	}
	if mcpStatus == "MCP" {
		mcpStatus = "MCP 未加载"
	}
	stopWithMessage := func(text string, status string) {
		if route.Answer != nil && status != "error" {
			*route.Answer = text
		}
		msg := &store.Message{ID: auth.NewID("msg"), SessionID: session.ID, Role: "assistant", Content: text, CreatedAt: max(time.Now().UnixMilli(), lastCreated+1)}
		_ = c.store.AppendMessage(context.WithoutCancel(ctx), msg)
		c.broker.PublishSession(session.ID, "message", msg)
		publishDone(map[string]any{"ok": false, "status": status, "error": text, "max_steps_reached": status == "stopped_max_steps"})
	}
	settings, _, settingsErr := c.ExecutionSettings(ctx)
	if settingsErr != nil {
		if ctx.Err() != nil {
			publishDone(map[string]bool{"ok": false, "cancelled": true})
		} else {
			stopWithMessage("无法读取 Agent 执行设置，请稍后重试。", "error")
		}
		return false
	}
	maxSteps := settings.ClassicMaxSteps
	var repeats repeatedBatch
	visionFallbackNote := false
	for step := 0; maxSteps == 0 || step < maxSteps; step++ {
		if ctx.Err() != nil {
			break
		}
		// Inject queued steering messages safely after any in-flight tool batch has
		// produced its tool results, right before the next model call.
		if steered := c.drainClassicSteers(session.ID); len(steered) > 0 {
			imgBudget := 12
			for _, item := range steered {
				actor := user
				if item.UserID != "" && item.UserID != user.ID {
					if u, uErr := c.store.GetUserByID(context.WithoutCancel(ctx), item.UserID); uErr == nil && u != nil {
						actor = u
					}
				}
				uMsg := &store.Message{
					ID:          auth.NewID("msg"),
					SessionID:   session.ID,
					Role:        "user",
					Content:     item.Content,
					Attachments: item.Attachments,
				}
				if err := c.store.AppendMessage(context.WithoutCancel(ctx), uMsg); err != nil {
					slog.Warn("append steered user message failed", "session_id", session.ID, "err", err)
					continue
				}
				c.broker.PublishSession(session.ID, "message", uMsg)
				lastCreated = max(lastCreated, uMsg.CreatedAt)
				var content any = item.Content
				parts := c.buildAttachmentLLMParts(context.WithoutCancel(ctx), item.Attachments, &imgBudget, device, actor, session, true)
				if len(parts) > 0 {
					textVal := item.Content
					if strings.TrimSpace(textVal) == "" {
						textVal = "请查看以下附件内容。"
					}
					arr := []map[string]any{{"type": "text", "text": textVal}}
					content = append(arr, parts...)
				}
				msgs = append(msgs, chatMsg{Role: "user", Content: content})
			}
		}
		messageID := auth.NewID("msg")
		created := max(time.Now().UnixMilli(), lastCreated+1)
		lastCreated = created
		emit := func(delta string) {
			c.broker.PublishSession(session.ID, "assistant_delta", &store.Message{ID: messageID, SessionID: session.ID, Role: "assistant", Content: delta, CreatedAt: created})
		}
		trace := &ModelTrace{Owner: user.ID, PrepareMS: time.Since(started).Milliseconds()}
		packed, used, err := packWindow(msgs, tools, limit, &msgs)
		trace.Context = fmt.Sprintf("输入约 %d / %d Token · %s · %s · %s", used, limit, memStatus, skillStatus, mcpStatus)
		respMsg := &chatMsg{}
		if err == nil {
			respMsg, err = c.complete(ctx, &route, packed, tools, emit, trace, started)
		}
		if errors.Is(err, errVision) && step == 0 && hasImageParts(msgs) && respMsg.Content == "" && ctx.Err() == nil {
			msgs = stripImagePartsForRetry(msgs)
			packed = stripImagePartsForRetry(packed)
			respMsg, err = c.complete(ctx, &route, packed, tools, emit, trace, started)
			visionFallbackNote = true
		}
		if len(respMsg.ToolCalls) > 0 && (route.Resume || (step > 0 && len(trace.Attempts) > 1)) {
			err = errors.New("恢复期间已阻止工具调用，请继续生成文字回答")
			if len(trace.Attempts) > 0 {
				trace.Attempts[len(trace.Attempts)-1].State = err.Error()
			}
		}
		trace.Resume = err != nil
		metadata, _ := json.Marshal(trace)
		if err != nil {
			partial, _ := respMsg.Content.(string)
			errMsg := &store.Message{Trace: metadata, ID: messageID, SessionID: session.ID, Role: "assistant", Content: partial + "\n\n> " + err.Error(), CreatedAt: created}
			_ = c.store.AppendMessage(context.WithoutCancel(ctx), errMsg)
			c.broker.PublishSession(session.ID, "message", errMsg)
			publishDone(map[string]any{"ok": false, "error": err.Error()})
			return
		}
		tcJSON, _ := json.Marshal(respMsg.ToolCalls)
		if len(respMsg.ToolCalls) == 0 {
			tcJSON = nil
		}
		respText, _ := respMsg.Content.(string)
		if visionFallbackNote && len(respMsg.ToolCalls) == 0 {
			respText += "\n\n> 💡 当前模型不支持直接读取图片内容，已自动转为文字/文件路径模式回答。如需直接看图分析，请切换支持视觉的模型。"
		}
		aMsg := &store.Message{
			Trace:     metadata,
			ID:        messageID,
			SessionID: session.ID,
			Role:      "assistant",
			Content:   respText,
			ToolCalls: tcJSON,
			CreatedAt: created,
		}
		saveErr := c.store.AppendMessage(context.WithoutCancel(ctx), aMsg)
		c.broker.PublishSession(session.ID, "message", aMsg)
		msgs = append(msgs, *respMsg)

		if len(respMsg.ToolCalls) == 0 {
			if ctx.Err() != nil {
				publishDone(map[string]bool{"ok": false, "cancelled": true})
				return
			}
			// A steering message may have arrived while the model was streaming its
			// final answer. Keep the turn open one more pass so it is never dropped.
			if c.hasSteerInputs(session.ID) {
				continue
			}
			if !route.Resume && memClient != nil && memCfg.AutoSave && strings.TrimSpace(respText) != "" {
				go func(sid, uText, aText string) {
					sCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					if sErr := memClient.SaveTurn(sCtx, sid, uText, aText); sErr != nil {
						slog.Warn("openviking save turn failed", "session_id", sid, "err", sErr)
					}
				}(session.ID, userPrompt, respText)
			}
			publishDone(map[string]any{"ok": saveErr == nil})
			if route.Answer != nil && saveErr == nil {
				*route.Answer = respText
			}
			return saveErr == nil
		}

		started = time.Now()
		results := runBatch(respMsg.ToolCalls, func(tc toolCall) string {
			argsRaw := json.RawMessage(tc.Function.Arguments)
			if len(argsRaw) == 0 {
				argsRaw = json.RawMessage("{}")
			}
			var rec *store.ToolCallRecord
			var execErr error
			if ctx.Err() != nil {
				execErr = errStopped
			} else if builtin, ok := builtinToolMap[tc.Function.Name]; ok {
				rec, execErr = c.ExecuteTool(ctx, user, device, session.ID, builtin, argsRaw)
			} else if ovToolsOn && isOpenVikingToolName(tc.Function.Name) {
				rec, execErr = c.executeOpenVikingTool(ctx, user, device, session.ID, tc.Function.Name, argsRaw, memClient)
			} else if target, ok := mcpDispatch[tc.Function.Name]; ok {
				rec, execErr = c.executeMCPTool(ctx, user, device, session.ID, target, argsRaw)
			} else {
				execErr = fmt.Errorf("unknown tool: %s", tc.Function.Name)
			}
			var resultStr string
			if execErr != nil && rec == nil {
				resultStr = fmt.Sprintf(`{"error":%q}`, execErr.Error())
			} else if execErr != nil {
				resultStr = fmt.Sprintf(`{"status":%q,"error":%q,"output":%q}`, rec.Status, execErr.Error(), rec.OutputText)
			} else if rec.ErrorText != "" {
				resultStr = fmt.Sprintf(`{"status":%q,"error":%q,"output":%q}`, rec.Status, rec.ErrorText, rec.OutputText)
			} else {
				resultStr = rec.OutputText
			}
			return resultStr
		})
		for i, tc := range respMsg.ToolCalls {
			resultStr := results[i]
			lastCreated = max(time.Now().UnixMilli(), lastCreated+1)
			tMsg := &store.Message{
				ID:         auth.NewID("msg"),
				SessionID:  session.ID,
				Role:       "tool",
				Content:    resultStr,
				ToolCallID: tc.ID,
				CreatedAt:  lastCreated,
			}
			_ = c.store.AppendMessage(context.WithoutCancel(ctx), tMsg)
			c.broker.PublishSession(session.ID, "message", tMsg)
			msgs = append(msgs, chatMsg{Role: "tool", Content: resultStr, ToolCallID: tc.ID})
		}
		if ctx.Err() != nil {
			break
		}
		if settings.RepeatGuard && repeats.observe(respMsg.ToolCalls, results) {
			stopWithMessage(repeatMessage, "stopped_repetition")
			return false
		}
	}
	if ctx.Err() != nil {
		publishDone(map[string]bool{"ok": false, "cancelled": true})
	} else {
		stopWithMessage(fmt.Sprintf("本轮已达到经典引擎的 %d 步上限。发送「继续」可接着执行。管理员可在「系统设置 → Agent 执行设置」中调整上限。", maxSteps), "stopped_max_steps")
	}
	return false
}

func hasImageParts(msgs []chatMsg) bool {
	for _, m := range msgs {
		arr, ok := m.Content.([]map[string]any)
		if !ok {
			continue
		}
		for _, part := range arr {
			if part["type"] == "image_url" {
				return true
			}
		}
	}
	return false
}

func stripImagePartsForRetry(msgs []chatMsg) []chatMsg {
	out := make([]chatMsg, len(msgs))
	for i, m := range msgs {
		out[i] = m
		arr, ok := m.Content.([]map[string]any)
		if !ok {
			continue
		}
		next := make([]map[string]any, 0, len(arr))
		dropped := 0
		for _, part := range arr {
			if part["type"] == "image_url" {
				dropped++
				continue
			}
			next = append(next, part)
		}
		if dropped > 0 {
			next = append(next, map[string]any{
				"type": "text",
				"text": fmt.Sprintf("[注：%d 张图片因当前模型不支持视觉输入已转为路径引用；如图片已同步到远程设备，可使用工具查看或处理，也可提示用户切换视觉模型。]", dropped),
			})
			out[i].Content = next
		}
	}
	return out
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n... (truncated)"
}

// buildAttachmentLLMParts converts stored attachments into OpenAI-compatible content parts:
//   - images -> image_url data URLs (using resized thumbnails when available)
//   - text files -> inline text blocks (up to 120KB each)
//   - binary files -> saved to the target device workspace via fs.write_base64 (or shell base64
//     fallback for older agents) so remote tools can operate on them, with their path reported to LLM.
func (c *Coordinator) buildAttachmentLLMParts(ctx context.Context, atts []store.Attachment, imageBudget *int, device *store.Device, user *store.User, session *store.ChatSession, pushToDevice bool) []map[string]any {
	var parts []map[string]any
	var remoteSaved []string
	supportsB64Tool := true

	for i := range atts {
		a := &atts[i]
		if a.Kind == "image" {
			path := a.StoragePath
			if a.ThumbPath != "" {
				if _, err := os.Stat(a.ThumbPath); err == nil {
					path = a.ThumbPath
				}
			}
			raw, err := os.ReadFile(path)
			if err != nil || len(raw) == 0 {
				continue
			}
			// Avoid blowing context if a previous turn had many images and model doesn't support vision.
			if imageBudget != nil && *imageBudget <= 0 {
				continue
			}
			if imageBudget != nil {
				*imageBudget--
			}
			mimeType := a.MIME
			if strings.HasSuffix(strings.ToLower(path), ".jpg") {
				mimeType = "image/jpeg"
			} else if mimeType == "" {
				mimeType = "image/png"
			}
			dataURL := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(raw)
			parts = append(parts, map[string]any{
				"type": "image_url",
				"image_url": map[string]any{
					"url": dataURL,
				},
			})
			// Also make the image available on the remote Windows machine (e.g. "把我上传的图放到桌面").
			if pushToDevice {
				if rp, ok := c.pushAttachmentToDevice(ctx, user, device, session, a, supportsB64Tool); ok {
					parts = append(parts, map[string]any{
						"type": "text",
						"text": "该图片也已同步保存到远程设备，路径：" + rp,
					})
				}
			}
			continue
		}

		// Non-image file:
		textBody := a.TextPreview
		if pushToDevice && a.StoragePath != "" {
			if raw, err := os.ReadFile(a.StoragePath); err == nil && len(raw) > 0 && len(raw) <= 4*1024*1024 && isTextLikeContent(a.MIME, raw) {
				textBody = string(bytes.ToValidUTF8(truncateAtNewline(raw, 120*1024), []byte("")))
			}
		}
		if textBody != "" {
			parts = append(parts, map[string]any{
				"type": "text",
				"text": fmt.Sprintf("### 用户上传的文件附件：%s (%s, %.1f KB)\n```\n%s\n```", a.Name, a.MIME, float64(a.Size)/1024, textBody),
			})
		}

		// Also persist the file onto the remote Windows device so it can inspect/convert/process it.
		if pushToDevice {
			remotePath, b64Supported := c.pushAttachmentToDevice(ctx, user, device, session, a, supportsB64Tool)
			supportsB64Tool = b64Supported
			if remotePath != "" {
				remoteSaved = append(remoteSaved, remotePath)
			} else if textBody == "" {
				parts = append(parts, map[string]any{
					"type": "text",
					"text": fmt.Sprintf("注意：用户上传的二进制文件 %s (%s, %.1f KB) 本次未能同步到远程设备（设备离线或写入未获授权），请告知用户。", a.Name, a.MIME, float64(a.Size)/1024),
				})
			}
		}
	}

	if len(remoteSaved) > 0 {
		parts = append(parts, map[string]any{
			"type": "text",
			"text": "以下用户上传的文件已同步保存到远程设备，可直接用工具（shell_exec / fs_read 等）处理：\n- " + strings.Join(remoteSaved, "\n- "),
		})
	}
	return parts
}

// pushAttachmentToDevice writes an uploaded file to the target Windows device's user profile
// `remote-agent-uploads/<attachment_id>-<safe_name>` directory, returning the resolved absolute path
// and whether the daemon supports fs.write_base64 (so callers can stop probing on older daemons).
func (c *Coordinator) pushAttachmentToDevice(ctx context.Context, user *store.User, device *store.Device, session *store.ChatSession, a *store.Attachment, supportsB64Tool bool) (string, bool) {
	if device == nil || a == nil || a.StoragePath == "" {
		return "", supportsB64Tool
	}
	if !c.hub.IsOnline(device.ID) {
		return "", supportsB64Tool
	}
	if _, err := os.Stat(a.StoragePath); err != nil {
		return "", supportsB64Tool
	}
	raw, err := os.ReadFile(a.StoragePath)
	if err != nil || len(raw) == 0 || len(raw) > 20*1024*1024 {
		return "", supportsB64Tool
	}
	safeName := sanitizeUploadNameForPath(a.Name)
	if safeName == "" {
		safeName = "file.bin"
	}
	if len(a.ID) <= 12 {
		safeName = a.ID + "-" + safeName
	} else {
		safeName = a.ID[:12] + "-" + safeName
	}
	// Keep command-line length well under Windows 32K limit by using a short destination path.
	destPath := `$env:USERPROFILE + '\remote-agent-uploads\` + safeName + `'`
	resolvedB64Script := `$p = ` + destPath + `; $d = Split-Path -Parent $p; if (!(Test-Path -LiteralPath $d)) { New-Item -ItemType Directory -Force -Path $d | Out-Null }; `

	b64 := base64.StdEncoding.EncodeToString(raw)

	// Preferred: single fs.write_base64 tool call (daemon >= 1.3.0, payload <= ~2.5MB base64).
	if supportsB64Tool && len(b64) <= 2_500_000 {
		args, _ := json.Marshal(map[string]any{
			"path":           "%USERPROFILE%\\remote-agent-uploads\\" + safeName,
			"content_base64": b64,
			"overwrite":      true,
		})
		rec, err := c.ExecuteTool(ctx, user, device, session.ID, proto.ToolFSWriteBase64, args)
		if err == nil && rec != nil {
			if rec.Status == proto.CallStatusSucceeded {
				return extractWrittenPath(rec.OutputText), true
			}
			// If tool itself is unsupported (old daemon), remember and fall back.
			if strings.Contains(rec.ErrorText, "unsupported") || strings.Contains(rec.ErrorText, "invalid tool") || strings.Contains(rec.ErrorText, "unknown tool") || strings.Contains(rec.ErrorText, "unsupported tool") {
				supportsB64Tool = false
			} else if rec.Status == proto.CallStatusDenied {
				// Approval denied or path not allowed -> don't spam fallback shell approvals.
				return "", supportsB64Tool
			}
		}
	}

	// Fallback for small files: one-shot PowerShell [IO.File]::WriteAllBytes.
	if len(b64) < 20000 {
		script := resolvedB64Script + fmt.Sprintf(`[IO.File]::WriteAllBytes($p, [Convert]::FromBase64String('%s')); Write-Output $p`, b64)
		if p, ok := c.execSilentShellOut(ctx, user, device, session, script); ok {
			return p, supportsB64Tool
		}
		return "", supportsB64Tool
	}

	// Large binary or old daemon with big file: stream base64 chunks via PowerShell.
	const chunkSize = 12000
	if !c.execSilentShell(ctx, user, device, session, resolvedB64Script+`[IO.File]::WriteAllBytes($p, @())`) {
		return "", supportsB64Tool
	}
	for off := 0; off < len(b64); off += chunkSize {
		end := off + chunkSize
		if end > len(b64) {
			end = len(b64)
		}
		piece := b64[off:end]
		cmd := resolvedB64Script + fmt.Sprintf(`[IO.File]::AppendAllText(($p + '.b64'), '%s', [Text.Encoding]::ASCII)`, piece)
		if !c.execSilentShell(ctx, user, device, session, cmd) {
			return "", supportsB64Tool
		}
	}
	decScript := resolvedB64Script + `$tmp = $p + '.b64'; $b = [IO.File]::ReadAllText($tmp); [IO.File]::Delete($tmp); [IO.File]::WriteAllBytes($p, [Convert]::FromBase64String($b)); Write-Output $p`
	if p, ok := c.execSilentShellOut(ctx, user, device, session, decScript); ok {
		return p, supportsB64Tool
	}
	return "", supportsB64Tool
}

func isTextLikeContent(mimeType string, raw []byte) bool {
	mt := strings.ToLower(mimeType)
	if strings.HasPrefix(mt, "text/") || strings.Contains(mt, "json") || strings.Contains(mt, "xml") || strings.Contains(mt, "yaml") {
		return true
	}
	limit := len(raw)
	if limit > 4096 {
		limit = 4096
	}
	return !bytes.Contains(raw[:limit], []byte{0})
}

func truncateAtNewline(raw []byte, maxBytes int) []byte {
	if len(raw) <= maxBytes {
		return raw
	}
	cut := raw[:maxBytes]
	if idx := bytes.LastIndexByte(cut, '\n'); idx > maxBytes/2 {
		return cut[:idx]
	}
	return cut
}

func extractWrittenPath(out string) string {
	var wr struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(out), &wr); err == nil && wr.Path != "" {
		return wr.Path
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l != "" {
			return l
		}
	}
	return strings.TrimSpace(out)
}

func (c *Coordinator) execSilentShell(ctx context.Context, user *store.User, device *store.Device, session *store.ChatSession, cmd string) bool {
	_, ok := c.execSilentShellOut(ctx, user, device, session, cmd)
	return ok
}

func (c *Coordinator) execSilentShellOut(ctx context.Context, user *store.User, device *store.Device, session *store.ChatSession, cmd string) (string, bool) {
	args, _ := json.Marshal(map[string]any{"command": cmd})
	rec, err := c.ExecuteTool(ctx, user, device, session.ID, proto.ToolShellExec, args)
	if err == nil && rec != nil && rec.Status == proto.CallStatusSucceeded {
		// ShellExec result is JSON {"stdout": "...", "stderr": "..."} on new daemons, raw string otherwise.
		var sr struct {
			Stdout string `json:"stdout"`
		}
		if json.Unmarshal([]byte(rec.OutputText), &sr) == nil && sr.Stdout != "" {
			return strings.TrimSpace(sr.Stdout), true
		}
		return strings.TrimSpace(rec.OutputText), true
	}
	return "", false
}

func sanitizeUploadNameForPath(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '.' || r == '-' || r == '_':
			return r
		case r >= 0x4e00 && r <= 0x9fff:
			return r
		default:
			return '_'
		}
	}, name)
}
