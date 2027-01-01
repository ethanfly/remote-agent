package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func videoCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func videoFixture(t *testing.T, ctx context.Context, extra http.Handler) (*Server, *httptest.Server, *store.Device, <-chan struct{}) {
	t.Helper()
	db, err := store.Open(ctx, "sqlite://:memory:")
	videoCheck(t, err)
	t.Cleanup(func() { db.Close() })
	for _, id := range []string{"operator", "other"} {
		videoCheck(t, db.CreateUser(ctx, &store.User{ID: id, Username: id, Role: "admin"}))
		videoCheck(t, db.CreateUserSession(ctx, &store.UserSession{ID: id, UserID: id, TokenHash: auth.HashToken(id), ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}))
	}
	_, err = db.RawDB().ExecContext(ctx, `INSERT INTO devices (id,owner_id,name,hostname,os,arch,version,shell,token_hash,allowed_roots_json,policy_json,status,paused,last_seen_at,created_at,revoked_at) VALUES ('dev','operator','pc','','windows','amd64','','',?,'[]','{"allow_remote_input":true,"auto_approve_read":true,"require_local_high_risk":true}','offline',0,0,1,0)`, auth.HashToken("device-token"))
	videoCheck(t, err)
	d, err := db.GetDeviceByID(ctx, "dev")
	videoCheck(t, err)
	s := &Server{cfg: &config.Config{}, store: db, hub: hub.New(db, "test", nil), logger: slog.Default()}
	active := make(chan struct{}, 1)
	s.hub.SetEventHooks(hub.EventHooks{OnInputControlChange: func(_ *store.Device, g *hub.InputGrant) {
		if g != nil && g.Active {
			active <- struct{}{}
		}
	}})
	router := s.buildRouter()
	if extra != nil {
		router.Mount("/probe", extra)
	}
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	return s, ts, d, active
}

