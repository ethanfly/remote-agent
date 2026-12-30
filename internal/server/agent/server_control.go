package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ethanfly/remote-agent/internal/agent/localagents"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

const (
	// ServerControlSkillName is the default built-in skill for managing Remote Agent
	// server configuration (skills, MCP servers, models), listing devices, and running
	// authorized tools on other devices via control-plane callbacks.
	ServerControlSkillName = "ra-server-control"

	serverConfigToolName = "server_config"
	deviceListToolName   = "device_list"
	deviceExecToolName   = "device_exec"
	deviceAgentToolName  = "device_agent"

	maxServerControlSkillBytes = 5600
	maxSkillContentRunes       = 120000
	maxDeviceExecOutputRunes   = 40000
)

// ServerControlSkillDescription describes when agents should use the server control skill.
const ServerControlSkillDescription = "Manage Remote Agent server configuration (skills, MCP servers, model profiles), inspect authorized devices, execute tools on other authorized devices, and delegate tasks to native local agents (codex, claude, opencode, antigravity, valimart, pi) via control-plane tools (server_config, device_list, device_exec, device_agent). Use whenever asked to view or change server skills/MCP/models, check online devices, coordinate across multiple devices, or invoke a device's native coding agent."

// ServerControlSkillContent returns the built-in SKILL.md seeded once into agent_skills.
func ServerControlSkillContent() string {
	return `---
name: ` + ServerControlSkillName + `
description: ` + ServerControlSkillDescription + `
---

# Remote Agent Server Control

Use the built-in control-plane tools instead of shell commands, local HTTP requests,
or direct database access. Credentials (API keys, MCP headers/env, device tokens)
always stay on the server and are never exposed in responses or containers.

## Available Tools

1. ` + "`server_config`" + ` — Read or modify server configuration (` + "`skill`" + `, ` + "`mcp`" + `, ` + "`model`" + `).
   - Parameters:
     - ` + "`resource`" + ` (required): ` + "`\"skill\"`" + `, ` + "`\"mcp\"`" + `, or ` + "`\"model\"`" + `.
     - ` + "`action`" + ` (required): ` + "`\"list\"`" + `, ` + "`\"get\"`" + `, ` + "`\"create\"`" + `, ` + "`\"update\"`" + `, ` + "`\"delete\"`" + `, or ` + "`\"activate\"`" + ` (model only).
     - ` + "`id`" + ` (optional): target ID (or skill name for ` + "`get`/`update`/`delete`" + `).
     - ` + "`data`" + ` (optional object): fields for ` + "`create`/`update`" + `.
   - Permissions: Any signed-in user may ` + "`list`/`get`" + ` (secrets are always masked).
     Only **admin** users may ` + "`create`/`update`/`delete`/`activate`" + `.
   - Notes:
     - ` + "`skill`" + `: ` + "`name`" + `, ` + "`description`" + `, ` + "`content`" + `, ` + "`enabled`" + `.
     - ` + "`mcp`" + `: ` + "`name`" + `, ` + "`transport`" + ` (` + "`http`/`sse`/`stdio`" + `), ` + "`url`" + `, ` + "`headers`" + `, ` + "`clear_headers`" + `, ` + "`command`" + `, ` + "`args`" + `, ` + "`env`" + `, ` + "`clear_env`" + `, ` + "`enabled`" + `. MCP tool cache is invalidated automatically on change.
     - ` + "`model`" + `: ` + "`name`" + `, ` + "`provider`" + `, ` + "`base_url`" + `, ` + "`api_key`" + `, ` + "`clear_api_key`" + `, ` + "`model`" + `, ` + "`reasoning_effort`" + `, ` + "`temperature`" + `, ` + "`max_tokens`" + `, ` + "`system_prompt`" + `, ` + "`is_default`" + `. Models linked to a shared supplier endpoint cannot change connection fields (` + "`base_url`/`provider`/`api_key`/`model`" + `) via this tool.

2. ` + "`device_list`" + ` — List all devices the current user is authorized to access.
   - Parameters: ` + "`online_only`" + ` (bool, optional), ` + "`query`" + ` (string, optional).
   - Returns: ` + "`id`" + `, ` + "`name`" + `, ` + "`os`" + `, ` + "`arch`" + `, ` + "`hostname`" + `, ` + "`version`" + `, ` + "`status`" + `, ` + "`paused`" + `, ` + "`my_role`" + `, ` + "`full_control`" + `, ` + "`last_seen_at`" + `, ` + "`is_current_session_device`" + `.

3. ` + "`device_exec`" + ` — Run an authorized tool on another (or specific) device.
   - Parameters:
     - ` + "`device`" + ` (required): device ID or exact device name.
     - ` + "`tool`" + ` (optional, default ` + "`\"shell.exec\"`" + `): ` + "`shell.exec`" + `, ` + "`fs.read`" + `, ` + "`fs.list`" + `, ` + "`fs.write`" + `, ` + "`fs.edit`" + `, ` + "`search.glob`" + `, ` + "`search.grep`" + `, ` + "`screen.capture`" + `.
     - ` + "`args`" + ` (required object): arguments for that tool (e.g. ` + "`{\"command\": \"uname -a\"}`" + `).
   - Check the target device's ` + "`os`" + ` via ` + "`device_list`" + ` first: use PowerShell syntax on Windows and POSIX sh/bash on Linux/macOS.
   - All calls go through the target device's policy, approval center, and audit log.

4. ` + "`device_agent`" + ` — Probe or delegate tasks to a native local coding agent (` + "`codex`" + `, ` + "`claude`" + `, ` + "`opencode`" + `, ` + "`antigravity`" + `, ` + "`valimart`" + `, ` + "`pi`" + `) on an authorized device where the current user is the device owner and Agent Center is enabled.
   - Parameters:
     - ` + "`device`" + ` (required): target device ID or exact device name.
     - ` + "`action`" + ` (required): ` + "`\"probe\"`" + ` (inspect installed native agents) or ` + "`\"chat\"`" + ` (delegate a prompt to a native agent).
     - For ` + "`\"chat\"`" + `: ` + "`provider`" + ` (required), ` + "`root`" + ` (required authorized absolute working directory on target device), ` + "`prompt`" + ` (required), ` + "`session_id`" + ` (optional 64-hex native session ID to resume), ` + "`model`" + ` (optional model override).
   - Always runs through the target device's Agent Center ownership check, allowed roots, approval policy, and audit log.

## Safety Rules

- Always inspect current state (` + "`list`/`get`" + `) before updating or deleting configs.
- Summarize the planned change clearly before destructive actions (` + "`delete`" + `).
- Never attempt to retrieve, print, or echo plaintext API keys, MCP headers, or env secrets.
- When ` + "`server_config`" + ` returns a permission error, inform the user that administrator privileges are required rather than trying workarounds.
`
}

