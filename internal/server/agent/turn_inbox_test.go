package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func setupLiveInputFixture(t *testing.T) (context.Context, *store.Store, *Coordinator, *store.User, *store.Device) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	st, err := store.Open(ctx, "sqlite://"+filepath.ToSlash(filepath.Join(t.TempDir(), "test.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	u := &store.User{ID: "owner", Username: "owner", Role: "user"}
	d := &store.Device{ID: "dev1", Name: "fixture", OS: "linux", AllowedRoots: []string{"/work"}, Policy: proto.DevicePolicy{AutoApproveRead: true, FullControl: true}}
	seedFreeHandTestDevice(t, st, u, d)
	c := NewCoordinator(&config.Config{AgentMaxSteps: 60, FreeHandEnabled: false}, st, hub.New(st, "test", nil), sse.NewBroker())
	if err := c.SaveExecutionSettings(ctx, &ExecutionSettings{ClassicMaxSteps: 60, AutoCompact: true, RepeatGuard: false}); err != nil {
		t.Fatal(err)
	}
	return ctx, st, c, u, d
}

func createLiveSession(t *testing.T, ctx context.Context, st *store.Store, id string, engine string) *store.ChatSession {
	t.Helper()
	cs := &store.ChatSession{ID: id, DeviceID: "dev1", UserID: "owner", Title: "新对话", AgentEngine: engine}
	if err := st.CreateChatSession(ctx, cs); err != nil {
		t.Fatal(err)
	}
	return cs
}

func requestUserTexts(body map[string]any) []string {
	out := []string{}
	msgs, _ := body["messages"].([]any)
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		if m["role"] != "user" {
			continue
		}
		switch c := m["content"].(type) {
		case string:
			out = append(out, c)
		case []any:
			var sb strings.Builder
			for _, p := range c {
				pm, _ := p.(map[string]any)
				if s, ok := pm["text"].(string); ok {
					sb.WriteString(s)
				}
			}
			out = append(out, sb.String())
		}
	}
	return out
}

func dbUserContents(t *testing.T, ctx context.Context, st *store.Store, sid string) []string {
	t.Helper()
	msgs, err := st.ListMessages(ctx, sid)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, m := range msgs {
		if m.Role == "user" {
			out = append(out, m.Content)
		}
	}
	return out
}

func TestClassicSteerDuringFinalAnswerIsInjectedInOrder(t *testing.T) {
	ctx, st, c, u, d := setupLiveInputFixture(t)
	cs := createLiveSession(t, ctx, st, "chat-steer", EngineClassic)

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var mu sync.Mutex
	seenRequests := [][]string{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		seenRequests = append(seenRequests, requestUserTexts(body))
		n := len(seenRequests)
		mu.Unlock()
		if n == 1 {
			close(firstStarted)
			<-releaseFirst
		}
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"第一版结论"},"finish_reason":"stop"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"已按补充调整结论"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	chainCtx, finish := c.BeginTurn(cs.ID)
	if !c.StartChainRun(cs.ID, cs.UserID) {
		t.Fatal("StartChainRun failed")
	}
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		defer finish()
		c.RunWebTurnChain(chainCtx, u, d, cs, "第一轮任务", "", nil, Route{Primary: &ResolvedLLM{Model: "fixture", BaseURL: srv.URL}})
	}()

	<-firstStarted
	item := &PendingInput{Content: "顺便检查磁盘空间"}
	mode, err := c.EnqueueLiveInput(cs.ID, item, LiveInputSteer, EngineClassic)
	if err != nil || mode != LiveInputSteer {
		t.Fatalf("enqueue steer: mode=%s err=%v", mode, err)
	}
	if got := c.PendingInputs(cs.ID); len(got) != 1 || got[0].Content != "顺便检查磁盘空间" {
		t.Fatalf("pending snapshot: %+v", got)
	}
	close(releaseFirst)

	select {
	case <-runDone:
	case <-time.After(15 * time.Second):
		t.Fatal("chain did not finish")
	}
	if active := c.TurnActive(cs.ID); active {
		t.Fatal("turn still active after chain")
	}
	if got := c.PendingInputs(cs.ID); len(got) != 0 {
		t.Fatalf("pending not drained: %+v", got)
	}

	mu.Lock()
	reqs := append([][]string(nil), seenRequests...)
	mu.Unlock()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 model requests, got %d: %+v", len(reqs), reqs)
	}
	if len(reqs[0]) != 1 || reqs[0][0] != "第一轮任务" {
		t.Fatalf("first request user texts: %v", reqs[0])
	}
	if len(reqs[1]) != 2 || reqs[1][0] != "第一轮任务" || reqs[1][1] != "顺便检查磁盘空间" {
		t.Fatalf("steered message missing or out of order in second model call: %v", reqs[1])
	}
	users := dbUserContents(t, ctx, st, cs.ID)
	if len(users) != 2 || users[0] != "第一轮任务" || users[1] != "顺便检查磁盘空间" {
		t.Fatalf("persisted user messages wrong: %v", users)
	}
	msgs, _ := st.ListMessages(ctx, cs.ID)
	for i := 1; i < len(msgs); i++ {
		if msgs[i].CreatedAt <= msgs[i-1].CreatedAt {
			t.Fatalf("non-monotonic message timestamps: %d then %d", msgs[i-1].CreatedAt, msgs[i].CreatedAt)
		}
	}
}

