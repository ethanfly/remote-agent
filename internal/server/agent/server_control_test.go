package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func TestServerControlSkillContentBudgetAndSchema(t *testing.T) {
	content := ServerControlSkillContent()
	if len(content) == 0 || len(content) > maxServerControlSkillBytes {
		t.Fatalf("server control SKILL.md length %d outside (0, %d] budget", len(content), maxServerControlSkillBytes)
	}
	for _, want := range []string{"name: " + ServerControlSkillName, "server_config", "device_list", "device_exec", "device_agent"} {
		if !strings.Contains(content, want) {
			t.Fatalf("SKILL.md missing %q", want)
		}
	}
	schemas := serverControlToolSchemas()
	if len(schemas) != 4 {
		t.Fatalf("expected 4 schemas, got %d", len(schemas))
	}
	seen := map[string]bool{}
	for _, s := range schemas {
		fn := s["function"].(map[string]any)
		seen[fn["name"].(string)] = true
	}
	for _, want := range []string{"server_config", "device_list", "device_exec", "device_agent"} {
		if !seen[want] {
			t.Fatalf("missing tool schema %q", want)
		}
	}
}

func TestEnsureServerControlSkillIdempotent(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{SecretKey: strings.Repeat("k", 32)}
	c := NewCoordinator(cfg, st, hub.New(st, "test", slog.Default()), sse.NewBroker())

	c.EnsureServerControlSkill(ctx)
	sk, err := st.GetAgentSkillByName(ctx, ServerControlSkillName)
	if err != nil || !sk.Enabled || sk.Source != "builtin" {
		t.Fatalf("unexpected seeded skill: err=%v sk=%+v", err, sk)
	}
	sk.Enabled = false
	if err := st.UpdateAgentSkill(ctx, sk); err != nil {
		t.Fatal(err)
	}
	c.EnsureServerControlSkill(ctx)
	sk2, err := st.GetAgentSkillByName(ctx, ServerControlSkillName)
	if err != nil || sk2.Enabled {
		t.Fatalf("expected admin disable to persist across re-seed, got err=%v enabled=%v", err, sk2.Enabled)
	}
}

