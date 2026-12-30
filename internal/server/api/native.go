package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/ethanfly/remote-agent/internal/agent/localagents"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
	"github.com/go-chi/chi/v5"
	"io"
	"net/http"
	"sync"
	"time"
)

type nativeRuns struct {
	sync.Mutex
	runs map[string]*nativeRun
}
type nativeState struct {
	Status   string
	Done     bool
	Previous string
	localagents.Answer
}
type nativeRun struct {
	nativeState
	provider      localagents.Provider
	root, session string
	digest        [32]byte
	cancel        context.CancelFunc
	done          chan struct{}
	finished      time.Time
}

func nativeAllowed(u *store.User, d *store.Device, root string) bool {
	project := store.Project{Name: "chat", Root: root}
	return d != nil && u != nil && u.ID == d.OwnerID && d.Policy.AgentCenterOwner == u.ID && !d.Paused && d.RevokedAt == 0 && d.Status != "revoked" && root != "" && project.Valid(d)
}
func nativeKey(u *store.User, d *store.Device, key string) string {
	return fmt.Sprintf("native_%x", sha256.Sum256([]byte(u.ID+"/"+d.ID+"/"+key)))
}
func (s *Server) startNative(parent context.Context, u *store.User, d *store.Device, q localagents.Chat, key string) *nativeRun {
	if !nativeAllowed(u, d, q.Root) || q.Device != d.ID || !q.Valid() {
		return nil
	}
	args, _ := json.Marshal(q)
	digest := sha256.Sum256(args)
	n := &s.native
	n.Lock()
	defer n.Unlock()
	if n.runs == nil {
		n.runs = make(map[string]*nativeRun)
	}
	if old := n.runs[key]; old != nil {
		if old.digest == digest {
			return old
		}
		return nil
	}
	if !s.hub.SupportsTool(d.ID, proto.AgentChat) || !s.hub.IsOnline(d.ID) {
		return nil
	}
	session := d.ID + "/" + q.ID
	for k, r := range n.runs {
		if r.finished.IsZero() && q.ID != "" && r.session == session {
			return nil
		}
		if !r.finished.IsZero() && time.Since(r.finished) > time.Hour {
			delete(n.runs, k)
		}
	}
	if len(n.runs) >= 512 {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	initialStatus := "正在发送"
	if d.Policy.RequireLocalHighRisk {
		initialStatus = "等待设备确认"
	} else if !d.Policy.FullControl {
		initialStatus = "等待审批"
	}
	run := &nativeRun{provider: q.Provider, root: q.Root, session: session, digest: digest, cancel: cancel, done: make(chan struct{}), nativeState: nativeState{Status: initialStatus}}
	n.runs[key] = run
	go func() {
		defer cancel()
		rec, err := s.coord.AgentChat(ctx, u, d, args, key, func(text string) {
			n.Lock()
			defer n.Unlock()
			if run.finished.IsZero() && len(text) <= 128<<10 {
				run.Status = "回答中"
				run.Text = text
			}
		})
		latest, e := s.store.GetDeviceByID(context.Background(), d.ID)
		n.Lock()
		defer n.Unlock()
		defer close(run.done)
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
		case err != nil || rec == nil || rec.Status != proto.CallStatusSucceeded || json.Unmarshal(rec.RawOutput, &answer) != nil || len(answer.ID) != 64 || q.ID != "" && answer.ID != q.ID:
			run.Status = "执行失败，请检查审批、CLI、登录和会话目录"
		default:
			run.Status = "已完成"
			run.Answer = answer
		}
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
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || len(in.Key) < 12 || len(in.Key) > 100 || !localagents.ValidSessionID(in.Key) {
		writeError(w, 400, "请求无效")
		return
	}
	if !nativeAllowed(u, d, in.Root) {
		writeError(w, 403, "仅限本人已授权目录")
		return
	}
	key := nativeKey(u, d, in.Key)
	in.Device = d.ID
	switch in.Action {
	case "start":
		if s.startNative(context.Background(), u, d, in.Chat, key) == nil {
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
	if run == nil || run.root != in.Root || (in.Provider != "" && in.Provider != run.provider) {
		s.native.Unlock()
		writeError(w, 404, "记录已过期，请查询原生历史")
		return
	}
	if in.Action == "stop" {
		run.cancel()
	}
	state := run.nativeState
	s.native.Unlock()
	writeJSON(w, 200, state)
}
