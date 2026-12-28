package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/api"
	srvcfg "github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
)

func waitRunningEvent(t *testing.T, ch <-chan sse.Event, sessionID string, want bool) {
	t.Helper()
	deadline := time.After(6 * time.Second)
	for {
		select {
		case ev := <-ch:
			var payload struct {
				SessionID string `json:"session_id"`
				Running   bool   `json:"running"`
			}
			if ev.Type != "session_running" || json.Unmarshal(ev.Data, &payload) != nil || payload.SessionID != sessionID || payload.Running != want {
				t.Fatalf("unexpected event %q %s", ev.Type, ev.Data)
			}
			return
		case <-deadline:
			t.Fatalf("missing session_running=%v for %s", want, sessionID)
		}
	}
}

type sseFrame struct{ Event, Data string }

func openUserSSE(t *testing.T, ts *httptest.Server, token string) (chan sseFrame, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events", nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := ts.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		cancel()
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		t.Fatalf("user SSE: %d %s", res.StatusCode, body)
	}
	frames := make(chan sseFrame, 32)
	go func() {
		defer close(frames)
		defer res.Body.Close()
		scan := bufio.NewScanner(res.Body)
		var frame sseFrame
		for scan.Scan() {
			line := scan.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				frame.Event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				frame.Data = strings.TrimPrefix(line, "data: ")
				frames <- frame
				frame = sseFrame{}
			}
		}
	}()
	return frames, func() { cancel(); res.Body.Close() }
}

func readRunningFrame(t *testing.T, frames <-chan sseFrame, sessionID string, running bool) {
	t.Helper()
	deadline := time.After(6 * time.Second)
	for {
		select {
		case frame, ok := <-frames:
			if !ok {
				t.Fatalf("user SSE closed while waiting for %s running=%v", sessionID, running)
			}
			if frame.Event != "session_running" {
				continue
			}
			var payload struct {
				SessionID string `json:"session_id"`
				Running   bool   `json:"running"`
			}
			if json.Unmarshal([]byte(frame.Data), &payload) != nil || payload.SessionID != sessionID || payload.Running != running {
				t.Fatalf("unexpected SSE frame %+v", frame)
			}
			return
		case <-deadline:
			t.Fatalf("missing SSE session_running=%v for %s", running, sessionID)
		}
	}
}

func assertNoEvent(t *testing.T, ch <-chan sse.Event) {
	t.Helper()
	select {
	case ev := <-ch:
		t.Fatalf("unexpected user event %q %s", ev.Type, ev.Data)
	default:
	}
}

