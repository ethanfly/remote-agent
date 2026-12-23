package api

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

var (
	directToolWhitelist = map[string]bool{
		proto.ToolFSRead:        true,
		proto.ToolFSList:        true,
		proto.ToolFSReadBase64:  true,
		proto.ToolFSWrite:       true,
		proto.ToolFSWriteBase64: true,
		proto.ToolFSEdit:        true,
		proto.ToolFSMkdir:       true,
		proto.ToolFSRename:      true,
		proto.ToolFSRemove:      true,
		proto.ToolSearchGlob:    true,
		proto.ToolSearchGrep:    true,
		proto.ToolShellExec:     true,
	}
	callIDRe = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,64}$`)
)

// toolCallResponseMap returns the ToolCallRecord JSON plus a convenient decoded
// "output" field (full raw tool result when available, otherwise parsed summary).
func toolCallResponseMap(rec *store.ToolCallRecord) map[string]any {
	b, _ := json.Marshal(rec)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	if len(rec.RawOutput) > 0 {
		var raw any
		if json.Unmarshal(rec.RawOutput, &raw) == nil {
			m["output"] = raw
		}
	} else if rec.OutputText != "" {
		var parsed any
		if json.Unmarshal([]byte(rec.OutputText), &parsed) == nil {
			m["output"] = parsed
		}
	}
	return m
}

// handleRunDeviceTool executes a file/search/shell tool directly on a device
// without requiring a chat session. Requires operator+ role on the device.
func (s *Server) handleRunDeviceTool(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required to run tools on this device")
		return
	}
	// Allow larger bodies for base64 file chunks (up to 8MB raw + JSON framing).
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024*1024)
	var req struct {
		Tool   string          `json:"tool"`
		Args   json.RawMessage `json:"args"`
		CallID string          `json:"call_id"`
		Wait   *bool           `json:"wait"`
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if !directToolWhitelist[req.Tool] {
		writeError(w, http.StatusBadRequest, "tool is not allowed via direct tool API: "+req.Tool)
		return
	}
	if len(req.Args) == 0 {
		req.Args = json.RawMessage("{}")
	}
	callID := strings.TrimSpace(req.CallID)
	if callID == "" {
		callID = auth.NewID("call")
	} else {
		if !callIDRe.MatchString(callID) {
			writeError(w, http.StatusBadRequest, "invalid call_id (letters, digits, _ or -, max 64 chars)")
			return
		}
		if _, err := s.store.GetToolCall(r.Context(), callID); err == nil {
			writeError(w, http.StatusConflict, "call_id already exists")
			return
		}
	}
	if !s.hub.IsOnline(d.ID) {
		writeError(w, http.StatusConflict, "设备离线，无法执行工具")
		return
	}
	if !s.hub.SupportsTool(d.ID, req.Tool) {
		writeError(w, http.StatusConflict, "当前执行端未声明支持工具 "+req.Tool+"，请先升级执行端到最新版本")
		return
	}

	user := currentUser(r)
	wait := true
	if req.Wait != nil {
		wait = *req.Wait
	}
	if !wait {
		go func() {
			_, _ = s.coord.ExecuteToolWithID(context.Background(), user, d, "", req.Tool, req.Args, callID)
		}()
		writeJSON(w, http.StatusAccepted, map[string]any{"call_id": callID, "id": callID, "status": proto.CallStatusQueued})
		return
	}

	rec, err := s.coord.ExecuteToolWithID(r.Context(), user, d, "", req.Tool, req.Args, callID)
	if rec == nil {
		if err != nil {
			writeError(w, http.StatusInternalServerError, "tool execution failed: "+err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "tool execution returned no record")
		return
	}
	writeJSON(w, http.StatusOK, toolCallResponseMap(rec))
}

// handleGetToolCall returns one audit/tool-call record for polling status.
func (s *Server) handleGetToolCall(w http.ResponseWriter, r *http.Request) {
	callID := chi.URLParam(r, "callID")
	rec, err := s.store.GetToolCall(r.Context(), callID)
	if err != nil {
		writeError(w, http.StatusNotFound, "tool call not found")
		return
	}
	user := currentUser(r)
	if rec.UserID != user.ID && user.Role != "admin" {
		dev, derr := s.store.GetDeviceByID(r.Context(), rec.DeviceID)
		allowed := false
		if derr == nil && dev != nil {
			if role, ok := s.store.GetUserDeviceRole(r.Context(), user, dev); ok && role.CanOperate() {
				allowed = true
			}
		}
		if !allowed {
			writeError(w, http.StatusForbidden, "no permission to view this tool call")
			return
		}
	}
	writeJSON(w, http.StatusOK, toolCallResponseMap(rec))
}

// handleCancelToolCall cancels a pending-approval or running tool call by ID.
func (s *Server) handleCancelToolCall(w http.ResponseWriter, r *http.Request) {
	callID := chi.URLParam(r, "callID")
	user := currentUser(r)
	rec, err := s.store.GetToolCall(r.Context(), callID)
	if err != nil {
		writeError(w, http.StatusNotFound, "tool call not found")
		return
	}
	allowed := rec.UserID == user.ID || user.Role == "admin"
	var devID string
	if dev, derr := s.store.GetDeviceByID(r.Context(), rec.DeviceID); derr == nil && dev != nil {
		devID = dev.ID
		if role, ok := s.store.GetUserDeviceRole(r.Context(), user, dev); ok && role.CanOperate() {
			allowed = true
		}
	}
	if !allowed {
		writeError(w, http.StatusForbidden, "operator role or requester identity required to cancel")
		return
	}
	localCancelled := s.coord.CancelCall(callID)
	hubSent := false
	if devID != "" {
		if err := s.hub.CancelCall(r.Context(), devID, callID, "cancelled by "+user.Username); err == nil {
			hubSent = true
		}
	}
	// Best-effort cancel pending approvals tied to this call so UI state updates.
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "call_id": callID, "local_cancelled": localCancelled, "agent_cancel_sent": hubSent,
	})
}
