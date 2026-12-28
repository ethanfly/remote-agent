package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/proto"
)

// handleGetInputControl returns the current server-tracked input grant and policy.
func (s *Server) handleGetInputControl(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	user := currentUser(r)
	local := d.Policy.InputNeedsLocalConfirmation(user.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"grant":              s.hub.GetInputGrant(d.ID),
		"allow_remote_input": d.Policy.AllowRemoteInput,
		"requires_local":     local,
		"paused":             d.Paused,
		"can_operate":        role.CanOperate(),
		"my_user_id":         user.ID,
		"is_admin":           user.Role == "admin",
	})
}

// handleGrantInputControl starts (or force-takes-over) a time-boxed input grant.
func (s *Server) handleGrantInputControl(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required to control remote input")
		return
	}
	if !d.Policy.AllowRemoteInput {
		writeError(w, http.StatusConflict, "设备策略未开启「允许远程键鼠控制」（allow_remote_input）；请由设备所有者在「策略与共享」中开启")
		return
	}
	if !s.hub.IsOnline(d.ID) {
		writeError(w, http.StatusConflict, "设备离线，无法开启远程控制")
		return
	}
	if d.Paused {
		writeError(w, http.StatusConflict, "设备正处于本机急停（暂停）状态，请先在设备托盘恢复运行")
		return
	}
	var req struct {
		TTLsec int  `json:"ttl_sec"`
		Force  bool `json:"force"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSONAllowEmpty(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
	}
	ttl := time.Duration(req.TTLsec) * time.Second
	if req.TTLsec <= 0 {
		ttl = 5 * time.Minute
	}
	force := req.Force && currentUser(r).Role == "admin"
	user := currentUser(r)
	if d.Policy.RequireLocalHighRisk && !d.Policy.InputNeedsLocalConfirmation(user.ID) && !s.hub.SupportsTool(d.ID, proto.UnattendedInputCapability) {
		writeError(w, http.StatusConflict, "当前客户端不支持单独的无人值守策略，请先更新客户端")
		return
	}
	grant, err := s.hub.GrantInputControl(r.Context(), d, user.ID, s.displayName(user), ttl, force)
	if err != nil {
		switch {
		case errors.Is(err, hub.ErrInputControlConflict):
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "input_grant_conflict"})
		case errors.Is(err, hub.ErrDeviceOffline):
			writeError(w, http.StatusConflict, "设备连接已断开，请稍后重试")
		default:
			writeError(w, http.StatusBadGateway, "开启远程控制失败："+err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "grant": grant})
}

// handleRevokeInputControl immediately stops remote mouse/keyboard control.
// Any user with CanOperate on the device (and admins) may trigger this emergency stop.
func (s *Server) handleRevokeInputControl(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() && currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "operator role required")
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 {
		_ = decodeJSONAllowEmpty(r, &req)
	}
	if req.Reason == "" {
		req.Reason = "stopped by " + s.displayName(currentUser(r))
	}
	s.hub.RevokeInputControl(r.Context(), d.ID, s.displayName(currentUser(r)), req.Reason)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleRunInputControl executes one input.control action synchronously for an
// operator holding a valid input grant. Never exposed to LLM tool schemas.
func (s *Server) handleRunInputControl(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required")
		return
	}
	var args proto.InputControlArgs
	if err := decodeJSONAllowEmpty(r, &args); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	b, err := json.Marshal(args)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid input args")
		return
	}
	user := currentUser(r)
	rec, err := s.coord.ExecuteToolWithID(r.Context(), user, d, "", proto.ToolInputControl, b, "")
	if rec == nil {
		msg := "input execution failed"
		if err != nil {
			msg = err.Error()
		}
		writeError(w, http.StatusInternalServerError, msg)
		return
	}
	status := http.StatusOK
	if rec.Status != proto.CallStatusSucceeded {
		status = http.StatusConflict
	}
	var result any
	if len(rec.RawOutput) > 0 {
		_ = json.Unmarshal(rec.RawOutput, &result)
	}
	writeJSON(w, status, map[string]any{
		"ok":          rec.Status == proto.CallStatusSucceeded,
		"status":      rec.Status,
		"error":       rec.ErrorText,
		"call_id":     rec.ID,
		"result":      result,
		"duration_ms": rec.FinishedAt - rec.StartedAt,
	})
}