func listSessionRunning(t *testing.T, hc *http.Client, base, token, sessionID string) (bool, bool) {
	t.Helper()
	code, raw := doJSON(t, hc, http.MethodGet, base+"/api/v1/sessions", token, nil)
	if code != http.StatusOK {
		t.Fatalf("list sessions: %d %s", code, raw)
	}
	var rows []struct {
		ID      string `json:"id"`
		Running bool   `json:"running"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("invalid session list: %v %s", err, raw)
	}
	for _, row := range rows {
		if row.ID == sessionID {
			return row.Running, true
		}
	}
	return false, false
}

func waitListRunning(t *testing.T, hc *http.Client, base, token, sessionID string, want bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		running, found := listSessionRunning(t, hc, base, token, sessionID)
		if found && running == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("session %s running=%v found=%v, want %v", sessionID, running, found, want)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestSessionRunningStatus(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &srvcfg.Config{
		ListenAddr: "127.0.0.1:0", DatabaseURL: "sqlite://:memory:",
		SecretKey:         "test-secret-key-at-least-32-bytes-long-0123456789",
		AllowRegistration: true, SessionTTL: time.Hour, PairingTTLSec: 300,
		AgentUpdateDir: t.TempDir(),
	}
	blockStarted := make(chan struct{}, 4)
	taskStarted := make(chan struct{}, 4)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		last := ""
		if len(body.Messages) > 0 {
			last = string(body.Messages[len(body.Messages)-1].Content)
		}
		switch {
		case strings.Contains(last, "session-running-block"):
			blockStarted <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
			return
		case strings.Contains(last, "session-running-task"):
			taskStarted <- struct{}{}
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer mockLLM.Close()

	broker := sse.NewBroker()
	h := hub.New(st, "test-running", nil)
	coord := agent.NewCoordinator(cfg, st, h, broker)
	srv := api.New(cfg, st, h, broker, coord, "test-running", nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	hc := ts.Client()
	register := func(username string) (store.User, string) {
		t.Helper()
		code, raw := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/auth/register", "", map[string]string{
			"username": username, "display_name": username, "password": "password123",
		})
		if code != http.StatusCreated {
			t.Fatalf("register %s: %d %s", username, code, raw)
		}
		var out struct {
			User  store.User `json:"user"`
			Token string     `json:"token"`
		}
		if json.Unmarshal(raw, &out) != nil {
			t.Fatal(string(raw))
		}
		return out.User, out.Token
	}
	alice, aliceTok := register("alice")
	bob, bobTok := register("bob")

	workDir := t.TempDir()
	code, raw := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/devices/pair-code", aliceTok, map[string]any{
		"device_name": "Running-PC", "allowed_roots": []string{workDir},
	})
	if code != http.StatusCreated {
		t.Fatalf("pair-code: %d %s", code, raw)
	}
	var pairCode struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &pairCode)
	code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/devices/pair", "", map[string]any{
		"code": pairCode.Code, "name": "Running-PC", "os": runtime.GOOS, "arch": "amd64", "version": "1.0.0",
	})
	if code != http.StatusCreated {
		t.Fatalf("pair: %d %s", code, raw)
	}
	var paired struct {
		DeviceID string `json:"device_id"`
	}
	_ = json.Unmarshal(raw, &paired)
	if code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/devices/"+paired.DeviceID+"/grants", aliceTok, map[string]string{
		"username": "bob", "role": "viewer",
	}); code != http.StatusOK {
		t.Fatalf("grant bob: %d %s", code, raw)
	}
	code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/models", aliceTok, map[string]any{
		"name": "mock", "provider": "openai", "base_url": mockLLM.URL, "model": "mock-1", "is_default": true,
	})
	if code != http.StatusCreated {
		t.Fatalf("create model: %d %s", code, raw)
	}
	var model struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &model)

	// Bob owns this session, although Alice owns the device and may operate on it.
	code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/sessions", bobTok, map[string]any{
		"device_id": paired.DeviceID, "title": "Bob 的会话",
	})
	if code != http.StatusCreated {
		t.Fatalf("create bob session: %d %s", code, raw)
	}
	var bobSession store.ChatSession
	_ = json.Unmarshal(raw, &bobSession)
	code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/sessions", aliceTok, map[string]any{
		"device_id": paired.DeviceID, "title": "Alice 的任务会话",
		"project": store.Project{Name: "running-project", Root: workDir, Model: model.ID},
	})
	if code != http.StatusCreated {
		t.Fatalf("create project session: %d %s", code, raw)
	}
	var projectSession store.ChatSession
	_ = json.Unmarshal(raw, &projectSession)

	aliceEvents, stopAlice := broker.SubscribeUser(alice.ID)
	defer stopAlice()
	bobEvents, stopBob := broker.SubscribeUser(bob.ID)
	defer stopBob()

	t.Run("WebTurnUsesSessionOwnerAndClearsOnCancel", func(t *testing.T) {
		bobFrames, closeBobSSE := openUserSSE(t, ts, bobTok)
		defer closeBobSSE()
		aliceFrames, closeAliceSSE := openUserSSE(t, ts, aliceTok)
		defer closeAliceSSE()
		for name, frames := range map[string]chan sseFrame{"bob": bobFrames, "alice": aliceFrames} {
			select {
			case frame := <-frames:
				if frame.Event != "snapshot" {
					t.Fatalf("%s initial SSE event %q", name, frame.Event)
				}
			case <-time.After(4 * time.Second):
				t.Fatalf("%s SSE snapshot timeout", name)
			}
		}
		code, raw := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/sessions/"+bobSession.ID+"/messages", aliceTok, map[string]string{
			"content": "session-running-block",
		})
		if code != http.StatusAccepted {
			t.Fatalf("post message: %d %s", code, raw)
		}
		select {
		case <-blockStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("model request not started")
		}
		// The event must go to the session owner (Bob), never to the acting admin (Alice).
		waitRunningEvent(t, bobEvents, bobSession.ID, true)
		assertNoEvent(t, aliceEvents)
		readRunningFrame(t, bobFrames, bobSession.ID, true)
		select {
		case frame := <-aliceFrames:
			t.Fatalf("owner event leaked to alice SSE: %+v", frame)
		default:
		}

		if running, found := listSessionRunning(t, hc, ts.URL, bobTok, bobSession.ID); !found || !running {
			t.Fatalf("bob list running=%v found=%v", running, found)
		}
		if _, found := listSessionRunning(t, hc, ts.URL, aliceTok, bobSession.ID); found {
			t.Fatal("bob session leaked into alice list")
		}
		code, detail := doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/sessions/"+bobSession.ID, bobTok, nil)
		if code != http.StatusOK || !strings.Contains(string(detail), `"turn_active":true`) {
			t.Fatalf("detail: %d %s", code, detail)
		}

		// Config, delete and duplicate send all conflict with the real turn without changing status.
		if code, raw = doJSON(t, hc, http.MethodPatch, ts.URL+"/api/v1/sessions/"+bobSession.ID+"/agent-config", aliceTok, map[string]string{"agent_engine": "classic"}); code != http.StatusConflict {
			t.Fatalf("config during run: %d %s", code, raw)
		}
		if code, raw = doJSON(t, hc, http.MethodDelete, ts.URL+"/api/v1/sessions/"+bobSession.ID, aliceTok, nil); code != http.StatusConflict {
			t.Fatalf("delete during run: %d %s", code, raw)
		}
		// Live send during a web turn is accepted into pending queue/steer (not a duplicate lock),
		// and stopping the turn clears it without emitting a second session_running cycle.
		if code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/sessions/"+bobSession.ID+"/messages", aliceTok, map[string]string{"content": "again", "mode": "queue"}); code != http.StatusAccepted || !strings.Contains(string(raw), `"mode":"queue"`) {
			t.Fatalf("live queue send: %d %s", code, raw)
		}
		if code, raw = doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/sessions/"+bobSession.ID, bobTok, nil); code != http.StatusOK || !strings.Contains(string(raw), "again") {
			t.Fatalf("pending input missing from detail: %d %s", code, raw)
		}
		assertNoEvent(t, bobEvents)
		assertNoEvent(t, aliceEvents)
		if running, _ := listSessionRunning(t, hc, ts.URL, bobTok, bobSession.ID); !running {
			t.Fatal("running cleared by a rejected lock")
		}

		if code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/sessions/"+bobSession.ID+"/stop", aliceTok, nil); code != http.StatusOK || !strings.Contains(string(raw), `"cancelled":true`) {
			t.Fatalf("stop: %d %s", code, raw)
		}
		waitRunningEvent(t, bobEvents, bobSession.ID, false)
		assertNoEvent(t, aliceEvents)
		readRunningFrame(t, bobFrames, bobSession.ID, false)
		select {
		case frame := <-aliceFrames:
			t.Fatalf("owner finish leaked to alice SSE: %+v", frame)
		default:
		}
		waitListRunning(t, hc, ts.URL, bobTok, bobSession.ID, false)
		code, detail = doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/sessions/"+bobSession.ID, bobTok, nil)
		if code != http.StatusOK || !strings.Contains(string(detail), `"turn_active":false`) {
			t.Fatalf("detail after stop: %d %s", code, detail)
		}
		if strings.Contains(string(detail), `"content":"again"`) || !strings.Contains(string(detail), `"pending_inputs":[]`) {
			t.Fatalf("queued item must be cleared on stop: %s", detail)
		}
	})

	t.Run("ConfigAndDeleteLocksNeverLookRunning", func(t *testing.T) {
		_, unlock := coord.BeginTurn(bobSession.ID)
		if coord.TurnActive(bobSession.ID) {
			t.Fatal("lock reported active turn")
		}
		if running, _ := listSessionRunning(t, hc, ts.URL, bobTok, bobSession.ID); running {
			t.Fatal("lock appeared running in list")
		}
		if code, raw := doJSON(t, hc, http.MethodPatch, ts.URL+"/api/v1/sessions/"+bobSession.ID+"/agent-config", aliceTok, map[string]string{"bash_target": "device"}); code != http.StatusConflict {
			t.Fatalf("config patch under lock: %d %s", code, raw)
		}
		if code, raw := doJSON(t, hc, http.MethodDelete, ts.URL+"/api/v1/sessions/"+bobSession.ID, aliceTok, nil); code != http.StatusConflict {
			t.Fatalf("delete under lock: %d %s", code, raw)
		}
		assertNoEvent(t, bobEvents)
		assertNoEvent(t, aliceEvents)
		unlock()

		if code, raw := doJSON(t, hc, http.MethodPatch, ts.URL+"/api/v1/sessions/"+bobSession.ID+"/agent-config", aliceTok, map[string]string{"bash_target": "device"}); code != http.StatusOK {
			t.Fatalf("config patch: %d %s", code, raw)
		}
		if code, raw := doJSON(t, hc, http.MethodDelete, ts.URL+"/api/v1/sessions/"+bobSession.ID, aliceTok, nil); code != http.StatusOK {
			t.Fatalf("delete: %d %s", code, raw)
		}
		assertNoEvent(t, bobEvents)
		assertNoEvent(t, aliceEvents)
	})

	t.Run("TaskTurnShowsAndClearsOnCancel", func(t *testing.T) {
		code, raw := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/tasks", aliceTok, map[string]any{
			"Action": "create", "Key": "session-running-task-key", "Session": projectSession.ID, "Steps": []string{"session-running-task"},
		})
		if code != http.StatusOK {
			t.Fatalf("create task: %d %s", code, raw)
		}
		var task store.Task
		if json.Unmarshal(raw, &task) != nil || task.ID == "" {
			t.Fatal(string(raw))
		}
		select {
		case <-taskStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("task model request not started")
		}
		waitRunningEvent(t, aliceEvents, projectSession.ID, true)
		assertNoEvent(t, bobEvents)
		if running, found := listSessionRunning(t, hc, ts.URL, aliceTok, projectSession.ID); !found || !running {
			t.Fatalf("task session running=%v found=%v", running, found)
		}
		code, raw = doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/sessions/"+projectSession.ID, aliceTok, nil)
		if code != http.StatusOK || !strings.Contains(string(raw), `"turn_active":true`) {
			t.Fatalf("task session detail: %d %s", code, raw)
		}
		code, raw = doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/tasks?id="+task.ID, aliceTok, nil)
		var runningTasks []store.Task
		if code != http.StatusOK || json.Unmarshal(raw, &runningTasks) != nil || len(runningTasks) != 1 {
			t.Fatalf("read task: %d %s", code, raw)
		}
		if code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/tasks", aliceTok, map[string]any{
			"Action": "cancel", "ID": task.ID, "Revision": runningTasks[0].Revision,
		}); code != http.StatusOK {
			t.Fatalf("cancel task: %d %s", code, raw)
		}
		waitRunningEvent(t, aliceEvents, projectSession.ID, false)
		waitListRunning(t, hc, ts.URL, aliceTok, projectSession.ID, false)
		deadline := time.Now().Add(4 * time.Second)
		for {
			code, raw = doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/tasks?id="+task.ID, aliceTok, nil)
			var rows []store.Task
			if code == http.StatusOK && json.Unmarshal(raw, &rows) == nil && len(rows) == 1 && rows[0].State == "cancelled" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("task not cancelled: %d %s", code, raw)
			}
			time.Sleep(15 * time.Millisecond)
		}
		code, raw = doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/sessions/"+projectSession.ID, aliceTok, nil)
		if code != http.StatusOK || !strings.Contains(string(raw), `"turn_active":false`) {
			t.Fatalf("task session detail after cancel: %d %s", code, raw)
		}
	})
}