func TestServerConfigPermissionsAndSecretMasking(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "sc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{SecretKey: strings.Repeat("k", 32)}
	c := NewCoordinator(cfg, st, hub.New(st, "test", slog.Default()), sse.NewBroker())

	admin := &store.User{ID: "u_admin", Username: "admin", Role: "admin"}
	viewer := &store.User{ID: "u_user", Username: "bob", Role: "user"}
	dev := &store.Device{ID: "dev1", OwnerID: admin.ID, Name: "Box", OS: "linux", Status: "online"}

	// Non-admin cannot mutate.
	rec, err := c.executeServerControlTool(ctx, viewer, dev, "s1", serverConfigToolName,
		json.RawMessage(`{"resource":"skill","action":"create","data":{"name":"x","content":"y"}}`))
	if err == nil || rec.Status != proto.CallStatusFailed || !strings.Contains(err.Error(), "admin role required") {
		t.Fatalf("expected admin rejection, got err=%v rec=%+v", err, rec)
	}

	// Admin creates skill, updates, lists, gets, deletes.
	rec, err = c.executeServerControlTool(ctx, admin, dev, "s1", serverConfigToolName,
		json.RawMessage(`{"resource":"skill","action":"create","data":{"name":"demo-skill","description":"d","content":"hello"}}`))
	if err != nil || rec.Status != proto.CallStatusSucceeded {
		t.Fatalf("create skill failed: err=%v out=%s", err, rec.OutputText)
	}
	// Non-admin can list skills.
	rec, err = c.executeServerControlTool(ctx, viewer, dev, "s1", serverConfigToolName,
		json.RawMessage(`{"resource":"skill","action":"list"}`))
	if err != nil || !strings.Contains(rec.OutputText, "demo-skill") {
		t.Fatalf("list skill failed: err=%v out=%s", err, rec.OutputText)
	}
	rec, err = c.executeServerControlTool(ctx, admin, dev, "s1", serverConfigToolName,
		json.RawMessage(`{"resource":"skill","action":"update","id":"demo-skill","data":{"enabled":false}}`))
	if err != nil || !strings.Contains(rec.OutputText, `"enabled":false`) {
		t.Fatalf("update skill failed: err=%v out=%s", err, rec.OutputText)
	}
	rec, err = c.executeServerControlTool(ctx, admin, dev, "s1", serverConfigToolName,
		json.RawMessage(`{"resource":"skill","action":"delete","id":"demo-skill"}`))
	if err != nil || !strings.Contains(rec.OutputText, `"ok":true`) {
		t.Fatalf("delete skill failed: err=%v out=%s", err, rec.OutputText)
	}

	// MCP secrets are masked in response and redacted in ToolCallRecord.Args.
	rec, err = c.executeServerControlTool(ctx, admin, dev, "s1", serverConfigToolName,
		json.RawMessage(`{"resource":"mcp","action":"create","data":{"name":"m1","transport":"http","url":"https://mcp.example.com/sse","headers":{"Authorization":"Bearer super-secret-hdr"}}}`))
	if err != nil {
		t.Fatalf("create mcp failed: %v", err)
	}
	if strings.Contains(rec.OutputText, "Bearer super-secret-hdr") || strings.Contains(string(rec.Args), "Bearer super-secret-hdr") {
		t.Fatalf("MCP secret leaked! out=%s args=%s", rec.OutputText, string(rec.Args))
	}
	if !strings.Contains(rec.OutputText, `"has_headers":true`) || !strings.Contains(rec.OutputText, `"Authorization"`) {
		t.Fatalf("expected header key metadata, got %s", rec.OutputText)
	}

	// Model create + mask + base_url change guard.
	rec, err = c.executeServerControlTool(ctx, admin, dev, "s1", serverConfigToolName,
		json.RawMessage(`{"resource":"model","action":"create","data":{"name":"mdl1","base_url":"https://api.example.com/v1","api_key":"sk-very-secret-123456","model":"gpt-test"}}`))
	if err != nil {
		t.Fatalf("create model failed: %v", err)
	}
	if strings.Contains(rec.OutputText, "sk-very-secret-123456") || strings.Contains(string(rec.Args), "sk-very-secret-123456") {
		t.Fatalf("model api_key leaked! out=%s args=%s", rec.OutputText, string(rec.Args))
	}
	var created struct {
		Model struct {
			ID string `json:"id"`
		} `json:"model"`
	}
	if err := json.Unmarshal([]byte(rec.OutputText), &created); err != nil {
		t.Fatal(err)
	}
	_, err = c.executeServerControlTool(ctx, admin, dev, "s1", serverConfigToolName,
		json.RawMessage(`{"resource":"model","action":"update","id":"`+created.Model.ID+`","data":{"base_url":"https://other.example.com/v1"}}`))
	if err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Fatalf("expected base_url key guard error, got %v", err)
	}

	// Linked endpoint model blocks connection field mutations.
	mp := &store.ModelProfile{
		ID: "mdl_linked", Name: "linked", Provider: "openai", BaseURL: "https://ep.example.com/v1",
		Model: "m-linked", EndpointID: "ep_1",
	}
	if err := st.CreateModelProfile(ctx, mp); err != nil {
		t.Fatal(err)
	}
	_, err = c.executeServerControlTool(ctx, admin, dev, "s1", serverConfigToolName,
		json.RawMessage(`{"resource":"model","action":"update","id":"mdl_linked","data":{"base_url":"https://evil.example.com/v1"}}`))
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected endpoint conflict guard, got %v", err)
	}
}