func TestScreenVideoRelay(t *testing.T) {
	for _, end := range []string{"policy", "session", "revoke", "renew", "reconnect", "viewer", "overflow", "extra_ack", "invalid_ack"} {
		t.Run(end, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			s, ts, d, active := videoFixture(t, ctx, nil)
			base := "ws" + strings.TrimPrefix(ts.URL, "http")
			dial := func(path string, headers http.Header, want int) *websocket.Conn {
				t.Helper()
				c, res, err := websocket.Dial(ctx, base+path, &websocket.DialOptions{HTTPHeader: headers})
				if res == nil || res.StatusCode != want {
					t.Fatalf("%s: want %d: %v, %v", path, want, res, err)
				}
				if want == 101 {
					videoCheck(t, err)
					t.Cleanup(func() { c.CloseNow() })
				}
				return c
			}
			agentHeaders := http.Header{"Authorization": {"Bearer device-token"}}
			agent := dial("/ws/agent", agentHeaders, 101)
			send := func(kind string, data any) {
				t.Helper()
				f, err := proto.NewFrame(kind, "", "", 0, data)
				videoCheck(t, err)
				videoCheck(t, wsjson.Write(ctx, agent, f))
			}
			read := func(kind string) proto.Frame {
				t.Helper()
				var f proto.Frame
				videoCheck(t, wsjson.Read(ctx, agent, &f))
				if f.Type != kind {
					t.Fatalf("want %s, got %s", kind, f.Type)
				}
				return f
			}
			send(proto.FrameRegister, proto.RegisterPayload{Capabilities: []string{proto.ToolScreenCapture, proto.ScreenVideoCapability}})
			read(proto.FrameRegistered)
			g, err := s.hub.GrantInputControl(ctx, d, "operator", "Operator", time.Minute, false)
			videoCheck(t, err)
			read(proto.FrameInputControl)
			path := fmt.Sprintf("/api/v1/devices/dev/screen-video?monitor=2&width=1920&grant=%d", g.GrantedAt)
			browser := http.Header{"Origin": {ts.URL}, "Cookie": {sessionCookieName + "=operator"}}
			dial(path, browser, 403) // still awaiting confirmation
			send(proto.FrameInputControl, proto.InputControlPayload{State: proto.InputControlActive, UserID: g.UserID, ExpiresAt: g.ExpiresAt})
			select {
			case <-active:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			dial(path+"1", browser, 403)
			dial(path, http.Header{"Origin": {ts.URL}, "Cookie": {sessionCookieName + "=other"}}, 403)
			dial(path, http.Header{"Origin": {"https://other.invalid"}, "Cookie": {sessionCookieName + "=operator"}}, 403)
			viewer := dial(path, browser, 101)
			invite := read(proto.FrameScreenVideo)
			var request proto.VideoRequest
			videoCheck(t, json.Unmarshal(invite.Payload, &request))
			if !request.Valid() || request.Monitor != 2 || request.UserID != g.UserID || request.ExpiresAt != g.ExpiresAt {
				t.Fatal(request)
			}
			dial(path, browser, 409)
			dial("/ws/agent/video", nil, 401)
			dial("/ws/agent/video", agentHeaders, 403)
			h := agentHeaders.Clone()
			h.Set(proto.VideoSessionHeader, invite.ID)
			media := dial("/ws/agent/video", h, 101)
			dial("/ws/agent/video", h, 403) // single use
			_, hello, err := media.Read(ctx)
			videoCheck(t, err)
			if string(hello) != "start" {
				t.Fatal(string(hello))
			}
			info := proto.VideoInfo{Monitor: 2, Monitors: 2, Width: 2560, Height: 1440, OriginX: -2560, OutWidth: 1920, OutHeight: 1080}
			videoCheck(t, wsjson.Write(ctx, media, info))
			var got proto.VideoInfo
			videoCheck(t, wsjson.Read(ctx, viewer, &got))
			if got != info {
				t.Fatal(got)
			}
			payload := []byte("private-screen-data")
			videoCheck(t, media.Write(ctx, websocket.MessageBinary, payload))
			kind, data, err := viewer.Read(ctx)
			videoCheck(t, err)
			if kind != websocket.MessageBinary || !bytes.Equal(data, payload) {
				t.Fatal("video packet changed")
			}
			videoCheck(t, viewer.Write(ctx, websocket.MessageText, []byte("+")))
			_, ack, err := media.Read(ctx)
			videoCheck(t, err)
			if string(ack) != "+" {
				t.Fatal("no credit")
			}
			switch end {
			case "policy":
				_, err = s.store.RawDB().ExecContext(ctx, `UPDATE devices SET policy_json='{"allow_remote_input":true,"full_control":true,"screen_capture_approval":true}'`)
				videoCheck(t, err)
			case "session":
				videoCheck(t, s.store.DeleteUserSession(ctx, auth.HashToken("operator")))
			case "revoke":
				s.hub.RevokeInputControl(ctx, d.ID, "operator", "stop")
			case "renew":
				// Even the same user must not inherit an earlier stream.
				_, err = s.hub.GrantInputControl(ctx, d, g.UserID, "Operator", 2*time.Minute, false)
				videoCheck(t, err)
				read(proto.FrameInputControl)
			case "reconnect":
				dial("/ws/agent", agentHeaders, 101)
			case "viewer":
				viewer.CloseNow()
			case "overflow":
				// A slow or broken decoder cannot accumulate unbounded video.
				for i := 0; i < proto.VideoWindow; i++ {
					videoCheck(t, media.Write(ctx, websocket.MessageBinary, payload))
					_, got, err := viewer.Read(ctx)
					videoCheck(t, err)
					if !bytes.Equal(got, payload) {
						t.Fatal("wrong in-window packet")
					}
				}
			case "extra_ack", "invalid_ack":
				ack := "+"
				if end == "invalid_ack" {
					ack = "?"
				}
				videoCheck(t, viewer.Write(ctx, websocket.MessageText, []byte(ack)))
			}
			if end != "viewer" {
				if end != "extra_ack" && end != "invalid_ack" {
					_ = media.Write(ctx, websocket.MessageBinary, payload)
				}
				if _, _, err = viewer.Read(ctx); err == nil || ctx.Err() != nil {
					t.Fatalf("viewer still receiving after %s: %v", end, err)
				}
			}
			if _, _, err = media.Read(ctx); err == nil || ctx.Err() != nil {
				t.Fatalf("media still open after %s: %v", end, err)
			}
			var audit string
			videoCheck(t, s.store.RawDB().QueryRowContext(ctx, `SELECT group_concat(args_json) FROM tool_calls WHERE tool=?`, proto.ScreenVideoCapability).Scan(&audit))
			if !strings.Contains(audit, "started") || strings.Contains(audit, string(payload)) || strings.Contains(audit, invite.ID) {
				t.Fatalf("audit: %s", audit)
			}
		})
	}
}
