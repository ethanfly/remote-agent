package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func TestNormalizeAgentEngineAndTarget(t *testing.T) {
	if NormalizeAgentEngine("") != EngineFreeHand || NormalizeAgentEngine("classic") != EngineClassic || NormalizeAgentEngine("go") != EngineClassic {
		t.Fatal("engine normalization")
	}
	if NormalizeBashTarget("sandbox") != TargetSandbox || NormalizeBashTarget("bogus") != TargetDevice || NormalizeBashTarget("") != TargetDevice {
		t.Fatal("target normalization")
	}
	cfg := &config.Config{FreeHandEnabled: false}
	c := &Coordinator{cfg: cfg}
	if c.DefaultAgentEngine() != EngineClassic || c.SessionAgentEngine(nil) != EngineClassic {
		t.Fatal("disabled freehand must resolve classic")
	}
	c.cfg.FreeHandEnabled = true
	c.cfg.FreeHandDefaultEngine = "freehand"
	if c.SessionAgentEngine(&store.ChatSession{}) != EngineFreeHand {
		t.Fatal("default must be freehand when enabled")
	}
	if c.SessionAgentEngine(&store.ChatSession{AgentEngine: "classic"}) != EngineClassic {
		t.Fatal("session override to classic")
	}
	if c.SessionAgentEngine(&store.ChatSession{Project: &store.Project{}}) != EngineClassic {
		t.Fatal("project session must stay classic")
	}
	if c.SessionAgentEngine(&store.ChatSession{Project: &store.Project{}, AgentEngine: EngineFreeHand}) != EngineFreeHand {
		t.Fatal("explicit project override ignored")
	}
}

