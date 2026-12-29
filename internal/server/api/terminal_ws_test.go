package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/internal/agent/executor"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/agent/wsclient"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
	"github.com/go-chi/chi/v5"
)

func terminalFixture(t *testing.T, ctx context.Context, policyJSON ...string) (*store.Store, *httptest.Server) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := store.Open(ctx, "sqlite://:memory:")
	check(err)
	t.Cleanup(func() { db.Close() })
	for _, id := range []string{"owner", "other"} {
		check(db.CreateUser(ctx, &store.User{ID: id, Username: id, Role: "admin"}))
		check(db.CreateUserSession(ctx, &store.UserSession{ID: id, UserID: id, TokenHash: auth.HashToken(id), ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}))
	}
	policy := `{"full_control":true,"terminal_owner":"owner"}`
	if len(policyJSON) > 0 && policyJSON[0] != "" {
		policy = policyJSON[0]
	}
	_, err = db.RawDB().ExecContext(ctx, `INSERT INTO devices (id,owner_id,name,hostname,os,arch,version,shell,token_hash,allowed_roots_json,policy_json,status,paused,last_seen_at,created_at,revoked_at) VALUES ('dev','owner','pc','','windows','amd64','','','fixture','["*"]',?,'offline',0,0,1,0)`, policy)
	check(err)
	device, err := db.GetDeviceByID(ctx, "dev")
	check(err)
	srv := &Server{store: db, hub: hub.New(db, "test", nil)}
	router := chi.NewRouter()
	router.With(srv.requireAuth).Get("/devices/{id}/terminal", srv.handleTerminal)
	router.With(srv.requireAuth).Get("/devices/{id}/terminal/sessions", srv.handleTerminalSessions)
	router.Get("/ws/agent", func(w http.ResponseWriter, r *http.Request) {
		socket, err := websocket.Accept(w, r, nil)
		if err == nil {
			srv.hub.ServeConn(r.Context(), device, socket)
		}
	})
	ts := httptest.NewServer(router)
	t.Cleanup(ts.Close)
	return db, ts
}

func TestTerminalWebSocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, ts := terminalFixture(t, ctx)
	base := "ws" + strings.TrimPrefix(ts.URL, "http")
	agent, _, err := websocket.Dial(ctx, base+"/ws/agent", nil)
	check(err)
	defer agent.CloseNow()
	send := func(kind, id string, data any) {
		t.Helper()
		frame, err := proto.NewFrame(kind, id, "", 0, data)
		check(err)
		check(wsjson.Write(ctx, agent, frame))
	}
	send(proto.FrameRegister, "", proto.RegisterPayload{Capabilities: []string{proto.TerminalCapability}})
	var frame proto.Frame
	check(wsjson.Read(ctx, agent, &frame))
	dial := func(id, origin string, want int) *websocket.Conn {
		t.Helper()
		headers := http.Header{"Origin": {origin}, "Cookie": {sessionCookieName + "=" + id}}
		ws, res, err := websocket.Dial(ctx, base+"/devices/dev/terminal", &websocket.DialOptions{HTTPHeader: headers})
		if res == nil || res.StatusCode != want {
			t.Fatalf("dial: %v %v", res, err)
		}
		if want == 101 {
			check(err)
		}
		return ws
	}
	dial("other", ts.URL, 403)
	dial("owner", "https://other.invalid", 403)
	dial("unknown", ts.URL, 401)
	read := func(op string) proto.TerminalRequest {
		t.Helper()
		var f proto.Frame
		check(wsjson.Read(ctx, agent, &f))
		var req proto.TerminalRequest
		check(json.Unmarshal(f.Payload, &req))
		if f.Type != proto.FrameTerminal || req.Owner != "owner" || req.Device != "dev" || req.Action.Op != op {
			t.Fatalf("unexpected frame %v", f.Type)
		}
		frame = f
		return req
	}
	ws := dial("owner", ts.URL, 101)
	defer ws.CloseNow()
	check(wsjson.Write(ctx, ws, proto.TerminalAction{Op: "open", Cols: 80, Rows: 24}))
	req := read("open")
	if !terminalID.MatchString(req.Session) {
		t.Fatal("invalid session")
	}
	respond := func(state string, seq int64, data string) {
		send(proto.FrameTerminalEvent, frame.ID, proto.TerminalEvent{State: state, Session: req.Session, Seq: seq, Data: []byte(data)})
	}
	respond("ready", 0, "")
	var event proto.TerminalEvent
	check(wsjson.Read(ctx, ws, &event))
	if event.State != "ready" {
		t.Fatal(event.State)
	}
	check(wsjson.Write(ctx, ws, proto.TerminalAction{Op: "input", Data: "private-input"}))
	if read("input").Action.Data != "private-input" {
		t.Fatal("input dropped")
	}
	respond("output", 1, "private-output")
	check(wsjson.Read(ctx, ws, &event))
	if string(event.Data) != "private-output" {
		t.Fatal("output dropped")
	}
	ws.CloseNow()
	read("detach")
	resumed := dial("owner", ts.URL, 101)
	defer resumed.CloseNow()
	check(wsjson.Write(ctx, resumed, proto.TerminalAction{Op: "resume", Session: req.Session, After: 1, Cols: 60, Rows: 20}))
	if got := read("resume"); got.Action.After != 1 || got.Session != req.Session {
		t.Fatal("cursor changed")
	}
	respond("ready", 0, "")
	check(wsjson.Read(ctx, resumed, &event))
	check(db.DeleteUserSession(ctx, auth.HashToken("owner")))
	read("revoke")
	read("detach")
	rows, err := db.ListAuditLogs(ctx, &store.User{ID: "owner"}, store.AuditFilter{Tool: "terminal.session"})
	check(err)
	if len(rows) < 4 {
		t.Fatal("missing audit")
	}
	data, _ := json.Marshal(rows)
	if strings.Contains(string(data), "private-") {
		t.Fatal("payload in audit")
	}
}

