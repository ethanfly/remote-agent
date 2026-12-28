package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	agentcfg "github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/internal/agent/executor"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/agent/wsclient"
	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/api"
	srvcfg "github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func TestAgentCenter(t *testing.T) {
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
		UploadDir: t.TempDir(), AgentUpdateDir: t.TempDir(),
	}
	broker := sse.NewBroker()
	h := hub.New(st, "test-1.4.0", nil)
	coord := agent.NewCoordinator(cfg, st, h, broker)
	srv := api.New(cfg, st, h, broker, coord, "1.4.0", nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	hc := ts.Client()

	_, data := doJSON(t, hc, "POST", ts.URL+"/api/v1/auth/register", "", map[string]string{"username": "owner_u", "password": "password123"})
	var ownerAuth struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(data, &ownerAuth)
	_, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/auth/register", "", map[string]string{"username": "operator_u", "password": "password123"})
	var opAuth struct {
		User  store.User `json:"user"`
		Token string     `json:"token"`
	}
	_ = json.Unmarshal(data, &opAuth)

	workDir := t.TempDir()
	_, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair-code", ownerAuth.Token, map[string]any{"device_name": "AgentPC", "allowed_roots": []string{workDir}})
	var pc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(data, &pc)
	_, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair", "", map[string]any{
		"code": pc.Code, "name": "AgentPC", "os": runtime.GOOS, "arch": "amd64", "version": "1.4.0",
	})
	var paired struct {
		DeviceID    string `json:"device_id"`
		DeviceToken string `json:"device_token"`
	}
	_ = json.Unmarshal(data, &paired)

	pol := proto.DefaultDevicePolicy()
	pol.FullControl = true
	pol.AutoApproveRead = true
	code, data := doJSON(t, hc, "PATCH", ts.URL+"/api/v1/devices/"+paired.DeviceID, ownerAuth.Token, map[string]any{"policy": pol})
	if code != http.StatusOK {
		t.Fatalf("update policy failed: %d %s", code, data)
	}

	// Grant operator_u an operator role on the device (for owner_only test).
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/grants", ownerAuth.Token, map[string]string{"username": "operator_u", "role": "operator"})
	if code != http.StatusOK {
		t.Fatalf("grant operator failed: %d", code)
	}

	g := guard.New([]string{workDir}, pol)
	ex := executor.New(g)
	agentCtx, agentCancel := context.WithCancel(ctx)
	defer agentCancel()
	cli := wsclient.New(&agentcfg.Config{
		ServerURL: ts.URL, DeviceID: paired.DeviceID, DeviceName: "AgentPC", AllowedRoots: []string{workDir},
	}, paired.DeviceToken, "1.4.0", g, ex, wsclient.Hooks{}, nil)
	go func() { _ = cli.Run(agentCtx) }()
	waitOnline(t, h, paired.DeviceID, true)

	base := ts.URL + "/api/v1/devices/" + paired.DeviceID
	probe := func(token string, want int) string {
		code, data := doJSON(t, hc, "POST", base+"/agents/probe", token, nil)
		if code != want {
			t.Fatalf("probe %d want %d: %s", code, want, data)
		}
		return string(data)
	}
	probe(ownerAuth.Token, 403)
	d, err := st.GetDeviceByID(ctx, paired.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	pol.AgentCenterOwner = d.OwnerID
	update := func() {
		code, data := doJSON(t, hc, "PATCH", base, ownerAuth.Token, map[string]any{"policy": pol})
		if code != 200 {
			t.Fatal(code, string(data))
		}
	}
	update()
	probe(opAuth.Token, 403)
	if code, _ := doJSON(t, hc, "POST", base+"/agents/probe", ownerAuth.Token, map[string]string{"path": "unexpected"}); code != 400 {
		t.Fatal(code)
	}
	restricted := proto.DefaultDevicePolicy()
	restricted.AutoApproveRead = false
	risk, _ := guard.ClassifyRisk(proto.AgentProbe, json.RawMessage("{}"))
	if needs, _ := guard.NeedsApproval(proto.AgentProbe, risk, restricted); !needs {
		t.Fatal("approval bypassed")
	}
	if proto.IsValidTool(proto.AgentProbe) {
		t.Fatal("public tool")
	}
	if _, _, _, err := ex.Run(ctx, proto.ToolCallPayload{Tool: proto.AgentProbe, RequesterID: "other", Args: json.RawMessage("{}")}, nil); err == nil {
		t.Fatal("device accepted other owner")
	}
	source := filepath.Join(workDir, "fake.go")
	if err := os.WriteFile(source, []byte(`package main
 import ("fmt";"os")
 func main(){if len(os.Args)==2 && os.Args[1]=="--version" {fmt.Println("codex-cli 9.8.7 private")}}`), 0600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(workDir, ".local", "bin", "codex.exe")
	if out, err := exec.Command("go", "build", "-o", target, source).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	t.Setenv("USERPROFILE", workDir)
	t.Setenv("HOME", workDir)
	historyURL := base + "/agents/history"
	query := map[string]any{"Provider": "pi", "Root": workDir}
	history := func(token string, want int) string {
		code, b := doJSON(t, hc, "POST", historyURL, token, query)
		if code != want {
			t.Fatalf("history %d want %d %s", code, want, b)
		}
		return string(b)
	}
	history(opAuth.Token, 403)
	query["Root"] = workDir + "/../other"
	history(ownerAuth.Token, 400)
	query["Root"] = workDir
	dir := filepath.Join(workDir, ".pi", "agent", "sessions")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cwd, _ := json.Marshal(workDir)
	lines := `{"type":"session","id":"abc","cwd":` + string(cwd) + "}\n" + strings.Repeat(`{"type":"message","message":{"role":"user","content":"fixture-content token=private"}}`+"\n", 21)
	if err := os.WriteFile(filepath.Join(dir, "abc.jsonl"), []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	var page struct {
		Items    []struct{ ID string }
		Messages []any
		More     bool
	}
	raw := history(ownerAuth.Token, 200)
	if json.Unmarshal([]byte(raw), &page) != nil || len(page.Items) != 1 || strings.Contains(raw, "private") {
		t.Fatal(raw)
	}
	query["ID"] = page.Items[0].ID
	query["Meta"] = map[string]any{"Alias": "custom", "Archived": true, "Pinned": true}
	raw = history(ownerAuth.Token, 200)
	if json.Unmarshal([]byte(raw), &page) != nil || len(page.Messages) != 20 || !page.More {
		t.Fatal(raw)
	}
	history(ownerAuth.Token, 200) // replaying the same metadata is idempotent
	delete(query, "Meta")
	query["Offset"] = 20
	raw = history(ownerAuth.Token, 200)
	if json.Unmarshal([]byte(raw), &page) != nil || len(page.Messages) != 1 || page.More {
		t.Fatal(raw)
	}
	delete(query, "ID")
	delete(query, "Offset")
	query["Filter"] = "archived"
	query["Search"] = "custom"
	if raw = history(ownerAuth.Token, 200); !strings.Contains(raw, `"Pinned":true`) {
		t.Fatal(raw)
	}
	_, logData := doJSON(t, hc, "GET", ts.URL+"/api/v1/audit?device_id="+paired.DeviceID+"&tool=agents.history", ownerAuth.Token, nil)
	if strings.Contains(string(logData), "fixture-content") || !strings.Contains(string(logData), "agent history checked") {
		t.Fatal(string(logData))
	}

	for i := 0; i < 2; i++ {
		result := probe(ownerAuth.Token, 200)
		if strings.Count(result, "version") != 6 || !strings.Contains(result, "9.8.7") || strings.Contains(result, "private") {
			t.Fatal(result)
		}
	}
	_, audit := doJSON(t, hc, "GET", ts.URL+"/api/v1/audit?device_id="+paired.DeviceID+"&tool=agents.probe", ownerAuth.Token, nil)
	if strings.Contains(string(audit), "9.8.7") || strings.Count(string(audit), "agent inventory checked") != 2 {
		t.Fatal(string(audit))
	}
	agentCancel()
	waitOnline(t, h, paired.DeviceID, false)
	probe(ownerAuth.Token, 409)
	history(ownerAuth.Token, 409)
	reconnectCtx, stop := context.WithCancel(ctx)
	defer stop()
	reconnected := wsclient.New(&agentcfg.Config{ServerURL: ts.URL, DeviceID: paired.DeviceID, DeviceName: "AgentPC", AllowedRoots: []string{workDir}}, paired.DeviceToken, "1.4.0", g, ex, wsclient.Hooks{}, nil)
	go func() { _ = reconnected.Run(reconnectCtx) }()
	waitOnline(t, h, paired.DeviceID, true)
	probe(ownerAuth.Token, 200)
	history(ownerAuth.Token, 200)
	pol.AgentCenterOwner = ""
	update()
	history(ownerAuth.Token, 403)
	probe(ownerAuth.Token, 403)
}
