package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
	"github.com/go-chi/chi/v5"
)

type pendingDesktopStep struct {
	ID, UserID           string
	GrantedAt, ExpiresAt int64
	Preview              ScreenPreview
	CaptureArgs          json.RawMessage
	Step                 agent.DesktopStep
}

// A pending local confirmation, an expired grant and a newly issued grant are
// all insufficient for a step proposed under a different authorization.
func (s *Server) desktopAccess(w http.ResponseWriter, r *http.Request, grantedAt int64) (*store.Device, bool) {
	d, ok := s.canPreviewDevice(w, r)
	if !ok {
		return nil, false
	}
	g := s.hub.GetInputGrant(d.ID)
	if !d.Policy.AllowRemoteInput || d.Paused || !s.hub.IsOnline(d.ID) ||
		!s.hub.SupportsTool(d.ID, proto.ToolInputControl) || !s.hub.SupportsTool(d.ID, proto.ToolScreenCapture) ||
		g == nil || !g.Active || g.UserID != currentUser(r).ID || grantedAt <= 0 || g.GrantedAt != grantedAt {
		writeError(w, http.StatusForbidden, "请确认设备在线、未急停且本次键鼠授权已在客户端激活")
		return nil, false
	}
	risk, _ := guard.ClassifyRisk(proto.ToolScreenCapture, nil)
	if approval, _ := guard.NeedsApproval(proto.ToolScreenCapture, risk, d.Policy); approval {
		writeError(w, http.StatusForbidden, "当前截屏策略要求逐次审批，无法使用桌面助手")
		return nil, false
	}
	return d, true
}

func sameDesktop(a, b ScreenPreview) bool {
	return a.FrameID != "" && a.FrameID == b.FrameID && a.DeviceID == b.DeviceID &&
		a.MonitorIndex == b.MonitorIndex && a.OriginX == b.OriginX && a.OriginY == b.OriginY &&
		a.Width == b.Width && a.Height == b.Height && a.OutWidth == b.OutWidth && a.OutHeight == b.OutHeight
}

// Only send the exact JPEG that the operator saw, even if another viewer
// replaces latest.jpg between the preview and this request.
func (s *Server) desktopImage(d *store.Device, pv ScreenPreview) []byte {
	latest, err := s.loadScreenPreview(d)
	if err != nil || !sameDesktop(pv, *latest) || pv.Width < 1 || pv.Height < 1 || pv.Bytes < 1 || pv.Bytes > maxScreenPayload {
		return nil
	}
	dir, err := s.screenDir(d.ID)
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "latest.jpg"))
	if err != nil || len(data) != pv.Bytes || fmt.Sprintf("%x", sha256.Sum256(data)) != pv.FrameID {
		return nil
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != pv.OutWidth || cfg.Height != pv.OutHeight {
		return nil
	}
	return data
}

