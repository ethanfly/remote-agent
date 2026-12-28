package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func TestWechatFullControlApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u := &store.User{ID: "user", Username: "owner", Role: "user"}
	d := &store.Device{ID: "device", Name: "demo", OS: "linux", AllowedRoots: []string{"/work"}, Policy: proto.DevicePolicy{FullControl: true, RequireLocalHighRisk: true, AutoApproveShell: true}}
	seedFreeHandTestDevice(t, st, u, d)
	cs := &store.ChatSession{ID: "chat", UserID: u.ID, DeviceID: d.ID, Project: &store.Project{Name: "demo", Root: "/work"}}
	if err := st.CreateChatSession(ctx, cs); err != nil {
		t.Fatal(err)
	}
	c := NewCoordinator(&config.Config{SecretKey: "fixture"}, st, hub.New(st, "test", nil), sse.NewBroker())
	id := make(chan string, 1)
	c.ApprovalNotice = func(_, a string) { id <- a }
	done := make(chan *store.ToolCallRecord, 1)
	args := json.RawMessage(`{"command":"sudo rm -rf /tmp/fixture"}`)
	go func() {
		r, _ := c.ExecuteTool(WechatContext(ctx, func(context.Context) bool { return false }), u, d, cs.ID, proto.ToolShellExec, args)
		done <- r
	}()
	select {
	case a := <-id:
		ap, err := st.GetApproval(ctx, a)
		if err != nil || !ap.RequireLocal || !strings.Contains(ap.Reason, "个人微信") {
			t.Fatal(ap, err)
		}
		if _, err := c.ResolveApproval(ctx, a, proto.ApprovalApproved, u.ID, "web"); err == nil {
			t.Fatal("Web bypassed local-only approval")
		}
		if _, err := c.ResolveApproval(ctx, a, proto.ApprovalApproved, u.ID, "local_tray"); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("no approval")
	case <-done:
		t.Fatal("ran without approval")
	}
	if rec := <-done; rec == nil || rec.Status != proto.CallStatusDenied || !strings.Contains(rec.ErrorText, "授权已变更") {
		t.Fatal(rec)
	}
	// An offline device fails at dispatch; the original Web policy still requires no approval.
	r, err := c.ExecuteTool(ctx, u, d, cs.ID, proto.ToolShellExec, args)
	if err == nil || !strings.Contains(err.Error(), "offline") || r == nil || r.ApprovalID != "" || r.Status != proto.CallStatusFailed {
		t.Fatal(r, err)
	}
}

func TestReasoningClassic(t *testing.T) {
	for model, want := range map[string]string{"gpt-5.2": "medium", "openai/o3-mini": "medium", "deepseek-v4-pro": "high", "gpt-4o": "", "unknown": "", "gpt-5-chat-latest": ""} {
		if got := AutoEffort(model, ""); got != want {
			t.Fatal(model, got)
		}
	}
	if AutoEffort("gpt-5", "default") != "" || EffectiveEffort("m", "auto", "high") != "high" || EffectiveEffort("m", "low", "high") != "low" {
		t.Fatal("priority")
	}
	if ModelReasoning("https://openrouter.ai/api/v1", "m", "high").Reasoning["effort"] != "high" {
		t.Fatal("router")
	}
	if ModelReasoning("https://api.deepseek.com/v1", "deepseek-v4-pro", "high").Thinking["type"] != "enabled" {
		t.Fatal("thinking")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		if json.NewDecoder(r.Body).Decode(&b) != nil || b["reasoning_effort"] != "medium" || b["max_completion_tokens"] != float64(900) || b["temperature"] != nil || b["max_tokens"] != nil {
			t.Error(b)
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()
	c := &Coordinator{cfg: &config.Config{}, httpC: modelClient()}
	m := c.profileToResolved(&store.ModelProfile{BaseURL: srv.URL, Model: "gpt-5", MaxTokens: 900, Temperature: 0.4})
	if _, err := c.callLLM(context.Background(), m, []chatMsg{{Role: "user", Content: "hi"}}, nil, func(string) {}); err != nil {
		t.Fatal(err)
	}
}
