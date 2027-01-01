package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

// This connection is separate from /ws/agent: a slow viewer cannot block
// terminal traffic, policy changes, mouse commands or an emergency stop.
type videoJoin struct {
	id      string
	claimed atomic.Bool
	media   chan *websocket.Conn
	done    <-chan struct{}
}

func (s *Server) handleVideoUpload(w http.ResponseWriter, r *http.Request) {
	token := extractBearer(r.Header.Get("Authorization"))
	if token == "" || r.Header.Get("Origin") != "" {
		writeError(w, 401, "device authentication required")
		return
	}
	d, err := s.store.GetDeviceByTokenHash(r.Context(), auth.HashToken(token))
	if err != nil || d.RevokedAt != 0 || d.Paused || !guard.CanStreamScreen(d.Policy) {
		writeError(w, 403, "video forbidden")
		return
	}
	entry, _ := s.screenVideos.Load(d.ID)
	j, ok := entry.(*videoJoin)
	if !ok || j.id != r.Header.Get(proto.VideoSessionHeader) || !j.claimed.CompareAndSwap(false, true) {
		writeError(w, 403, "no matching video session")
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(proto.VideoFrameLimit)
	select {
	case j.media <- conn:
		<-j.done
	case <-j.done:
	case <-r.Context().Done():
	}
}

func (s *Server) handleScreenVideo(w http.ResponseWriter, r *http.Request) {
	d, ok := s.canPreviewDevice(w, r)
	if !ok {
		return
	}
	u := currentUser(r)
	g := s.hub.GetInputGrant(d.ID)
	q := r.URL.Query()
	grant, _ := strconv.ParseInt(q.Get("grant"), 10, 64)
	if r.Header.Get("Origin") == "" || g == nil || !g.Active || g.UserID != u.ID || g.GrantedAt != grant || d.Paused || !guard.CanStreamScreen(d.Policy) {
		writeError(w, 403, "实时视频需要有效的本人控制授权和免逐次审批的截屏权限")
		return
	}
	monitor, _ := strconv.Atoi(q.Get("monitor"))
	width, _ := strconv.Atoi(q.Get("width"))
	req := proto.VideoRequest{DeviceID: d.ID, UserID: u.ID, ExpiresAt: g.ExpiresAt, Monitor: monitor, MaxWidth: width}
	if !req.Valid() || !s.hub.SupportsTool(d.ID, proto.ToolScreenCapture) || !s.hub.SupportsTool(d.ID, proto.ScreenVideoCapability) {
		writeError(w, 409, "视频模式不可用")
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), time.UnixMilli(g.ExpiresAt))
	defer cancel()
	join := &videoJoin{id: auth.NewID("video"), media: make(chan *websocket.Conn), done: ctx.Done()}
	if _, busy := s.screenVideos.LoadOrStore(d.ID, join); busy {
		writeError(w, 409, "设备已有视频会话")
		return
	}
	defer s.screenVideos.Delete(d.ID)
	viewer, err := websocket.Accept(w, r, nil) // same-origin browser only
	if err != nil {
		return
	}
	defer viewer.CloseNow()
	viewer.SetReadLimit(1)
	var frames int64
	audit := func(event string) error {
		auditCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer stop()
		now := time.Now().UnixMilli()
		args, _ := json.Marshal(map[string]any{"event": event, "monitor": monitor, "max_width": width, "frames": frames, "granted_at": grant})
		row := &store.ToolCallRecord{ID: auth.NewID("call"), UserID: u.ID, DeviceID: d.ID, Tool: proto.ScreenVideoCapability, Args: args, RiskLevel: proto.RiskHigh, Status: proto.CallStatusSucceeded, StartedAt: now, FinishedAt: now, CreatedAt: now}
		row.ArgsHash, _ = proto.ComputeArgsHash(row.ID, d.ID, row.Tool, args)
		return s.store.CreateToolCall(auditCtx, row)
	}
	if audit("requested") != nil {
		return
	}
	defer audit("ended")
	defer cancel() // tear down the upload before touching storage on exit

	// One acknowledgement per decoded frame. Forward no other browser data to
	// the device. A fixed window bounds the backlog, including TCP buffers.
	pending := make(chan *websocket.Conn, proto.VideoWindow)
	go func() {
		defer cancel()
		for {
			typ, p, err := viewer.Read(ctx)
			if err != nil || typ != websocket.MessageText || string(p) != "+" {
				return
			}
			select {
			case media := <-pending:
				if media.Write(ctx, websocket.MessageText, p) != nil {
					return
				}
			default:
				return
			}
		}
	}()
	live, err := s.hub.BeginScreenVideo(ctx, join.id, req, grant)
	if err != nil {
		return
	}
	hash, _ := ctx.Value(ctxSessionHashKey).(string)
	authorized := func() bool {
		if !live() {
			return false
		}
		user, _, err := s.store.GetUserBySessionTokenHash(ctx, hash, time.Now().UnixMilli())
		if err != nil || user.ID != u.ID {
			return false
		}
		dev, err := s.store.GetDeviceByID(ctx, d.ID)
		if err != nil || dev.RevokedAt != 0 || dev.Paused || !guard.CanStreamScreen(dev.Policy) || dev.Policy.ScreenCaptureOwnerOnly && user.ID != dev.OwnerID && user.Role != "admin" {
			return false
		}
		role, ok := s.store.GetUserDeviceRole(ctx, user, dev)
		return ok && role.CanOperate() && live()
	}
	var media *websocket.Conn
	select {
	case media = <-join.media:
	case <-time.After(8 * time.Second):
		return
	case <-ctx.Done():
		return
	}
	if !authorized() || media.Write(ctx, websocket.MessageText, []byte("start")) != nil {
		return
	}
	var info proto.VideoInfo
	first, stop := context.WithTimeout(ctx, 5*time.Second)
	err = wsjson.Read(first, media, &info)
	stop()
	if err != nil || !info.Valid(req) || !authorized() || audit("started") != nil || wsjson.Write(ctx, viewer, info) != nil {
		return
	}
	for {
		read, finish := context.WithTimeout(ctx, 4*time.Second)
		kind, data, err := media.Read(read)
		finish()
		if err != nil || kind != websocket.MessageBinary || len(data) < 5 || !authorized() {
			return
		}
		select {
		case pending <- media:
		default:
			return
		}
		write, done := context.WithTimeout(ctx, time.Second)
		err = viewer.Write(write, websocket.MessageBinary, data)
		done()
		if err != nil {
			return
		}
		frames++
	}
}