// EnsureServerControlSkill seeds the built-in server control skill into agent_skills once
// (ON CONFLICT DO NOTHING via CreateAgentSkill) so admin edits/disables persist across restarts.
func (c *Coordinator) EnsureServerControlSkill(ctx context.Context) {
	if c == nil || c.store == nil {
		return
	}
	content := ServerControlSkillContent()
	if len(content) > maxServerControlSkillBytes {
		slog.Warn("server control skill exceeds maxServerControlSkillBytes", "bytes", len(content), "max", maxServerControlSkillBytes)
	}
	sk := &store.AgentSkill{
		ID:          auth.NewID("skl"),
		Name:        ServerControlSkillName,
		Description: ServerControlSkillDescription,
		Content:     content,
		Source:      "builtin",
		SourceURI:   "builtin://" + ServerControlSkillName,
		Enabled:     true,
	}
	if err := c.store.CreateAgentSkill(ctx, sk); err != nil {
		if !errors.Is(err, store.ErrConflict) {
			slog.Warn("seed server control skill failed", "err", err)
		}
		return
	}
	slog.Info("seeded built-in server control skill", "name", ServerControlSkillName)
}

func isServerControlToolName(name string) bool {
	switch name {
	case serverConfigToolName, deviceListToolName, deviceExecToolName, deviceAgentToolName:
		return true
	default:
		return false
	}
}

func (c *Coordinator) serverControlToolsAllowedForTurn(ctx context.Context, session *store.ChatSession, route Route, command bool) bool {
	if command || route.Resume || session == nil || session.Project != nil {
		return false
	}
	if ctx.Value(wechatApproval{}) != nil {
		return false
	}
	return c.serverControlSkillEnabled(ctx)
}

func (c *Coordinator) serverControlSkillEnabled(ctx context.Context) bool {
	if c == nil || c.store == nil {
		return false
	}
	sk, err := c.store.GetAgentSkillByName(ctx, ServerControlSkillName)
	return err == nil && sk != nil && sk.Enabled
}

func serverControlToolSchemas() []map[string]any {
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        serverConfigToolName,
				"description": "Read or modify Remote Agent server configuration (skill, mcp, model). Secrets are always masked. Write actions (create, update, delete, activate) require admin role.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"resource": map[string]any{
							"type":        "string",
							"enum":        []string{"skill", "mcp", "model"},
							"description": "Configuration resource type.",
						},
						"action": map[string]any{
							"type":        "string",
							"enum":        []string{"list", "get", "create", "update", "delete", "activate"},
							"description": "Operation to perform. 'activate' only applies to model.",
						},
						"id": map[string]any{
							"type":        "string",
							"description": "Target resource ID (or skill name for skill get/update/delete).",
						},
						"data": map[string]any{
							"type":        "object",
							"description": "Fields for create/update.",
						},
					},
					"required": []string{"resource", "action"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        deviceListToolName,
				"description": "List devices the current user is authorized to access, including OS, online status, version, role, and full-control state.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"online_only": map[string]any{
							"type":        "boolean",
							"description": "If true, only return online devices.",
						},
						"query": map[string]any{
							"type":        "string",
							"description": "Optional case-insensitive filter matching name, id, os, or hostname.",
						},
					},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        deviceExecToolName,
				"description": "Execute an authorized tool (default shell.exec) on another device the current user can operate. Goes through the target device's policy, approval center, and audit log.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"device": map[string]any{
							"type":        "string",
							"description": "Target device ID or exact device name.",
						},
						"tool": map[string]any{
							"type":        "string",
							"enum":        []string{"shell.exec", "fs.read", "fs.list", "fs.write", "fs.edit", "search.glob", "search.grep", "screen.capture"},
							"description": "Tool to execute on the target device (default shell.exec).",
						},
						"args": map[string]any{
							"type":        "object",
							"description": "Tool arguments (e.g. {\"command\": \"uname -a\"} for shell.exec).",
						},
					},
					"required": []string{"device", "args"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        deviceAgentToolName,
				"description": "Probe installed native local coding agents or delegate a prompt to one (codex, claude, opencode, antigravity, valimart, pi) on an authorized device owned by the current user with Agent Center enabled.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"device": map[string]any{
							"type":        "string",
							"description": "Target device ID or exact device name.",
						},
						"action": map[string]any{
							"type":        "string",
							"enum":        []string{"probe", "chat"},
							"description": "'probe' lists installed native agents; 'chat' sends a prompt to a native agent.",
						},
						"provider": map[string]any{
							"type":        "string",
							"enum":        []string{"codex", "claude", "opencode", "antigravity", "valimart", "pi"},
							"description": "Required for action='chat': target native agent provider.",
						},
						"root": map[string]any{
							"type":        "string",
							"description": "Required for action='chat': authorized absolute working directory on the target device.",
						},
						"prompt": map[string]any{
							"type":        "string",
							"description": "Required for action='chat': task instruction to send to the native agent.",
						},
						"session_id": map[string]any{
							"type":        "string",
							"description": "Optional 64-hex native session ID to continue an existing conversation.",
						},
						"model": map[string]any{
							"type":        "string",
							"description": "Optional model override supported by the local CLI.",
						},
					},
					"required": []string{"device", "action"},
				},
			},
		},
	}
}

func redactSecretArgs(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("{}")
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		return raw
	}
	redactMapSecrets(obj)
	b, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return b
}

