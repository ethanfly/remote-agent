package api

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata"
)

var scheduleSecret = regexp.MustCompile(`(?i)(bearer[[:space:]]+[^[:space:]]+|sk-[a-z0-9_-]{12,}|(pass(word)?|api[_-]?key|token|secret|密码|密钥)[[:space:]]*[:=：][[:space:]]*[^[:space:]]+)`)

// Civil dates are monotonic even through the repeated hour of a DST transition.
func latestSlot(a store.Schedule, now time.Time) (string, bool) {
	loc, e := time.LoadLocation(a.Zone)
	if e != nil || a.Zone == "" || a.Zone == "Local" {
		return "", false
	}
	if _, e = time.Parse("15:04", a.At); e != nil || len(a.At) != 5 {
		return "", false
	}
	local := now.In(loc)
	clock := local.Format("15:04")
	// Subtract civil days without normalizing through missing local midnights.
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	if clock < a.At {
		day = day.AddDate(0, 0, -1)
	}
	for a.Weekdays && (day.Weekday() == 0 || day.Weekday() == 6) {
		day = day.AddDate(0, 0, -1)
	}
	return day.Format(time.DateOnly), clock == a.At && day.Day() == local.Day()
}
func (s *Server) RunSchedules(ctx context.Context) {
	timer := time.NewTicker(15 * time.Second)
	defer timer.Stop()
	for {
		owners, e := s.store.ScheduleOwners()
		if e != nil {
			slog.Warn("schedule scan failed")
		}
		for _, owner := range owners {
			items, e := s.store.Schedules(owner)
			if e != nil {
				continue
			}
			for _, a := range items {
				if ctx.Err() != nil {
					return
				}
				if a.Enabled && s.enqueueSlot(owner, a, time.Now()) {
					s.dispatchTasks()
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}
func (s *Server) enqueueSlot(owner string, a store.Schedule, now time.Time) bool {
	date, onTime := latestSlot(a, now)
	if !a.Enabled || date <= a.Last || len(a.Steps) == 0 {
		return false
	}
	a.Last = date
	h := store.Occurrence{Date: date, Status: "错过已跳过"}
	var t *store.Task
	if onTime || a.CatchUp {
		h.Status = "正常"
		if !onTime {
			h.Status = "补跑"
		}
		h.Task = "flow_" + auth.HashToken(a.ID+date)
		t = &store.Task{ScheduleID: a.ID, ID: h.Task, Owner: owner, Session: a.Steps[0].Session, Title: a.Name, Total: len(a.Steps), Plan: make([]store.TaskStep, len(a.Steps)), Created: now.UnixMilli(), Input: store.TaskInput{Workflow: a.Steps}}
	}
	a.History = append([]store.Occurrence{h}, a.History...)
	a.History = a.History[:min(20, len(a.History))]
	if s.store.SaveSchedule(owner, a, false, t) != nil {
		return false
	}
	return t != nil
}
func projectDigest(cs *store.ChatSession) string {
	b, _ := json.Marshal(cs.Project)
	return auth.HashToken(string(b))
}
func (s *Server) bindFlow(ctx context.Context, u *store.User, a *store.Schedule) bool {
	if len(a.Steps) < 1 || len(a.Steps) > 12 {
		return false
	}
	for i, v := range a.Steps {
		if v.Depends < 0 || v.Depends > i {
			return false
		}
		cs, e := s.store.GetChatSession(ctx, v.Session)
		if e != nil || cs.UserID != u.ID || cs.Project == nil {
			return false
		}
		d, e := s.store.GetDeviceByID(ctx, cs.DeviceID)
		if e != nil || d.OwnerID != u.ID || d.Status == "revoked" || !cs.Project.Valid(d) {
			return false
		}
		if role, ok := s.store.GetUserDeviceRole(ctx, u, d); !ok || !role.CanOperate() {
			return false
		}
		x := store.WorkflowStep{Session: cs.ID, Device: d.ID, ProjectHash: projectDigest(cs), Kind: v.Kind, Depends: v.Depends, Continue: v.Continue}
		switch v.Kind {
		case "build", "test":
			if strings.TrimSpace(projectCommand(cs, v.Kind)) == "" {
				return false
			}
		case "report", "health", "health_ai":
			if len(a.Steps) != 1 || v.Continue || v.Text != "" || (v.Kind != "report" && strings.TrimSpace(cs.Project.Test) == "") {
				return false
			}
			if v.Kind != "health_ai" {
				break
			}
			fallthrough
		case "ai":
			if v.Kind == "ai" && (len(v.Text) > 2000 || strings.TrimSpace(v.Text) == "" || scheduleSecret.MatchString(v.Text)) {
				return false
			}
			m, e := s.coord.ResolveModel(ctx, cs.Project.Model)
			if e != nil || m == nil {
				return false
			}
			x.Text = v.Text
			x.ModelID = m.ProfileID
			x.Model = m.Model
			x.EndpointHash = auth.HashToken(m.BaseURL)
		default:
			return false
		}
		a.Steps[i] = x
	}
	return true
}
func projectCommand(cs *store.ChatSession, kind string) string {
	if kind == "build" {
		return cs.Project.Build
	}
	if kind == "test" {
		return cs.Project.Test
	}
	return ""
}
func (s *Server) workflowStep(ctx context.Context, t store.Task, u *store.User, d *store.Device, cs *store.ChatSession) string {
	v := t.Input.Workflow[t.Done]
	if v.Session != cs.ID || v.Device != d.ID || d.OwnerID != u.ID || d.Paused || d.Status == "revoked" || cs.Project == nil || projectDigest(cs) != v.ProjectHash {
		return "设备授权或项目配置已变更"
	}
	ctx = agent.WithTask(ctx, t.ID)
	if v.Kind == "ai" {
		m, e := s.coord.ResolveModel(ctx, v.ModelID)
		if e != nil || m == nil || m.ProfileID != v.ModelID || m.Model != v.Model || auth.HashToken(m.BaseURL) != v.EndpointHash {
			return "模型配置已变更"
		}
		if !s.coord.RunAgentTurnWithAttachments(ctx, u, d, cs, v.Text, m.ProfileID, nil, agent.Route{Primary: m}) {
			return "AI 执行失败"
		}
		return ""
	}
	if v.Kind == "report" {
		summary, e := s.store.WorkReport(ctx, u.ID, t.ID, t.Created)
		if e != nil {
			return "工作报告统计失败"
		}
		t.Plan[t.Done].Summary = summary
		return ""
	}
	cmd := projectCommand(cs, v.Kind)
	probe := v.Kind == "health" || v.Kind == "health_ai"
	if probe {
		cmd = cs.Project.Test
	}
	if strings.TrimSpace(cmd) == "" {
		return "缺少项目命令"
	}
	args, _ := json.Marshal(map[string]string{"command": cmd})
	rec, e := s.coord.ExecuteTool(ctx, u, d, cs.ID, proto.ToolShellExec, args)
	if e != nil || rec == nil || rec.Status != proto.CallStatusSucceeded || rec.ExitCode != nil && *rec.ExitCode != 0 {
		return "脚本未通过审批或执行失败"
	}
	if probe {
		if rec.ExitCode == nil {
			return "巡检缺少退出码"
		}
		return inspectService(ctx, rec.RawOutput, &t.Plan[t.Done], v.Kind == "health_ai", func(code string) string {
			m, e := s.coord.ResolveModel(ctx, v.ModelID)
			if e != nil || m == nil || m.ProfileID != v.ModelID || m.Model != v.Model || auth.HashToken(m.BaseURL) != v.EndpointHash {
				return "模型配置已变更，未分析"
			}
			answer, e := s.coord.AnalyzeService(ctx, m, code, u.ID)
			if e != nil || answer == "" || scheduleSecret.MatchString(answer) {
				return "分析不可用"
			}
			runes := []rune(answer)
			return "AI 建议：" + string(runes[:min(500, len(runes))])
		})
	}
	return ""
}
func advanceFlow(t *store.Task, reason string) (string, string) {
	i := t.Done
	t.Plan[i].Failed = reason != ""
	if reason != "" && !t.Input.Workflow[i].Continue {
		return "failed", reason
	}
	if reason == "" {
		reason = "完成"
	}
	reason = fmt.Sprintf("第 %d 步 %s", i+1, reason)
	t.Done++
	for t.Done < t.Total {
		v := t.Input.Workflow[t.Done]
		if v.Depends == 0 || (!t.Plan[v.Depends-1].Failed && !t.Plan[v.Depends-1].Skipped) {
			t.Session = v.Session
			return "queued", reason
		}
		t.Plan[t.Done].Skipped = true
		t.Done++
		reason += fmt.Sprintf("，依赖未满足，跳过第 %d 步", t.Done)
	}
	for _, step := range t.Plan {
		if step.Failed {
			return "failed", reason + "，工作流含失败步骤"
		}
	}
	return "completed", reason
}
func (s *Server) handleSchedules(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	u := currentUser(r)
	items, e := s.store.Schedules(u.ID)
	if e != nil {
		writeError(w, 500, "读取失败")
		return
	}
	if r.Method == "GET" {
		sessions, e := s.store.ListChatSessions(r.Context(), u.ID, "")
		if e != nil {
			writeError(w, 500, "读取失败")
			return
		}
		options := map[string]string{}
		for _, cs := range sessions {
			if cs.Project == nil {
				continue
			}
			d, e := s.store.GetDeviceByID(r.Context(), cs.DeviceID)
			if e == nil && d.OwnerID == u.ID && cs.Project.Valid(d) && d.Status != "revoked" {
				options[cs.ID] = d.Name + " / " + cs.Project.Name + " / " + cs.Title
			}
		}
		writeJSON(w, 200, map[string]any{"Items": items, "Options": options})
		return
	}
	var req struct {
		Action    string
		Item      store.Schedule
		Confirmed bool
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&req) != nil {
		writeError(w, 400, "参数无效")
		return
	}
	a := req.Item
	if req.Action == "create" {
		if len(items) >= 50 || len(a.ID) < 8 || len(a.ID) > 80 || a.Revision != 0 {
			writeError(w, 400, "标识无效或已达50条")
			return
		}
		a.ID = auth.HashToken(u.ID + "/schedule/" + a.ID)
		a.History = nil
		a.Last = ""
		a.Enabled = true
	} else {
		found := false
		for _, old := range items {
			if old.ID == a.ID && old.Revision == a.Revision {
				found = true
				a = old
				break
			}
		}
		if !found {
			writeError(w, 409, "请刷新后重试")
			return
		}
		switch req.Action {
		case "pause", "delete":
			a.Enabled = false
		case "resume":
			a.Enabled = true
		case "edit":
			a.Name, a.At, a.Zone = req.Item.Name, req.Item.At, req.Item.Zone
			a.Weekdays, a.CatchUp, a.Steps = req.Item.Weekdays, req.Item.CatchUp, req.Item.Steps
			a.Enabled = true
		default:
			writeError(w, 400, "未知操作")
			return
		}
	}
	if a.Enabled {
		date, _ := latestSlot(a, time.Now())
		if !req.Confirmed || date == "" || len(a.Name) > 100 || strings.TrimSpace(a.Name) == "" || scheduleSecret.MatchString(a.Name) {
			writeError(w, 400, "请确认名称、时区和时间")
			return
		}
		if a.Last < date {
			a.Last = date
		}
		previous := append([]store.WorkflowStep(nil), a.Steps...)
		if !s.bindFlow(r.Context(), u, &a) {
			writeError(w, 403, "请检查本人项目、设备权限、命令、模型及依赖顺序")
			return
		}
		if req.Action == "resume" {
			for i, v := range previous {
				if v != a.Steps[i] {
					writeError(w, 409, "项目或模型已变化，请重新创建并确认")
					return
				}
			}
		}
	}
	if s.store.SaveSchedule(u.ID, a, req.Action == "delete", nil) != nil {
		writeError(w, 409, "计划已变化，请刷新")
		return
	}
	slog.Info("schedule change", "owner", u.ID, "id", a.ID, "action", req.Action)
	writeJSON(w, 200, true)
}

// Only a successful, explicit service observation can change health.
func inspectService(ctx context.Context, raw []byte, step *store.TaskStep, ai bool, analyze func(string) string) string {
	var out struct {
		Stdout, Stderr string
		Truncated      bool
	}
	if ctx.Err() != nil {
		return "已取消"
	}
	if json.Unmarshal(raw, &out) != nil || out.Truncated || strings.TrimSpace(out.Stderr) != "" {
		return "巡检结果不可用"
	}
	code := strings.TrimSpace(out.Stdout)
	switch code {
	case "UP":
		step.Health = "up"
		step.Summary = "服务健康"
		return ""
	case "DOWN", "TIMEOUT", "HTTP_5XX", "REFUSED", "TLS_ERROR":
		step.Health = "down"
		step.Summary = code
		if ai {
			step.Summary += " · " + analyze(code)
		}
		return "服务异常"
	default:
		return "巡检信号无效"
	}
}
