package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/api"
	srvcfg "github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
)

func TestLiveInputHTTPFlowAndPreferences(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	firstModelStarted := make(chan struct{})
	releaseFirstModel := make(chan struct{})
	var releaseOnce sync.Once
	releaseModel1 := func() { releaseOnce.Do(func() { close(releaseFirstModel) }) }
	var mu sync.Mutex
	modelPrompts := []string{}

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		lastUser := ""
		for i := len(body.Messages) - 1; i >= 0; i-- {
			if body.Messages[i].Content != "" {
				lastUser = body.Messages[i].Content
				break
			}
		}
		mu.Lock()
		modelPrompts = append(modelPrompts, lastUser)
		n := len(modelPrompts)
		mu.Unlock()
		if n == 1 {
			close(firstModelStarted)
			select {
			case <-releaseFirstModel:
			case <-time.After(15 * time.Second):
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"回复:%s"},"finish_reason":"stop"}]}`, strings.NewReplacer("\"", "'", "\n", " ").Replace(lastUser))
	}))
	defer mockLLM.Close()
	defer releaseModel1()

	cfg := &srvcfg.Config{
		ListenAddr: "127.0.0.1:0", DatabaseURL: "sqlite://:memory:",
		SecretKey:         "test-secret-key-at-least-32-bytes-long-0123456789",
		AllowRegistration: true, SessionTTL: time.Hour, PairingTTLSec: 300,
		AgentUpdateDir: t.TempDir(),
	}
	broker := sse.NewBroker()
	h := hub.New(st, "test-live", nil)
	coord := agent.NewCoordinator(cfg, st, h, broker)
	srv := api.New(cfg, st, h, broker, coord, "test-live", nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	hc := ts.Client()

	register := func(username string) (store.User, string) {
		t.Helper()
		code, raw := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/auth/register", "", map[string]string{
			"username": username, "display_name": username, "password": "password123",
		})
		if code != http.StatusCreated {
			t.Fatalf("register: %d %s", code, raw)
		}
		var out struct {
			User  store.User `json:"user"`
			Token string     `json:"token"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.User, out.Token
	}
	_, tok1 := register("liveuser1")
	_, tok2 := register("liveuser2")

	// Per-user preference endpoints.
	code, raw := doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/chat/input-prefs", "", nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated prefs: %d", code)
	}
	code, raw = doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/chat/input-prefs", tok1, nil)
	if code != http.StatusOK || !strings.Contains(string(raw), `"input_mode":"steer"`) {
		t.Fatalf("default prefs: %d %s", code, raw)
	}
	code, raw = doJSON(t, hc, http.MethodPut, ts.URL+"/api/v1/chat/input-prefs", tok1, map[string]string{"input_mode": "queue"})
	if code != http.StatusOK || !strings.Contains(string(raw), `"input_mode":"queue"`) {
		t.Fatalf("put prefs: %d %s", code, raw)
	}
	if _, raw = doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/chat/input-prefs", tok2, nil); !strings.Contains(string(raw), `"input_mode":"steer"`) {
		t.Fatalf("prefs leaked across users: %s", raw)
	}
	if code, _ = doJSON(t, hc, http.MethodPut, ts.URL+"/api/v1/chat/input-prefs", tok1, map[string]string{"input_mode": "bad"}); code != http.StatusBadRequest {
		t.Fatalf("invalid prefs accepted: %d", code)
	}

	// Device + model + session for user1.
	code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/devices/pair-code", tok1, map[string]any{
		"device_name": "LivePC", "allowed_roots": []string{t.TempDir()},
	})
	var pc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &pc)
	code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/devices/pair", "", map[string]any{
		"code": pc.Code, "name": "LivePC", "os": "linux", "arch": "amd64", "version": "1.0.0",
	})
	if code != http.StatusCreated {
		t.Fatalf("pair device: %d %s", code, raw)
	}
	var paired struct {
		DeviceID string `json:"device_id"`
	}
	_ = json.Unmarshal(raw, &paired)
	code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/models", tok1, map[string]any{
		"name": "mock", "provider": "openai", "base_url": mockLLM.URL, "model": "mock-1", "is_default": true,
	})
	if code != http.StatusCreated {
		t.Fatalf("create model: %d %s", code, raw)
	}
	var mp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &mp)

	code, raw = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/sessions", tok1, map[string]any{
		"device_id": paired.DeviceID, "title": "实时输入测试", "agent_engine": "classic",
	})
	if code != http.StatusCreated {
		t.Fatalf("create session: %d %s", code, raw)
	}
	var cs store.ChatSession
	_ = json.Unmarshal(raw, &cs)
	base := ts.URL + "/api/v1/sessions/" + cs.ID

	// Start turn 1.
	code, raw = doJSON(t, hc, http.MethodPost, base+"/messages", tok1, map[string]any{"content": "第一条任务", "model_id": mp.ID, "agent_engine": "classic"})
	if code != http.StatusAccepted {
		t.Fatalf("first message: %d %s", code, raw)
	}
	select {
	case <-firstModelStarted:
	case <-time.After(10 * time.Second):
		t.Fatal("model turn 1 did not start")
	}

	// Queue message explicitly.
	code, raw = doJSON(t, hc, http.MethodPost, base+"/messages", tok1, map[string]any{"content": "排队的第二条", "mode": "queue", "model_id": mp.ID})
	if code != http.StatusAccepted || !strings.Contains(string(raw), `"mode":"queue"`) || !strings.Contains(string(raw), `"queued":true`) {
		t.Fatalf("queue message: %d %s", code, raw)
	}
	// Slash command requested as steer must fall back to queue.
	code, raw = doJSON(t, hc, http.MethodPost, base+"/messages", tok1, map[string]any{"content": "/context", "mode": "steer"})
	if code != http.StatusAccepted || !strings.Contains(string(raw), `"mode":"queue"`) {
		t.Fatalf("slash command steer fallback: %d %s", code, raw)
	}
	// Omitting mode uses user preference (queue for user1, steered default for others).
	code, raw = doJSON(t, hc, http.MethodPost, base+"/messages", tok1, map[string]any{"content": "走默认偏好的第三条"})
	if code != http.StatusAccepted || !strings.Contains(string(raw), `"mode":"queue"`) {
		t.Fatalf("default pref queue expected: %d %s", code, raw)
	}

	var detail struct {
		TurnActive   bool `json:"turn_active"`
		PendingInput []struct {
			ID      string `json:"id"`
			Mode    string `json:"mode"`
			Content string `json:"content"`
		} `json:"pending_inputs"`
	}
	code, raw = doJSON(t, hc, http.MethodGet, base, tok1, nil)
	if code != http.StatusOK || json.Unmarshal(raw, &detail) != nil || !detail.TurnActive || len(detail.PendingInput) != 3 {
		t.Fatalf("detail with pending inputs: %d %s", code, raw)
	}

	// Single cancel and cancel of nonexistent id.
	victim := detail.PendingInput[0].ID
	code, raw = doJSON(t, hc, http.MethodDelete, base+"/pending-inputs/"+victim, tok1, nil)
	if code != http.StatusOK || !strings.Contains(string(raw), `"removed":true`) {
		t.Fatalf("cancel one: %d %s", code, raw)
	}
	code, raw = doJSON(t, hc, http.MethodDelete, base+"/pending-inputs/"+victim, tok1, nil)
	if code != http.StatusOK || !strings.Contains(string(raw), `"removed":false`) {
		t.Fatalf("idempotent cancel: %d %s", code, raw)
	}
	// User2 must not be able to clear user1's session pending items.
	if code, _ = doJSON(t, hc, http.MethodDelete, base+"/pending-inputs", tok2, nil); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("unrelated user cleared pending: %d", code)
	}
	code, raw = doJSON(t, hc, http.MethodDelete, base+"/pending-inputs", tok1, nil)
	if code != http.StatusOK || !strings.Contains(string(raw), `"cleared":2`) {
		t.Fatalf("clear all: %d %s", code, raw)
	}

	// Now queue Q-A and Q-B, cancel Q-B, let Q-A run after turn 1 completes.
	code, raw = doJSON(t, hc, http.MethodPost, base+"/messages", tok1, map[string]any{"content": "QA-final", "mode": "queue"})
	var enqA struct {
		InputID string `json:"input_id"`
	}
	_ = json.Unmarshal(raw, &enqA)
	code, raw = doJSON(t, hc, http.MethodPost, base+"/messages", tok1, map[string]any{"content": "QB-cancelled", "mode": "queue"})
	var enqB struct {
		InputID string `json:"input_id"`
	}
	_ = json.Unmarshal(raw, &enqB)
	if enqA.InputID == "" || enqB.InputID == "" {
		t.Fatal("missing input_id in response")
	}
	if code, _ = doJSON(t, hc, http.MethodDelete, base+"/pending-inputs/"+enqB.InputID, tok1, nil); code != http.StatusOK {
		t.Fatalf("cancel QB: %d", code)
	}

	releaseModel1()
	deadline := time.Now().Add(12 * time.Second)
	for {
		_, raw = doJSON(t, hc, http.MethodGet, base, tok1, nil)
		var stDetail struct {
			TurnActive   bool  `json:"turn_active"`
			PendingInput []any `json:"pending_inputs"`
			Messages     []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &stDetail)
		hasQA, hasQB, hasCleared := false, false, false
		for _, m := range stDetail.Messages {
			if m.Role == "user" && m.Content == "QA-final" {
				hasQA = true
			}
			if m.Content == "QB-cancelled" || m.Content == "排队的第二条" {
				hasQB = true
			}
		}
		if hasQA {
			hasCleared = true
		}
		if hasCleared && !stDetail.TurnActive {
			if hasQB {
				t.Fatalf("cancelled/cleared messages appeared in history: %s", raw)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("chain did not finish in time: %s", raw)
		}
		time.Sleep(40 * time.Millisecond)
	}

	mu.Lock()
	joined := strings.Join(modelPrompts, "|")
	mu.Unlock()
	if joined != "第一条任务|QA-final" {
		t.Fatalf("unexpected model prompt sequence: %s", joined)
	}

	// Non-web StartRun turns must still reject POST /messages with 409.
	_, finishNW := coord.BeginTurn(cs.ID)
	if !coord.StartRun(cs.ID, cs.UserID) {
		t.Fatal("StartRun failed")
	}
	if code, _ = doJSON(t, hc, http.MethodPost, base+"/messages", tok1, map[string]any{"content": "non-web busy"}); code != http.StatusConflict {
		t.Fatalf("non-web busy turn should return 409, got %d", code)
	}
	coord.StopTurn(cs.ID)
	finishNW()

	// Config/delete lock (BeginTurn without StartRun) also returns 409 and never reports turn_active.
	_, finishLock := coord.BeginTurn(cs.ID)
	if code, _ = doJSON(t, hc, http.MethodPost, base+"/messages", tok1, map[string]any{"content": "config busy"}); code != http.StatusConflict {
		t.Fatalf("config lock should return 409, got %d", code)
	}
	if _, raw = doJSON(t, hc, http.MethodGet, base, tok1, nil); !strings.Contains(string(raw), `"turn_active":false`) {
		t.Fatalf("config lock reported turn_active: %s", raw)
	}
	finishLock()
}
