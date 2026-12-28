package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/config"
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

func doJSON(t *testing.T, client *http.Client, method, url, token string, body any) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func TestEndToEndControlPlaneAndDaemon(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	cfg := &srvcfg.Config{
		ListenAddr:        "127.0.0.1:0",
		DatabaseURL:       "sqlite://:memory:",
		SecretKey:         "test-secret-key-at-least-32-bytes-long-0123456789",
		AllowRegistration: true,
		SessionTTL:        time.Hour,
		PairingTTLSec:     300,
		AgentUpdateDir:    t.TempDir(),
		FreeHandEnabled:   true,
		FreeHandDir:       t.TempDir(),
	}
	broker := sse.NewBroker()
	h := hub.New(st, "test-1.0", nil)
	coord := agent.NewCoordinator(cfg, st, h, broker)
	srv := api.New(cfg, st, h, broker, coord, "test-1.0", nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	hc := ts.Client()

	// 1. Register first user (becomes admin) and second collaborator user.
	code, data := doJSON(t, hc, "POST", ts.URL+"/api/v1/auth/register", "", map[string]string{
		"username": "alice", "display_name": "Alice", "password": "password123",
	})
	if code != http.StatusCreated {
		t.Fatalf("register alice: %d %s", code, data)
	}
	var aliceAuth struct {
		User  store.User `json:"user"`
		Token string     `json:"token"`
	}
	_ = json.Unmarshal(data, &aliceAuth)
	if aliceAuth.User.Role != "admin" {
		t.Fatalf("expected first user to be admin, got %s", aliceAuth.User.Role)
	}

	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/auth/register", "", map[string]string{
		"username": "bob", "display_name": "Bob", "password": "password123",
	})
	if code != http.StatusCreated {
		t.Fatalf("register bob: %d %s", code, data)
	}
	var bobAuth struct {
		User  store.User `json:"user"`
		Token string     `json:"token"`
	}
	_ = json.Unmarshal(data, &bobAuth)

	// 2. Alice generates a 6-char pairing code.
	workDir := t.TempDir()
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair-code", aliceAuth.Token, map[string]any{
		"device_name":   "Alice-Win11",
		"allowed_roots": []string{workDir},
	})
	if code != http.StatusCreated {
		t.Fatalf("pair-code: %d %s", code, data)
	}
	var pairCode struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(data, &pairCode)
	if len(pairCode.Code) != 6 {
		t.Fatalf("expected 6-char pair code, got %q", pairCode.Code)
	}

	// 3. Daemon pairs using the one-time code.
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair", "", map[string]any{
		"code":          pairCode.Code,
		"name":          "Alice-Win11",
		"hostname":      "DESKTOP-TEST",
		"os":            "windows",
		"arch":          "amd64",
		"version":       "1.0.0",
		"shell":         "powershell",
		"allowed_roots": []string{workDir},
	})
	if code != http.StatusCreated {
		t.Fatalf("pair: %d %s", code, data)
	}
	var paired struct {
		DeviceID    string `json:"device_id"`
		DeviceToken string `json:"device_token"`
	}
	_ = json.Unmarshal(data, &paired)

	// Reusing the same pairing code must fail.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair", "", map[string]any{"code": pairCode.Code})
	if code != http.StatusUnauthorized {
		t.Fatalf("expected reused pair code rejected, got %d", code)
	}

	// 4. Bob cannot view Alice's device until granted.
	code, _ = doJSON(t, hc, "GET", ts.URL+"/api/v1/devices/"+paired.DeviceID, bobAuth.Token, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected bob forbidden, got %d", code)
	}
	// Grant Bob viewer role -> can read device, cannot run tools.
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/grants", aliceAuth.Token, map[string]string{
		"username": "bob", "role": "viewer",
	})
	if code != http.StatusOK {
		t.Fatalf("grant bob viewer: %d %s", code, data)
	}

	// 5. Connect real wsclient daemon over WebSocket.
	agentGuard := guard.New([]string{workDir}, proto.DefaultDevicePolicy())
	agentExec := executor.New(agentGuard)
	notifyCh := make(chan proto.UpdateNotifyPayload, 4)
	client := wsclient.New(&config.Config{
		ServerURL:    ts.URL,
		DeviceID:     paired.DeviceID,
		DeviceName:   "Alice-Win11",
		AllowedRoots: []string{workDir},
	}, paired.DeviceToken, "1.0.0", agentGuard, agentExec, wsclient.Hooks{
		OnUpdateNotify: func(u proto.UpdateNotifyPayload) { notifyCh <- u },
	}, nil)

	agentCtx, agentCancel := context.WithCancel(ctx)
	defer agentCancel()
	go func() { _ = client.Run(agentCtx) }()

	deadline := time.Now().Add(5 * time.Second)
	for !h.IsOnline(paired.DeviceID) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if !h.IsOnline(paired.DeviceID) {
		t.Fatalf("agent did not come online in time")
	}
	// Capabilities arrive with the register frame and gate screen.preview.
	if !h.SupportsTool(paired.DeviceID, proto.ToolFSRead) {
		t.Fatalf("hub did not record daemon capabilities")
	}
	if runtime.GOOS == "windows" && !h.SupportsTool(paired.DeviceID, proto.ToolScreenCapture) {
		t.Fatalf("windows daemon must advertise screen.capture")
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" && h.SupportsTool(paired.DeviceID, proto.ToolScreenCapture) {
		t.Fatalf("unsupported-platform daemon must not advertise screen.capture")
	}
	// A desktop failure must still fail the suite without hiding later daemon checks.
	t.Run("ScreenCapture", func(t *testing.T) {
		code, data := doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/screen-capture", aliceAuth.Token, map[string]any{"max_width": 320})
		if runtime.GOOS == "windows" {
			if code != http.StatusOK {
				t.Fatalf("screen-capture: %d %s", code, data)
			}
			var pv struct {
				URL      string `json:"url"`
				Width    int    `json:"width"`
				OutWidth int    `json:"out_width"`
				Bytes    int    `json:"bytes"`
			}
			_ = json.Unmarshal(data, &pv)
			if pv.Width <= 0 || pv.OutWidth <= 0 || pv.OutWidth > 320 || pv.Bytes <= 0 || pv.URL == "" {
				t.Fatalf("unexpected preview payload: %+v", pv)
			}
			imgReq, _ := http.NewRequest("GET", ts.URL+pv.URL, nil)
			imgReq.Header.Set("Authorization", "Bearer "+aliceAuth.Token)
			imgResp, err := hc.Do(imgReq)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(imgResp.Body)
			_ = imgResp.Body.Close()
			if imgResp.StatusCode != http.StatusOK || !bytes.HasPrefix(body, []byte{0xFF, 0xD8}) {
				t.Fatalf("preview image is not a JPEG: status=%d", imgResp.StatusCode)
			}
			// The audit row keeps a compact summary, never the base64 payload.
			code, data = doJSON(t, hc, "GET", ts.URL+"/api/v1/audit?device_id="+paired.DeviceID+"&tool="+proto.ToolScreenCapture, aliceAuth.Token, nil)
			var audit []store.ToolCallRecord
			_ = json.Unmarshal(data, &audit)
			if code != http.StatusOK || len(audit) == 0 || audit[0].Status != proto.CallStatusSucceeded || strings.Contains(audit[0].OutputText, "data_base64") {
				t.Fatalf("unexpected audit trail for screen.capture: code=%d %+v", code, audit)
			}
		} else if runtime.GOOS == "linux" {
			// On headless CI without X11, screen.capture is supported on Linux but fails to connect to X display (502) or lock (409).
			if code != http.StatusBadGateway && code != http.StatusConflict {
				t.Fatalf("expected linux screen.capture headless error (502/409), got %d %s", code, data)
			}
		} else if code != http.StatusBadGateway {
			t.Fatalf("expected daemon to report screen.capture unsupported (502), got %d %s", code, data)
		}
	})

	// 5b. Publish a signed release and push it to the online daemon via WS.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/agent/signing-key", aliceAuth.Token, map[string]string{})
	if code != http.StatusCreated {
		t.Fatalf("signing-key: %d", code)
	}
	payload := fakeAgentBinary("9.9.9")
	if code, data = publishMultipart(t, hc, ts.URL, aliceAuth.Token, payload, map[string]string{"version": "9.9.9"}); code != http.StatusCreated {
		t.Fatalf("publish: %d %s", code, data)
	}
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/push-update", aliceAuth.Token, nil)
	if code != http.StatusOK {
		t.Fatalf("push-update: %d %s", code, data)
	}
	var pushed struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	_ = json.Unmarshal(data, &pushed)
	if pushed.From != "1.0.0" || pushed.To != "9.9.9" {
		t.Fatalf("unexpected push result: %+v", pushed)
	}
	select {
	case u := <-notifyCh:
		if u.Version != "9.9.9" || u.SHA256 == "" {
			t.Fatalf("unexpected update_notify payload: %+v", u)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("daemon never received update_notify")
	}
	// Non-owner cannot push.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/push-update", bobAuth.Token, nil)
	if code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("expected bob forbidden from push-update, got %d", code)
	}

	// 6. Enable auto_approve_write so write+read works smoothly while shell stays gated!
	pol := proto.DefaultDevicePolicy()
	pol.AutoApproveWrite = true
	pol.AutoApproveShell = false
	code, data = doJSON(t, hc, "PATCH", ts.URL+"/api/v1/devices/"+paired.DeviceID, aliceAuth.Token, map[string]any{
		"policy": pol,
	})
	if code != http.StatusOK {
		t.Fatalf("update policy: %d %s", code, data)
	}
	time.Sleep(50 * time.Millisecond)

	// Create session as Alice.
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/sessions", aliceAuth.Token, map[string]string{
		"device_id": paired.DeviceID,
		"title":     "E2E Session",
	})
	if code != http.StatusCreated {
		t.Fatalf("create session: %d %s", code, data)
	}
	var sess store.ChatSession
	_ = json.Unmarshal(data, &sess)
	t.Run("FreeHand access and session configuration", func(t *testing.T) {
		url := ts.URL + "/api/v1/sessions/" + sess.ID + "/agent-config"
		cfg := map[string]string{"agent_engine": "freehand", "bash_target": "sandbox"}
		for _, path := range []string{"exec", "ov-tool", "cancel-exec"} {
			if status, _ := doJSON(t, hc, "POST", ts.URL+"/api/v1/internal/freehand/"+path, aliceAuth.Token, cfg); status != 401 {
				t.Fatalf("bridge endpoint %s: %d", path, status)
			}
		}
		if status, _ := doJSON(t, hc, "GET", ts.URL+"/api/v1/internal/freehand/context/"+strings.Repeat("0", 64), aliceAuth.Token, nil); status != 403 {
			t.Fatalf("bad context token: %d", status)
		}
		if status, _ := doJSON(t, hc, "PATCH", url, bobAuth.Token, cfg); status != 403 {
			t.Fatalf("viewer changed configuration: %d", status)
		}
		if status, _ := doJSON(t, hc, "PATCH", url, aliceAuth.Token, map[string]string{"bash_target": "host"}); status != 400 {
			t.Fatalf("invalid target: %d", status)
		}
		_, finish := coord.BeginTurn(sess.ID)
		status, _ := doJSON(t, hc, "PATCH", url, aliceAuth.Token, cfg)
		finish()
		if status != 409 {
			t.Fatalf("concurrent patch: %d", status)
		}
		if status, _ := doJSON(t, hc, "PATCH", url, aliceAuth.Token, cfg); status != 200 {
			t.Fatalf("update failed: %d", status)
		}
		stored, err := st.GetChatSession(ctx, sess.ID)
		if err != nil || stored.AgentEngine != "freehand" || stored.BashTarget != "sandbox" {
			t.Fatal("settings not saved")
		}
	})

	// 7. Bob (viewer) tries to create a session & execute tool -> forbidden!
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/sessions", bobAuth.Token, map[string]string{
		"device_id": paired.DeviceID,
	})
	var bobSess store.ChatSession
	_ = json.Unmarshal(data, &bobSess)
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/sessions/"+bobSess.ID+"/tool-run", bobAuth.Token, map[string]any{
		"tool": proto.ToolFSRead, "args": map[string]string{"path": "note.txt"},
	})
	if code != http.StatusForbidden {
		t.Fatalf("expected viewer tool-run forbidden, got %d", code)
	}

	// 8. Alice runs fs.write + fs.read (auto-approved).
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/sessions/"+sess.ID+"/tool-run", aliceAuth.Token, map[string]any{
		"tool": proto.ToolFSWrite,
		"args": map[string]string{"path": "note.txt", "content": "remote-agent e2e ok\n"},
	})
	if code != http.StatusAccepted {
		t.Fatalf("write tool-run: %d", code)
	}
	waitForCallStatus(t, hc, ts.URL, aliceAuth.Token, sess.ID, proto.ToolFSWrite, proto.CallStatusSucceeded)

	// Path escape must be denied!
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/sessions/"+sess.ID+"/tool-run", aliceAuth.Token, map[string]any{
		"tool": proto.ToolFSRead,
		"args": map[string]string{"path": filepath.Join(workDir, "..", "escape.txt")},
	})
	if code != http.StatusAccepted {
		t.Fatalf("escape tool-run: %d", code)
	}
	waitForCallStatus(t, hc, ts.URL, aliceAuth.Token, sess.ID, proto.ToolFSRead, proto.CallStatusDenied)

	// 9. Shell command requires approval -> approve via REST -> succeeds!
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/sessions/"+sess.ID+"/tool-run", aliceAuth.Token, map[string]any{
		"tool": proto.ToolShellExec,
		"args": map[string]string{"command": "echo e2e-shell-approved"},
	})
	if code != http.StatusAccepted {
		t.Fatalf("shell tool-run: %d", code)
	}
	ap := waitForPendingApproval(t, hc, ts.URL, aliceAuth.Token)
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/approvals/"+ap.ID+"/decide", aliceAuth.Token, map[string]string{
		"decision": "approved",
	})
	if code != http.StatusOK {
		t.Fatalf("approve failed: %d %s", code, data)
	}
	rec := waitForCallStatus(t, hc, ts.URL, aliceAuth.Token, sess.ID, proto.ToolShellExec, proto.CallStatusSucceeded)
	if !strings.Contains(rec.OutputText, "e2e-shell-approved") {
		t.Fatalf("unexpected shell output: %q", rec.OutputText)
	}

	// 10. RequireLocalHighRisk blocks phone approval for high-risk commands.
	pol.RequireLocalHighRisk = true
	code, _ = doJSON(t, hc, "PATCH", ts.URL+"/api/v1/devices/"+paired.DeviceID, aliceAuth.Token, map[string]any{"policy": pol})
	if code != http.StatusOK {
		t.Fatalf("update local-only policy failed: %d", code)
	}
	_, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/sessions/"+sess.ID+"/tool-run", aliceAuth.Token, map[string]any{
		"tool": proto.ToolShellExec,
		"args": map[string]string{"command": "git push --force origin main"},
	})
	apHigh := waitForPendingApproval(t, hc, ts.URL, aliceAuth.Token)
	if !apHigh.RequireLocal {
		t.Fatalf("expected require_local=true on high-risk approval")
	}
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/approvals/"+apHigh.ID+"/decide", aliceAuth.Token, map[string]string{
		"decision": "approved",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected remote phone approval rejected for local-only device, got %d", code)
	}
	// Deny cleans it up cleanly.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/approvals/"+apHigh.ID+"/decide", aliceAuth.Token, map[string]string{
		"decision": "denied",
	})
	if code != http.StatusOK {
		t.Fatalf("expected deny allowed, got %d", code)
	}

	// 11. Audit log records every call.
	code, data = doJSON(t, hc, "GET", ts.URL+"/api/v1/audit?device_id="+paired.DeviceID, aliceAuth.Token, nil)
	if code != http.StatusOK {
		t.Fatalf("audit: %d %s", code, data)
	}
	var audit []store.ToolCallRecord
	_ = json.Unmarshal(data, &audit)
	if len(audit) < 4 {
		t.Fatalf("expected >=4 audit entries, got %d", len(audit))
	}

	// 12. Default allowed_roots = ["*"] + signed pre-configured installer download + vLLM model CRUD.
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair-code", aliceAuth.Token, map[string]any{
		"device_name": "Default-All-Roots",
	})
	if code != http.StatusCreated {
		t.Fatalf("default pair-code: %d %s", code, data)
	}
	var defPair struct {
		AllowedRoots []string `json:"allowed_roots"`
		DownloadURL  string   `json:"download_url"`
	}
	_ = json.Unmarshal(data, &defPair)
	if len(defPair.AllowedRoots) != 1 || defPair.AllowedRoots[0] != "*" {
		t.Fatalf("expected default allowed_roots=[*], got %+v", defPair.AllowedRoots)
	}
	// Tampered download signature must fail with 403.
	code, _ = doJSON(t, hc, "GET", defPair.DownloadURL+"0", "", nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected tampered download signature rejected, got %d", code)
	}

	// vLLM keyless model profile CRUD.
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/models", aliceAuth.Token, map[string]any{
		"name":     "Local vLLM Qwen",
		"provider": "vllm",
		"base_url": "http://127.0.0.1:8000/v1",
		"model":    "Qwen/Qwen2.5-Coder-32B-Instruct",
		"api_key":  "",
	})
	if code != http.StatusCreated {
		t.Fatalf("create vllm model: %d %s", code, data)
	}
	var createdModel store.ModelProfile
	_ = json.Unmarshal(data, &createdModel)
	if !createdModel.IsDefault || createdModel.HasAPIKey {
		t.Fatalf("unexpected model profile: %+v", createdModel)
	}
	// Non-admin Bob cannot create models.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/models", bobAuth.Token, map[string]any{
		"name": "Hack", "base_url": "http://127.0.0.1:8000/v1", "model": "x",
	})
	if code != http.StatusForbidden {
		t.Fatalf("expected non-admin model create forbidden, got %d", code)
	}

	// 13. Revoking device immediately drops WSS connection.
	t.Run("RevokeDisconnect", func(t *testing.T) {
		code, _ := doJSON(t, hc, "DELETE", ts.URL+"/api/v1/devices/"+paired.DeviceID, aliceAuth.Token, nil)
		if code != http.StatusOK {
			t.Fatalf("revoke: %d", code)
		}
		deadline := time.Now().Add(3 * time.Second)
		for h.IsOnline(paired.DeviceID) && time.Now().Before(deadline) {
			time.Sleep(25 * time.Millisecond)
		}
		if h.IsOnline(paired.DeviceID) {
			t.Fatalf("expected revoked device to be disconnected")
		}
	})
}

func waitForPendingApproval(t *testing.T, hc *http.Client, baseURL, token string) store.Approval {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, data := doJSON(t, hc, "GET", baseURL+"/api/v1/approvals?state=pending", token, nil)
		var list []store.Approval
		_ = json.Unmarshal(data, &list)
		if len(list) > 0 {
			return list[0]
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for pending approval")
	return store.Approval{}
}

func waitForCallStatus(t *testing.T, hc *http.Client, baseURL, token, sessionID, tool, wantStatus string) store.ToolCallRecord {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	var last []store.ToolCallRecord
	for time.Now().Before(deadline) {
		_, data := doJSON(t, hc, "GET", baseURL+"/api/v1/sessions/"+sessionID, token, nil)
		var resp struct {
			ToolCalls []store.ToolCallRecord `json:"tool_calls"`
		}
		_ = json.Unmarshal(data, &resp)
		last = resp.ToolCalls
		for _, tc := range resp.ToolCalls {
			if tc.Tool == tool && tc.Status == wantStatus {
				return tc
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for tool=%s status=%s, got=%+v", tool, wantStatus, last)
	return store.ToolCallRecord{}
}
