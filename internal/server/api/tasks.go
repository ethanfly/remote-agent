package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
)

const taskLimit = 2

type taskQueue struct {
	sync.Mutex
	active     map[string]*store.Task
	timer      *time.Timer
	recovering bool
}

func (s *Server) startTasks() {
	s.tasks.active = make(map[string]*store.Task)
	s.tasks.recovering = true
	s.dispatchTasks()
}

func (s *Server) dispatchTasks() {
	q := &s.tasks
	q.Lock()
	defer q.Unlock()
	if q.timer != nil {
		q.timer.Stop()
		q.timer = nil
	}
	retry := func() { q.timer = time.AfterFunc(time.Second, s.dispatchTasks) }
	if q.recovering {
		interrupted, err := s.store.Tasks("", "", "")
		if err != nil {
			retry()
			return
		}
		for i := range interrupted {
			if q.active[interrupted[i].ID] != nil {
				continue
			}
			if s.store.SaveTask(&interrupted[i], "confirm", "服务中断，当前步骤可能已产生副作用，请核查会话后确认或取消") != nil {
				retry()
				return
			}
		}
		q.recovering = false
	}
	if len(q.active) >= taskLimit {
		return
	}
	queue, err := s.store.Tasks("", "queued", "")
	if err != nil {
		retry()
		return
	}
	for i := range queue {
		if len(q.active) >= taskLimit {
			return
		}
		t := &queue[i]
		ctx, finish := s.coord.BeginTurn(t.Session)
		if finish == nil {
			if q.timer == nil {
				retry()
			}
			continue
		}
		if err := s.store.SaveTask(t, "running", fmt.Sprintf("开始第 %d 步", t.Done+1)); err != nil {
			finish()
			retry()
			return
		}
		q.active[t.ID] = t
		go s.runTask(ctx, finish, t)
	}
}

func (s *Server) executeStep(ctx context.Context, t store.Task) string {
	u, err := s.store.GetUserByID(ctx, t.Owner)
	if err != nil {
		return "用户不可用"
	}
	cs, err := s.store.GetChatSession(ctx, t.Session)
	if err != nil || cs.UserID != u.ID {
		return "会话不可用"
	}
	device, err := s.store.GetDeviceByID(ctx, cs.DeviceID)
	if err != nil {
		return "设备不可用"
	}
	if role, ok := s.store.GetUserDeviceRole(ctx, u, device); !ok || !role.CanOperate() {
		return "设备操作权限不足"
	}
	if !cs.Project.Valid(device) {
		return "项目目录授权失效"
	}
	m, err := s.coord.ResolveModel(ctx, t.Input.ModelID)
	if err != nil || m == nil || m.Model != t.Input.Model || m.BaseURL != t.Input.URL || m.ProfileID != t.Input.ModelID {
		return "原模型配置不可用"
	}
	if !s.coord.RunAgentTurnWithAttachments(ctx, u, device, cs, t.Input.Steps[t.Done], m.ProfileID, nil, agent.Route{Primary: m}) {
		return "执行失败，请核查会话和工具记录"
	}
	return ""
}

func (s *Server) runTask(ctx context.Context, finish func(), t *store.Task) {
	q := &s.tasks
	q.Lock()
	snapshot := *t
	q.Unlock()
	reason := s.executeStep(ctx, snapshot)
	q.Lock()
	next := *t
	state := "failed"
	switch {
	case t.State == "cancelling" || ctx.Err() != nil:
		state, reason = "cancelled", "已停止，请核查已执行的操作"
	case reason == "":
		next.Done++
		state, reason = "queued", fmt.Sprintf("第 %d 步完成，已保存检查点", next.Done)
		if next.Done == next.Total {
			state = "completed"
		} else if t.State == "pausing" {
			state = "paused"
			reason += "，已暂停"
		}
	}
	finish()
	if err := s.store.SaveTask(&next, state, reason); err != nil {
		q.recovering = true
		slog.Error("task checkpoint failed", "task", t.ID, "err", err)
	}
	delete(q.active, t.ID)
	q.Unlock()
	s.dispatchTasks()
}