func TestFreeHandContextTokenLifecycle(t *testing.T) {
	root := t.TempDir()
	m := &freeHandManager{
		rootDir: root,
		turns:   map[string]*freeHandActiveTurn{},
		tokens:  map[string]string{},
	}
	c := &Coordinator{fh: m}
	sid := "chat_ctx_test"
	m.turns[sid] = &freeHandActiveTurn{ctx: context.Background(), contextToken: "tok123", session: &store.ChatSession{ID: sid}}
	m.tokens["tok123"] = sid

	if _, err := c.ReadFreeHandContext("tok123"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.WriteFreeHandContext("tok123", []byte(`{"bad":1}`)); err == nil {
		t.Fatal("expected schema error")
	}
	n, err := c.WriteFreeHandContext("tok123", []byte(`{"items":[{"role":"user","content":"hi"}],"extra":1}`))
	if err != nil || n != 1 {
		t.Fatalf("write: %v n=%d", err, n)
	}
	raw, err := c.ReadFreeHandContext("tok123")
	if err != nil || !strings.Contains(string(raw), `"hi"`) || strings.Contains(string(raw), `"extra"`) {
		t.Fatalf("read back: %s err=%v", raw, err)
	}
	if _, err := c.ReadFreeHandContext("wrong"); err == nil {
		t.Fatal("unknown token must fail")
	}
	if err := os.MkdirAll(m.exchangeDir(sid), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := m.exportTranscript(sid); err != nil {
		t.Fatal(err)
	}
	if copy, err := readExchangeFile(m.exchangeDir(sid), "transcript.json", 1024); err != nil || string(copy) != string(raw) {
		t.Fatalf("bad export: %s %v", copy, err)
	}
	if _, err := readExchangeFile(m.exchangeDir(sid), "transcript.json", 1); err == nil {
		t.Fatal("oversize exchange file accepted")
	}
	if err := os.Symlink(filepath.Join(m.sessionDir(sid), "transcript.json"), filepath.Join(m.exchangeDir(sid), "link")); err == nil {
		if _, err := readExchangeFile(m.exchangeDir(sid), "link", 1024); err == nil {
			t.Fatal("sandbox link followed")
		}
	}
	m.turns[sid].contextToken = "next"
	if _, err := c.ReadFreeHandContext("tok123"); err == nil {
		t.Fatal("token from previous turn accepted")
	}
	delete(m.turns, sid)
	if _, err := c.ReadFreeHandContext("tok123"); err == nil {
		t.Fatal("token without active turn must fail")
	}
}

func seedFreeHandTestDevice(t *testing.T, st *store.Store, u *store.User, d *store.Device) {
	t.Helper()
	ctx := context.Background()
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatalf("create user: %v", err)
	}
	pc := &store.PairingCode{
		CodeHash:     "hash-" + d.ID,
		OwnerID:      u.ID,
		DeviceName:   d.Name,
		AllowedRoots: d.AllowedRoots,
		ExpiresAt:    time.Now().Add(time.Minute).UnixMilli(),
	}
	if err := st.CreatePairingCode(ctx, pc); err != nil {
		t.Fatalf("pairing code: %v", err)
	}
	d.AllowedRoots = pc.AllowedRoots
	if err := st.ConsumePairingCode(ctx, pc.CodeHash, time.Now().UnixMilli(), d); err != nil {
		t.Fatalf("consume pairing: %v", err)
	}
}

func TestFreeHandSandboxApprovalDeniedAudit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	broker := sse.NewBroker()
	cfg := &config.Config{SecretKey: strings.Repeat("s", 32), FreeHandEnabled: true, FreeHandDefaultEngine: "freehand", AgentMaxSteps: 5}
	c := NewCoordinator(cfg, st, hub.New(st, "test", slog.Default()), broker)

	dev := &store.Device{ID: "dev1", Name: "TestPC", OS: "linux", OwnerID: "u1", Status: "offline", Policy: proto.DevicePolicy{AutoApproveShell: false, ApprovalTTLSec: 10}}
	u := &store.User{ID: "u1", Username: "alice", Role: "user"}
	seedFreeHandTestDevice(t, st, u, dev)
	dev, _ = st.GetDeviceByID(ctx, dev.ID)
	cs := &store.ChatSession{ID: "chat_sbx1", UserID: u.ID, DeviceID: dev.ID, Title: "t", BashTarget: TargetSandbox}
	if err := st.CreateChatSession(ctx, cs); err != nil {
		t.Fatal(err)
	}

	m := &freeHandManager{coord: c, turns: map[string]*freeHandActiveTurn{}, tokens: map[string]string{}, execs: map[string]freeHandExecHandle{}}
	c.fh = m
	_, turn, err := m.registerTurn(ctx, u, dev, cs, TargetSandbox, "")
	if err != nil {
		t.Fatal(err)
	}
	defer m.unregisterTurn(cs.ID, turn)
	for _, bad := range [][2]string{{turn.runID, TargetDevice}, {"wrong", TargetSandbox}} {
		body, _ := json.Marshal(map[string]string{"session_id": cs.ID, "run_id": bad[0], "exec_target": bad[1], "command": "echo bad"})
		if res := c.HandleFreeHandExec(ctx, body); res["ok"] != false || turn.executed.Load() {
			t.Fatal("bad callback accepted")
		}
	}
	type outcome struct {
		res map[string]any
	}
	ch := make(chan outcome, 1)
	go func() {
		ch <- outcome{res: c.runFreeHandSandboxBash(ctx, turn, "sudo rm -rf /tmp/x", "", 10, "call_sbx_test")}
	}()

	// Wait for approval row to be persisted and broadcast.
	var apList []store.Approval
	deadline := time.Now().Add(5 * time.Second)
	var early *outcome
	for time.Now().Before(deadline) {
		apList, _ = st.ListApprovalsForUser(ctx, u, "pending")
		if len(apList) > 0 {
			break
		}
		select {
		case got := <-ch:
			early = &got
		default:
		}
		if early != nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if len(apList) != 1 {
		if early != nil {
			t.Fatalf("sandbox bash returned before approval (policy=%+v): %+v", dev.Policy, early.res)
		}
		t.Fatalf("expected pending approval for sandbox high-risk command, got %d", len(apList))
	}
	if _, err := c.ResolveApproval(ctx, apList[0].ID, proto.ApprovalDenied, "alice", "test"); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-ch:
		if got.res["ok"] != false || !strings.Contains(asString(got.res["note"]), "denied") {
			t.Fatalf("unexpected sandbox denied result: %+v", got.res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sandbox bash did not finish after denial")
	}

	rec, err := st.GetToolCall(ctx, "call_sbx_test")
	if err != nil {
		t.Fatalf("audit record missing: %v", err)
	}
	if rec.Status != proto.CallStatusDenied || rec.ApprovalID != apList[0].ID {
		t.Fatalf("bad audit record: status=%s approval=%s", rec.Status, rec.ApprovalID)
	}
}

func TestFreeHandLocalPythonEndToEnd(t *testing.T) {
	pyBin, err := exec.LookPath("python")
	if err != nil {
		pyBin, err = exec.LookPath("python3")
	}
	if err != nil {
		t.Skip("python not installed on test host")
	}

	const apiKey = "sk-freehand-e2e-supersecret-999888"
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "data", "remote.db")
	st, err := store.Open(context.Background(), "sqlite://"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Mock OpenAI-compatible SSE model.
	var mu sync.Mutex
	var seenBodies [][]byte
	var loopCalls, summaries atomic.Int32
	var sawSummary atomic.Bool
	cancelStarted := make(chan struct{}, 1)
	modelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+apiKey {
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}
		all := readAllBody(r)
		mu.Lock()
		seenBodies = append(seenBodies, all)
		mu.Unlock()

		// Parse request messages deterministically instead of substring-matching raw JSON.
		var reqBody struct {
			Effort string `json:"reasoning_effort"`
			Model  string `json:"model"`
			Tools  []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(all, &reqBody)
		if reqBody.Model == "mock-fh-model" && reqBody.Effort != "high" {
			t.Error("FreeHand lost reasoning effort")
		}
		loop := strings.HasPrefix(reqBody.Model, "loop-")
		if !(loop && len(reqBody.Tools) == 0) && (len(reqBody.Tools) != 1 || reqBody.Tools[0].Function.Name != "bash") {
			t.Error("only bash should be exposed")
		}
		if reqBody.Model == "broken" {
			http.Error(w, `{"error":{"message":"model unavailable"}}`, 400)
			return
		}
		hasToolResult := false
		userText := ""
		for _, msg := range reqBody.Messages {
			if msg.Role == "tool" {
				b, _ := json.Marshal(msg.Content)
				if strings.Contains(string(b), "FH_DEVICE_OK_42") {
					hasToolResult = true
				}
			}
			if msg.Role == "user" {
				b, _ := json.Marshal(msg.Content)
				userText += string(b)
			}
		}

		if strings.Count(userText, "E2E_TASK_ONE") > 1 || strings.Count(userText, "RETRY_ONCE") > 1 {
			t.Error("user prompt duplicated")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Connection", "close")
		fl := w.(http.Flusher)
		send := func(obj string) {
			fmt.Fprintf(w, "data: %s\n\n", obj)
			fl.Flush()
		}
		if loop {
			if len(reqBody.Tools) == 0 {
				summaries.Add(1)
				send(`{"choices":[{"index":0,"delta":{"content":"COMPACT_CHECKPOINT"},"finish_reason":"stop"}]}`)
			} else {
				if strings.Contains(userText, "COMPACT_CHECKPOINT") {
					sawSummary.Store(true)
				}
				n := loopCalls.Add(1)
				if reqBody.Model == "loop-cancel" {
					cancelStarted <- struct{}{}
					select {
					case <-r.Context().Done():
					case <-time.After(5 * time.Second):
					}
					return
				}
				end := int32(8)
				if reqBody.Model == "loop-long" {
					end = 101
				}
				if n <= end {
					send(fmt.Sprintf(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_%d","type":"function","function":{"name":"bash","arguments":"{\"command\":\"echo FH_DEVICE_OK_42\",\"description\":\"step %d\"}"}}]},"finish_reason":null}]}`, n, n))
					send(`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
				} else {
					send(`{"choices":[{"index":0,"delta":{"content":"loop done"},"finish_reason":"stop"}]}`)
				}
			}
			send(`[DONE]`)
			return
		}

		// Turn A first model call: ask for bash. Once bash result is present, reply final text.
		if strings.Contains(userText, "E2E_TASK_ONE") && !hasToolResult {
			send(`{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"先执行命令查看。"},"finish_reason":null}]}`)
			send(`{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_bash_1","type":"function","function":{"name":"bash","arguments":""}}]},"finish_reason":null}]}`)
			send(`{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"command\":\"echo FH_DEVICE_OK_42\",\"description\":\"print marker\"}"}}]},"finish_reason":null}]}`)
			send(`{"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
			send(`[DONE]`)
			return
		}
		if strings.Contains(userText, "E2E_TASK_ONE") && hasToolResult {
			send(`{"id":"c2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"任务完成，拿到 FH_DEVICE_OK_42"},"finish_reason":null}]}`)
			send(`{"id":"c2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
			send(`[DONE]`)
			return
		}
		if strings.Contains(userText, "E2E_AFTER_CLEAR") {
			send(`{"id":"c3","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"清空后新对话正常"},"finish_reason":null}]}`)
			send(`{"id":"c3","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
			send(`[DONE]`)
			return
		}
		send(`{"id":"c4","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"通用回复"},"finish_reason":null}]}`)
		send(`{"id":"c4","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		send(`[DONE]`)
	}))
	defer modelSrv.Close()

	// Callback server standing in for the Go HTTP server (handles bridge exec, cancel-exec, context).
	execCalls := &atomic.Int32{}
	var srv *httptest.Server
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	var coord *Coordinator
	mux.HandleFunc("/api/v1/internal/freehand/exec", func(w http.ResponseWriter, r *http.Request) {
		if !coord.BridgeKeyForInternalHandler(r.Header.Get("X-FreeHand-Bridge-Key")) {
			w.WriteHeader(401)
			return
		}
		var req struct {
			RunID      string `json:"run_id"`
			Command    string `json:"command"`
			TimeoutS   int    `json:"timeout_s"`
			ReqID      string `json:"req_id"`
			SessionID  string `json:"session_id"`
			ExecTarget string `json:"exec_target"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		execCalls.Add(1)
		turn := coord.peekFreeHand().activeTurn(req.SessionID)
		if turn == nil || turn.runID != req.RunID || req.Command != "echo FH_DEVICE_OK_42" || req.ExecTarget != TargetDevice {
			t.Error("unexpected device command")
		}
		w.Header().Set("Content-Type", "application/json")
		output := "FH_DEVICE_OK_42"
		switch req.SessionID {
		case "loop-long":
			output += fmt.Sprint(execCalls.Load())
		case "loop-progress":
			output = strings.Repeat("x", 21000) + fmt.Sprint(execCalls.Load()) + strings.Repeat("y", 21000)
		case "loop-compact", "loop-disabled":
			output += strings.Repeat("x", 10000)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "exit_code": 0, "output": output, "note": "mock-device"})
	})
	mux.HandleFunc("/api/v1/internal/freehand/cancel-exec", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("/api/v1/internal/freehand/context/", func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.URL.Path, "/api/v1/internal/freehand/context/")
		if r.Method == http.MethodPut {
			raw := readAllBody(r)
			n, err := coord.WriteFreeHandContext(tok, raw)
			w.Header().Set("Content-Type", "application/json")
			if err != nil {
				w.WriteHeader(400)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "items": n})
			return
		}
		raw, err := coord.ReadFreeHandContext(tok)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error":"forbidden"}`))
			return
		}
		_, _ = w.Write(raw)
	})
	srv = &httptest.Server{Listener: ln, Config: &http.Server{Handler: mux}}
	srv.Start()
	defer srv.Close()

	cfg := &config.Config{
		SecretKey:             strings.Repeat("k", 32),
		ListenAddr:            ln.Addr().String(),
		PublicURL:             srv.URL,
		DatabaseURL:           "sqlite://" + dbPath,
		FreeHandEnabled:       true,
		FreeHandDir:           filepath.Join(tmp, "fh-runtime"),
		FreeHandLocalPython:   pyBin,
		FreeHandBridgePort:    0,
		FreeHandDefaultEngine: "freehand",
	}
	broker := sse.NewBroker()
	coord = NewCoordinator(cfg, st, hub.New(st, "test", slog.Default()), broker)
	defer coord.StopFreeHand()

	dev := &store.Device{ID: "dev_e2e", Name: "LinuxBox", OS: "linux", Shell: "bash", AllowedRoots: []string{"/tmp"}}
	u := &store.User{ID: "u1", Username: "alice", Role: "user"}
	seedFreeHandTestDevice(t, st, u, dev)
	dev, _ = st.GetDeviceByID(context.Background(), dev.ID)
	cs := &store.ChatSession{ID: "chat_fhe2e1", UserID: u.ID, DeviceID: dev.ID, Title: "会话 · LinuxBox", BashTarget: TargetDevice}
	if err := st.CreateChatSession(context.Background(), cs); err != nil {
		t.Fatal(err)
	}

	// Pre-existing classic message in DB to verify seed_history works.
	_ = st.AppendMessage(context.Background(), &store.Message{ID: "seed1", SessionID: cs.ID, Role: "user", Content: "之前聊过 SEED_MARKER_TOPIC", CreatedAt: time.Now().UnixMilli() - 10000})
	_ = st.AppendMessage(context.Background(), &store.Message{ID: "seed2", SessionID: cs.ID, Role: "assistant", Content: "是的，之前讨论过这个话题", CreatedAt: time.Now().UnixMilli() - 9000})

	// Subscribe to session events before starting turn.
	evCh, unsub := broker.SubscribeSession(cs.ID)
	defer unsub()
	var sseEvents []string

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	llm := &ResolvedLLM{ProfileID: "mp1", Name: "MockLLM", Model: "mock-fh-model", BaseURL: modelSrv.URL + "/v1", APIKey: apiKey, ReasoningEffort: "high"}
	ok := coord.RunFreeHandTurnWithAttachments(ctx, u, dev, cs, "E2E_TASK_ONE 请运行 echo", "", nil, Route{Primary: llm})
	for len(evCh) > 0 {
		sseEvents = append(sseEvents, (<-evCh).Type)
	}
	if !ok {
		if logRaw, rerr := os.ReadFile(filepath.Join(cfg.FreeHandDir, "bridge-local.log")); rerr == nil {
			t.Logf("bridge log:\n%s", truncateForTest(string(logRaw), 4000))
		}
		if sessDir := filepath.Join(cfg.FreeHandDir, "sessions", cs.ID); sessDir != "" {
			if j, jerr := os.ReadFile(filepath.Join(sessDir, "log", "journal.jsonl")); jerr == nil {
				t.Logf("journal:\n%s", truncateForTest(string(j), 4000))
			}
		}
		t.Logf("sse events: %v", sseEvents)
		t.Fatal("first FreeHand turn failed")
	}
	if execCalls.Load() != 1 {
		t.Fatalf("expected 1 bash exec callback, got %d", execCalls.Load())
	}

	// Check SSE events seen: assistant_delta, tool events not required for mock exec, agent_start & agent_done.
	joinedSSE := strings.Join(sseEvents, ",")
	for _, want := range []string{"message", "agent_start", "assistant_delta", "agent_done"} {
		if !strings.Contains(joinedSSE, want) {
			t.Fatalf("missing SSE event %s in %s", want, joinedSSE)
		}
	}

	// Verify DB messages: no role=tool, assistant segments persisted in order.
	msgs, err := st.ListMessages(ctx, cs.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundPre, foundFinal := false, false
	for _, m := range msgs {
		if m.Role == "tool" {
			t.Fatalf("FreeHand must not write role=tool messages to chat DB: %+v", m)
		}
		if m.Role == "assistant" && strings.Contains(m.Content, "先执行命令查看。") {
			foundPre = true
		}
		if m.Role == "assistant" && strings.Contains(m.Content, "任务完成，拿到 FH_DEVICE_OK_42") {
			foundFinal = true
		}
	}
	if !foundPre || !foundFinal {
		t.Fatalf("missing assistant segments in DB: %+v", msgs)
	}
	// Title should be auto-updated from "会话 · " prefix.
	freshCS, _ := st.GetChatSession(ctx, cs.ID)
	if freshCS.Title == "会话 · LinuxBox" {
		t.Fatal("session title was not auto-updated")
	}

	// Verify API key never written to disk anywhere under FreeHandDir.
	_ = filepath.WalkDir(cfg.FreeHandDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, rerr := os.ReadFile(p)
		if rerr == nil && strings.Contains(string(raw), apiKey) {
			t.Errorf("API key leaked into %s", p)
		}
		return nil
	})

	// Verify seed_history was sent on first model call.
	mu.Lock()
	if len(seenBodies) == 0 || !strings.Contains(string(seenBodies[0]), "SEED_MARKER_TOPIC") {
		mu.Unlock()
		t.Fatal("seed_history from previous classic messages was not included in first model request")
	}
	mu.Unlock()

	// /clear resets transcript via bridge /reset and writes context marker.
	ok = coord.RunFreeHandTurnWithAttachments(ctx, u, dev, cs, "/clear", "", nil, Route{Primary: llm})
	if !ok {
		t.Fatal("/clear failed")
	}
	// Next real turn must work cleanly from an empty transcript.
	csNow, _ := st.GetChatSession(ctx, cs.ID)
	ok = coord.RunFreeHandTurnWithAttachments(ctx, u, dev, csNow, "E2E_AFTER_CLEAR", "", nil, Route{Primary: llm})
	if !ok {
		t.Fatal("turn after /clear failed")
	}
	msgs, _ = st.ListMessages(ctx, cs.ID)
	last := msgs[len(msgs)-1]
	if !strings.Contains(last.Content, "清空后新对话正常") {
		t.Fatalf("unexpected last message after clear: %s", last.Content)
	}
	broken := *llm
	broken.Model = "broken"
	if !coord.RunFreeHandTurnWithAttachments(ctx, u, dev, csNow, "RETRY_ONCE", "", nil, Route{Primary: &broken, Backup: llm}) {
		t.Fatal("backup model failed")
	}
	// Context token from finished turn must be expired.
	m := coord.peekFreeHand()
	if m == nil || m.activeTurn(cs.ID) != nil {
		t.Fatal("turn registration must be cleaned up after turn finishes")
	}
	t.Setenv("AGENT_CONTEXT_WINDOWS", `{"loop-compact":16384,"loop-disabled":16384}`)
	for _, tc := range []struct {
		name      string
		settings  *ExecutionSettings
		wantCalls int32
		wantText  string
		ok        bool
	}{
		{"loop-long", nil, 101, "loop done", true},
		{"loop-limit", &ExecutionSettings{FreeHandMaxTurns: 2}, 2, "轮次上限", false},
		{"loop-repeat", &ExecutionSettings{RepeatGuard: true}, 5, "连续 5 次", false},
		{"loop-progress", &ExecutionSettings{RepeatGuard: true}, 8, "loop done", true},
		{"loop-compact", &ExecutionSettings{AutoCompact: true}, 8, "loop done", true},
		{"loop-disabled", &ExecutionSettings{}, 8, "loop done", true},
		{"loop-cancel", nil, 0, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := coord.SaveExecutionSettings(ctx, tc.settings); err != nil {
				t.Fatal(err)
			}
			loopCalls.Store(0)
			summaries.Store(0)
			sawSummary.Store(false)
			execCalls.Store(0)
			session := &store.ChatSession{ID: tc.name, UserID: u.ID, DeviceID: dev.ID, Title: tc.name, BashTarget: TargetDevice}
			if err := st.CreateChatSession(ctx, session); err != nil {
				t.Fatal(err)
			}
			model := *llm
			model.Model = tc.name
			turn, stop := context.WithCancel(ctx)
			defer stop()
			if tc.name == "loop-cancel" {
				go func() {
					select {
					case <-cancelStarted:
						stop()
					case <-turn.Done():
					}
				}()
			}
			var answer string
			got := coord.RunFreeHandTurnWithAttachments(turn, u, dev, session, "work", "", nil, Route{Primary: &model, Answer: &answer})
			if got != tc.ok || execCalls.Load() != tc.wantCalls || !strings.Contains(answer, tc.wantText) || (tc.name == "loop-cancel" && turn.Err() != context.Canceled) {
				msgs, _ := st.ListMessages(ctx, session.ID)
				t.Fatalf("success=%t tools=%d answer=%q messages=%+v", got, execCalls.Load(), answer, msgs)
			}
			if tc.name == "loop-compact" && (!sawSummary.Load() || summaries.Load() == 0) || tc.name == "loop-disabled" && summaries.Load() != 0 {
				t.Fatalf("summaries=%d, reused=%v", summaries.Load(), sawSummary.Load())
			}
		})
	}
}

func readAllBody(r *http.Request) []byte {
	defer r.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := r.Body.Read(buf)
		if n > 0 {
			sb.Write(buf[:n])
		}
		if err != nil {
			break
		}
	}
	return []byte(sb.String())
}

func truncateForTest(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