func TestTerminalDaemon(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("platform unsupported")
	}
	dir := t.TempDir()
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOME", dir)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Default policy has require_local_high_risk=false: interactive terminal opens
	// immediately without any local client prompt (ConfirmLocal hook is nil).
	_, ts := terminalFixture(t, ctx)
	g := guard.New([]string{"*"}, proto.DefaultDevicePolicy())
	registered := make(chan struct{}, 1)
	client := wsclient.New(&config.Config{ServerURL: ts.URL, DeviceID: "dev"}, "fixture", "local", g, executor.New(g), wsclient.Hooks{
		OnRegistered: func(proto.RegisteredPayload) { registered <- struct{}{} },
	}, nil)
	done := make(chan struct{})
	go func() { defer close(done); _ = client.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Error("daemon did not stop")
		}
	}()
	select {
	case <-registered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	dial := func(a proto.TerminalAction) (*websocket.Conn, proto.TerminalEvent) {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/devices/dev/terminal", &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {sessionCookieName + "=owner"}, "Origin": {ts.URL}}})
		check(err)
		a.Cols = 80
		a.Rows = 24
		check(wsjson.Write(ctx, ws, a))
		var event proto.TerminalEvent
		check(wsjson.Read(ctx, ws, &event))
		return ws, event
	}
	first, event := dial(proto.TerminalAction{Op: "open"})
	defer first.CloseNow()
	if event.State != "ready" {
		t.Fatal(event.State)
	}
	session := event.Session
	for _, user := range []string{"owner", "other"} {
		request, err := http.NewRequestWithContext(ctx, "GET", ts.URL+"/devices/dev/terminal/sessions", nil)
		check(err)
		request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: user})
		response, err := ts.Client().Do(request)
		check(err)
		if user == "owner" {
			var sessions []string
			check(json.NewDecoder(response.Body).Decode(&sessions))
			if len(sessions) != 1 || sessions[0] != session {
				t.Fatal("missing active session")
			}
		} else if response.StatusCode != 403 {
			t.Fatal("other user can enumerate sessions")
		}
		response.Body.Close()
	}
	check(wsjson.Write(ctx, first, proto.TerminalAction{Op: "resize", Cols: 72, Rows: 20}))
	check(wsjson.Write(ctx, first, proto.TerminalAction{Op: "input", Data: "echo local-terminal-check\r"}))
	var output strings.Builder
	for strings.Count(output.String(), "local-terminal-check") < 2 {
		check(wsjson.Read(ctx, first, &event))
		if event.State != "output" {
			t.Fatal(event.State)
		}
		output.Write(event.Data)
	}
	next, event := dial(proto.TerminalAction{Op: "takeover", Session: session})
	defer next.CloseNow()
	if event.State != "ready" {
		t.Fatal(event.State)
	}
	for event.State != "taken" {
		check(wsjson.Read(ctx, first, &event))
	}
	check(wsjson.Read(ctx, next, &event))
	if event.State != "output" || event.Seq != 1 {
		t.Fatalf("replay %s %d", event.State, event.Seq)
	}
	last := event.Seq
	next.CloseNow()
	for i := 0; i < 10; i++ {
		next, event = dial(proto.TerminalAction{Op: "resume", Session: session, After: last})
		if event.State == "ready" {
			break
		}
		next.CloseNow()
		time.Sleep(20 * time.Millisecond)
	}
	defer next.CloseNow()
	if event.State != "ready" {
		t.Fatal("resume failed")
	}
	// ConPTY can position the cursor instead of writing a newline. Check
	// two distinct computed results that cannot occur in the echoed input.
	commands := "echo $((731*83))\recho $((732*83))\r"
	if runtime.GOOS == "windows" {
		commands = "set /a 731*83\rset /a 732*83\r"
	}
	check(wsjson.Write(ctx, next, proto.TerminalAction{Op: "input", Data: commands}))
	output.Reset()
	for !strings.Contains(output.String(), "60673") || !strings.Contains(output.String(), "60756") {
		check(wsjson.Read(ctx, next, &event))
		if event.State != "output" || event.Seq <= last {
			t.Fatal("duplicate or lost output")
		}
		last = event.Seq
		output.Write(event.Data)
	}
	check(wsjson.Write(ctx, next, proto.TerminalAction{Op: "input", Data: "\x03"}))
	check(wsjson.Write(ctx, next, proto.TerminalAction{Op: "revoke"}))
	for event.State != "revoked" {
		check(wsjson.Read(ctx, next, &event))
	}
	expired, event := dial(proto.TerminalAction{Op: "resume", Session: session})
	expired.CloseNow()
	if event.State != "denied" {
		t.Fatal("revoked session reopened")
	}
}