func redactMapSecrets(m map[string]any) {
	for k, v := range m {
		lk := strings.ToLower(k)
		if lk == "api_key" || lk == "apikey" || lk == "headers" || lk == "env" || lk == "secret" || lk == "token" || lk == "password" || lk == "passwd" || lk == "authorization" {
			switch tv := v.(type) {
			case string:
				if tv != "" {
					m[k] = "***"
				}
			case map[string]any:
				redacted := make(map[string]any, len(tv))
				for hk := range tv {
					redacted[hk] = "***"
				}
				m[k] = redacted
			}
			continue
		}
		if sub, ok := v.(map[string]any); ok {
			redactMapSecrets(sub)
		}
	}
}

func (c *Coordinator) executeServerControlTool(ctx context.Context, user *store.User, sessionDevice *store.Device, sessionID, name string, args json.RawMessage) (*store.ToolCallRecord, error) {
	if user == nil {
		return nil, errors.New("authenticated user required")
	}
	// device_exec delegates directly to ExecuteToolWithID so the target device's
	// real ToolCallRecord, policy grading, approval center, live output, and cancel
	// flow are used without duplicating a wrapper card.
	if name == deviceExecToolName {
		return c.executeCrossDeviceTool(ctx, user, sessionID, args)
	}
	if name == deviceAgentToolName {
		return c.executeCrossDeviceAgentTool(ctx, user, sessionID, args)
	}

	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	displayArgs := redactSecretArgs(args)
	callID := auth.NewID("call")
	startedAt := time.Now().UnixMilli()
	argsHashBytes := sha256.Sum256(displayArgs)
	devID := ""
	if sessionDevice != nil {
		devID = sessionDevice.ID
	}
	risk := proto.RiskLow
	if name == serverConfigToolName {
		var peek struct {
			Action string `json:"action"`
		}
		_ = json.Unmarshal(args, &peek)
		switch strings.ToLower(strings.TrimSpace(peek.Action)) {
		case "create", "update", "delete", "activate":
			risk = proto.RiskMedium
		}
	}
	rec := &store.ToolCallRecord{
		ID:         callID,
		SessionID:  sessionID,
		DeviceID:   devID,
		DeviceName: "Server Control",
		UserID:     user.ID,
		Username:   user.Username,
		Tool:       name,
		Args:       displayArgs,
		ArgsHash:   hex.EncodeToString(argsHashBytes[:]),
		RiskLevel:  risk,
		Status:     proto.CallStatusRunning,
		StartedAt:  startedAt,
		CreatedAt:  startedAt,
	}
	_ = c.store.CreateToolCall(context.Background(), rec)
	c.broker.PublishSession(sessionID, "tool_created", rec)
	c.broker.PublishSession(sessionID, "tool_start", rec)

	tCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	var out string
	var runErr error
	switch name {
	case serverConfigToolName:
		out, runErr = c.execServerConfigTool(tCtx, user, args)
	case deviceListToolName:
		out, runErr = c.execDeviceListTool(tCtx, user, devID, args)
	default:
		runErr = fmt.Errorf("unsupported server control tool: %s", name)
	}

	finishedAt := time.Now().UnixMilli()
	rec.FinishedAt = finishedAt
	if ctx.Err() != nil {
		rec.Status = proto.CallStatusCancelled
		rec.ErrorText = errStopped.Error()
		rec.OutputText = out
	} else if runErr != nil {
		rec.Status = proto.CallStatusFailed
		rec.ErrorText = runErr.Error()
		if rec.OutputText == "" {
			rec.OutputText = runErr.Error()
		}
	} else {
		rec.Status = proto.CallStatusSucceeded
		rec.OutputText = out
	}
	_ = c.store.UpdateToolCallStatus(context.Background(), callID, rec.Status, rec.OutputText, rec.ErrorText, nil, startedAt, finishedAt)
	c.broker.PublishSession(sessionID, "tool_done", rec)
	if runErr != nil {
		return rec, runErr
	}
	return rec, nil
}

func (c *Coordinator) execDeviceListTool(ctx context.Context, user *store.User, currentDeviceID string, args json.RawMessage) (string, error) {
	var in struct {
		OnlineOnly bool   `json:"online_only"`
		Query      string `json:"query"`
	}
	if len(args) > 0 && string(args) != "null" {
		if err := json.Unmarshal(args, &in); err != nil {
			return "", errors.New("arguments must be a JSON object")
		}
	}
	devs, err := c.store.ListDevicesForUser(ctx, user)
	if err != nil {
		return "", err
	}
	q := strings.ToLower(strings.TrimSpace(in.Query))
	type devView struct {
		ID                     string `json:"id"`
		Name                   string `json:"name"`
		OS                     string `json:"os"`
		Arch                   string `json:"arch"`
		Hostname               string `json:"hostname"`
		Version                string `json:"version"`
		Status                 string `json:"status"`
		Paused                 bool   `json:"paused"`
		MyRole                 string `json:"my_role"`
		FullControl            bool   `json:"full_control"`
		LastSeenAt             int64  `json:"last_seen_at"`
		IsCurrentSessionDevice bool   `json:"is_current_session_device"`
	}
	items := make([]devView, 0, len(devs))
	for i := range devs {
		d := &devs[i]
		if d.RevokedAt != 0 || d.Status == "revoked" {
			continue
		}
		online := c.hub != nil && c.hub.IsOnline(d.ID)
		status := d.Status
		if online {
			status = "online"
		} else if status == "online" {
			status = "offline"
		}
		if in.OnlineOnly && status != "online" {
			continue
		}
		if q != "" {
			hay := strings.ToLower(d.ID + " " + d.Name + " " + d.OS + " " + d.Hostname)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		role, ok := c.store.GetUserDeviceRole(ctx, user, d)
		if !ok {
			continue
		}
		pol := d.Policy
		items = append(items, devView{
			ID:                     d.ID,
			Name:                   d.Name,
			OS:                     d.OS,
			Arch:                   d.Arch,
			Hostname:               d.Hostname,
			Version:                d.Version,
			Status:                 status,
			Paused:                 d.Paused,
			MyRole:                 string(role),
			FullControl:            pol.FullControl,
			LastSeenAt:             d.LastSeenAt,
			IsCurrentSessionDevice: d.ID == currentDeviceID,
		})
	}
	b, err := json.Marshal(map[string]any{"count": len(items), "devices": items})
	return string(b), err
}

func (c *Coordinator) resolveAuthorizedDevice(ctx context.Context, user *store.User, ref string) (*store.Device, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, errors.New("device is required (device ID or exact name)")
	}
	devs, err := c.store.ListDevicesForUser(ctx, user)
	if err != nil {
		return nil, err
	}
	var matched *store.Device
	refLower := strings.ToLower(ref)
	for i := range devs {
		d := &devs[i]
		if d.RevokedAt != 0 || d.Status == "revoked" {
			continue
		}
		if d.ID == ref {
			matched = d
			break
		}
		if strings.ToLower(strings.TrimSpace(d.Name)) == refLower {
			if matched != nil {
				return nil, fmt.Errorf("multiple devices named %q; specify device ID instead", ref)
			}
			matched = d
		}
	}
	if matched == nil {
		return nil, fmt.Errorf("device %q not found or not authorized for this user", ref)
	}
	if role, ok := c.store.GetUserDeviceRole(ctx, user, matched); !ok || !role.CanOperate() {
		return nil, fmt.Errorf("operator role required on device %s (%s)", matched.Name, matched.ID)
	}
	if matched.Paused {
		return nil, fmt.Errorf("device %s (%s) is paused (emergency stop active)", matched.Name, matched.ID)
	}
	return matched, nil
}

