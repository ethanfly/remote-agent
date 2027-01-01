package api_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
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
	}, paired.DeviceToken, "1.4.0", g, ex, wsclient.Hooks{ConfirmLocal: func(call proto.ToolCallPayload, _ proto.RiskLevel, _ string) bool {
		return call.Tool == proto.AgentChat || call.Tool == proto.AgentInstall && strings.Contains(string(call.Args), "9.8.7")
	}}, nil)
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
	source := "../../agent/localagents/testdata/fake.go"
	target := filepath.Join(workDir, ".local", "bin", "codex.exe")
	if out, err := exec.Command("go", "build", "-o", target, source).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	acpBin := filepath.Join(filepath.Dir(target), "agy.exe")
	if out, err := exec.Command("go", "build", "-o", acpBin, "../../agent/localagents/testdata/acp.go").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	prepareACP := func() {
		path := filepath.Join(workDir, ".gemini", "antigravity-cli", "conversation_summaries.db")
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", filepath.Join(workDir, "agy.fixture"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err = db.Exec("CREATE TABLE conversation_summaries(conversation_id,title,preview,workspace_uris,last_modified_time); INSERT INTO conversation_summaries VALUES('abc','title','hello',?,123)", "file:///"+filepath.ToSlash(workDir)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("USERPROFILE", workDir)
	t.Setenv("HOME", workDir)
	t.Setenv("REMOTE_AGENT_INSTALL_PUBLIC_KEY", "")
	preview := map[string]any{"Provider": "codex"}
	for _, tc := range []struct {
		token  string
		body   any
		want   int
		status string
	}{
		{opAuth.Token, preview, 403, ""},
		{ownerAuth.Token, map[string]string{"Provider": "pi", "url": "forbidden"}, 400, ""},
		{ownerAuth.Token, preview, 200, "unconfigured"},
		{ownerAuth.Token, map[string]any{"Provider": "codex", "Apply": true, "Version": "1.2.3", "SHA256": strings.Repeat("a", 64)}, 200, "failed"},
	} {
		code, data := doJSON(t, hc, "POST", base+"/agents/install", tc.token, tc.body)
		if code != tc.want || !strings.Contains(string(data), tc.status) {
			t.Fatal(code, string(data))
		}
	}
	pkg := filepath.Join(workDir, ".remote-agent", "packages", "codex")
	if err := os.MkdirAll(pkg, 0700); err != nil {
		t.Fatal(err)
	}
	fake, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(make([]byte, 32))
	t.Setenv("REMOTE_AGENT_INSTALL_PUBLIC_KEY", hex.EncodeToString(key.Public().(ed25519.PublicKey)))
	digest := fmt.Sprintf("%x", sha256.Sum256(fake))
	manifest, _ := json.Marshal(map[string]string{"Provider": "codex", "Platform": runtime.GOOS + "/" + runtime.GOARCH, "Version": "9.8.7", "SHA256": digest})
	for name, data := range map[string][]byte{"codex.exe": fake, "release.json": manifest, "release.sig": ed25519.Sign(key, manifest)} {
		if err := os.WriteFile(filepath.Join(pkg, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkPackage := func(body any, want string) {
		t.Helper()
		code, data := doJSON(t, hc, "POST", base+"/agents/install", ownerAuth.Token, body)
		if code != 200 || !strings.Contains(string(data), want) || strings.Contains(string(data), "private") {
			t.Fatal(code, string(data))
		}
	}
	checkPackage(preview, "ready")
	checkPackage(map[string]any{"Provider": "codex", "Apply": true, "Version": "9.8.7", "SHA256": digest}, "recheck")
	checkPackage(preview, "installed")
	chat := map[string]string{"Root": workDir, "Provider": "codex", "Key": "native-test-001", "Action": "start", "Prompt": "test $(literal)"}
	post := func(token string, want int) map[string]any {
		t.Helper()
		code, data := doJSON(t, hc, "POST", base+"/agents/chat", token, chat)
		if code != want {
			t.Fatal(code, string(data))
		}
		var state map[string]any
		if err := json.Unmarshal(data, &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	post(opAuth.Token, 403)
	post(ownerAuth.Token, 200)
	post(ownerAuth.Token, 200)
	waitChat := func(status string) map[string]any {
		t.Helper()
		chat["Action"] = "status"
		for i := 0; i < 100; i++ {
			state := post(ownerAuth.Token, 200)
			if state["Status"] == status {
				return state
			}
			time.Sleep(40 * time.Millisecond)
		}
		t.Fatal(post(ownerAuth.Token, 200))
		return nil
	}
	state := waitChat("已完成")
	if state["Text"] != "hello" || len(state["ID"].(string)) != 64 {
		t.Fatal(state)
	}
	chat["ID"] = state["ID"].(string)
	chat["Action"] = "start"
	chat["Prompt"] = "wait"
	post(ownerAuth.Token, 409)
	chat["Key"] = "native-test-002"
	post(ownerAuth.Token, 200)
	if waitChat("回答中")["Text"] != "hello" {
		t.Fatal("snapshot")
	}
	// Verify server-side active run lookup for cross-device resume.
	activeReq := map[string]string{"Root": workDir, "Provider": "codex", "ID": chat["ID"], "Action": "active"}
	codeAct, dataAct := doJSON(t, hc, "POST", base+"/agents/chat", ownerAuth.Token, activeReq)
	var activeState map[string]any
	if codeAct != 200 || json.Unmarshal(dataAct, &activeState) != nil || activeState["Active"] != true || activeState["Key"] != "native-test-002" {
		t.Fatalf("expected active run lookup to return native-test-002, got %d %s", codeAct, dataAct)
	}
	chat["Key"] = "native-test-003"
	chat["Action"] = "start"
	post(ownerAuth.Token, 409)
	chat["Key"] = "native-test-002"
	chat["Action"] = "stop"
	chat["Provider"] = "pi"
	post(ownerAuth.Token, 404)
	chat["Provider"] = "codex"
	chat["ID"] = strings.Repeat("f", 64)
	post(ownerAuth.Token, 404)
	chat["Action"] = "status"
	post(ownerAuth.Token, 404)
	chat["ID"] = state["ID"].(string)
	if post(ownerAuth.Token, 200)["Active"] != true {
		t.Fatal("another session stopped this turn")
	}
	chat["Action"] = "stop"
	post(ownerAuth.Token, 200)
	if stopped := waitChat("已停止"); stopped["Previous"] != chat["ID"] {
		t.Fatal(stopped)
	}
	prepareACP()
	original := chat
	chat = map[string]string{"Root": workDir, "Provider": "antigravity", "Key": "native-agy-001", "Action": "start", "Prompt": "test $(literal)"}
	post(opAuth.Token, 403)
	post(ownerAuth.Token, 200)
	first := waitChat("已完成")
	chat["ID"] = first["ID"].(string)
	chat["Action"] = "start"
	chat["Key"] = "native-agy-002"
	post(ownerAuth.Token, 200)
	if next := waitChat("已完成"); next["Text"] != "hello" || next["ID"] != first["ID"] {
		t.Fatal(next)
	}
	chat = original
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
		Start    int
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
	query["Latest"] = true
	raw = history(ownerAuth.Token, 200)
	if json.Unmarshal([]byte(raw), &page) != nil || len(page.Messages) != 20 || page.More || page.Start != 1 {
		t.Fatal(raw)
	}
	delete(query, "Latest")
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
	delete(query, "Filter")
	delete(query, "Search")
	query["ID"] = page.Items[0].ID
	query["Meta"] = map[string]any{"Alias": "custom", "Archived": false, "Pinned": false}
	history(ownerAuth.Token, 200)
	delete(query, "ID")
	delete(query, "Meta")
	if raw = history(ownerAuth.Token, 200); !strings.Contains(raw, `"Alias":"custom"`) || strings.Contains(raw, `"Pinned":true`) || strings.Contains(raw, `"Archived":true`) {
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
	t.Run("NativeWeixin", func(t *testing.T) {
		pol.FullControl = true
		update()
		cs := store.ChatSession{ID: "native-project", UserID: d.OwnerID, DeviceID: d.ID, Title: "project", Project: &store.Project{Name: "native", Root: workDir}}
		if err := st.CreateChatSession(ctx, &cs); err != nil {
			t.Fatal(err)
		}
		send, receive, _ := pairMock(t, srv, ts, ownerAuth.Token, opAuth.Token, d.ID, cs)
		send(28, "alice", "设备")
		receive("native")
		send(29, "alice", "切换 1")
		receive("已选择会话 1")
		send(30, "alice", "Agent列表")
		receive("codex")
		send(31, "alice", "切换 codex")
		receive("codex")
		user, _ := st.GetUserByID(ctx, d.OwnerID)
		t.Setenv("WX_TEST_DEFAULT_MODEL", "1")
		for _, name := range []string{"pi", "claude", "opencode", "valimart"} {
			program := target
			if name == "opencode" || name == "valimart" {
				program = acpBin
				folder := "opencode"
				schema := "CREATE TABLE session(id,directory,title,time_created,time_updated); CREATE TABLE message(id,session_id,data,time_created); CREATE TABLE part(id,message_id,session_id,data); INSERT INTO session VALUES('abc',?,'title',12,13)"
				if name == "valimart" {
					folder = "valimart-harness"
					schema = "CREATE TABLE session_v2(id,directory,title,time_created,time_updated); CREATE TABLE session_message(id,session_id,type,seq); CREATE TABLE session_part(message_id,session_id,ordinal,type,data); INSERT INTO session_v2 VALUES('abc',?,'title',12,13)"
				}
				if err := os.MkdirAll(filepath.Join(workDir, ".local", "share", folder), 0700); err != nil {
					t.Fatal(err)
				}
				db, err := sql.Open("sqlite", filepath.Join(workDir, name+".fixture"))
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.Exec(schema, workDir)
				db.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Link(program, filepath.Join(filepath.Dir(target), name+".exe")); err != nil {
				t.Fatal(err)
			}
		}
		providers := []string{"codex", "antigravity", "pi", "claude", "opencode", "valimart"}
		for i := 0; i < 2*len(providers); i++ {
			if i == 1 {
				pol.FullControl = false
				update()
			}
			if i >= 4 && i%2 == 0 {
				name := providers[i/2]
				send(100+i, "alice", "切换 "+name)
				receive(name)
			}
			if i == 2 {
				prepareACP()
				send(38, "alice", "切换 antigravity")
				receive("antigravity")
			}
			if i == 1 {
				send(36, "alice", "新建")
				receive("codex")
				send(37, "alice", "继续 2")
				receive("已选择")
			}
			send(200+i, "alice", "test $(literal)")
			receive("已提交")
			if pol.FullControl {
				receive("hello")
				if rows, err := st.ListApprovalsForUser(ctx, user, "pending"); err != nil || len(rows) != 0 {
					t.Fatal(rows, err)
				}
				continue
			}
			send(200+i, "alice", "test $(literal)")
			send(300+i, "mallory", "停止")
			send(400+i, "alice", "切换 remote")
			receive("正在执行")
			rows, err := st.ListApprovalsForUser(ctx, user, "pending")
			for n := 0; len(rows) == 0 && n < 80; n++ {
				time.Sleep(30 * time.Millisecond)
				rows, err = st.ListApprovalsForUser(ctx, user, "pending")
			}
			if err != nil || len(rows) != 1 || rows[0].Tool != proto.AgentChat {
				t.Fatal(rows, err)
			}
			if _, err = coord.ResolveApproval(ctx, rows[0].ID, proto.ApprovalApproved, user.ID, "local_tray"); err != nil {
				t.Fatal(err)
			}
			receive("hello")
		}
		pol.AgentCenterOwner = ""
		update()
		send(60, "alice", "继续 2")
		receive("未授权")
		send(61, "alice", "test $(literal)")
		receive("未授权")
		pol.AgentCenterOwner = d.OwnerID
		update()
		if err := st.DeleteChatSession(ctx, cs.ID); err != nil {
			t.Fatal(err)
		}
		send(62, "alice", "继续 2")
		receive("授权失效")
		send(63, "alice", "test $(literal)")
		receive("授权失效")
	})
	pol.FullControl = true
	update()
	agentCancel()
	waitOnline(t, h, paired.DeviceID, false)
	probe(ownerAuth.Token, 409)
	history(ownerAuth.Token, 409)
	reconnectCtx, stop := context.WithCancel(ctx)
	defer stop()
	reconnected := wsclient.New(&agentcfg.Config{ServerURL: ts.URL, DeviceID: paired.DeviceID, DeviceName: "AgentPC", AllowedRoots: []string{workDir}}, paired.DeviceToken, "1.4.0", g, ex, wsclient.Hooks{}, nil)
	go func() { _ = reconnected.Run(reconnectCtx) }()
	waitOnline(t, h, paired.DeviceID, true)
	checkPackage(preview, "installed")
	probe(ownerAuth.Token, 200)
	history(ownerAuth.Token, 200)
	chat["Key"] = "native-test-001"
	chat["Action"] = "status"
	// The original start had no ID. Only the verified result ID (or the
	// original empty ID) may identify that completed turn after reconnection.
	chat["ID"] = strings.Repeat("f", 64)
	post(ownerAuth.Token, 404)
	chat["ID"] = state["ID"].(string)
	if recovered := post(ownerAuth.Token, 200); recovered["ID"] != state["ID"] || recovered["Done"] != true {
		t.Fatal(recovered)
	}
	chat["Action"] = "start"
	chat["Prompt"] = "test $(literal)"
	chat["Key"] = "native-test-004"
	post(ownerAuth.Token, 200)
	waitChat("已完成")
	pol.RequireLocalHighRisk = true
	update()
	chat["Action"] = "start"
	chat["Prompt"] = "test $(literal)"
	chat["Key"] = "native-test-005"
	post(ownerAuth.Token, 200)
	waitChat("需要设备本机确认（未在设备上点击同意或设备无确认弹窗）")
	pol.RequireLocalHighRisk = false
	update()
	_, chatAudit := doJSON(t, hc, "GET", ts.URL+"/api/v1/audit?device_id="+d.ID+"&tool=agents.chat", ownerAuth.Token, nil)
	if strings.Contains(string(chatAudit), "literal") || strings.Contains(string(chatAudit), "hello") || !strings.Contains(string(chatAudit), "native chat completed") {
		t.Fatal(string(chatAudit))
	}
	pol.AgentCenterOwner = ""
	update()
	post(ownerAuth.Token, 403)
	history(ownerAuth.Token, 403)
	probe(ownerAuth.Token, 403)
}
