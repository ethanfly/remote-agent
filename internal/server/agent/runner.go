// Package agent coordinates the shared tool execution pipeline (risk grading,
// phone/local-tray approvals, live SSE streaming, cancellation, and audit logging)
// plus an OpenAI/vLLM-compatible multi-turn LLM tool-calling loop.
package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	ProfileID    string
	Name         string
	Provider     string
	BaseURL      string
	APIKey       string
	Model        string
	Temperature  float64
	MaxTokens    int
	SystemPrompt string
	Source       string // "db" | "env"
}

type Coordinator struct {
	cfg    *config.Config
	store  *store.Store
	hub    *hub.Hub
	broker *sse.Broker
	httpC  *http.Client

	mu       sync.Mutex
	waiters  map[string]chan approvalResult
	cancels  map[string]context.CancelFunc
	mcpCache map[string]mcpCacheEntry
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
		httpC:    &http.Client{Timeout: 180 * time.Second},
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
		delete(c.mcpCache, serverID)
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
			Name:     c.cfg.OpenAIModel,
			Provider: "openai",
			BaseURL:  strings.TrimRight(c.cfg.OpenAIBaseURL, "/"),
			APIKey:   c.cfg.OpenAIAPIKey,
			Model:    c.cfg.OpenAIModel,
			Source:   "env",
		}, nil
	}
	return nil, nil
}

func (c *Coordinator) profileToResolved(mp *store.ModelProfile) *ResolvedLLM {
	key, _ := auth.DecryptSecret(c.cfg.SecretKey, mp.APIKeyEnc)
	return &ResolvedLLM{
		ProfileID:    mp.ID,
		Name:         mp.Name,
		Provider:     mp.Provider,
		BaseURL:      strings.TrimRight(strings.TrimSpace(mp.BaseURL), "/"),
		APIKey:       key,
		Model:        mp.Model,
		Temperature:  mp.Temperature,
		MaxTokens:    mp.MaxTokens,
		SystemPrompt: mp.SystemPrompt,
		Source:       "db",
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
	c.broker.BroadcastUsers("approval_resolved", updated)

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
	if !proto.IsValidTool(tool) {
		return nil, fmt.Errorf("unsupported tool: %s", tool)
	}
	// Refresh device policy from store so live changes (e.g. full_control) apply mid-turn.
	if latest, err := c.store.GetDeviceByID(parentCtx, device.ID); err == nil && latest != nil {
		device = latest
	}
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	callID := auth.NewID("call")
	argsHash, err := proto.ComputeArgsHash(callID, device.ID, tool, args)
	if err != nil {
		return nil, err
	}

	risk, reason := guard.ClassifyRisk(tool, args)
	needsApproval, requireLocal := guard.NeedsApproval(tool, risk, device.Policy)

	callCtx, cancel := context.WithCancel(parentCtx)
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
	rec := &store.ToolCallRecord{
		ID:         callID,
		SessionID:  sessionID,
		DeviceID:   device.ID,
		DeviceName: device.Name,
		UserID:     user.ID,
		Username:   user.Username,
		Tool:       tool,
		Args:       args,
		ArgsHash:   argsHash,
		RiskLevel:  risk,
		Status:     initialStatus,
		CreatedAt:  time.Now().UnixMilli(),
	}
	if err := c.store.CreateToolCall(context.Background(), rec); err != nil {
		return nil, err
	}
	c.broker.PublishSession(sessionID, "tool_created", rec)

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
			Args:          args,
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
		c.broker.BroadcastUsers("approval_created", ap)
		_ = c.hub.NotifyApproval(context.Background(), device.ID, proto.ApprovalNotifyPayload{
			ApprovalID:   ap.ID,
			CallID:       callID,
			DeviceID:     device.ID,
			DeviceName:   device.Name,
			RequestedBy:  user.Username,
			Tool:         tool,
			Args:         args,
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
			now := time.Now().UnixMilli()
			_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusCancelled, "", "cancelled while awaiting approval", nil, 0, now)
			rec.Status = proto.CallStatusCancelled
			rec.ErrorText = "cancelled while awaiting approval"
			rec.FinishedAt = now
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
		chunkMu.Lock()
		if liveOut.Len() < 512*1024 {
			liveOut.WriteString(ch.Data)
		}
		chunkMu.Unlock()
		c.broker.PublishSession(sessionID, "tool_chunk", ch)
	}

	timeoutMS := device.Policy.Normalize().MaxCommandTimeoutSec * 1000
	outcome, err := c.hub.CallTool(callCtx, device.ID, proto.ToolCallPayload{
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
		case "denied", "path_denied", "paused":
			status = proto.CallStatusDenied
		}
		rec.Status = status
		rec.OutputText = liveOut.String()
		rec.ExitCode = outcome.Error.ExitCode
		rec.ErrorText = outcome.Error.Message
		rec.FinishedAt = finishedAt
		_ = c.store.UpdateToolCallStatus(context.Background(), callID, status, rec.OutputText, rec.ErrorText, rec.ExitCode, startedAt, finishedAt)
		c.broker.PublishSession(sessionID, "tool_done", rec)
		return rec, nil
	}

	outputStr := string(outcome.Result.Output)
	rec.Status = proto.CallStatusSucceeded
	rec.OutputText = outputStr
	rec.ExitCode = outcome.Result.ExitCode
	rec.FinishedAt = finishedAt
	_ = c.store.UpdateToolCallStatus(context.Background(), callID, rec.Status, outputStr, "", rec.ExitCode, startedAt, finishedAt)
	c.broker.PublishSession(sessionID, "tool_done", rec)
	return rec, nil
}

// ---------- OpenAI / vLLM-compatible Agent Loop ----------

type chatMsg struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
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
	Model       string           `json:"model"`
	Messages    []chatMsg        `json:"messages"`
	Tools       []map[string]any `json:"tools,omitempty"`
	Temperature *float64         `json:"temperature,omitempty"`
	MaxTokens   int              `json:"max_tokens,omitempty"`
}

