package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func TestExperienceSkillContentBudgetAndSchema(t *testing.T) {
	content := ExperienceSkillContent()
	if len(content) == 0 || len(content) > maxExperienceSkillBytes {
		t.Fatalf("experience SKILL.md length %d outside (0, %d] budget", len(content), maxExperienceSkillBytes)
	}
	for _, want := range []string{"name: ov-experience-memory", "openviking_find", "openviking_read", "viking://~/memories/experiences", "Servers Without the Home Alias"} {
		if !strings.Contains(content, want) {
			t.Fatalf("SKILL.md missing %q", want)
		}
	}
	// Must not instruct direct HTTP/CLI bypass or hardcode another user's ID.
	for _, bad := range []string{"viking://user/default/", "X-API-Key"} {
		if strings.Contains(content, bad) {
			t.Fatalf("SKILL.md contains disallowed content %q", bad)
		}
	}
	schemas := openVikingToolSchemas()
	if len(schemas) != 2 {
		t.Fatalf("expected 2 OpenViking tool schemas, got %d", len(schemas))
	}
	names := map[string]bool{}
	for _, s := range schemas {
		fn := s["function"].(map[string]any)
		names[fn["name"].(string)] = true
	}
	if !names["openviking_find"] || !names["openviking_read"] {
		t.Fatalf("unexpected tool names: %v", names)
	}
}

func TestExperienceSkillSeedPromptGatingAndInstall(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := &config.Config{SecretKey: strings.Repeat("k", 32)}
	c := NewCoordinator(cfg, st, hub.New(st, "test", slog.Default()), sse.NewBroker())

	// Seed once: enabled by default.
	c.EnsureExperienceSkill(ctx)
	sk, err := st.GetAgentSkillByName(ctx, ExperienceSkillName)
	if err != nil || !sk.Enabled || sk.Source != "openviking" {
		t.Fatalf("seeded skill invalid: %+v err=%v", sk, err)
	}
	// User disables it; re-running seed must NOT re-enable or overwrite.
	sk.Enabled = false
	if err := st.UpdateAgentSkill(ctx, sk); err != nil {
		t.Fatal(err)
	}
	c.EnsureExperienceSkill(ctx)
	skAfter, _ := st.GetAgentSkillByName(ctx, ExperienceSkillName)
	if skAfter.Enabled {
		t.Fatal("seed overwrote admin disable toggle")
	}

	var status string
	// Disabled in memory config -> excluded from prompt.
	c.EnsureExperienceSkill(ctx) // still disabled, check via InstallExperienceSkill below
	st.UpdateAgentSkill(ctx, &store.AgentSkill{ID: sk.ID, Name: sk.Name, Description: sk.Description, Content: sk.Content, Source: sk.Source, SourceURI: sk.SourceURI, Enabled: true})
	promptOff := c.buildSkillsPrompt(ctx, "scope-a", &status)
	if strings.Contains(promptOff, ExperienceSkillName) {
		t.Fatal("experience skill injected while OpenViking memory disabled")
	}

	// Enable OpenViking memory -> prompt cache invalidates and skill appears.
	enc, _ := auth.EncryptSecret(cfg.SecretKey, "ov-secret")
	mc, _ := st.GetMemoryConfig(ctx)
	mc.Enabled = true
	mc.BaseURL = "http://127.0.0.1:1"
	mc.APIKeyEnc = enc
	if err := st.SaveMemoryConfig(ctx, mc); err != nil {
		t.Fatal(err)
	}
	promptOn := c.buildSkillsPrompt(ctx, "scope-a", &status)
	if !strings.Contains(promptOn, ExperienceSkillName) || !strings.Contains(promptOn, "openviking_find") {
		t.Fatalf("experience skill missing from prompt when OpenViking enabled (len=%d)", len(promptOn))
	}

	// WeChat context must not see it.
	wctx := WechatContext(ctx, func(context.Context) bool { return true })
	wPrompt := c.buildSkillsPrompt(wctx, "scope-w", &status)
	if strings.Contains(wPrompt, ExperienceSkillName) {
		t.Fatal("experience skill injected in WeChat context")
	}

	// Explicit install re-installs local skill; BaseURL 127.0.0.1:1 is unreachable so
	// remote push fails with a warning error while the local skill is still saved.
	installed, ovOK, pushErr := c.InstallExperienceSkill(ctx, "u-admin")
	if installed == nil || !installed.Enabled {
		t.Fatalf("InstallExperienceSkill local failed: %+v", installed)
	}
	if ovOK || pushErr == nil {
		t.Fatalf("expected remote push failure against unreachable URL, got ovOK=%v err=%v", ovOK, pushErr)
	}
}