func TestTerminalDaemonLocalConfirmWhenRequired(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("platform unsupported")
	}
	dir := t.TempDir()
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOME", dir)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Explicit opt-in require_local_high_risk=true keeps on-device confirmation.
	_, ts := terminalFixture(t, ctx, `{"full_control":true,"terminal_owner":"owner","require_local_high_risk":true}`)
	g := guard.New([]string{"*"}, proto.DefaultDevicePolicy())
	registered := make(chan struct{}, 1)
	var attempts atomic.Int32
	client := wsclient.New(&config.Config{ServerURL: ts.URL, DeviceID: "dev"}, "fixture", "local", g, executor.New(g), wsclient.Hooks{
		OnRegistered: func(proto.RegisteredPayload) { registered <- struct{}{} },
		ConfirmLocal: func(call proto.ToolCallPayload, risk proto.RiskLevel, reason string) bool {
			if call.RequesterID != "owner" || risk != proto.RiskCritical || call.Tool != proto.TerminalCapability {
				return false
			}
			return attempts.Add(1) > 1
		},
	}, nil)
	done := make(chan struct{})
	go func() { defer close(done); _ = client.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(4 * time.Second):
			t.Error("daemon did not stop")
		}
	}()
	select {
	case <-registered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	dial := func(a proto.TerminalAction) (*websocket.Conn, proto.TerminalEvent) {
		t.Helper()
		ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/devices/dev/terminal", &websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {sessionCookieName + "=owner"}, "Origin": {ts.URL}}})
		check(err)
		a.Cols = 80
		a.Rows = 24
		check(wsjson.Write(ctx, ws, a))
		var event proto.TerminalEvent
		check(wsjson.Read(ctx, ws, &event))
		return ws, event
	}
	denied, event := dial(proto.TerminalAction{Op: "open"})
	denied.CloseNow()
	if event.State != "denied" {
		t.Fatal(event.State)
	}
	allowed, event := dial(proto.TerminalAction{Op: "open"})
	if event.State != "ready" {
		t.Fatal(event.State)
	}
	check(wsjson.Write(ctx, allowed, proto.TerminalAction{Op: "revoke"}))
	for event.State != "revoked" {
		check(wsjson.Read(ctx, allowed, &event))
	}
	allowed.CloseNow()
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 local prompts, got %d", attempts.Load())
	}
}