func TestDeviceListAndCrossDeviceAuth(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "dev.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{SecretKey: strings.Repeat("k", 32)}
	c := NewCoordinator(cfg, st, hub.New(st, "test", slog.Default()), sse.NewBroker())

	owner := &store.User{ID: "u_owner", Username: "owner", Role: "user"}
	viewer := &store.User{ID: "u_viewer", Username: "viewer", Role: "user"}
	dev1 := &store.Device{ID: "dev_1", OwnerID: owner.ID, Name: "Alpha", OS: "linux", Arch: "amd64", Version: "1.17.1", Status: "online", TokenHash: "tok-dev-1"}
	dev2 := &store.Device{ID: "dev_2", OwnerID: owner.ID, Name: "PausedBox", OS: "windows", Arch: "amd64", Version: "1.17.1", Status: "online", Paused: true, TokenHash: "tok-dev-2"}
	seedFreeHandTestDevice(t, st, owner, dev1)
	if err := st.CreateUser(ctx, viewer); err != nil {
		t.Fatal(err)
	}
	pc2 := &store.PairingCode{CodeHash: "hash-" + dev2.ID, OwnerID: owner.ID, DeviceName: dev2.Name, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	if err := st.CreatePairingCode(ctx, pc2); err != nil {
		t.Fatal(err)
	}
	if err := st.ConsumePairingCode(ctx, pc2.CodeHash, time.Now().UnixMilli(), dev2); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateDeviceStatus(ctx, dev2.ID, "online", true, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertDeviceGrant(ctx, &store.DeviceGrant{DeviceID: dev1.ID, UserID: viewer.ID, Role: proto.RoleViewer, GrantedBy: owner.ID}); err != nil {
		t.Fatal(err)
	}

	rec, err := c.executeServerControlTool(ctx, owner, dev1, "s1", deviceListToolName, json.RawMessage(`{}`))
	if err != nil || !strings.Contains(rec.OutputText, `"Alpha"`) || !strings.Contains(rec.OutputText, `"PausedBox"`) {
		t.Fatalf("owner device_list failed: err=%v out=%s", err, rec.OutputText)
	}
	rec, err = c.executeServerControlTool(ctx, viewer, dev1, "s1", deviceListToolName, json.RawMessage(`{}`))
	if err != nil || !strings.Contains(rec.OutputText, `"Alpha"`) || strings.Contains(rec.OutputText, `"PausedBox"`) {
		t.Fatalf("viewer device_list scoping failed: err=%v out=%s", err, rec.OutputText)
	}
	// Viewer cannot execute on Alpha.
	_, err = c.executeServerControlTool(ctx, viewer, dev1, "s1", deviceExecToolName,
		json.RawMessage(`{"device":"Alpha","tool":"shell.exec","args":{"command":"id"}}`))
	if err == nil || !strings.Contains(err.Error(), "operator role required") {
		t.Fatalf("expected viewer exec rejection, got %v", err)
	}
	// Paused device rejected.
	_, err = c.executeServerControlTool(ctx, owner, dev1, "s1", deviceExecToolName,
		json.RawMessage(`{"device":"PausedBox","tool":"shell.exec","args":{"command":"whoami"}}`))
	if err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("expected paused device rejection, got %v", err)
	}
}

func TestHandleFreeHandServerToolAuthAndScoping(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "srv-fh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{SecretKey: strings.Repeat("k", 32), FreeHandEnabled: true}
	c := NewCoordinator(cfg, st, hub.New(st, "test", slog.Default()), sse.NewBroker())

	u := &store.User{ID: "u_admin", Username: "admin", Role: "admin"}
	dev := &store.Device{ID: "dev_fh", OwnerID: u.ID, Name: "FH", OS: "linux", Status: "online"}
	seedFreeHandTestDevice(t, st, u, dev)
	dev, _ = st.GetDeviceByID(ctx, dev.ID)
	sess := &store.ChatSession{ID: "chat_srv_fh", DeviceID: dev.ID, UserID: u.ID, Title: "t"}
	if err := st.CreateChatSession(ctx, sess); err != nil {
		t.Fatal(err)
	}

	m := &freeHandManager{coord: c, turns: map[string]*freeHandActiveTurn{}, tokens: map[string]string{}, execs: map[string]freeHandExecHandle{}}
	c.fh = m
	_, turn, err := m.registerTurn(ctx, u, dev, sess, TargetDevice, "")
	if err != nil {
		t.Fatal(err)
	}
	defer m.unregisterTurn(sess.ID, turn)

	if res := c.HandleFreeHandServerTool(ctx, []byte(`{"session_id":"missing","run_id":"x","name":"device_list","args":{}}`)); res["ok"] != false {
		t.Fatalf("expected missing session rejection: %v", res)
	}
	if res := c.HandleFreeHandServerTool(ctx, []byte(`{"session_id":"chat_srv_fh","run_id":"wrong","name":"device_list","args":{}}`)); res["ok"] != false {
		t.Fatalf("expected wrong run_id rejection: %v", res)
	}
	if res := c.HandleFreeHandServerTool(ctx, []byte(`{"session_id":"chat_srv_fh","run_id":"`+turn.runID+`","name":"bash","args":{}}`)); res["ok"] != false {
		t.Fatalf("expected disallowed tool rejection: %v", res)
	}
	c.EnsureServerControlSkill(ctx)
	res := c.HandleFreeHandServerTool(ctx, []byte(`{"session_id":"chat_srv_fh","run_id":"`+turn.runID+`","name":"device_list","args":{}}`))
	if res["ok"] != true || !strings.Contains(res["output"].(string), `"FH"`) {
		t.Fatalf("expected valid device_list result, got %v", res)
	}
	// Disabling the skill blocks callback immediately.
	sk, err := st.GetAgentSkillByName(ctx, ServerControlSkillName)
	if err != nil {
		t.Fatal(err)
	}
	sk.Enabled = false
	if err := st.UpdateAgentSkill(ctx, sk); err != nil {
		t.Fatal(err)
	}
	if res := c.HandleFreeHandServerTool(ctx, []byte(`{"session_id":"chat_srv_fh","run_id":"`+turn.runID+`","name":"device_list","args":{}}`)); res["ok"] != false {
		t.Fatalf("expected disabled skill rejection, got %v", res)
	}
}

func TestDeviceAgentAuthorizationChecks(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "devagent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{SecretKey: strings.Repeat("k", 32)}
	c := NewCoordinator(cfg, st, hub.New(st, "test", slog.Default()), sse.NewBroker())

	owner := &store.User{ID: "u_owner", Username: "owner", Role: "admin"}
	op := &store.User{ID: "u_op", Username: "op", Role: "user"}
	dev := &store.Device{
		ID:           "dev_native_1",
		OwnerID:      owner.ID,
		Name:         "DevBox",
		OS:           "windows",
		Arch:         "amd64",
		Version:      "1.17.2",
		Status:       "online",
		TokenHash:    "hash-dev-native-1",
		AllowedRoots: []string{`C:\work`},
		Policy:       proto.DefaultDevicePolicy(),
	}
	seedFreeHandTestDevice(t, st, owner, dev)
	if err := st.CreateUser(ctx, op); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertDeviceGrant(ctx, &store.DeviceGrant{DeviceID: dev.ID, UserID: op.ID, Role: proto.RoleOperator, GrantedBy: owner.ID}); err != nil {
		t.Fatal(err)
	}
	// Agent Center not yet enabled -> rejected even for owner.
	if _, err := c.executeServerControlTool(ctx, owner, dev, "s1", deviceAgentToolName,
		json.RawMessage(`{"device":"DevBox","action":"probe"}`)); err == nil || !strings.Contains(err.Error(), "Agent Center") {
		t.Fatalf("expected Agent Center disabled rejection, got %v", err)
	}
	// Enable Agent Center for owner.
	freshDev, err := st.GetDeviceByID(ctx, dev.ID)
	if err != nil {
		t.Fatal(err)
	}
	pol := freshDev.Policy
	pol.AgentCenterOwner = owner.ID
	if err := st.UpdateDeviceConfig(ctx, freshDev, freshDev.Name, freshDev.AllowedRoots, pol); err != nil {
		t.Fatal(err)
	}
	// Operator still rejected for native agent delegation.
	if _, err := c.executeServerControlTool(ctx, op, dev, "s1", deviceAgentToolName,
		json.RawMessage(`{"device":"DevBox","action":"probe"}`)); err == nil || !strings.Contains(err.Error(), "Agent Center") {
		t.Fatalf("expected non-owner operator rejection, got %v", err)
	}
	// Offline hub rejected cleanly for owner.
	if _, err := c.executeServerControlTool(ctx, owner, dev, "s1", deviceAgentToolName,
		json.RawMessage(`{"device":"DevBox","action":"probe"}`)); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("expected offline rejection, got %v", err)
	}
}
