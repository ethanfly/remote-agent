package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func seedHubDevice(t *testing.T, st *store.Store, id string) *store.Device {
	t.Helper()
	ctx := context.Background()
	_, err := st.RawDB().ExecContext(ctx, `INSERT INTO users (id, username, display_name, password_hash, role, created_at) VALUES ('u1', 'u1', 'U1', 'x', 'admin', 1) ON CONFLICT (id) DO NOTHING`)
	if err != nil {
		t.Fatal(err)
	}
	dev := &store.Device{
		ID: id, OwnerID: "u1", Name: "Test-" + id, OS: "windows", Arch: "amd64",
		TokenHash: "tok_hash_" + id, AllowedRoots: []string{"*"}, Policy: proto.DefaultDevicePolicy(),
	}
	_, err = st.RawDB().ExecContext(ctx, `INSERT INTO devices (id, owner_id, name, hostname, os, arch, version, shell, token_hash, allowed_roots_json, policy_json, status, paused, last_seen_at, created_at, revoked_at) VALUES (?, 'u1', ?, '', 'windows', 'amd64', '1.3.2', 'pwsh', ?, '["*"]', '{}', 'offline', 0, 0, 1, 0)`, dev.ID, dev.Name, dev.TokenHash)
	if err != nil {
		t.Fatal(err)
	}
	return dev
}

func dialAgentToHub(t *testing.T, h *Hub, dev *store.Device) (*websocket.Conn, string) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		h.ServeConn(r.Context(), dev, conn)
	}))
	t.Cleanup(ts.Close)

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial agent ws: %v", err)
	}
	regFrame, _ := proto.NewFrame(proto.FrameRegister, "", "", 0, proto.RegisterPayload{
		AgentVersion: "1.4.0", OS: "windows", Arch: "amd64",
		Capabilities: []string{proto.ToolScreenCapture, proto.ToolInputControl},
	})
	b, _ := json.Marshal(regFrame)
	if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatalf("write register: %v", err)
	}
	readCtx, rc := context.WithTimeout(context.Background(), 2*time.Second)
	_, _, _ = conn.Read(readCtx)
	rc()
	return conn, wsURL
}

func TestHubOfflineGracePeriodAndReconnect(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dev := seedHubDevice(t, st, "dev_grace_1")

	oldGrace := offlineGracePeriod
	offlineGracePeriod = 250 * time.Millisecond
	defer func() { offlineGracePeriod = oldGrace }()

	h := New(st, "test", nil)
	var offlineEvents atomic.Int32
	h.SetHandlers(nil, func(deviceID, status string, paused bool) {
		if status == "offline" {
			offlineEvents.Add(1)
		}
	})
	var confirmedOffline atomic.Int32
	h.SetEventHooks(EventHooks{
		OnOfflineConfirmed: func(d *store.Device) { confirmedOffline.Add(1) },
	})

	conn, _ := dialAgentToHub(t, h, dev)
	defer conn.Close(websocket.StatusNormalClosure, "done")
	time.Sleep(60 * time.Millisecond)
	if !h.IsOnline(dev.ID) {
		t.Fatal("device should be online after connect")
	}

	_ = conn.Close(websocket.StatusNormalClosure, "test drop")
	deadline := time.Now().Add(2 * time.Second)
	for h.IsOnline(dev.ID) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if h.IsOnline(dev.ID) {
		t.Fatal("IsOnline must immediately reflect socket disconnect")
	}
	d1, _ := st.GetDeviceByID(ctx, dev.ID)
	if d1.Status != "online" {
		t.Fatalf("DB should stay online during grace period, got %s", d1.Status)
	}

	// Reconnect within grace window -> cancel offline timer, no offline events.
	conn2, _ := dialAgentToHub(t, h, dev)
	time.Sleep(offlineGracePeriod + 150*time.Millisecond)
	if !h.IsOnline(dev.ID) {
		t.Fatal("device should be online after reconnect within grace")
	}
	if confirmedOffline.Load() != 0 || offlineEvents.Load() != 0 {
		t.Fatalf("expected 0 offline events during brief blip, got confirmed=%d status=%d", confirmedOffline.Load(), offlineEvents.Load())
	}

	// Stay disconnected past grace -> DB offline + confirmedOffline fired once.
	_ = conn2.Close(websocket.StatusNormalClosure, "stay offline")
	deadline2 := time.Now().Add(2 * time.Second)
	for h.IsOnline(dev.ID) && time.Now().Before(deadline2) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(offlineGracePeriod + 200*time.Millisecond)
	d2, _ := st.GetDeviceByID(ctx, dev.ID)
	if d2.Status != "offline" {
		t.Fatalf("expected DB offline after grace elapsed, got %s", d2.Status)
	}
	if confirmedOffline.Load() != 1 || offlineEvents.Load() != 1 {
		t.Fatalf("expected exactly 1 confirmed offline, got confirmed=%d status=%d", confirmedOffline.Load(), offlineEvents.Load())
	}
}

