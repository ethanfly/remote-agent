package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ethanfly/remote-agent/internal/agent/localagents"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

type nativeRuns struct {
	sync.Mutex
	runs map[string]*nativeRun
}
type nativeState struct {
	Status   string                     `json:"Status"`
	Done     bool                       `json:"Done"`
	Previous string                     `json:"Previous"`
	Steps    []localagents.ProgressStep `json:"Steps,omitempty"`
	Error    string                     `json:"Error,omitempty"`
	Key      string                     `json:"Key,omitempty"`
	Active   bool                       `json:"Active,omitempty"`
	localagents.Answer
}
type nativeRun struct {
	nativeState
	userID    string
	deviceID  string
	clientKey string
	provider  localagents.Provider
	root      string
	sessionID string
	digest    [32]byte
	cancel    context.CancelFunc
	done      chan struct{}
	finished  time.Time
}

func cloneNativeState(st nativeState) nativeState {
	if len(st.Steps) > 0 {
		cp := make([]localagents.ProgressStep, len(st.Steps))
		copy(cp, st.Steps)
		st.Steps = cp
	}
	return st
}

func upsertProgressStep(steps []localagents.ProgressStep, step localagents.ProgressStep) []localagents.ProgressStep {
	if step.ID != "" {
		for i := range steps {
			if steps[i].ID == step.ID && steps[i].Kind == step.Kind {
				steps[i] = step
				return steps
			}
		}
	}
	if len(steps) >= 24 {
		steps = append(steps[:0], steps[1:]...)
	}
	return append(steps, step)
}

func formatNativeFailure(rec *store.ToolCallRecord, err error) string {
	if rec != nil {
		if rec.Status == proto.CallStatusTimeout {
			return "执行超时，请检查本机 Agent 响应或重试"
		}
		if msg := strings.TrimSpace(rec.ErrorText); msg != "" && msg != "agent probe failed" {
			return msg
		}
		if rec.Status == proto.CallStatusDenied {
			return "审批未通过或被设备策略拒绝"
		}
	}
	if err != nil {
		if msg := strings.TrimSpace(localagents.Clean(err.Error(), 160)); msg != "" {
			return msg
		}
	}
	return "执行失败，请检查审批、CLI、登录和会话目录"
}

func (s *Server) publishNativeEvent(userID, deviceID string, provider localagents.Provider, root, sessionID, clientKey string, st nativeState) {
	if s.broker == nil || userID == "" {
		return
	}
	st = cloneNativeState(st)
	st.Key = clientKey
	st.Active = !st.Done
	s.broker.PublishUser(userID, "native_chat", map[string]any{
		"device":     deviceID,
		"provider":   provider,
		"root":       root,
		"session_id": sessionID,
		"key":        clientKey,
		"state":      st,
	})
}

func nativeAllowed(u *store.User, d *store.Device, root string) bool {
	project := store.Project{Name: "chat", Root: root}
	return d != nil && u != nil && u.ID == d.OwnerID && d.Policy.AgentCenterOwner == u.ID && !d.Paused && d.RevokedAt == 0 && d.Status != "revoked" && root != "" && project.Valid(d)
}
func nativeKey(u *store.User, d *store.Device, key string) string {
	return fmt.Sprintf("native_%x", sha256.Sum256([]byte(u.ID+"/"+d.ID+"/"+key)))
}