var allowedCrossDeviceTools = map[string]bool{
	proto.ToolShellExec:     true,
	proto.ToolFSRead:        true,
	proto.ToolFSList:        true,
	proto.ToolFSWrite:       true,
	proto.ToolFSEdit:        true,
	proto.ToolSearchGlob:    true,
	proto.ToolSearchGrep:    true,
	proto.ToolScreenCapture: true,
}

func (c *Coordinator) executeCrossDeviceTool(ctx context.Context, user *store.User, sessionID string, args json.RawMessage) (*store.ToolCallRecord, error) {
	var in struct {
		Device string          `json:"device"`
		Tool   string          `json:"tool"`
		Args   json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	tool := strings.TrimSpace(in.Tool)
	if tool == "" {
		tool = proto.ToolShellExec
	}
	if !allowedCrossDeviceTools[tool] || !proto.IsValidTool(tool) {
		return nil, fmt.Errorf("unsupported cross-device tool: %s", tool)
	}
	targetDev, err := c.resolveAuthorizedDevice(ctx, user, in.Device)
	if err != nil {
		return nil, err
	}
	toolArgs := in.Args
	if len(toolArgs) == 0 || string(toolArgs) == "null" {
		toolArgs = json.RawMessage("{}")
	}
	rec, runErr := c.ExecuteToolWithID(ctx, user, targetDev, sessionID, tool, toolArgs, "")
	if rec == nil {
		return nil, runErr
	}
	if runErr != nil {
		return rec, runErr
	}
	// Wrap a copy with device context in OutputText for the model while preserving the DB record.
	wrapped := *rec
	out := rec.OutputText
	if truncated, ok := truncateRunes(out, maxDeviceExecOutputRunes); ok {
		out = truncated + fmt.Sprintf("\n\n[... output truncated to %d runes ...]", maxDeviceExecOutputRunes)
	}
	b, _ := json.Marshal(map[string]any{
		"device_id":   targetDev.ID,
		"device_name": targetDev.Name,
		"device_os":   targetDev.OS,
		"tool":        tool,
		"status":      rec.Status,
		"output":      out,
		"error":       rec.ErrorText,
	})
	wrapped.OutputText = string(b)
	return &wrapped, nil
}

func (c *Coordinator) executeCrossDeviceAgentTool(ctx context.Context, user *store.User, sessionID string, args json.RawMessage) (*store.ToolCallRecord, error) {
	var in struct {
		Device    string `json:"device"`
		Action    string `json:"action"`
		Provider  string `json:"provider"`
		Root      string `json:"root"`
		Prompt    string `json:"prompt"`
		SessionID string `json:"session_id"`
		Model     string `json:"model"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action != "probe" && action != "chat" {
		return nil, errors.New("action must be 'probe' or 'chat'")
	}
	targetDev, err := c.resolveAuthorizedDevice(ctx, user, in.Device)
	if err != nil {
		return nil, err
	}
	if targetDev.OwnerID != user.ID || targetDev.Policy.AgentCenterOwner != user.ID {
		return nil, fmt.Errorf("device %s (%s) does not have Agent Center enabled for the current owner", targetDev.Name, targetDev.ID)
	}
	if c.hub == nil || !c.hub.IsOnline(targetDev.ID) {
		return nil, fmt.Errorf("device %s (%s) is offline", targetDev.Name, targetDev.ID)
	}
	if action == "probe" {
		if !c.hub.SupportsTool(targetDev.ID, proto.AgentProbe) {
			return nil, fmt.Errorf("device %s (%s) agent does not support native agent probe", targetDev.Name, targetDev.ID)
		}
		rec, runErr := c.ProbeAgents(ctx, user, targetDev)
		if runErr != nil || rec == nil {
			return rec, runErr
		}
		var cards []localagents.Card
		if rec.Status == proto.CallStatusSucceeded && len(rec.RawOutput) > 0 {
			_ = json.Unmarshal(rec.RawOutput, &cards)
		}
		wrapped := *rec
		b, _ := json.Marshal(map[string]any{
			"device_id":   targetDev.ID,
			"device_name": targetDev.Name,
			"action":      "probe",
			"status":      rec.Status,
			"agents":      cards,
			"error":       rec.ErrorText,
		})
		wrapped.OutputText = string(b)
		return &wrapped, nil
	}

	if !c.hub.SupportsTool(targetDev.ID, proto.AgentChat) {
		return nil, fmt.Errorf("device %s (%s) agent does not support native agent chat", targetDev.Name, targetDev.ID)
	}
	provider := localagents.Provider(strings.ToLower(strings.TrimSpace(in.Provider)))
	if _, err := localagents.Lookup(provider); err != nil {
		return nil, fmt.Errorf("unsupported native provider: %q", in.Provider)
	}
	root := strings.TrimSpace(in.Root)
	proj := store.Project{Name: "chat", Root: root}
	if root == "" || !proj.Valid(targetDev) {
		return nil, fmt.Errorf("working directory %q is outside allowed roots for device %s", root, targetDev.Name)
	}
	q := localagents.Chat{
		Provider: provider,
		Device:   targetDev.ID,
		Root:     root,
		ID:       strings.TrimSpace(in.SessionID),
		Model:    strings.TrimSpace(in.Model),
		Prompt:   in.Prompt,
	}
	if !q.Valid() {
		return nil, errors.New("invalid native chat arguments (check provider, root, prompt, session_id, model)")
	}
	rawArgs, _ := json.Marshal(q)
	rec, runErr := c.AgentChat(ctx, user, targetDev, rawArgs, "", nil)
	if runErr != nil || rec == nil {
		return rec, runErr
	}
	var ans localagents.Answer
	if rec.Status == proto.CallStatusSucceeded && len(rec.RawOutput) > 0 {
		_ = json.Unmarshal(rec.RawOutput, &ans)
	}
	answerText := ans.Text
	if truncated, ok := truncateRunes(answerText, maxDeviceExecOutputRunes); ok {
		answerText = truncated + fmt.Sprintf("\n\n[... output truncated to %d runes ...]", maxDeviceExecOutputRunes)
	}
	wrapped := *rec
	b, _ := json.Marshal(map[string]any{
		"device_id":   targetDev.ID,
		"device_name": targetDev.Name,
		"action":      "chat",
		"provider":    provider,
		"root":        root,
		"status":      rec.Status,
		"session_id":  ans.ID,
		"answer":      answerText,
		"error":       rec.ErrorText,
	})
	wrapped.OutputText = string(b)
	return &wrapped, nil
}

func (c *Coordinator) execServerConfigTool(ctx context.Context, user *store.User, args json.RawMessage) (string, error) {
	var in struct {
		Resource string          `json:"resource"`
		Action   string          `json:"action"`
		ID       string          `json:"id"`
		Data     json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", errors.New("arguments must be a JSON object")
	}
	resource := strings.ToLower(strings.TrimSpace(in.Resource))
	action := strings.ToLower(strings.TrimSpace(in.Action))
	id := strings.TrimSpace(in.ID)
	isWrite := action == "create" || action == "update" || action == "delete" || action == "activate"
	if isWrite && user.Role != "admin" {
		return "", errors.New("admin role required to modify server configuration")
	}

	switch resource {
	case "skill":
		return c.execSkillConfig(ctx, user, action, id, in.Data)
	case "mcp":
		return c.execMCPConfig(ctx, user, action, id, in.Data)
	case "model":
		return c.execModelConfig(ctx, user, action, id, in.Data)
	default:
		return "", errors.New("resource must be one of: skill, mcp, model")
	}
}

func (c *Coordinator) execSkillConfig(ctx context.Context, user *store.User, action, id string, data json.RawMessage) (string, error) {
	findSkill := func(ref string) (*store.AgentSkill, error) {
		if ref == "" {
			return nil, errors.New("id (or skill name) is required")
		}
		sk, err := c.store.GetAgentSkill(ctx, ref)
		if errors.Is(err, store.ErrNotFound) {
			sk, err = c.store.GetAgentSkillByName(ctx, ref)
		}
		return sk, err
	}
	switch action {
	case "list":
		skills, err := c.store.ListAgentSkills(ctx)
		if err != nil {
			return "", err
		}
		type skillSummary struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			Description string `json:"description"`
			Source      string `json:"source"`
			Enabled     bool   `json:"enabled"`
			ContentLen  int    `json:"content_len"`
			UpdatedAt   int64  `json:"updated_at"`
		}
		out := make([]skillSummary, 0, len(skills))
		for _, sk := range skills {
			out = append(out, skillSummary{
				ID: sk.ID, Name: sk.Name, Description: sk.Description,
				Source: sk.Source, Enabled: sk.Enabled,
				ContentLen: utf8.RuneCountInString(sk.Content), UpdatedAt: sk.UpdatedAt,
			})
		}
		b, _ := json.Marshal(map[string]any{"count": len(out), "skills": out})
		return string(b), nil
	case "get":
		sk, err := findSkill(id)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(sk)
		return string(b), nil
	case "create":
		var req struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Content     string `json:"content"`
			SourceURI   string `json:"source_uri"`
			Enabled     *bool  `json:"enabled"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			return "", errors.New("data must be a JSON object")
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			return "", errors.New("data.name is required")
		}
		if utf8.RuneCountInString(req.Content) > maxSkillContentRunes {
			return "", fmt.Errorf("data.content exceeds %d runes", maxSkillContentRunes)
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		sk := &store.AgentSkill{
			ID:          auth.NewID("skl"),
			Name:        name,
			Description: strings.TrimSpace(req.Description),
			Content:     req.Content,
			Source:      "manual",
			SourceURI:   strings.TrimSpace(req.SourceURI),
			Enabled:     enabled,
			CreatedBy:   user.ID,
		}
		if err := c.store.CreateAgentSkill(ctx, sk); err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "skill": sk})
		return string(b), nil
	case "update":
		sk, err := findSkill(id)
		if err != nil {
			return "", err
		}
		var req struct {
			Name        *string `json:"name"`
			Description *string `json:"description"`
			Content     *string `json:"content"`
			SourceURI   *string `json:"source_uri"`
			Enabled     *bool   `json:"enabled"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			return "", errors.New("data must be a JSON object")
		}
		if req.Name != nil {
			n := strings.TrimSpace(*req.Name)
			if n == "" {
				return "", errors.New("data.name cannot be empty")
			}
			sk.Name = n
		}
		if req.Description != nil {
			sk.Description = strings.TrimSpace(*req.Description)
		}
		if req.Content != nil {
			if utf8.RuneCountInString(*req.Content) > maxSkillContentRunes {
				return "", fmt.Errorf("data.content exceeds %d runes", maxSkillContentRunes)
			}
			sk.Content = *req.Content
		}
		if req.SourceURI != nil {
			sk.SourceURI = strings.TrimSpace(*req.SourceURI)
		}
		if req.Enabled != nil {
			sk.Enabled = *req.Enabled
		}
		if err := c.store.UpdateAgentSkill(ctx, sk); err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "skill": sk})
		return string(b), nil
	case "delete":
		sk, err := findSkill(id)
		if err != nil {
			return "", err
		}
		if err := c.store.DeleteAgentSkill(ctx, sk.ID); err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "deleted_id": sk.ID, "name": sk.Name})
		return string(b), nil
	default:
		return "", errors.New("skill action must be list, get, create, update, or delete")
	}
}

func (c *Coordinator) decorateMCPSafe(srv *store.MCPServer) map[string]any {
	sortedKeys := func(enc string) []string {
		if enc == "" {
			return nil
		}
		plain, err := auth.DecryptSecret(c.cfg.SecretKey, enc)
		if err != nil || plain == "" {
			return nil
		}
		var m map[string]string
		if json.Unmarshal([]byte(plain), &m) != nil || len(m) == 0 {
			return nil
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return keys
	}
	headerKeys := sortedKeys(srv.HeadersEnc)
	envKeys := sortedKeys(srv.EnvEnc)
	return map[string]any{
		"id":           srv.ID,
		"name":         srv.Name,
		"transport":    srv.Transport,
		"url":          srv.URL,
		"command":      srv.Command,
		"args":         srv.Args,
		"enabled":      srv.Enabled,
		"has_headers":  srv.HeadersEnc != "",
		"header_keys":  headerKeys,
		"has_env":      srv.EnvEnc != "",
		"env_keys":     envKeys,
		"tool_count":   srv.ToolCount,
		"last_status":  srv.LastStatus,
		"last_error":   srv.LastError,
		"last_sync_at": srv.LastSyncAt,
		"updated_at":   srv.UpdatedAt,
	}
}

func normalizeMCPTransportCtrl(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "http", "streamable_http":
		return "http"
	case "sse":
		return "sse"
	case "stdio":
		return "stdio"
	default:
		return ""
	}
}

func (c *Coordinator) encryptMapCtrl(m map[string]string) (string, error) {
	cleaned := map[string]string{}
	for k, v := range m {
		k = strings.TrimSpace(k)
		if k != "" {
			cleaned[k] = v
		}
	}
	if len(cleaned) == 0 {
		return "", nil
	}
	b, _ := json.Marshal(cleaned)
	return auth.EncryptSecret(c.cfg.SecretKey, string(b))
}

func (c *Coordinator) execMCPConfig(ctx context.Context, user *store.User, action, id string, data json.RawMessage) (string, error) {
	switch action {
	case "list":
		servers, err := c.store.ListMCPServers(ctx)
		if err != nil {
			return "", err
		}
		out := make([]map[string]any, 0, len(servers))
		for i := range servers {
			out = append(out, c.decorateMCPSafe(&servers[i]))
		}
		b, _ := json.Marshal(map[string]any{"count": len(out), "servers": out})
		return string(b), nil
	case "get":
		if id == "" {
			return "", errors.New("id is required")
		}
		srv, err := c.store.GetMCPServer(ctx, id)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(c.decorateMCPSafe(srv))
		return string(b), nil
	case "create":
		var req struct {
			Name      string            `json:"name"`
			Transport string            `json:"transport"`
			URL       string            `json:"url"`
			Headers   map[string]string `json:"headers"`
			Command   string            `json:"command"`
			Args      []string          `json:"args"`
			Env       map[string]string `json:"env"`
			Enabled   *bool             `json:"enabled"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			return "", errors.New("data must be a JSON object")
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			return "", errors.New("data.name is required")
		}
		tr := normalizeMCPTransportCtrl(req.Transport)
		if tr == "" {
			return "", errors.New("data.transport must be http, sse, or stdio")
		}
		urlStr := strings.TrimSpace(req.URL)
		cmdStr := strings.TrimSpace(req.Command)
		if tr == "stdio" {
			if cmdStr == "" {
				return "", errors.New("data.command is required for stdio MCP server")
			}
		} else {
			if urlStr == "" || !validHTTPURLCtrl(urlStr) {
				return "", errors.New("data.url must be a valid http:// or https:// URL")
			}
		}
		headersEnc, err := c.encryptMapCtrl(req.Headers)
		if err != nil {
			return "", err
		}
		envEnc, err := c.encryptMapCtrl(req.Env)
		if err != nil {
			return "", err
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		argsList := req.Args
		if argsList == nil {
			argsList = []string{}
		}
		srv := &store.MCPServer{
			ID:         auth.NewID("mcp"),
			Name:       name,
			Transport:  tr,
			URL:        urlStr,
			HeadersEnc: headersEnc,
			Command:    cmdStr,
			Args:       argsList,
			EnvEnc:     envEnc,
			Enabled:    enabled,
			CreatedBy:  user.ID,
		}
		if err := c.store.CreateMCPServer(ctx, srv); err != nil {
			return "", err
		}
		c.InvalidateMCPCache(srv.ID)
		b, _ := json.Marshal(map[string]any{"ok": true, "server": c.decorateMCPSafe(srv)})
		return string(b), nil
	case "update":
		if id == "" {
			return "", errors.New("id is required")
		}
		srv, err := c.store.GetMCPServer(ctx, id)
		if err != nil {
			return "", err
		}
		var req struct {
			Name         *string           `json:"name"`
			Transport    *string           `json:"transport"`
			URL          *string           `json:"url"`
			Headers      map[string]string `json:"headers"`
			ClearHeaders bool              `json:"clear_headers"`
			Command      *string           `json:"command"`
			Args         []string          `json:"args"`
			Env          map[string]string `json:"env"`
			ClearEnv     bool              `json:"clear_env"`
			Enabled      *bool             `json:"enabled"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			return "", errors.New("data must be a JSON object")
		}
		if req.Name != nil {
			n := strings.TrimSpace(*req.Name)
			if n == "" {
				return "", errors.New("data.name cannot be empty")
			}
			srv.Name = n
		}
		if req.Transport != nil {
			tr := normalizeMCPTransportCtrl(*req.Transport)
			if tr == "" {
				return "", errors.New("data.transport must be http, sse, or stdio")
			}
			srv.Transport = tr
		}
		if req.URL != nil {
			srv.URL = strings.TrimSpace(*req.URL)
		}
		if req.Command != nil {
			srv.Command = strings.TrimSpace(*req.Command)
		}
		if req.Args != nil {
			srv.Args = req.Args
		}
		if req.ClearHeaders {
			srv.HeadersEnc = ""
		} else if req.Headers != nil {
			enc, err := c.encryptMapCtrl(req.Headers)
			if err != nil {
				return "", err
			}
			srv.HeadersEnc = enc
		}
		if req.ClearEnv {
			srv.EnvEnc = ""
		} else if req.Env != nil {
			enc, err := c.encryptMapCtrl(req.Env)
			if err != nil {
				return "", err
			}
			srv.EnvEnc = enc
		}
		if req.Enabled != nil {
			srv.Enabled = *req.Enabled
		}
		if srv.Transport == "stdio" {
			if strings.TrimSpace(srv.Command) == "" {
				return "", errors.New("data.command is required for stdio MCP server")
			}
		} else if srv.URL == "" || !validHTTPURLCtrl(srv.URL) {
			return "", errors.New("data.url must be a valid http:// or https:// URL")
		}
		if err := c.store.UpdateMCPServer(ctx, srv); err != nil {
			return "", err
		}
		c.InvalidateMCPCache(srv.ID)
		b, _ := json.Marshal(map[string]any{"ok": true, "server": c.decorateMCPSafe(srv)})
		return string(b), nil
	case "delete":
		if id == "" {
			return "", errors.New("id is required")
		}
		if err := c.store.DeleteMCPServer(ctx, id); err != nil {
			return "", err
		}
		c.InvalidateMCPCache(id)
		b, _ := json.Marshal(map[string]any{"ok": true, "deleted_id": id})
		return string(b), nil
	default:
		return "", errors.New("mcp action must be list, get, create, update, or delete")
	}
}

func validHTTPURLCtrl(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func (c *Coordinator) decorateModelSafe(mp *store.ModelProfile) map[string]any {
	hasKey := mp.APIKeyEnc != ""
	masked := ""
	if hasKey {
		if plain, err := auth.DecryptSecret(c.cfg.SecretKey, mp.APIKeyEnc); err == nil {
			masked = auth.MaskSecret(plain)
		} else {
			masked = "****"
		}
	}
	return map[string]any{
		"id":               mp.ID,
		"name":             mp.Name,
		"provider":         mp.Provider,
		"base_url":         mp.BaseURL,
		"model":            mp.Model,
		"endpoint_id":      mp.EndpointID,
		"has_api_key":      hasKey,
		"api_key_masked":   masked,
		"reasoning_effort": mp.ReasoningEffort,
		"auto_effort":      AutoEffort(mp.Model, mp.ReasoningHint),
		"temperature":      mp.Temperature,
		"max_tokens":       mp.MaxTokens,
		"system_prompt":    mp.SystemPrompt,
		"is_default":       mp.IsDefault,
		"updated_at":       mp.UpdatedAt,
	}
}

func (c *Coordinator) execModelConfig(ctx context.Context, user *store.User, action, id string, data json.RawMessage) (string, error) {
	switch action {
	case "list":
		models, err := c.store.ListModelProfiles(ctx)
		if err != nil {
			return "", err
		}
		out := make([]map[string]any, 0, len(models))
		for i := range models {
			out = append(out, c.decorateModelSafe(&models[i]))
		}
		b, _ := json.Marshal(map[string]any{"count": len(out), "models": out})
		return string(b), nil
	case "get":
		if id == "" {
			return "", errors.New("id is required")
		}
		mp, err := c.store.GetModelProfile(ctx, id)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(c.decorateModelSafe(mp))
		return string(b), nil
	case "create":
		var req struct {
			Name         string  `json:"name"`
			Provider     string  `json:"provider"`
			BaseURL      string  `json:"base_url"`
			APIKey       string  `json:"api_key"`
			Model        string  `json:"model"`
			Effort       string  `json:"reasoning_effort"`
			Temperature  float64 `json:"temperature"`
			MaxTokens    int     `json:"max_tokens"`
			SystemPrompt string  `json:"system_prompt"`
			IsDefault    bool    `json:"is_default"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			return "", errors.New("data must be a JSON object")
		}
		if req.Effort == "" {
			req.Effort = "auto"
		}
		if !ValidEffort(req.Effort) {
			return "", errors.New("invalid reasoning_effort")
		}
		baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
		model := strings.TrimSpace(req.Model)
		if baseURL == "" || !validHTTPURLCtrl(baseURL) {
			return "", errors.New("data.base_url must start with http:// or https://")
		}
		if model == "" {
			return "", errors.New("data.model is required")
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			name = model
		}
		provider := strings.TrimSpace(req.Provider)
		if provider == "" {
			provider = "vllm"
		}
		enc, err := auth.EncryptSecret(c.cfg.SecretKey, strings.TrimSpace(req.APIKey))
		if err != nil {
			return "", err
		}
		mp := &store.ModelProfile{
			ID:              auth.NewID("mdl"),
			Name:            name,
			Provider:        provider,
			BaseURL:         baseURL,
			APIKeyEnc:       enc,
			Model:           model,
			ReasoningEffort: req.Effort,
			Temperature:     req.Temperature,
			MaxTokens:       req.MaxTokens,
			SystemPrompt:    req.SystemPrompt,
			IsDefault:       req.IsDefault,
			CreatedBy:       user.ID,
		}
		if err := c.store.CreateModelProfile(ctx, mp); err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "model": c.decorateModelSafe(mp)})
		return string(b), nil
	case "update":
		if id == "" {
			return "", errors.New("id is required")
		}
		mp, err := c.store.GetModelProfile(ctx, id)
		if err != nil {
			return "", err
		}
		var req struct {
			Name         *string  `json:"name"`
			Provider     *string  `json:"provider"`
			BaseURL      *string  `json:"base_url"`
			APIKey       *string  `json:"api_key"`
			ClearAPIKey  bool     `json:"clear_api_key"`
			Model        *string  `json:"model"`
			Effort       *string  `json:"reasoning_effort"`
			Temperature  *float64 `json:"temperature"`
			MaxTokens    *int     `json:"max_tokens"`
			SystemPrompt *string  `json:"system_prompt"`
			IsDefault    *bool    `json:"is_default"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			return "", errors.New("data must be a JSON object")
		}
		if req.Effort != nil {
			if !ValidEffort(*req.Effort) {
				return "", errors.New("invalid reasoning_effort")
			}
			mp.ReasoningEffort = *req.Effort
		}
		if mp.EndpointID != "" && (req.APIKey != nil && *req.APIKey != "" || req.ClearAPIKey || req.BaseURL != nil && *req.BaseURL != mp.BaseURL || req.Provider != nil && *req.Provider != mp.Provider || req.Model != nil && *req.Model != mp.Model) {
			return "", errors.New("conflict: this model is linked to a supplier endpoint; modify connection fields in the endpoint settings")
		}
		if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
			mp.Name = strings.TrimSpace(*req.Name)
		}
		if req.Provider != nil && strings.TrimSpace(*req.Provider) != "" {
			mp.Provider = strings.TrimSpace(*req.Provider)
		}
		if req.BaseURL != nil && strings.TrimSpace(*req.BaseURL) != "" {
			u := strings.TrimRight(strings.TrimSpace(*req.BaseURL), "/")
			if !validHTTPURLCtrl(u) {
				return "", errors.New("data.base_url must start with http:// or https://")
			}
			if u != mp.BaseURL && mp.APIKeyEnc != "" && !req.ClearAPIKey && (req.APIKey == nil || strings.TrimSpace(*req.APIKey) == "") {
				return "", errors.New("modifying base_url requires providing api_key again or setting clear_api_key=true")
			}
			mp.BaseURL = u
		}
		if req.Model != nil && strings.TrimSpace(*req.Model) != "" {
			nm := strings.TrimSpace(*req.Model)
			if mp.Model != nm {
				mp.ReasoningHint = ""
			}
			mp.Model = nm
		}
		if req.ClearAPIKey {
			mp.APIKeyEnc = ""
		} else if req.APIKey != nil && strings.TrimSpace(*req.APIKey) != "" {
			enc, err := auth.EncryptSecret(c.cfg.SecretKey, strings.TrimSpace(*req.APIKey))
			if err != nil {
				return "", err
			}
			mp.APIKeyEnc = enc
		}
		if req.Temperature != nil {
			mp.Temperature = *req.Temperature
		}
		if req.MaxTokens != nil {
			mp.MaxTokens = *req.MaxTokens
		}
		if req.SystemPrompt != nil {
			mp.SystemPrompt = *req.SystemPrompt
		}
		if req.IsDefault != nil {
			mp.IsDefault = *req.IsDefault
		}
		if err := c.store.UpdateModelProfile(ctx, mp); err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "model": c.decorateModelSafe(mp)})
		return string(b), nil
	case "activate":
		if id == "" {
			return "", errors.New("id is required")
		}
		if err := c.store.SetDefaultModelProfile(ctx, id); err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "active_id": id})
		return string(b), nil
	case "delete":
		if id == "" {
			return "", errors.New("id is required")
		}
		if err := c.store.DeleteModelProfile(ctx, id); err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"ok": true, "deleted_id": id})
		return string(b), nil
	default:
		return "", errors.New("model action must be list, get, create, update, delete, or activate")
	}
}

// HandleFreeHandServerTool serves server_config, device_list, and device_exec callbacks
// from the Python bridge (bridge-key authenticated at HTTP layer and run_id verified here).
func (c *Coordinator) HandleFreeHandServerTool(parentCtx context.Context, body []byte) map[string]any {
	fail := func(msg string) map[string]any {
		return map[string]any{"ok": false, "exit_code": 1, "output": msg, "error": msg}
	}
	m, err := c.freeHand()
	if err != nil {
		return fail("FreeHand bridge not available: " + err.Error())
	}
	var req struct {
		RunID     string          `json:"run_id"`
		SessionID string          `json:"session_id"`
		Name      string          `json:"name"`
		Args      json.RawMessage `json:"args"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return fail("invalid server tool payload: " + err.Error())
	}
	if !isServerControlToolName(req.Name) {
		return fail("unsupported server control tool: " + req.Name)
	}

	m.turnsMu.Lock()
	turn := m.turns[req.SessionID]
	if turn == nil || turn.runID != req.RunID || turn.ctx.Err() != nil {
		m.turnsMu.Unlock()
		return fail("no active FreeHand turn for this session (it may have been cancelled)")
	}
	turn.callbacks.Add(1)
	m.turnsMu.Unlock()
	defer turn.callbacks.Done()

	if turn.session == nil || turn.session.Project != nil {
		return fail("server control tools are unavailable for project sessions")
	}
	if !c.serverControlSkillEnabled(parentCtx) {
		return fail("server control skill (ra-server-control) is disabled")
	}
	execCtx, cancel := context.WithCancel(turn.ctx)
	go func() {
		select {
		case <-parentCtx.Done():
			cancel()
		case <-execCtx.Done():
		}
	}()
	defer cancel()

	device, err := c.store.GetDeviceByID(execCtx, turn.device.ID)
	if err != nil || device.RevokedAt != 0 || device.Status == "revoked" || device.Paused {
		return fail("device unavailable")
	}
	if role, ok := c.store.GetUserDeviceRole(execCtx, turn.user, device); !ok || !role.CanOperate() {
		return fail("operator role required")
	}

	rec, runErr := c.executeServerControlTool(execCtx, turn.user, device, turn.session.ID, req.Name, req.Args)
	if runErr != nil {
		msg := runErr.Error()
		if rec != nil && rec.ErrorText != "" {
			msg = rec.ErrorText
		}
		return map[string]any{"ok": false, "exit_code": 1, "output": msg, "error": msg}
	}
	return map[string]any{"ok": true, "exit_code": 0, "output": rec.OutputText}
}