type chatCompletionResp struct {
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
	"fs_read":     proto.ToolFSRead,
	"fs_write":    proto.ToolFSWrite,
	"fs_edit":     proto.ToolFSEdit,
	"fs_list":     proto.ToolFSList,
	"search_glob": proto.ToolSearchGlob,
	"search_grep": proto.ToolSearchGrep,
	"shell_exec":  proto.ToolShellExec,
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

func (c *Coordinator) discoverMCPTools(ctx context.Context) ([]map[string]any, map[string]mcpToolTarget) {
	servers, err := c.store.ListEnabledMCPServers(ctx)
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

		c.mu.Lock()
		entry, ok := c.mcpCache[srv.ID]
		c.mu.Unlock()

		var tools []mcp.ToolInfo
		if ok && time.Since(entry.fetchedAt) < mcpCacheTTL {
			tools = entry.tools
		} else {
			tCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
			discovered, dErr := mcp.ListTools(tCtx, cfg)
			cancel()
			now := time.Now().UnixMilli()
			if dErr != nil {
				slog.Warn("mcp discover failed", "server", srv.Name, "err", dErr)
				_ = c.store.UpdateMCPServerStatus(context.Background(), srv.ID, srv.ToolCount, "error", truncateStr(dErr.Error(), 300), now)
				if ok {
					tools = entry.tools
				} else {
					continue
				}
			} else {
				tools = discovered
				c.mu.Lock()
				c.mcpCache[srv.ID] = mcpCacheEntry{tools: discovered, fetchedAt: time.Now()}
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
	if err != nil {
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

func (c *Coordinator) buildSkillsPrompt(ctx context.Context) string {
	skills, err := c.store.ListEnabledAgentSkills(ctx)
	if err != nil || len(skills) == 0 {
		return ""
	}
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
	return strings.TrimSpace(b.String())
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
	uMsg := &store.Message{
		ID:        auth.NewID("msg"),
		SessionID: session.ID,
		Role:      "user",
		Content:   userPrompt,
		CreatedAt: time.Now().UnixMilli(),
	}
	_ = c.store.AppendMessage(ctx, uMsg)
	c.broker.PublishSession(session.ID, "message", uMsg)

	llm, err := c.ResolveModel(ctx, modelID)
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
		c.broker.PublishSession(session.ID, "agent_done", map[string]any{"ok": false})
		return
	}

	c.broker.PublishSession(session.ID, "agent_start", map[string]any{
		"model_id":   llm.ProfileID,
		"model_name": llm.Name,
		"model":      llm.Model,
		"provider":   llm.Provider,
	})

	history, _ := c.store.ListMessages(ctx, session.ID)
	rootsDesc := strings.Join(device.AllowedRoots, ", ")
	if rootsDesc == "*" {
		rootsDesc = "all drives/folders (*)"
	}
	policyHint := "Standard approval policy is active."
	if device.Policy.FullControl {
		policyHint = "Full-control mode is enabled on this device: all commands execute directly without approval prompts."
	}
	sysPrompt := fmt.Sprintf(
		"You are Remote Agent, an engineering assistant operating the user's remote %s/%s device %q (shell: %s, allowed roots: %s). %s Use the provided tools carefully and summarize results clearly in concise GitHub-Flavored Markdown (tables, code blocks, lists) using the user's language. Do not escape asterisks or put HTML <br> tags unnecessarily unless inside table cells.",
		device.OS, device.Arch, device.Name, device.Shell, rootsDesc, policyHint,
	)
	if strings.TrimSpace(llm.SystemPrompt) != "" {
		sysPrompt += "\n\n" + strings.TrimSpace(llm.SystemPrompt)
	}
	if skillsBlock := c.buildSkillsPrompt(ctx); skillsBlock != "" {
		sysPrompt += "\n\n" + skillsBlock
	}

	// OpenViking memory recall
	memCfg, _ := c.store.GetMemoryConfig(ctx)
	memClient := c.buildMemoryClient(memCfg)
	if memClient != nil && memCfg.AutoRecall {
		rCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		entries, rErr := memClient.RecallContext(rCtx, userPrompt, memCfg.RecallLimit, memCfg.RecallMaxTokens)
		cancel()
		if rErr != nil {
			slog.Warn("openviking recall failed", "err", rErr)
		} else if len(entries) > 0 {
			sysPrompt += "\n\n" + memory.FormatContextMarkdown(entries)
			c.broker.PublishSession(session.ID, "memory_recalled", map[string]any{
				"count":   len(entries),
				"entries": entries,
			})
		}
	}

	msgs := []chatMsg{{Role: "system", Content: sysPrompt}}
	for _, m := range history {
		cm := chatMsg{Role: m.Role, Content: m.Content, ToolCallID: m.ToolCallID}
		if len(m.ToolCalls) > 0 {
			_ = json.Unmarshal(m.ToolCalls, &cm.ToolCalls)
		}
		msgs = append(msgs, cm)
	}

	maxSteps := c.cfg.AgentMaxSteps
	if maxSteps <= 0 {
		maxSteps = 16
	}
	tools := openAIToolsSchema()
	mcpSchemas, mcpDispatch := c.discoverMCPTools(ctx)
	if len(mcpSchemas) > 0 {
		tools = append(tools, mcpSchemas...)
	}

	for step := 0; step < maxSteps; step++ {
		respMsg, err := c.callLLM(ctx, llm, msgs, tools)
		if err != nil {
			errMsg := &store.Message{
				ID:        auth.NewID("msg"),
				SessionID: session.ID,
				Role:      "assistant",
				Content:   fmt.Sprintf("调用模型 **%s** (`%s`) 失败：%s", llm.Name, llm.Model, err.Error()),
				CreatedAt: time.Now().UnixMilli(),
			}
			_ = c.store.AppendMessage(ctx, errMsg)
			c.broker.PublishSession(session.ID, "message", errMsg)
			c.broker.PublishSession(session.ID, "agent_done", map[string]any{"ok": false, "error": err.Error()})
			return
		}

		tcJSON, _ := json.Marshal(respMsg.ToolCalls)
		if len(respMsg.ToolCalls) == 0 {
			tcJSON = nil
		}
		aMsg := &store.Message{
			ID:        auth.NewID("msg"),
			SessionID: session.ID,
			Role:      "assistant",
			Content:   respMsg.Content,
			ToolCalls: tcJSON,
			CreatedAt: time.Now().UnixMilli(),
		}
		_ = c.store.AppendMessage(ctx, aMsg)
		c.broker.PublishSession(session.ID, "message", aMsg)
		msgs = append(msgs, *respMsg)

		if len(respMsg.ToolCalls) == 0 {
			if memClient != nil && memCfg.AutoSave && strings.TrimSpace(respMsg.Content) != "" {
				go func(sid, uText, aText string) {
					sCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					if sErr := memClient.SaveTurn(sCtx, sid, uText, aText); sErr != nil {
						slog.Warn("openviking save turn failed", "session_id", sid, "err", sErr)
					}
				}(session.ID, userPrompt, respMsg.Content)
			}
			c.broker.PublishSession(session.ID, "agent_done", map[string]any{"ok": true})
			return
		}

		for _, tc := range respMsg.ToolCalls {
			argsRaw := json.RawMessage(tc.Function.Arguments)
			if len(argsRaw) == 0 {
				argsRaw = json.RawMessage("{}")
			}
			var rec *store.ToolCallRecord
			var execErr error
			if builtin, ok := builtinToolMap[tc.Function.Name]; ok {
				rec, execErr = c.ExecuteTool(ctx, user, device, session.ID, builtin, argsRaw)
			} else if target, ok := mcpDispatch[tc.Function.Name]; ok {
				rec, execErr = c.executeMCPTool(ctx, user, device, session.ID, target, argsRaw)
			} else {
				execErr = fmt.Errorf("unknown tool: %s", tc.Function.Name)
			}
			var resultStr string
			if execErr != nil && rec == nil {
				resultStr = fmt.Sprintf(`{"error":%q}`, execErr.Error())
			} else if execErr != nil {
				resultStr = fmt.Sprintf(`{"status":%q,"error":%q,"output":%q}`, rec.Status, execErr.Error(), truncateStr(rec.OutputText, 12000))
			} else if rec.ErrorText != "" {
				resultStr = fmt.Sprintf(`{"status":%q,"error":%q,"output":%q}`, rec.Status, rec.ErrorText, truncateStr(rec.OutputText, 12000))
			} else {
				resultStr = truncateStr(rec.OutputText, 16000)
			}
			tMsg := &store.Message{
				ID:         auth.NewID("msg"),
				SessionID:  session.ID,
				Role:       "tool",
				Content:    resultStr,
				ToolCallID: tc.ID,
				CreatedAt:  time.Now().UnixMilli(),
			}
			_ = c.store.AppendMessage(ctx, tMsg)
			c.broker.PublishSession(session.ID, "message", tMsg)
			msgs = append(msgs, chatMsg{Role: "tool", Content: resultStr, ToolCallID: tc.ID})
		}
	}
	c.broker.PublishSession(session.ID, "agent_done", map[string]any{"ok": true, "max_steps_reached": true})
}

func (c *Coordinator) callLLM(ctx context.Context, llm *ResolvedLLM, msgs []chatMsg, tools []map[string]any) (*chatMsg, error) {
	reqBody := chatCompletionReq{
		Model:    llm.Model,
		Messages: msgs,
		Tools:    tools,
	}
	if llm.Temperature > 0 {
		t := llm.Temperature
		reqBody.Temperature = &t
	}
	if llm.MaxTokens > 0 {
		reqBody.MaxTokens = llm.MaxTokens
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimRight(llm.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(llm.APIKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(llm.APIKey))
	}
	resp, err := c.httpC.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	var parsed chatCompletionResp
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("LLM HTTP %d: %s", resp.StatusCode, truncateStr(string(raw), 300))
	}
	if parsed.Error != nil {
		return nil, errors.New(parsed.Error.Message)
	}
	if resp.StatusCode >= 300 || len(parsed.Choices) == 0 {
		if parsed.Detail != nil {
			return nil, fmt.Errorf("LLM HTTP %d: %v", resp.StatusCode, parsed.Detail)
		}
		return nil, fmt.Errorf("LLM HTTP %d: %s", resp.StatusCode, truncateStr(string(raw), 300))
	}
	m := parsed.Choices[0].Message
	return &m, nil
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n... (truncated)"
}