// Before the CLI reports the ID, active lookups identify the turn by its
// device, provider and directory. Two starts in this slot would be ambiguous.
func (r *nativeRun) occupies(q localagents.Chat) bool {
	if !r.finished.IsZero() || r.deviceID != q.Device || r.sessionID != q.ID {
		return false
	}
	if q.ID != "" {
		return true
	}
	if r.provider != q.Provider {
		return false
	}
	// The device OS can differ from the server's. Fold only validated
	// drive paths, and only for exclusion, never for granting access.
	if len(q.Root) >= 2 && q.Root[1] == ':' && q.Root[0] != '/' {
		windowsPath := func(p string) string { return path.Clean(strings.ReplaceAll(p, `\`, "/")) }
		return strings.EqualFold(windowsPath(r.root), windowsPath(q.Root))
	}
	return path.Clean(r.root) == path.Clean(q.Root)
}

func (s *Server) startNative(parent context.Context, u *store.User, d *store.Device, q localagents.Chat, clientKey string) *nativeRun {
	if !nativeAllowed(u, d, q.Root) || q.Device != d.ID || !q.Valid() {
		return nil
	}
	key := nativeKey(u, d, clientKey)
	args, _ := json.Marshal(q)
	digest := sha256.Sum256(args)
	n := &s.native
	n.Lock()
	if n.runs == nil {
		n.runs = make(map[string]*nativeRun)
	}
	if old := n.runs[key]; old != nil {
		n.Unlock()
		if old.digest == digest {
			return old
		}
		return nil
	}
	if !s.hub.SupportsTool(d.ID, proto.AgentChat) || !s.hub.IsOnline(d.ID) {
		n.Unlock()
		return nil
	}
	for k, r := range n.runs {
		if r.occupies(q) {
			n.Unlock()
			return nil
		}
		if !r.finished.IsZero() && time.Since(r.finished) > time.Hour {
			delete(n.runs, k)
		}
	}
	if len(n.runs) >= 512 {
		n.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	initialStatus := "正在发送"
	if d.Policy.RequireLocalHighRisk {
		initialStatus = "等待设备确认"
	} else if !d.Policy.FullControl {
		initialStatus = "等待审批"
	}
	run := &nativeRun{
		userID:      u.ID,
		deviceID:    d.ID,
		clientKey:   clientKey,
		provider:    q.Provider,
		root:        q.Root,
		sessionID:   q.ID,
		digest:      digest,
		cancel:      cancel,
		done:        make(chan struct{}),
		nativeState: nativeState{Status: initialStatus, Previous: q.ID},
	}
	n.runs[key] = run
	initSnap := cloneNativeState(run.nativeState)
	n.Unlock()
	s.publishNativeEvent(u.ID, d.ID, q.Provider, q.Root, q.ID, clientKey, initSnap)

	go func() {
		defer cancel()
		rec, err := s.coord.AgentChatStream(ctx, u, d, args, key, func(stream, data string) {
			var snap nativeState
			changed := false
			n.Lock()
			if run.finished.IsZero() {
				if stream == "progress" {
					var step localagents.ProgressStep
					if json.Unmarshal([]byte(data), &step) == nil && step.Title != "" {
						run.Steps = upsertProgressStep(run.Steps, step)
						if run.Text == "" && step.Kind == "tool" {
							run.Status = "执行工具 · " + step.Title
						} else if run.Text == "" && step.Kind == "plan" {
							run.Status = "规划中 · " + step.Title
						}
						snap = cloneNativeState(run.nativeState)
						changed = true
					}
				} else if len(data) <= 128<<10 {
					run.Status = "回答中"
					run.Text = data
					snap = cloneNativeState(run.nativeState)
					changed = true
				}
			}
			n.Unlock()
			if changed {
				s.publishNativeEvent(u.ID, d.ID, q.Provider, q.Root, q.ID, clientKey, snap)
			}
		})
		latest, e := s.store.GetDeviceByID(context.Background(), d.ID)
		n.Lock()
		run.finished = time.Now()
		time.AfterFunc(time.Hour, func() {
			n.Lock()
			defer n.Unlock()
			if n.runs[key] == run {
				delete(n.runs, key)
			}
		})
		run.Done = true
		run.Previous = q.ID
		var answer localagents.Answer
		switch {
		case ctx.Err() != nil:
			run.Status = "已停止"
		case e != nil || !nativeAllowed(u, latest, q.Root):
			run.nativeState = nativeState{Status: "已撤权", Done: true}
		case err != nil || rec == nil || rec.Status != proto.CallStatusSucceeded:
			reason := formatNativeFailure(rec, err)
			run.Status = reason
			run.Error = reason
		case json.Unmarshal(rec.RawOutput, &answer) != nil || !localagents.ValidHistoryID(answer.ID) || q.ID != "" && answer.ID != q.ID:
			run.Status = "执行完成但原生会话校验失败，请刷新历史记录"
			run.Error = run.Status
		default:
			run.Status = "已完成"
			run.Answer = answer
		}
		finalSnap := cloneNativeState(run.nativeState)
		close(run.done)
		n.Unlock()
		s.publishNativeEvent(u.ID, d.ID, q.Provider, q.Root, q.ID, clientKey, finalSnap)
	}()
	return run
}
func (s *Server) handleNative(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := currentUser(r)
	d, _, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	var in struct {
		localagents.Chat
		Action, Key string
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "请求无效")
		return
	}
	if in.Action != "active" && (len(in.Key) < 12 || len(in.Key) > 100 || !localagents.ValidSessionID(in.Key)) {
		writeError(w, 400, "请求无效")
		return
	}
	if !nativeAllowed(u, d, in.Root) {
		writeError(w, 403, "仅限本人已授权目录")
		return
	}
	if in.Action == "active" {
		if _, err := localagents.Lookup(in.Provider); err != nil || in.ID != "" && !localagents.ValidHistoryID(in.ID) {
			writeError(w, 400, "请求无效")
			return
		}
		s.native.Lock()
		for _, r := range s.native.runs {
			if r.finished.IsZero() && r.userID == u.ID && r.deviceID == d.ID && r.provider == in.Provider && r.root == in.Root && r.sessionID == in.ID {
				state := cloneNativeState(r.nativeState)
				state.Key = r.clientKey
				state.Active = true
				s.native.Unlock()
				writeJSON(w, 200, state)
				return
			}
		}
		s.native.Unlock()
		writeJSON(w, 200, nativeState{Active: false})
		return
	}
	key := nativeKey(u, d, in.Key)
	in.Device = d.ID
	switch in.Action {
	case "start":
		if s.startNative(context.Background(), u, d, in.Chat, in.Key) == nil {
			writeError(w, 409, "请检查参数、设备在线状态、版本或会话占用")
			return
		}
	case "status", "stop":
	default:
		writeError(w, 400, "操作无效")
		return
	}
	s.native.Lock()
	run := s.native.runs[key]
	// Older clients omit the ID. A new conversation starts without one, but
	// after a reconnect the caller may already know its verified result ID.
	if run == nil || run.root != in.Root || (in.Provider != "" && in.Provider != run.provider) ||
		(in.ID != "" && in.ID != run.sessionID && !(run.Done && in.ID == run.ID)) {
		s.native.Unlock()
		writeError(w, 404, "记录已过期，请查询原生历史")
		return
	}
	if in.Action == "stop" {
		run.cancel()
	}
	state := cloneNativeState(run.nativeState)
	state.Key = run.clientKey
	state.Active = run.finished.IsZero()
	s.native.Unlock()
	writeJSON(w, 200, state)
}
