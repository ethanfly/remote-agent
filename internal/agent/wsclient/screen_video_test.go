package wsclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/internal/agent/executor"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

// Exercise the daemon's real pacing and cancellation without opening a desktop.
type testVideo struct {
	frames       atomic.Int32
	closed       atomic.Int32
	beforeReturn func()
}

func (*testVideo) Info() proto.VideoInfo {
	return proto.VideoInfo{Width: 1280, Height: 720, OutWidth: 1280, OutHeight: 720, Monitor: 1, Monitors: 1}
}

func (v *testVideo) Next() ([]byte, error) {
	i := v.frames.Add(1)
	if v.beforeReturn != nil {
		v.beforeReturn()
	}
	return []byte{0, 0, 1, 0x65, byte(i)}, nil
}

func (v *testVideo) Close() { v.closed.Add(1) }

func TestScreenVideoSender(t *testing.T) {
	for _, end := range []string{"stalled", "cancel", "revoke_during_capture"} {
		t.Run(end, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			parent, cancel := context.WithCancel(ctx)
			defer cancel()
			peer := make(chan *websocket.Conn, 1)
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/ws/agent/video" || r.Header.Get(proto.VideoSessionHeader) != "once" || r.Header.Get("Authorization") != "Bearer local" {
					t.Error("wrong endpoint or media credentials")
					return
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				peer <- conn
				<-ctx.Done()
				conn.CloseNow()
			}))
			t.Cleanup(ts.Close)
			p := proto.DefaultDevicePolicy()
			p.AllowRemoteInput = true
			g := guard.New(nil, p)
			c := New(&config.Config{ServerURL: ts.URL, DeviceID: "local", DisableDirectIP: true}, "local", "test", g, executor.New(g), Hooks{}, nil)
			r := proto.VideoRequest{DeviceID: "local", UserID: "owner", ExpiresAt: time.Now().Add(time.Minute).UnixMilli(), MaxWidth: 1280, Monitor: 1}
			c.grantInputControl(proto.InputControlPayload{UserID: r.UserID, ExpiresAt: r.ExpiresAt})
			defer c.RevokeInputGrant("cleanup")
			v := &testVideo{}
			if end == "revoke_during_capture" {
				v.beforeReturn = func() { c.RevokeInputGrant("stop") }
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				c.streamScreen(parent, "once", r, func(proto.VideoRequest) (executor.ScreenVideo, error) { return v, nil })
			}()
			var conn *websocket.Conn
			select {
			case conn = <-peer:
			case <-done:
				t.Fatal("sender did not connect")
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if err := conn.Write(ctx, websocket.MessageText, []byte("start")); err != nil {
				t.Fatal(err)
			}
			var info proto.VideoInfo
			if err := wsjson.Read(ctx, conn, &info); err != nil || info != v.Info() {
				t.Fatal("bad geometry", info, err)
			}
			read := func(n int) {
				t.Helper()
				kind, data, err := conn.Read(ctx)
				if err != nil || kind != websocket.MessageBinary || len(data) != 5 || data[4] != byte(n) {
					t.Fatal("missing frame", n, data, err)
				}
			}
			switch end {
			case "stalled":
				for i := 1; i <= proto.VideoWindow; i++ {
					read(i)
				}
				// Leave four capture ticks without a decoder acknowledgement.
				<-time.After(4 * time.Second / proto.VideoFPS)
				if v.frames.Load() != proto.VideoWindow {
					t.Fatal("sender continued to capture while viewer was stalled")
				}
				if err := conn.Write(ctx, websocket.MessageText, []byte("+")); err != nil {
					t.Fatal(err)
				}
				read(proto.VideoWindow + 1)
				c.RevokeInputGrant("stop")
			case "cancel":
				read(1)
				cancel()
			}
			select {
			case <-done:
			case <-ctx.Done():
				t.Fatal("sender did not release resources")
			}
			if v.closed.Load() != 1 {
				t.Fatal("expected exactly one close")
			}
			if end == "revoke_during_capture" {
				if _, _, err := conn.Read(ctx); err == nil || ctx.Err() != nil || v.frames.Load() != 1 {
					t.Fatal("frame was sent after revocation or connection not closed")
				}
			}
		})
	}
}
