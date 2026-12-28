package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
	"github.com/go-chi/chi/v5"
)

func TestDesktopConfirmation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, _ := terminalFixture(t, ctx)
	dev, err := db.GetDeviceByID(ctx, "dev")
	check(err)
	policy := dev.Policy
	policy.AllowRemoteInput = true
	check(db.UpdateDeviceConfig(ctx, dev, dev.Name, dev.AllowedRoots, policy, nil))
	var jpg bytes.Buffer
	check(jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 100, 50)), nil))
	encoded := base64.StdEncoding.EncodeToString(jpg.Bytes())
	var models, inputs atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		models.Add(1)
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(encoded)) || bytes.Contains(body, []byte(`"tools"`)) || !bytes.Contains(body, []byte("test-goal")) {
			t.Error("expected just the selected screenshot and goal, without tools")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"action\":\"click\",\"x\":0,\"y\":49,\"reason\":\"test\"}"}}]}`)
	}))
	defer model.Close()
	cfg := &config.Config{UploadDir: filepath.Join(t.TempDir(), "uploads"), OpenAIModel: "vision", OpenAIBaseURL: model.URL, OpenAIAPIKey: "test"}
	h := hub.New(db, "test", nil)
	c := agent.NewCoordinator(cfg, db, h, sse.NewBroker())
	s := &Server{cfg: cfg, store: db, hub: h, coord: c}
	c.OutputSink = s.persistToolOutput
	router := chi.NewRouter()
	router.Post("/{id}/capture", s.handleScreenCapture)
	router.Post("/{id}/plan", s.handleDesktopPlan)
	router.Post("/{id}/confirm", s.handleDesktopConfirm)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err == nil {
			h.ServeConn(r.Context(), dev, ws)
		}
	}))
	defer server.Close()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	check(err)
	defer ws.CloseNow()
	send := func(kind string, p any) error {
		f, err := proto.NewFrame(kind, "", "", 0, p)
		if err != nil {
			return err
		}
		return wsjson.Write(ctx, ws, f)
	}
	check(send(proto.FrameRegister, proto.RegisterPayload{OS: "windows", Capabilities: []string{proto.ToolScreenCapture, proto.ToolInputControl}}))
	var frame proto.Frame
	check(wsjson.Read(ctx, ws, &frame))
	grant, err := h.GrantInputControl(ctx, dev, "owner", "owner", time.Minute, false)
	check(err)
	check(wsjson.Read(ctx, ws, &frame))
	post := func(path string, body any, status int) []byte {
		t.Helper()
		data, _ := json.Marshal(body)
		user := &store.User{ID: "owner", Username: "owner", Role: "admin"}
		r := httptest.NewRequestWithContext(context.WithValue(ctx, ctxUserKey, user), "POST", "/dev/"+path, bytes.NewReader(data))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s got %d want %d: %s", path, w.Code, status, w.Body.String())
		}
		return w.Body.Bytes()
	}
	plan := map[string]any{"goal": "test-goal", "model": "vision", "granted_at": grant.GrantedAt}
	post("plan", plan, 403)
	check(send(proto.FrameInputControl, proto.InputControlPayload{State: proto.InputControlActive, UserID: "owner", ExpiresAt: grant.ExpiresAt}))
	var changed atomic.Bool
	go func() {
		for {
			var f proto.Frame
			if wsjson.Read(ctx, ws, &f) != nil {
				return
			}
			if f.Type != proto.FrameToolCall {
				continue
			}
			var call proto.ToolCallPayload
			if json.Unmarshal(f.Payload, &call) != nil {
				return
			}
			var output []byte
			switch call.Tool {
			case proto.ToolScreenCapture:
				origin := -200
				if changed.Load() {
					origin = 0
				}
				output, _ = json.Marshal(proto.ScreenCaptureResult{Width: 200, Height: 100, OutWidth: 100, OutHeight: 50, OriginX: origin, DataBase64: encoded})
			case proto.ToolInputControl:
				inputs.Add(1)
				var a proto.InputControlArgs
				if json.Unmarshal(call.Args, &a) != nil || a.Action != "click" || a.X != -199 || a.Y != 99 || call.RequesterID != "owner" || call.InputGrantExpiresAt != grant.ExpiresAt {
					t.Error("incorrect input action or grant")
				}
				output = []byte(`{"ok":true}`)
			default:
				t.Error("unexpected tool")
				return
			}
			if send(proto.FrameToolResult, proto.ToolResultPayload{CallID: call.CallID, Output: output}) != nil {
				return
			}
		}
	}()
	var pv ScreenPreview
	check(json.Unmarshal(post("capture", map[string]any{"max_width": 100}, 200), &pv))
	plan["call_id"] = pv.CallID
	plan["frame_id"] = "outdated"
	post("plan", plan, 409)
	if models.Load() != 0 {
		t.Fatal("disclosed image without consent")
	}
	plan["frame_id"] = pv.FrameID
	getStep := func() map[string]string {
		var result struct {
			ID string `json:"id"`
		}
		check(json.Unmarshal(post("plan", plan, 200), &result))
		if result.ID == "" {
			t.Fatal("missing step")
		}
		return map[string]string{"id": result.ID}
	}
	step := getStep()
	if inputs.Load() != 0 {
		t.Fatal("automatic input")
	}
	post("confirm", step, 200)
	post("confirm", step, 409)
	step = getStep()
	changed.Store(true)
	post("confirm", step, 409)
	changed.Store(false)
	check(json.Unmarshal(post("capture", map[string]any{}, 200), &pv))
	plan["call_id"] = pv.CallID
	step = getStep()
	h.RevokeInputControl(ctx, "dev", "owner", "stop")
	post("confirm", step, 403)
	if inputs.Load() != 1 || models.Load() != 3 {
		t.Fatal("unexpected model or desktop calls")
	}
	logs, err := db.ListAuditLogs(ctx, &store.User{ID: "owner", Role: "admin"}, store.AuditFilter{Tool: "computer.use.plan"})
	check(err)
	data, _ := json.Marshal(logs)
	if len(logs) != 3 || bytes.Contains(data, []byte(encoded)) || bytes.Contains(data, []byte("test-goal")) {
		t.Fatal("invalid desktop audit")
	}
}