func taskTransition(state, action string) string {
	switch action {
	case "pause":
		if state == "queued" {
			return "paused"
		}
		if state == "running" {
			return "pausing"
		}
	case "resume":
		if state == "paused" {
			return "queued"
		}
	case "retry":
		if state == "failed" {
			return "queued"
		}
	case "confirm":
		if state == "confirm" {
			return "queued"
		}
	case "cancel":
		switch state {
		case "running", "pausing":
			return "cancelling"
		case "queued", "paused", "confirm", "failed":
			return "cancelled"
		}
	}
	return ""
}

func (s *Server) handleTasks(w http.ResponseWriter, r *http.Request) {
	owner := currentUser(r).ID
	if r.Method == http.MethodGet {
		list, err := s.store.Tasks(owner, r.URL.Query().Get("state"), "")
		if err != nil {
			writeError(w, 500, "读取任务失败")
			return
		}
		writeJSON(w, 200, list)
		return
	}
	var req struct {
		Action, ID, Session, ModelID, Key string
		Revision                          int64
		Steps                             []string
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&req) != nil {
		writeError(w, 400, "任务参数无效")
		return
	}
	q := &s.tasks
	q.Lock()
	defer q.Unlock()
	var t store.Task
	var state, reason string
	if req.Action == "create" {
		if len(req.Key) < 8 || len(req.Key) > 80 || len(req.Steps) < 1 || len(req.Steps) > 20 || len(req.ModelID) > 128 {
			writeError(w, 400, "请提交 1–20 条指令及请求标识")
			return
		}
		for _, step := range req.Steps {
			if strings.TrimSpace(step) == "" {
				writeError(w, 400, "指令为空")
				return
			}
		}
		cs, _, role, ok := s.loadSessionAccess(w, r, req.Session)
		if !ok {
			return
		}
		if cs.UserID != owner || !role.CanOperate() {
			writeError(w, 403, "需要本人会话及操作权限")
			return
		}
		id := "task_" + auth.HashToken(owner+"/"+req.Key)
		existing, err := s.store.Tasks(owner, "", id)
		if err != nil {
			writeError(w, 500, "查询失败")
			return
		}
		if len(existing) > 0 {
			writeJSON(w, 200, existing[0])
			return
		}
		if cs.Project != nil {
			req.ModelID = cs.Project.Model
		}
		m, err := s.coord.ResolveModel(r.Context(), req.ModelID)
		if err != nil || m == nil {
			writeError(w, 400, "请选择有效模型")
			return
		}
		t = store.Task{ID: id, Owner: owner, Session: cs.ID, Title: cs.Title, Created: time.Now().UnixMilli(), Total: len(req.Steps), Input: store.TaskInput{Steps: req.Steps, ModelID: m.ProfileID, Model: m.Model, URL: m.BaseURL}}
		state, reason = "queued", "已排队"
	} else {
		if req.ID == "" {
			writeError(w, 400, "需要任务标识")
			return
		}
		list, err := s.store.Tasks(owner, "", req.ID)
		if err != nil {
			writeError(w, 500, "读取失败")
			return
		}
		if len(list) != 1 {
			writeError(w, 404, "任务不存在")
			return
		}
		t = list[0]
		state = taskTransition(t.State, req.Action)
		if state == "" || req.Revision != t.Revision {
			writeError(w, 409, "状态已变更，请刷新")
			return
		}
		reason = map[string]string{"pause": "请求暂停", "resume": "继续排队", "cancel": "请求取消", "retry": "用户确认重试", "confirm": "用户确认重跑中断步骤"}[req.Action]
	}
	if err := s.store.SaveTask(&t, state, reason); err != nil {
		writeError(w, 500, "任务保存失败")
		return
	}
	if active := q.active[t.ID]; active != nil {
		active.State, active.Revision, active.Log = t.State, t.Revision, t.Log
		if state == "cancelling" {
			s.coord.StopTurn(t.Session)
		}
	}
	writeJSON(w, 200, t)
	go s.dispatchTasks()
}