func (s *Server) handleDesktopPlan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req struct {
		Goal      string `json:"goal"`
		ModelID   string `json:"model_id"`
		Model     string `json:"model"`
		BaseURL   string `json:"base_url"`
		CallID    string `json:"call_id"`
		FrameID   string `json:"frame_id"`
		GrantedAt int64  `json:"granted_at"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	d, ok := s.desktopAccess(w, r, req.GrantedAt)
	if !ok {
		return
	}
	user := currentUser(r)
	req.Goal = strings.TrimSpace(req.Goal)
	if req.Goal == "" || utf8.RuneCountInString(req.Goal) > 500 || req.Model == "" || req.FrameID == "" || req.CallID == "" {
		writeError(w, 400, "请指定目标、模型及当前画面")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	call, err := s.store.GetToolCall(ctx, req.CallID)
	var pv ScreenPreview
	if err != nil || call.Tool != proto.ToolScreenCapture || call.DeviceID != d.ID || call.UserID != user.ID ||
		call.Status != proto.CallStatusSucceeded || json.Unmarshal([]byte(call.OutputText), &pv) != nil ||
		pv.DeviceID != d.ID || pv.FrameID != req.FrameID || pv.CapturedAt < req.GrantedAt || time.Since(time.UnixMilli(pv.CapturedAt)) > 2*time.Minute {
		writeError(w, 409, "请刷新画面后再分析")
		return
	}
	image := s.desktopImage(d, pv)
	if image == nil {
		writeError(w, 409, "画面已变化，请刷新后重试")
		return
	}
	model, err := s.coord.ResolveModel(ctx, req.ModelID)
	if err != nil || model == nil || model.ProfileID != req.ModelID || model.Model != req.Model ||
		(model.Source == "db" && model.BaseURL != strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")) {
		writeError(w, 409, "模型配置已变更，请重新选择")
		return
	}
	// Record the disclosure, without logging the image, goal or proposed text.
	args, _ := json.Marshal(map[string]string{"model_id": model.ProfileID, "model": model.Model, "capture": call.ID})
	audit := store.ToolCallRecord{
		ID: auth.NewID("call"), Tool: "computer.use.plan", UserID: user.ID, DeviceID: d.ID, Args: args,
		RiskLevel: proto.RiskHigh, Status: proto.CallStatusRunning, StartedAt: time.Now().UnixMilli(),
	}
	if err := s.store.CreateToolCall(ctx, &audit); err != nil {
		writeError(w, 500, "无法记录审计，已取消分析")
		return
	}
	defer func() {
		if audit.Status == proto.CallStatusRunning {
			audit.Status = proto.CallStatusFailed
		}
		_ = s.store.UpdateToolCallStatus(context.Background(), audit.ID, audit.Status, audit.OutputText, "", nil, audit.StartedAt, time.Now().UnixMilli())
	}()
	step, err := s.coord.SuggestDesktopStep(ctx, model, req.Goal, image, pv.OutWidth, pv.OutHeight)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if _, ok = s.desktopAccess(w, r, req.GrantedAt); !ok || ctx.Err() != nil {
		return
	}
	audit.Status = proto.CallStatusSucceeded
	audit.OutputText = step.Action
	if step.Action == "stop" {
		s.desktopSteps.Delete(d.ID)
		writeJSON(w, 200, map[string]any{"step": step})
		return
	}
	const ttl = 45 * time.Second
	p := &pendingDesktopStep{
		ID: auth.NewID("step"), UserID: user.ID, GrantedAt: req.GrantedAt, ExpiresAt: time.Now().Add(ttl).UnixMilli(),
		Preview: pv, CaptureArgs: call.Args, Step: step,
	}
	s.desktopSteps.Store(d.ID, p)
	time.AfterFunc(ttl, func() { s.desktopSteps.CompareAndDelete(d.ID, p) })
	writeJSON(w, 200, map[string]any{"step": step, "id": p.ID, "expires_at": p.ExpiresAt})
}

func (s *Server) handleDesktopConfirm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	id := chi.URLParam(r, "id")
	user := currentUser(r)
	value, _ := s.desktopSteps.Load(id)
	p, _ := value.(*pendingDesktopStep)
	if p == nil || p.UserID != user.ID || p.ID != req.ID || p.ExpiresAt <= time.Now().UnixMilli() || !s.desktopSteps.CompareAndDelete(id, p) {
		writeError(w, 409, "建议已失效，请重新分析")
		return
	}
	d, ok := s.desktopAccess(w, r, p.GrantedAt)
	if !ok {
		return
	}
	// Re-capture with the original monitor, size and JPEG quality. Never apply
	// a stale click or type into a window that changed during inference.
	var capture proto.ScreenCaptureArgs
	if json.Unmarshal(p.CaptureArgs, &capture) != nil {
		writeError(w, 409, "无法核对截屏参数")
		return
	}
	capture.SkipUnchanged = false
	args, _ := json.Marshal(capture)
	check, err := s.coord.ExecuteTool(r.Context(), user, d, "", proto.ToolScreenCapture, args)
	var fresh ScreenPreview
	pv := p.Preview
	if err != nil || check == nil || check.Status != proto.CallStatusSucceeded ||
		json.Unmarshal([]byte(check.OutputText), &fresh) != nil || !sameDesktop(pv, fresh) || p.ExpiresAt <= time.Now().UnixMilli() {
		writeError(w, 409, "画面已变化或无法复核，未执行，请刷新后重新分析")
		return
	}
	d, ok = s.desktopAccess(w, r, p.GrantedAt)
	if !ok || r.Context().Err() != nil {
		return
	}
	input := p.Step.Input(pv.Width, pv.Height, pv.OutWidth, pv.OutHeight, pv.OriginX, pv.OriginY)
	b, _ := json.Marshal(input)
	rec, err := s.coord.ExecuteTool(r.Context(), user, d, "", proto.ToolInputControl, b)
	if err != nil || rec == nil || rec.Status != proto.CallStatusSucceeded {
		writeError(w, 409, "未能确认客户端执行结果，请刷新核对")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "call_id": rec.ID})
}