func TestWebQueueRunsFIFOUnderSingleRunningLock(t *testing.T) {
	ctx, st, c, u, d := setupLiveInputFixture(t)
	cs := createLiveSession(t, ctx, st, "chat-queue", EngineClassic)

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var mu sync.Mutex
	promptsSeen := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		ut := requestUserTexts(body)
		last := ut[len(ut)-1]
		mu.Lock()
		promptsSeen = append(promptsSeen, last)
		n := len(promptsSeen)
		mu.Unlock()
		if n == 1 {
			close(firstStarted)
			<-releaseFirst
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"回答:%s"},"finish_reason":"stop"}]}`, strings.NewReplacer("\"", "'", "\\", "").Replace(last))
	}))
	defer srv.Close()

	broker := c.broker
	userEvents, stopSub := broker.SubscribeUser(cs.UserID)
	defer stopSub()

	lockCtx, finish := c.BeginTurn(cs.ID)
	if !c.StartChainRun(cs.ID, cs.UserID) {
		t.Fatal("StartChainRun failed")
	}
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		defer finish()
		c.RunWebTurnChain(lockCtx, u, d, cs, "初始指令", "", nil, Route{Primary: &ResolvedLLM{Model: "fixture", BaseURL: srv.URL}})
	}()

	<-firstStarted
	for _, tc := range []struct{ text, mode string }{
		{"Q1", LiveInputQueue},
		{"/context", LiveInputSteer}, // slash commands always fall back to queue
		{"Q2", LiveInputQueue},
	} {
		gotMode, err := c.EnqueueLiveInput(cs.ID, &PendingInput{Content: tc.text, UserID: u.ID}, tc.mode, EngineClassic)
		if err != nil {
			t.Fatal(err)
		}
		if tc.text == "/context" && gotMode != LiveInputQueue {
			t.Fatalf("slash command should run as queue turn, got %s", gotMode)
		}
	}
	close(releaseFirst)

	select {
	case <-runDone:
	case <-time.After(15 * time.Second):
		t.Fatal("queue chain did not finish in time")
	}

	users := dbUserContents(t, ctx, st, cs.ID)
	want := []string{"初始指令", "Q1", "/context", "Q2"}
	if strings.Join(users, "|") != strings.Join(want, "|") {
		t.Fatalf("FIFO user message order mismatch: got %v want %v", users, want)
	}
	mu.Lock()
	seen := append([]string(nil), promptsSeen...)
	mu.Unlock()
	if strings.Join(seen, "|") != "初始指令|Q1|Q2" {
		t.Fatalf("model calls mismatch (command should not call model): %v", seen)
	}
	if c.TurnActive(cs.ID) || len(c.PendingInputs(cs.ID)) != 0 {
		t.Fatal("chain ended with stale active/pending state")
	}

	// Exactly one running=true and one running=false for the entire multi-turn chain.
	var runningEvents []bool
	timeout := time.After(500 * time.Millisecond)
collect:
	for {
		select {
		case ev := <-userEvents:
			if ev.Type != "session_running" {
				continue
			}
			var p struct {
				SessionID string `json:"session_id"`
				Running   bool   `json:"running"`
			}
			if json.Unmarshal(ev.Data, &p) == nil && p.SessionID == cs.ID {
				runningEvents = append(runningEvents, p.Running)
			}
		case <-timeout:
			break collect
		}
	}
	if len(runningEvents) != 2 || runningEvents[0] != true || runningEvents[1] != false {
		t.Fatalf("session_running should be [true false] across whole chain, got %v", runningEvents)
	}
}

func TestStopTurnClearsQueueAndPreventsFollowUps(t *testing.T) {
	ctx, st, c, u, d := setupLiveInputFixture(t)
	cs := createLiveSession(t, ctx, st, "chat-stopq", EngineClassic)

	started := make(chan struct{})
	stopBlock := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		select {
		case <-stopBlock:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(stopBlock)

	chainCtx, finish := c.BeginTurn(cs.ID)
	if !c.StartChainRun(cs.ID, cs.UserID) {
		t.Fatal("StartChainRun failed")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer finish()
		c.RunWebTurnChain(chainCtx, u, d, cs, "长任务", "", nil, Route{Primary: &ResolvedLLM{Model: "fixture", BaseURL: srv.URL}})
	}()

	<-started
	if _, err := c.EnqueueLiveInput(cs.ID, &PendingInput{Content: "排队后续"}, LiveInputQueue, EngineClassic); err != nil {
		t.Fatal(err)
	}
	if _, err := c.EnqueueLiveInput(cs.ID, &PendingInput{Content: "待注入引导"}, LiveInputSteer, EngineClassic); err != nil {
		t.Fatal(err)
	}
	if len(c.PendingInputs(cs.ID)) != 2 {
		t.Fatal("expected 2 pending items")
	}
	if !c.StopTurn(cs.ID) {
		t.Fatal("StopTurn returned false")
	}
	if got := c.PendingInputs(cs.ID); len(got) != 0 {
		t.Fatalf("StopTurn did not clear pending: %+v", got)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("chain did not exit after stop")
	}
	users := dbUserContents(t, ctx, st, cs.ID)
	if len(users) != 1 || users[0] != "长任务" {
		t.Fatalf("stopped chain executed queued items: %v", users)
	}
}

func TestLiveInputGuardsSingleCancelAndClear(t *testing.T) {
	ctx, _, c, _, _ := setupLiveInputFixture(t)
	cs := createLiveSession(t, ctx, c.store, "chat-guards", EngineClassic)

	if _, err := c.EnqueueLiveInput(cs.ID, &PendingInput{Content: "x"}, LiveInputQueue, EngineClassic); !errors.Is(err, ErrTurnNotRunning) {
		t.Fatalf("expected ErrTurnNotRunning when idle, got %v", err)
	}

	// Non-chain run (WeChat/task style StartRun) must not accept live queue items.
	_, finishNonChain := c.BeginTurn(cs.ID)
	if !c.StartRun(cs.ID, cs.UserID) {
		t.Fatal("StartRun failed")
	}
	active, chain := c.SessionTurnState(cs.ID)
	if !active || chain {
		t.Fatalf("non-chain run state wrong: active=%v chain=%v", active, chain)
	}
	if _, err := c.EnqueueLiveInput(cs.ID, &PendingInput{Content: "x"}, LiveInputQueue, EngineClassic); !errors.Is(err, ErrTurnNotRunning) {
		t.Fatalf("non-chain run accepted queue: %v", err)
	}
	c.StopTurn(cs.ID)
	finishNonChain()

	cs2 := createLiveSession(t, ctx, c.store, "chat-guards2", EngineClassic)
	_, finish := c.BeginTurn(cs2.ID)
	defer finish()
	if !c.StartChainRun(cs2.ID, cs2.UserID) {
		t.Fatal("StartChainRun failed")
	}
	first, err := c.EnqueueLiveInput(cs2.ID, &PendingInput{Content: "第一条"}, LiveInputQueue, EngineClassic)
	if err != nil || first != LiveInputQueue {
		t.Fatal(first, err)
	}
	pending := c.PendingInputs(cs2.ID)
	if len(pending) != 1 {
		t.Fatal("missing pending")
	}
	removed, delivered, err := c.RemovePendingInput(cs2.ID, pending[0].ID)
	if err != nil || !removed || delivered {
		t.Fatalf("cancel queue item: removed=%v delivered=%v err=%v", removed, delivered, err)
	}
	if len(c.PendingInputs(cs2.ID)) != 0 {
		t.Fatal("cancel did not remove item")
	}

	for i := 0; i < MaxLivePendingInputs; i++ {
		if _, err := c.EnqueueLiveInput(cs2.ID, &PendingInput{Content: fmt.Sprintf("m-%d", i)}, LiveInputQueue, EngineClassic); err != nil {
			t.Fatalf("enqueue %d: %v", i, err)
		}
	}
	if _, err := c.EnqueueLiveInput(cs2.ID, &PendingInput{Content: "overflow"}, LiveInputQueue, EngineClassic); !errors.Is(err, ErrTooManyPendingInput) {
		t.Fatalf("expected limit error, got %v", err)
	}
	if n := c.ClearPendingInputs(cs2.ID); n != MaxLivePendingInputs {
		t.Fatalf("clear count=%d want %d", n, MaxLivePendingInputs)
	}
	if len(c.PendingInputs(cs2.ID)) != 0 {
		t.Fatal("ClearPendingInputs left items")
	}
}

func TestConcurrentLiveEnqueueNoLossOrDuplication(t *testing.T) {
	ctx, st, c, u, d := setupLiveInputFixture(t)
	cs := createLiveSession(t, ctx, st, "chat-race", EngineClassic)

	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		time.Sleep(15 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	chainCtx, finish := c.BeginTurn(cs.ID)
	if !c.StartChainRun(cs.ID, cs.UserID) {
		t.Fatal("StartChainRun failed")
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer finish()
		c.RunWebTurnChain(chainCtx, u, d, cs, "种子任务", "", nil, Route{Primary: &ResolvedLLM{Model: "fixture", BaseURL: srv.URL}})
	}()
	<-started

	const N = 8
	var wg sync.WaitGroup
	errs := make(chan error, N)
	ids := make(chan string, N)
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			item := &PendingInput{Content: fmt.Sprintf("并发消息-%d", i), UserID: u.ID}
			if _, err := c.EnqueueLiveInput(cs.ID, item, LiveInputQueue, EngineClassic); err != nil {
				errs <- err
				return
			}
			ids <- item.ID
		}(i)
	}
	wg.Wait()
	close(errs)
	close(ids)
	for err := range errs {
		t.Fatalf("concurrent enqueue failed: %v", err)
	}
	seenIDs := map[string]bool{}
	for id := range ids {
		if seenIDs[id] {
			t.Fatalf("duplicate generated input id %s", id)
		}
		seenIDs[id] = true
	}

	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("concurrent queue chain timed out")
	}
	users := dbUserContents(t, ctx, st, cs.ID)
	if len(users) != N+1 {
		t.Fatalf("expected %d user messages (1 seed + %d queued), got %d: %v", N+1, N, len(users), users)
	}
	counts := map[string]int{}
	for _, s := range users {
		counts[s]++
	}
	if counts["种子任务"] != 1 {
		t.Fatalf("seed count wrong: %v", counts)
	}
	for i := 0; i < N; i++ {
		key := fmt.Sprintf("并发消息-%d", i)
		if counts[key] != 1 {
			t.Fatalf("message %q count=%d, want 1 (all=%v)", key, counts[key], users)
		}
	}
}

func TestFreeHandSteerBridgeLifecycle(t *testing.T) {
	ctx, _, c, _, _ := setupLiveInputFixture(t)
	cs := createLiveSession(t, ctx, c.store, "chat-fh-steer", EngineClassic)

	var mu sync.Mutex
	actions := []string{}
	rejectEnqueue := false
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/steer" {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		mu.Lock()
		actions = append(actions, fmt.Sprintf("%v:%v", body["action"], body["steer_id"]))
		rej := rejectEnqueue
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if body["action"] == "enqueue" && rej {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":"turn not active","code":"turn_closed"}`)
			return
		}
		if body["action"] == "remove" {
			fmt.Fprint(w, `{"ok":true,"removed":true}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"queued":true,"status":"queued"}`)
	}))
	defer bridge.Close()

	m := &freeHandManager{
		turns:      map[string]*freeHandActiveTurn{"chat-fh-steer": {runID: "run-123"}},
		tokens:     map[string]string{},
		bridgeKey:  "k",
		ctrlClient: bridge.Client(),
	}
	m.endpoint.Store(bridge.URL)
	c.fh = m

	_, finish := c.BeginTurn(cs.ID)
	defer finish()
	if !c.StartChainRun(cs.ID, cs.UserID) {
		t.Fatal("StartChainRun failed")
	}

	// 1. Enqueue steer -> bridge enqueue 200 -> status becomes steering; steer_consumed persists once.
	it1 := &PendingInput{Content: "引导1", UserID: "owner"}
	if _, err := c.EnqueueLiveInput(cs.ID, it1, LiveInputSteer, EngineFreeHand); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		p := c.PendingInputs(cs.ID)
		if len(p) == 1 && p[0].Status == "steering" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("steer not delivered to bridge: %+v", c.PendingInputs(cs.ID))
		}
		time.Sleep(10 * time.Millisecond)
	}
	got := c.consumeFreeHandSteers(cs.ID, []string{it1.ID})
	if len(got) != 1 || got[0].Content != "引导1" {
		t.Fatalf("consumeFreeHandSteers returned %+v", got)
	}
	if again := c.consumeFreeHandSteers(cs.ID, []string{it1.ID}); len(again) != 0 {
		t.Fatal("steer consumed twice")
	}
	if len(c.PendingInputs(cs.ID)) != 0 {
		t.Fatal("consumed steer still in pending list")
	}

	// 2. Remove a pending bridge steer -> bridge remove called and removed.
	it2 := &PendingInput{Content: "引导2", UserID: "owner", Mode: LiveInputSteer, engine: EngineFreeHand}
	it2.bridgeSent = true
	it2.Status = "steering"
	c.mu.Lock()
	box := c.inboxForLocked(cs.ID)
	box.items = append(box.items, it2)
	box.track[it2.ID] = it2
	c.mu.Unlock()
	removed, delivered, err := c.RemovePendingInput(cs.ID, it2.ID)
	if err != nil || !removed || delivered {
		t.Fatalf("RemovePendingInput: removed=%v delivered=%v err=%v", removed, delivered, err)
	}

	// 3. Bridge returns 409 on enqueue (turn ended right then) -> item converts to queue (not lost).
	mu.Lock()
	rejectEnqueue = true
	mu.Unlock()
	it3 := &PendingInput{Content: "边界消息", UserID: "owner"}
	if _, err := c.EnqueueLiveInput(cs.ID, it3, LiveInputSteer, EngineFreeHand); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		p := c.PendingInputs(cs.ID)
		if len(p) == 1 && p[0].Mode == LiveInputQueue {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("409 steer was not converted to queue: %+v", c.PendingInputs(cs.ID))
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 4. Unconsumed at normal turn end -> queue; at cancelled turn -> dropped.
	it4 := &PendingInput{ID: "s-left", Content: "未消费", Mode: LiveInputSteer, engine: EngineFreeHand}
	it4b := &PendingInput{ID: "s-cancel", Content: "停止残留", Mode: LiveInputSteer, engine: EngineFreeHand}
	c.mu.Lock()
	box.items = append(box.items, it4, it4b)
	box.track[it4.ID] = it4
	box.track[it4b.ID] = it4b
	c.mu.Unlock()
	c.handleFreeHandUnconsumedSteers(cs.ID, []string{"s-left"}, false)
	c.handleFreeHandUnconsumedSteers(cs.ID, []string{"s-cancel"}, true)
	remaining := c.PendingInputs(cs.ID)
	foundLeft, foundCancel := false, false
	for _, p := range remaining {
		if p.ID == "s-left" && p.Mode == LiveInputQueue {
			foundLeft = true
		}
		if p.ID == "s-cancel" {
			foundCancel = true
		}
	}
	if !foundLeft || foundCancel {
		t.Fatalf("unconsumed steer reconciliation wrong: %+v", remaining)
	}
	mu.Lock()
	joined := strings.Join(actions, ",")
	mu.Unlock()
	if !strings.Contains(joined, "remove:"+it2.ID) {
		t.Fatalf("bridge remove was not called: %s", joined)
	}
}
