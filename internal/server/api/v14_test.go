package api_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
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

func publishBin(t *testing.T, hc *http.Client, baseURL, token string, data []byte, fields map[string]string) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "agentd.bin")
	_, _ = fw.Write(data)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	req, _ := http.NewRequest("POST", baseURL+"/api/v1/agent/publish", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func TestV14FeaturesEndToEnd(t *testing.T) {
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
	broker := sse.NewBroker()
	h := hub.New(st, "test-1.4.0", nil)
	coord := agent.NewCoordinator(cfg, st, h, broker)
	srv := api.New(cfg, st, h, broker, coord, "1.4.0", nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	hc := ts.Client()

	// Admin alice & viewer bob.
	code, data := doJSON(t, hc, "POST", ts.URL+"/api/v1/auth/register", "", map[string]string{"username": "alice", "password": "password123"})
	if code != http.StatusCreated {
		t.Fatalf("register alice: %d %s", code, data)
	}
	var aliceAuth struct {
		User  store.User `json:"user"`
		Token string     `json:"token"`
	}
	_ = json.Unmarshal(data, &aliceAuth)
	_, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/auth/register", "", map[string]string{"username": "bob", "password": "password123"})
	var bobAuth struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(data, &bobAuth)

	workDir := t.TempDir()
	_, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair-code", aliceAuth.Token, map[string]any{"device_name": "V14-PC", "allowed_roots": []string{workDir}})
	var pc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(data, &pc)
	_, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair", "", map[string]any{
		"code": pc.Code, "name": "V14-PC", "os": runtime.GOOS, "arch": "amd64", "version": "1.3.2",
	})
	var paired struct {
		DeviceID    string `json:"device_id"`
		DeviceToken string `json:"device_token"`
	}
	_ = json.Unmarshal(data, &paired)

	// Grant bob viewer.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/grants", aliceAuth.Token, map[string]string{"username": "bob", "role": "viewer"})
	if code != http.StatusOK {
		t.Fatalf("grant bob viewer failed: %d", code)
	}

	pol := proto.DefaultDevicePolicy()
	pol.FullControl = true
	pol.AutoApproveRead = true
	code, data = doJSON(t, hc, "PATCH", ts.URL+"/api/v1/devices/"+paired.DeviceID, aliceAuth.Token, map[string]any{
		"policy": pol, "group_name": "研发部", "tags": []string{"测试", "核心", "测试"},
	})
	if code != http.StatusOK {
		t.Fatalf("update policy+group: %d %s", code, data)
	}
	var devInfo store.Device
	_ = json.Unmarshal(data, &devInfo)
	if devInfo.GroupName != "研发部" || len(devInfo.Tags) != 2 {
		t.Fatalf("expected group/tags saved (dedup tags), got %+v", devInfo)
	}

	// Connect real daemon.
	g := guard.New([]string{workDir}, pol)
	ex := executor.New(g)
	ex.ProjectHistory(t.TempDir(), paired.DeviceToken)
	notifyCh := make(chan proto.UpdateNotifyPayload, 8)
	mkClient := func(ctx context.Context) *wsclient.Client {
		cli := wsclient.New(&agentcfg.Config{
			ServerURL: ts.URL, DeviceID: paired.DeviceID, DeviceName: "V14-PC", AllowedRoots: []string{workDir},
		}, paired.DeviceToken, "1.3.2", g, ex, wsclient.Hooks{
			OnUpdateNotify: func(u proto.UpdateNotifyPayload) { notifyCh <- u },
		}, nil)
		go func() { _ = cli.Run(ctx) }()
		return cli
	}
	agentCtx, agentCancel := context.WithCancel(ctx)
	defer agentCancel()
	mkClient(agentCtx)
	waitOnline(t, h, paired.DeviceID, true)

	t.Run("ScheduleHTTP", func(t *testing.T) {
		cs := &store.ChatSession{ID: "scheduled_fixture", DeviceID: paired.DeviceID, UserID: aliceAuth.User.ID, Project: &store.Project{ID: "scheduled", Root: workDir, Name: "fixture", Test: "echo scheduled"}}
		if err := st.CreateChatSession(ctx, cs); err != nil {
			t.Fatal(err)
		}
		_, body := doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair-code", aliceAuth.Token, map[string]any{"device_name": "Second", "allowed_roots": []string{workDir}})
		var secondCode struct{ Code string }
		if json.Unmarshal(body, &secondCode) != nil {
			t.Fatal("pair code")
		}
		_, body = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair", "", map[string]any{"code": secondCode.Code, "name": "Second", "os": runtime.GOOS, "arch": "amd64", "version": "1.3.2"})
		second := paired
		if json.Unmarshal(body, &second) != nil || second.DeviceID == paired.DeviceID {
			t.Fatal("second device")
		}
		secondCtx, disconnect := context.WithCancel(ctx)
		defer disconnect()
		guard2 := guard.New([]string{workDir}, pol)
		client := wsclient.New(&agentcfg.Config{ServerURL: ts.URL, DeviceID: second.DeviceID, DeviceName: "Second", AllowedRoots: []string{workDir}}, second.DeviceToken, "1.3.2", guard2, executor.New(guard2), wsclient.Hooks{}, nil)
		go func() { _ = client.Run(secondCtx) }()
		waitOnline(t, h, second.DeviceID, true)
		diagnoses := make(chan string, 10)
		called := make(chan bool, 1)
		model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if bytes.Contains(b, []byte("服务巡检异常")) {
				diagnoses <- string(b)
			}
			if bytes.Contains(b, []byte("scheduled-summary")) {
				select {
				case called <- true:
				default:
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_cache_hit_tokens":2},"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
		}))
		defer model.Close()
		if err := st.CreateModelProfile(ctx, &store.ModelProfile{ID: "scheduled-model", Name: "local", Provider: "vllm", BaseURL: model.URL + "/v1", Model: "fixture", CreatedBy: cs.UserID}); err != nil {
			t.Fatal(err)
		}
		cs2 := &store.ChatSession{ID: "second-fixture", DeviceID: second.DeviceID, UserID: cs.UserID, Project: &store.Project{ID: "second", Root: workDir, Name: "second", Model: "scheduled-model"}}
		if err := st.CreateChatSession(ctx, cs2); err != nil {
			t.Fatal(err)
		}
		item := store.Schedule{ID: "schedule-test", Name: "测试", At: "09:00", Zone: "UTC", CatchUp: true, Steps: []store.WorkflowStep{{Kind: "test", Session: cs.ID}, {Kind: "ai", Session: cs2.ID, Text: "scheduled-summary", Depends: 1}}}
		post := func(token, action string, confirm bool, want int) {
			t.Helper()
			status, b := doJSON(t, hc, "POST", ts.URL+"/api/v1/schedules", token, map[string]any{"Action": action, "Item": item, "Confirmed": confirm})
			if status != want {
				t.Fatalf("%d %s", status, b)
			}
		}
		post(bobAuth.Token, "create", true, 403)
		post(aliceAuth.Token, "create", false, 400)
		post(aliceAuth.Token, "create", true, 200)
		post(aliceAuth.Token, "create", true, 409)
		read := func() store.Schedule {
			a, e := st.Schedules(cs.UserID)
			if e != nil || len(a) != 1 {
				t.Fatal(e, a)
			}
			return a[0]
		}
		item = read()
		post(bobAuth.Token, "delete", true, 409)
		item.Steps[1].Depends = 2
		post(aliceAuth.Token, "edit", true, 403)
		item.Steps[1].Depends = 1
		item.Name = "更新后"
		post(aliceAuth.Token, "edit", true, 200)
		post(aliceAuth.Token, "edit", true, 409)
		item = read()
		if item.Name != "更新后" {
			t.Fatal("edit lost")
		}
		post(aliceAuth.Token, "pause", false, 200)
		item = read()
		post(aliceAuth.Token, "resume", true, 200)
		item = read()
		item.Last = "2000-01-01"
		if e := st.SaveSchedule(cs.UserID, item, false, nil); e != nil {
			t.Fatal(e)
		}
		run, stop := context.WithCancel(ctx)
		defer stop()
		go srv.RunSchedules(run)
		for range 200 {
			item = read()
			if len(item.History) > 0 {
				tasks, e := st.Tasks(cs.UserID, "", item.History[0].Task)
				if e != nil || len(tasks) != 1 {
					t.Fatal(e)
				}
				if tasks[0].State == "completed" {
					if tasks[0].Session != cs2.ID || tasks[0].Done != 2 || len(called) == 0 {
						t.Fatal("missing second device AI turn")
					}
					post(aliceAuth.Token, "delete", false, 200)
					day := time.Now().UTC().Format(time.DateOnly)
					url := ts.URL + "/api/v1/monitor?from=" + day + "&to=" + day
					for _, suffix := range []string{"&from=" + day, "&to=2000-01-01", "&extra=%ZZ"} {
						if code, _ := doJSON(t, hc, "GET", url+suffix, aliceAuth.Token, nil); code != 400 {
							t.Fatalf("invalid monitor query %q returned %d", suffix, code)
						}
					}
					if status, data := doJSON(t, hc, "GET", ts.URL+"/api/v1/monitor?from=2000-01-01&to=2000-01-01", aliceAuth.Token, nil); status != 200 || strings.TrimSpace(string(data)) != "{}" {
						t.Fatal(status, string(data))
					}
					if status, _ := doJSON(t, hc, "POST", url, aliceAuth.Token, map[string]any{"Model": "fixture", "Input": -1, "Cache": 0, "Output": 4}); status != 400 {
						t.Fatal(status)
					}
					price := map[string]any{"Model": "fixture", "Input": 2, "Cache": 1, "Output": 4}
					for _, token := range []string{bobAuth.Token, aliceAuth.Token, aliceAuth.Token} {
						want := 200
						if token == bobAuth.Token {
							want = 400
						}
						if status, data := doJSON(t, hc, "POST", url, token, price); status != want {
							t.Fatal(status, string(data))
						}
					}
					if status, data := doJSON(t, hc, "GET", url, bobAuth.Token, nil); status != 200 || strings.TrimSpace(string(data)) != "{}" {
						t.Fatal(status, string(data))
					}
					if status, data := doJSON(t, hc, "GET", url, aliceAuth.Token, nil); status != 200 || !bytes.Contains(data, []byte(`"Cost":0.000038`)) || !bytes.Contains(data, []byte(`"Success":1`)) {
						t.Fatal(status, string(data))
					}
					if status, _ := doJSON(t, hc, "GET", url+"&owner=bob", aliceAuth.Token, nil); status != 400 {
						t.Fatal(status)
					}
					pending := tasks[0]
					pending.ID = "scheduled-cancel"
					pending.Revision = 0
					pending.Done = 0
					pending.Session = cs.ID
					if e := st.SaveTask(&pending, "paused", "fixture"); e != nil {
						t.Fatal(e)
					}
					status, b := doJSON(t, hc, "POST", ts.URL+"/api/v1/tasks", aliceAuth.Token, map[string]any{"Action": "cancel", "ID": pending.ID, "Revision": pending.Revision})
					if status != 200 || !bytes.Contains(b, []byte("cancelled")) {
						t.Fatal(status, string(b))
					}
					stop()
					for _, signal := range []string{"UP", "TIMEOUT", "report"} {
						kind := "health_ai"
						if signal == "report" {
							kind = "report"
						}
						session := &store.ChatSession{ID: "probe_" + signal, DeviceID: paired.DeviceID, UserID: cs.UserID, Project: &store.Project{ID: "monitor", Name: "monitor", Root: workDir, Test: "echo " + signal, Model: "scheduled-model"}}
						if e := st.CreateChatSession(ctx, session); e != nil {
							t.Fatal(e)
						}
						item = store.Schedule{ID: "monitor-" + signal, Name: "巡检", Zone: "UTC", At: "08:00", CatchUp: true, Steps: []store.WorkflowStep{{Kind: kind, Session: session.ID}}}
						post(bobAuth.Token, "create", true, 403)
						post(aliceAuth.Token, "create", true, 200)
						item = read()
						item.Last = "2000-01-01"
						if e := st.SaveSchedule(cs.UserID, item, false, nil); e != nil {
							t.Fatal(e)
						}
						scan, cancel := context.WithCancel(ctx)
						defer cancel()
						go srv.RunSchedules(scan)
						var result store.Task
						for range 200 {
							item = read()
							if len(item.History) > 0 {
								list, e := st.Tasks(cs.UserID, "", item.History[0].Task)
								if e != nil || len(list) != 1 {
									t.Fatal(e)
								}
								result = list[0]
								if result.State == "completed" || result.State == "failed" {
									break
								}
							}
							time.Sleep(50 * time.Millisecond)
						}
						cancel()
						post(aliceAuth.Token, "delete", false, 200)
						if len(result.Plan) != 1 {
							t.Fatal(result.Log)
						}
						switch signal {
						case "UP":
							if result.State != "completed" || result.Plan[0].Health != "up" || len(diagnoses) != 0 {
								t.Fatal(result.Log)
							}
						case "TIMEOUT":
							if result.State != "failed" || !strings.Contains(result.Plan[0].Summary, "done") || len(diagnoses) != 1 {
								t.Fatal(result.Log)
							}
							today := time.Now().UTC().Format(time.DateOnly)
							if status, data := doJSON(t, hc, "GET", ts.URL+"/api/v1/monitor?from="+today+"&to="+today, aliceAuth.Token, nil); status != 200 || !bytes.Contains(data, []byte(`"Priced":2`)) {
								t.Fatal(status, string(data))
							}
							body := <-diagnoses
							if strings.Contains(body, "scheduled-summary") || strings.Contains(body, "tools") || !strings.Contains(body, "TIMEOUT") {
								t.Fatal("unexpected model context")
							}
						case "report":
							if result.State != "completed" || !strings.Contains(result.Plan[0].Summary, "工作报告") || len(diagnoses) != 0 {
								t.Fatal(result.Log)
							}
						}
					}
					return
				}
				if tasks[0].State == "failed" {
					t.Fatal(tasks[0].Log)
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("schedule timeout")
	})
	t.Run("ProjectHTTP", func(t *testing.T) {
		cs := &store.ChatSession{ID: "chat_fixture", DeviceID: paired.DeviceID, UserID: aliceAuth.User.ID, Project: &store.Project{ID: "project_fixture", Root: workDir, Name: "files"}}
		if err := st.CreateChatSession(ctx, cs); err != nil {
			t.Fatal(err)
		}
		call := func(token, tool, action, path string, want int) []byte {
			t.Helper()
			status, out := doJSON(t, hc, "POST", ts.URL+"/api/v1/sessions/"+cs.ID+"/tool-run", token, map[string]any{"tool": tool, "args": map[string]string{"path": path, "action": action, "content": "sample", "version": "missing"}})
			if status != want {
				t.Fatalf("%s %d %s", action, status, out)
			}
			return out
		}
		call(bobAuth.Token, proto.ToolProjectRead, "history", ".", 403)
		call(aliceAuth.Token, proto.ToolProjectRead, "open", "../outside", 400)
		call(aliceAuth.Token, proto.ToolProjectChange, "save", "sample.txt", 200)
		call(aliceAuth.Token, proto.ToolProjectChange, "save", "sample.txt", 409)
		var rows []struct{ Path string }
		if json.Unmarshal(call(aliceAuth.Token, proto.ToolProjectRead, "history", ".", 200), &rows) != nil || len(rows) != 1 || rows[0].Path != "sample.txt" {
			t.Fatal(rows)
		}
		initRepo := exec.Command("git", "init", "-b", "fixture")
		initRepo.Dir = workDir
		initRepo.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
		if err := initRepo.Run(); err != nil {
			t.Fatal(err)
		}
		call(bobAuth.Token, proto.ToolProjectRead, "git.status", ".", 403)
		if !bytes.Contains(call(aliceAuth.Token, proto.ToolProjectRead, "git.status", ".", 200), []byte("sample.txt")) {
			t.Fatal("missing git status")
		}
		call(aliceAuth.Token, proto.ToolProjectChange, "git.commit", ".", 409)
	})
	// Viewer forbidden on tools/run; whitelist rejects input.control on tools/run.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/tools/run", bobAuth.Token, map[string]any{
		"tool": "fs.list", "args": map[string]any{"path": workDir},
	})
	if code != http.StatusForbidden {
		t.Fatalf("viewer tools/run expected 403, got %d", code)
	}
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/tools/run", aliceAuth.Token, map[string]any{
		"tool": "input.control", "args": map[string]any{"action": "move", "x": 1, "y": 1},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("tools/run must reject input.control with 400, got %d", code)
	}

	// File manager flow over tools/run.
	callTool := func(tool string, args any) (int, map[string]any) {
		cd, cb := doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/tools/run", aliceAuth.Token, map[string]any{
			"tool": tool, "args": args,
		})
		m := map[string]any{}
		_ = json.Unmarshal(cb, &m)
		return cd, m
	}
	sub := filepath.Join(workDir, "fmtest")
	cd, m := callTool("fs.mkdir", map[string]any{"path": sub})
	if cd != 200 || m["status"] != proto.CallStatusSucceeded {
		t.Fatalf("fs.mkdir failed: %d %v", cd, m)
	}
	part1 := strings.Repeat("hello-", 100) // 600 bytes
	part2 := strings.Repeat("world", 200)
	fpath := filepath.Join(sub, "a.txt")
	cd, _ = callTool("fs.write_base64", map[string]any{
		"path": fpath, "content_base64": base64.StdEncoding.EncodeToString([]byte(part1)), "overwrite": true,
	})
	if cd != 200 {
		t.Fatalf("write chunk 1 failed: %d", cd)
	}
	cd, _ = callTool("fs.write_base64", map[string]any{
		"path": fpath, "content_base64": base64.StdEncoding.EncodeToString([]byte(part2)), "append": true,
	})
	if cd != 200 {
		t.Fatalf("write chunk 2 append failed: %d", cd)
	}
	// Audit args for fs.write_base64 must not contain raw base64 payload.
	_, ad := doJSON(t, hc, "GET", ts.URL+"/api/v1/audit?device_id="+paired.DeviceID+"&tool=fs.write_base64", aliceAuth.Token, nil)
	if strings.Contains(string(ad), base64.StdEncoding.EncodeToString([]byte(part2))) {
		t.Fatalf("audit args_json leaked full base64 payload: %s", ad)
	}

	cd, m = callTool("fs.read_base64", map[string]any{"path": fpath, "offset": 0, "length": 2000})
	if cd != 200 || m["status"] != proto.CallStatusSucceeded {
		t.Fatalf("fs.read_base64 failed: %d %v", cd, m)
	}
	outMap := m["output"].(map[string]any)
	rawRead, _ := base64.StdEncoding.DecodeString(outMap["data_base64"].(string))
	if string(rawRead) != part1+part2 {
		t.Fatalf("file content mismatch after append: %q", string(rawRead))
	}
	// Audit output_text for fs.read_base64 must be compact summary (no data_base64).
	_, ad = doJSON(t, hc, "GET", ts.URL+"/api/v1/audit?device_id="+paired.DeviceID+"&tool=fs.read_base64", aliceAuth.Token, nil)
	if strings.Contains(string(ad), outMap["data_base64"].(string)) {
		t.Fatalf("audit output_text leaked base64 file data")
	}

	cd, _ = callTool("fs.rename", map[string]any{"path": fpath, "new_path": "b.txt"})
	if cd != 200 {
		t.Fatalf("fs.rename failed: %d", cd)
	}
	if _, err := os.Stat(filepath.Join(sub, "b.txt")); err != nil {
		t.Fatal("renamed file missing on disk")
	}
	cd, m = callTool("fs.remove", map[string]any{"path": sub, "recursive": false})
	// Non-empty dir non-recursive removal fails at executor level (status failed, HTTP 200).
	if cd == 200 && m["status"] == proto.CallStatusSucceeded {
		t.Fatal("non-recursive remove of non-empty dir should not succeed")
	}
	cd, m = callTool("fs.remove", map[string]any{"path": sub, "recursive": true})
	if cd != 200 || m["status"] != proto.CallStatusSucceeded {
		t.Fatalf("recursive fs.remove failed: %d %v", cd, m)
	}

	// Cancel tool-call endpoint works.
	cd, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/tool-calls/nonexistent_call/cancel", aliceAuth.Token, map[string]any{})
	if cd != http.StatusNotFound {
		t.Fatalf("cancel unknown call should 404, got %d", cd)
	}

	// Input control security gates.
	cd, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/input-control/grant", aliceAuth.Token, map[string]any{})
	if cd != http.StatusConflict {
		t.Fatalf("grant must fail 409 when allow_remote_input=false, got %d", cd)
	}
	pol.AllowRemoteInput = true
	// This daemon has no ConfirmLocal hook. Enable owner-only unattended
	// control without relaxing local confirmation for other high-risk tools.
	pol.RequireLocalHighRisk = true
	pol.UnattendedInputOwner = "another-user"
	code, _ = doJSON(t, hc, "PATCH", ts.URL+"/api/v1/devices/"+paired.DeviceID, aliceAuth.Token, map[string]any{"policy": pol})
	if code != http.StatusForbidden {
		t.Fatalf("unattended control may only target the device owner, got %d", code)
	}
	pol.UnattendedInputOwner = aliceAuth.User.ID
	code, _ = doJSON(t, hc, "PATCH", ts.URL+"/api/v1/devices/"+paired.DeviceID, aliceAuth.Token, map[string]any{"policy": pol})
	if code != http.StatusOK {
		t.Fatalf("enable allow_remote_input failed: %d", code)
	}
	for token, wantLocal := range map[string]bool{aliceAuth.Token: false, bobAuth.Token: true} {
		cd, data = doJSON(t, hc, "GET", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/input-control", token, nil)
		var status struct {
			Local *bool `json:"requires_local"`
		}
		if cd != http.StatusOK || json.Unmarshal(data, &status) != nil || status.Local == nil || *status.Local != wantLocal {
			t.Fatalf("expected requires_local=%v, got %d %s", wantLocal, cd, data)
		}
	}
	cd, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/input-control/grant", aliceAuth.Token, map[string]any{"ttl_sec": 60})
	if cd != http.StatusOK {
		t.Fatalf("grant after enabling allow_remote_input failed: %d %s", cd, data)
	}
	// The grant request returns before the daemon acknowledges local activation.
	activationDeadline := time.Now().Add(3 * time.Second)
	for {
		if grant := h.GetInputGrant(paired.DeviceID); grant != nil && grant.Active && grant.UserID == aliceAuth.User.ID {
			break
		}
		if time.Now().After(activationDeadline) {
			t.Fatal("client did not activate remote input")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// After activation the bogus action reaches the executor's validation.
	cd, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/input-control/run", aliceAuth.Token, map[string]any{"action": "not_a_real_action"})
	if cd != http.StatusConflict || !strings.Contains(string(data), "unsupported input action") {
		t.Fatalf("expected invalid_args denial from daemon (grant passed), got %d %s", cd, data)
	}
	cd, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/input-control/revoke", aliceAuth.Token, map[string]any{})
	if cd != http.StatusOK {
		t.Fatalf("revoke failed: %d", cd)
	}
	// Immediately after revoke, input.control is denied for lack of grant.
	time.Sleep(100 * time.Millisecond)
	cd, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/input-control/run", aliceAuth.Token, map[string]any{"action": "not_a_real_action"})
	if cd != http.StatusConflict || !strings.Contains(string(data), "grant") {
		t.Fatalf("expected no-grant denial after revoke, got %d %s", cd, data)
	}
	if !strings.Contains(string(data), `"duration_ms":0`) {
		t.Fatalf("denied action should have zero execution time: %s", data)
	}

	pol.AllowRemoteInput = false
	code, data = doJSON(t, hc, "PATCH", ts.URL+"/api/v1/devices/"+paired.DeviceID, aliceAuth.Token, map[string]any{"policy": pol})
	var disabled store.Device
	if code != http.StatusOK || json.Unmarshal(data, &disabled) != nil || disabled.Policy.UnattendedInputOwner != "" || !disabled.Policy.RequireLocalHighRisk {
		t.Fatalf("disabling input must clear only its unattended exception: %d %s", code, data)
	}
	logs, err := st.ListAuditLogs(ctx, &aliceAuth.User, store.AuditFilter{Tool: "input.unattended.policy"})
	if err != nil || len(logs) != 2 {
		t.Fatalf("expected unattended enable/disable audit: %v %v", logs, err)
	}

	// Release history, version download, and rollback activation.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/agent/signing-key", aliceAuth.Token, map[string]string{})
	if code != http.StatusCreated {
		t.Fatalf("signing key: %d", code)
	}
	bin140 := append([]byte("MZfake-agent-binary-"), []byte("1.4.0")...)
	bin141 := append([]byte("MZfake-agent-binary-"), []byte("1.4.1")...)
	// Pad so binary len > 64.
	for len(bin140) < 128 {
		bin140 = append(bin140, 0)
	}
	for len(bin141) < 128 {
		bin141 = append(bin141, 0)
	}
	if code, body := publishBin(t, hc, ts.URL, aliceAuth.Token, bin140, map[string]string{"version": "1.4.0", "os": runtime.GOOS, "arch": "amd64"}); code != http.StatusCreated {
		t.Fatalf("publish 1.4.0: %d %s", code, body)
	}
	if code, body := publishBin(t, hc, ts.URL, aliceAuth.Token, bin141, map[string]string{"version": "1.4.1", "os": runtime.GOOS, "arch": "amd64"}); code != http.StatusCreated {
		t.Fatalf("publish 1.4.1: %d %s", code, body)
	}
	_, data = doJSON(t, hc, "GET", ts.URL+"/api/v1/agent/latest?os="+runtime.GOOS+"&arch=amd64&version=1.4.0", "", nil)
	var m140 proto.UpdateManifest
	_ = json.Unmarshal(data, &m140)
	if m140.Version != "1.4.0" {
		t.Fatalf("expected 1.4.0 manifest via ?version=, got %s", data)
	}
	// Public history download returns exact bytes for 1.4.0.
	dlReq, _ := http.NewRequest("GET", ts.URL+m140.DownloadURL, nil)
	dlResp, err := hc.Do(dlReq)
	if err != nil {
		t.Fatal(err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	_ = dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK || !bytes.Equal(dlBytes, bin140) {
		t.Fatalf("history binary download mismatch: status=%d len=%d", dlResp.StatusCode, len(dlBytes))
	}
	// Activate 1.4.0 (rollback latest channel).
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/agent/releases/activate", aliceAuth.Token, map[string]any{"os": runtime.GOOS, "arch": "amd64", "version": "1.4.0"})
	if code != http.StatusOK {
		t.Fatalf("activate history 1.4.0 failed: %d", code)
	}
	_, data = doJSON(t, hc, "GET", ts.URL+"/api/v1/agent/releases", aliceAuth.Token, nil)
	if !strings.Contains(string(data), `"current":true`) {
		t.Fatalf("releases missing current flag: %s", data)
	}

	// Offline push queues with HTTP 200 and auto-pushes when device reconnects.
	agentCancel()
	waitOnline(t, h, paired.DeviceID, false)
	// Give hub a moment to remove conn (already removed synchronously by close handler).
	cd, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/push-update", aliceAuth.Token, map[string]any{"version": "1.4.0"})
	if cd != http.StatusOK || !strings.Contains(string(data), `"queued":true`) {
		t.Fatalf("offline push should return 200 queued:true, got %d %s", cd, data)
	}
	dAfter, _ := st.GetDeviceByID(ctx, paired.DeviceID)
	if dAfter.PendingUpdateVersion != "1.4.0" {
		t.Fatalf("expected PendingUpdateVersion=1.4.0, got %q", dAfter.PendingUpdateVersion)
	}

	// Reconnect agent -> server auto-pushes queued update via NotifyUpdate.
	agentCtx2, agentCancel2 := context.WithCancel(ctx)
	defer agentCancel2()
	mkClient(agentCtx2)
	waitOnline(t, h, paired.DeviceID, true)
	select {
	case u := <-notifyCh:
		if u.Version != "1.4.0" {
			t.Fatalf("expected auto-pushed version 1.4.0, got %+v", u)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("expected auto-push update_notify on agent reconnect")
	}

	// Alerts config & test webhook via API.
	hookRecv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer hookRecv.Close()
	_, data = doJSON(t, hc, "PUT", ts.URL+"/api/v1/alerts/config", aliceAuth.Token, map[string]any{
		"enabled": true, "webhook_url": hookRecv.URL, "webhook_type": "generic",
	})
	if !strings.Contains(string(data), `"ok":true`) {
		t.Fatalf("save alert config failed: %s", data)
	}
	// Viewer bob forbidden from alerts admin endpoints.
	code, _ = doJSON(t, hc, "GET", ts.URL+"/api/v1/alerts/config", bobAuth.Token, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected non-admin alerts config 403, got %d", code)
	}
	_, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/alerts/test", aliceAuth.Token, map[string]any{"channel": "webhook"})
	if !strings.Contains(string(data), `"webhook":"ok"`) {
		t.Fatalf("alert webhook test failed: %s", data)
	}

	// Maintenance: online backup via VACUUM INTO + overview + audit cleanup.
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/system/backup", aliceAuth.Token, map[string]any{})
	if code != http.StatusOK || !strings.Contains(string(data), `"ok":true`) {
		t.Fatalf("manual sqlite backup failed: %d %s", code, data)
	}
	_, data = doJSON(t, hc, "GET", ts.URL+"/api/v1/system/maintenance", aliceAuth.Token, nil)
	var ov struct {
		Backups            []map[string]any `json:"backups"`
		AuditRetentionDays int              `json:"audit_retention_days"`
	}
	_ = json.Unmarshal(data, &ov)
	if len(ov.Backups) == 0 || ov.AuditRetentionDays != 30 {
		t.Fatalf("expected backup listed in overview, got %s", data)
	}
	// Verify backup file is a valid SQLite file (header magic).
	dbBackupName := ""
	for _, b := range ov.Backups {
		if b["kind"] == "db" {
			dbBackupName = b["name"].(string)
			break
		}
	}
	if dbBackupName == "" {
		t.Fatalf("no db backup in overview: %+v", ov.Backups)
	}
	bPath := filepath.Join(filepath.Dir(st.SQLitePath()), "backups", dbBackupName)
	if st.SQLitePath() == "" {
		// :memory: DB — backups still written under fallback dir; find via download endpoint instead.
		_, body := doJSON(t, hc, "GET", ts.URL+"/api/v1/system/backup/download/"+dbBackupName, aliceAuth.Token, nil)
		if !bytes.HasPrefix(body, []byte("SQLite format 3")) {
			t.Fatalf("downloaded backup is not a valid SQLite database: %q", string(body[:minLen(16, len(body))]))
		}
	} else if raw, err := os.ReadFile(bPath); err == nil {
		if !bytes.HasPrefix(raw, []byte("SQLite format 3")) {
			t.Fatalf("backup file missing SQLite header")
		}
	}
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/system/cleanup-audit", aliceAuth.Token, map[string]any{"retention_days": 30})
	if code != http.StatusOK {
		t.Fatalf("cleanup-audit failed: %d", code)
	}
}

func minLen(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func waitOnline(t *testing.T, h *hub.Hub, deviceID string, want bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if h.IsOnline(deviceID) == want {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for IsOnline(%s) == %v", deviceID, want)
}