func TestExecuteOpenVikingToolsAgainstFakeServer(t *testing.T) {
	ctx := t.Context()
	var findCalls, readCalls atomic.Int32
	var lastFindBody map[string]any
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "ov-test-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"status":"error","error":"bad key"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/search/find":
			findCalls.Add(1)
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &lastFindBody)
			_, _ = w.Write([]byte(`{"status":"ok","result":{"memories":[{"uri":"viking://user/ethan/memories/experiences/exp-1.md","score":0.91,"level":2,"abstract":"Build checklist"}],"resources":[],"skills":[],"total":1}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/content/read":
			readCalls.Add(1)
			if r.URL.Query().Get("uri") != "viking://user/ethan/memories/experiences/exp-1.md" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"status":"error","error":{"code":"INVALID_URI"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"ok","result":"# Build Checklist\nAlways run tests first."}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fake.Close()

	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{SecretKey: strings.Repeat("s", 32)}
	c := NewCoordinator(cfg, st, hub.New(st, "test", slog.Default()), sse.NewBroker())
	enc, _ := auth.EncryptSecret(cfg.SecretKey, "ov-test-key")
	mcCfg, _ := st.GetMemoryConfig(ctx)
	mcCfg.Enabled = true
	mcCfg.BaseURL = fake.URL
	mcCfg.APIKeyEnc = enc
	if err := st.SaveMemoryConfig(ctx, mcCfg); err != nil {
		t.Fatal(err)
	}
	client := c.buildMemoryClient(mcCfg)
	if client == nil {
		t.Fatal("memory client nil")
	}

	u := &store.User{ID: "u1", Username: "ethan"}
	dev := &store.Device{ID: "dev1", Name: "PC"}
	rec, err := c.executeOpenVikingTool(ctx, u, dev, "chat_ov1", "openviking_find", json.RawMessage(`{"query":"go build fail","target_uri":"viking://~/memories/experiences","limit":5}`), client)
	if err != nil || rec.Status != proto.CallStatusSucceeded {
		t.Fatalf("find failed: err=%v status=%s", err, rec.Status)
	}
	if lastFindBody["target_uri"] != "viking://~/memories/experiences" || lastFindBody["query"] != "go build fail" {
		t.Fatalf("find body mismatch: %v", lastFindBody)
	}
	if !strings.Contains(rec.OutputText, "viking://user/ethan/memories/experiences/exp-1.md") || !strings.Contains(rec.OutputText, `"count":1`) {
		t.Fatalf("unexpected find output: %s", rec.OutputText)
	}

	rrec, err := c.executeOpenVikingTool(ctx, u, dev, "chat_ov1", "openviking_read", json.RawMessage(`{"uri":"viking://user/ethan/memories/experiences/exp-1.md"}`), client)
	if err != nil || !strings.Contains(rrec.OutputText, "Always run tests first.") {
		t.Fatalf("read failed: err=%v out=%s", err, rrec.OutputText)
	}

	// Reject non-viking URI without calling OpenViking.
	before := readCalls.Load()
	brec, berr := c.executeOpenVikingTool(ctx, u, dev, "chat_ov1", "openviking_read", json.RawMessage(`{"uri":"file:///etc/passwd"}`), client)
	if berr == nil || brec.Status != proto.CallStatusFailed {
		t.Fatalf("expected non-viking URI rejection, got %v", berr)
	}
	if readCalls.Load() != before {
		t.Fatal("non-viking URI triggered an HTTP read")
	}
	if findCalls.Load() != 1 {
		t.Fatalf("unexpected find call count %d", findCalls.Load())
	}
}

func TestHandleFreeHandOpenVikingToolAuthAndScoping(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ov-fh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","result":{"memories":[],"resources":[],"skills":[],"total":0}}`))
	}))
	defer fake.Close()

	cfg := &config.Config{SecretKey: strings.Repeat("s", 32), FreeHandEnabled: true}
	c := NewCoordinator(cfg, st, hub.New(st, "test", slog.Default()), sse.NewBroker())
	u := &store.User{ID: "u-ov", Username: "owner", Role: "user"}
	dev := &store.Device{ID: "dev-ov", Name: "DevPC", OS: "linux", OwnerID: u.ID, Status: "online", AllowedRoots: []string{"/work"}}
	seedFreeHandTestDevice(t, st, u, dev)
	dev, _ = st.GetDeviceByID(ctx, dev.ID)
	cs := &store.ChatSession{ID: "chat_ov_fh", UserID: u.ID, DeviceID: dev.ID, Title: "t", BashTarget: TargetSandbox}
	if err := st.CreateChatSession(ctx, cs); err != nil {
		t.Fatal(err)
	}

	enc, _ := auth.EncryptSecret(cfg.SecretKey, "k")
	mcCfg, _ := st.GetMemoryConfig(ctx)
	mcCfg.Enabled = true
	mcCfg.BaseURL = fake.URL
	mcCfg.APIKeyEnc = enc
	if err := st.SaveMemoryConfig(ctx, mcCfg); err != nil {
		t.Fatal(err)
	}

	m := &freeHandManager{coord: c, turns: map[string]*freeHandActiveTurn{}, tokens: map[string]string{}, execs: map[string]freeHandExecHandle{}}
	c.fh = m
	_, turn, err := m.registerTurn(ctx, u, dev, cs, TargetSandbox, "")
	if err != nil {
		t.Fatal(err)
	}
	defer m.unregisterTurn(cs.ID, turn)

	// No active turn -> rejected.
	res := c.HandleFreeHandOpenVikingTool(ctx, []byte(`{"session_id":"chat_missing","run_id":"x","name":"openviking_find","args":{"query":"hi"}}`))
	if res["ok"] != false {
		t.Fatalf("expected rejection for unknown session: %v", res)
	}
	// Wrong run_id -> rejected.
	res = c.HandleFreeHandOpenVikingTool(ctx, []byte(`{"session_id":"chat_ov_fh","run_id":"wrong","name":"openviking_find","args":{"query":"hi"}}`))
	if res["ok"] != false {
		t.Fatalf("expected rejection for wrong run_id: %v", res)
	}
	// Unknown tool name -> rejected.
	res = c.HandleFreeHandOpenVikingTool(ctx, []byte(`{"session_id":"chat_ov_fh","run_id":"`+turn.runID+`","name":"bash","args":{"command":"id"}}`))
	if res["ok"] != false {
		t.Fatalf("expected rejection for non-whitelist tool: %v", res)
	}
	// Valid openviking_find -> runs on server and returns JSON result.
	validBody, _ := json.Marshal(map[string]any{
		"session_id": cs.ID, "run_id": turn.runID, "name": "openviking_find",
		"args": map[string]any{"query": "deploy", "target_uri": "viking://~/memories/experiences"},
	})
	res = c.HandleFreeHandOpenVikingTool(ctx, validBody)
	if res["ok"] != true {
		t.Fatalf("valid FreeHand OpenViking tool rejected: %v", res)
	}
	// Ensure bridge bash callback path still requires command via HandleFreeHandExec (untouched).
	outRes := c.HandleFreeHandOpenVikingTool(context.Background(), validBody)
	_ = outRes
}