func TestHubInputGrantLifecycleOverWS(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(ctx, ":memory:")
	defer st.Close()
	dev := seedHubDevice(t, st, "dev_ig_1")
	h := New(st, "test", nil)

	if _, err := h.GrantInputControl(ctx, dev, "userA", "A", time.Minute, false); err != ErrDeviceOffline {
		t.Fatalf("expected ErrDeviceOffline for offline device, got %v", err)
	}

	var changes atomic.Int32
	h.SetEventHooks(EventHooks{
		OnInputControlChange: func(d *store.Device, g *InputGrant) { changes.Add(1) },
	})

	conn, _ := dialAgentToHub(t, h, dev)
	defer conn.Close(websocket.StatusNormalClosure, "done")
	time.Sleep(50 * time.Millisecond)

	g, err := h.GrantInputControl(ctx, dev, "userA", "Alice", time.Minute, false)
	if err != nil || g == nil || g.UserID != "userA" {
		t.Fatalf("grant userA failed: %v", err)
	}
	if !h.HasValidInputGrant(dev.ID, "userA") || h.HasValidInputGrant(dev.ID, "userB") {
		t.Fatal("HasValidInputGrant mismatch after granting userA")
	}

	// userB conflicts unless force=true.
	if _, err := h.GrantInputControl(ctx, dev, "userB", "Bob", time.Minute, false); err == nil {
		t.Fatal("expected ErrInputControlConflict for second operator without force")
	}
	if _, err := h.GrantInputControl(ctx, dev, "userB", "Bob", time.Minute, true); err != nil {
		t.Fatalf("force takeover by admin failed: %v", err)
	}
	if h.HasValidInputGrant(dev.ID, "userA") || !h.HasValidInputGrant(dev.ID, "userB") {
		t.Fatal("force takeover did not transfer grant to userB")
	}
	h.handleAgentInputControl(dev, proto.InputControlPayload{State: proto.InputControlActive, UserID: "userA", ExpiresAt: g.ExpiresAt})
	if h.GetInputGrant(dev.ID).Active {
		t.Fatal("previous operator's confirmation activated the new grant")
	}

	// Agent frame active updates grant.Active.
	af, _ := proto.NewFrame(proto.FrameInputControl, "", "", 0, proto.InputControlPayload{State: proto.InputControlActive, UserID: "userB"})
	ab, _ := json.Marshal(af)
	actx, ac := context.WithTimeout(ctx, 2*time.Second)
	_ = conn.Write(actx, websocket.MessageText, ab)
	ac()
	time.Sleep(100 * time.Millisecond)
	if cur := h.GetInputGrant(dev.ID); cur == nil || !cur.Active {
		t.Fatalf("expected active=true after agent active frame, got %+v", cur)
	}

	// Revoke clears grant and notifies listeners.
	active := h.GetInputGrant(dev.ID)
	before := changes.Load()
	h.RevokeInputControl(ctx, dev.ID, "Bob", "user clicked stop")
	h.handleAgentInputControl(dev, proto.InputControlPayload{State: proto.InputControlActive, UserID: "userB", ExpiresAt: active.ExpiresAt})
	time.Sleep(50 * time.Millisecond)
	if h.GetInputGrant(dev.ID) != nil || h.HasValidInputGrant(dev.ID, "userB") {
		t.Fatal("grant should be nil after revoke")
	}
	if changes.Load() <= before {
		t.Fatal("expected OnInputControlChange callback on revoke")
	}
}
