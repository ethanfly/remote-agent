package api_test

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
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

func TestScreenCaptureDedupAndPolicyGates(t *testing.T) {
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
	_, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair-code", ownerAuth.Token, map[string]any{"device_name": "ScreenPC", "allowed_roots": []string{workDir}})
	var pc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(data, &pc)
	_, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair", "", map[string]any{
		"code": pc.Code, "name": "ScreenPC", "os": runtime.GOOS, "arch": "amd64", "version": "1.4.0",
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

	// Deterministic screen pixels controlled by the test.
	greenPixel := false
	mkImg := func() image.Image {
		im := image.NewRGBA(image.Rect(0, 0, 320, 200))
		base := color.RGBA{R: 20, G: 40, B: 80, A: 255}
		if greenPixel {
			base = color.RGBA{R: 30, G: 220, B: 60, A: 255}
		}
		for y := 0; y < 200; y++ {
			for x := 0; x < 320; x++ {
				im.SetRGBA(x, y, base)
			}
		}
		return im
	}
	executor.ScreenCaptureHook = func(a proto.ScreenCaptureArgs) (image.Image, int, int, int, int, error) {
		mi := a.MonitorIndex
		if mi <= 0 {
			mi = 1
		}
		ox := 0
		if mi == 2 {
			ox = -1920
		}
		return mkImg(), 2, mi, ox, 0, nil
	}
	defer func() { executor.ScreenCaptureHook = nil }()

	g := guard.New([]string{workDir}, pol)
	ex := executor.New(g)
	agentCtx, agentCancel := context.WithCancel(ctx)
	defer agentCancel()
	cli := wsclient.New(&agentcfg.Config{
		ServerURL: ts.URL, DeviceID: paired.DeviceID, DeviceName: "ScreenPC", AllowedRoots: []string{workDir},
	}, paired.DeviceToken, "1.4.0", g, ex, wsclient.Hooks{}, nil)
	go func() { _ = cli.Run(agentCtx) }()
	waitOnline(t, h, paired.DeviceID, true)

	capScreen := func(tok string, body map[string]any) (int, map[string]any) {
		cd, raw := doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/screen-capture", tok, body)
		m := map[string]any{}
		_ = json.Unmarshal(raw, &m)
		return cd, m
	}
	auditCount := func() int {
		_, raw := doJSON(t, hc, "GET", ts.URL+"/api/v1/audit?device_id="+paired.DeviceID+"&tool=screen.capture&limit=100", ownerAuth.Token, nil)
		var arr []map[string]any
		_ = json.Unmarshal(raw, &arr)
		return len(arr)
	}

	// 1. First capture -> full frame stored, 1 audit row, origin metadata returned.
	code, m1 := capScreen(ownerAuth.Token, map[string]any{"monitor_index": 1, "skip_unchanged": false})
	if code != 200 {
		t.Fatalf("first capture failed: %d %v", code, m1)
	}
	imageURL := ts.URL + m1["url"].(string) + "&delta=1"
	t.Run("PreviewAndAudit", func(t *testing.T) {
		full := ts.URL + m1["url"].(string)
		meta := ts.URL + "/api/v1/devices/" + paired.DeviceID + "/screen-preview"
		for _, target := range []string{meta, full, full + "&thumb=1", imageURL} {
			req, err := http.NewRequest(http.MethodGet, target, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+ownerAuth.Token)
			resp, err := hc.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "private, no-store" {
				t.Fatalf("%s: status %d cache %q", target, resp.StatusCode, resp.Header.Get("Cache-Control"))
			}
			if target == meta {
				continue
			}
			img, err := jpeg.Decode(resp.Body)
			if err != nil || resp.Header.Get("Content-Type") != "image/jpeg" {
				t.Fatalf("%s: invalid JPEG response: %v", target, err)
			}
			if target == full && img.Bounds().Size() != image.Pt(320, 200) {
				t.Fatalf("unexpected full frame size %v", img.Bounds())
			}
		}
		status, raw := doJSON(t, hc, "GET", ts.URL+"/api/v1/audit?device_id="+paired.DeviceID+"&tool=screen.capture", ownerAuth.Token, nil)
		var rows []store.ToolCallRecord
		if status != 200 || json.Unmarshal(raw, &rows) != nil || len(rows) != 1 || rows[0].Status != proto.CallStatusSucceeded || strings.Contains(string(raw), "data_base64") {
			t.Fatal("expected one successful capture audit without image data")
		}
	})
	if status, _ := doJSON(t, hc, "GET", imageURL, ownerAuth.Token, nil); status != 200 || m1["frame_id"] == nil {
		t.Fatal("missing authorized frame", status)
	}
	capturedAt1, _ := m1["captured_at"].(float64)
	if capturedAt1 == 0 || m1["unchanged"] == true || m1["origin_x"] != nil && m1["origin_x"].(float64) != 0 {
		t.Fatalf("unexpected first preview: %v", m1)
	}
	if n := auditCount(); n != 1 {
		t.Fatalf("expected 1 audit row after first capture, got %d", n)
	}

	// 2. Unchanged auto-refresh -> reuses old captured_at, sets unchanged:true, writes NO new audit row.
	time.Sleep(10 * time.Millisecond)
	code, m2 := capScreen(ownerAuth.Token, map[string]any{"monitor_index": 1, "skip_unchanged": true})
	if code != 200 || m2["unchanged"] != true {
		t.Fatalf("expected unchanged=true on identical frame, got code=%d body=%v", code, m2)
	}
	if m2["captured_at"].(float64) != capturedAt1 {
		t.Fatalf("unchanged frame must keep original captured_at (%v), got %v", capturedAt1, m2["captured_at"])
	}
	url2, _ := m2["url"].(string)
	if !strings.Contains(url2, "v=") {
		t.Fatalf("preview url must include cache-busting timestamp: %s", url2)
	}
	if n := auditCount(); n != 1 {
		t.Fatalf("unchanged frame must NOT add audit row; expected 1 got %d", n)
	}
	// Stored preview GET also remains on original frame.
	_, gp := doJSON(t, hc, "GET", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/screen-preview", ownerAuth.Token, nil)
	var gpv map[string]any
	_ = json.Unmarshal(gp, &gpv)
	if gpv["captured_at"].(float64) != capturedAt1 {
		t.Fatalf("stored latest.json captured_at must not be overwritten by unchanged frame: %v", gpv)
	}

	// 3. Changed pixels + skip_unchanged=true -> new frame, new captured_at, new audit row.
	greenPixel = true
	time.Sleep(10 * time.Millisecond)
	code, m3 := capScreen(ownerAuth.Token, map[string]any{"monitor_index": 1, "skip_unchanged": true})
	if code != 200 || m3["unchanged"] == true {
		t.Fatalf("changed frame must not be marked unchanged: %d %v", code, m3)
	}
	if m3["captured_at"].(float64) == capturedAt1 {
		t.Fatal("changed frame must update captured_at")
	}
	if n := auditCount(); n != 2 {
		t.Fatalf("changed frame must write a new audit row (expected 2, got %d)", n)
	}

	// 4. block_screen_capture hard gate -> 403 screen_blocked even with full_control=true.
	pol.BlockScreenCapture = true
	code, _ = doJSON(t, hc, "PATCH", ts.URL+"/api/v1/devices/"+paired.DeviceID, ownerAuth.Token, map[string]any{"policy": pol})
	if code != 200 {
		t.Fatal("patch policy failed")
	}
	code, mb := capScreen(ownerAuth.Token, map[string]any{"monitor_index": 1})
	if code != http.StatusForbidden || mb["code"] != "screen_blocked" {
		t.Fatalf("block_screen_capture expected 403 screen_blocked, got %d %v", code, mb)
	}

	// 5. screen_capture_approval hard gate -> 409 even with full_control=true.
	pol.BlockScreenCapture = false
	pol.ScreenCaptureApproval = true
	_, _ = doJSON(t, hc, "PATCH", ts.URL+"/api/v1/devices/"+paired.DeviceID, ownerAuth.Token, map[string]any{"policy": pol})
	code, _ = capScreen(ownerAuth.Token, map[string]any{"monitor_index": 1})
	if code != http.StatusConflict {
		t.Fatalf("screen_capture_approval must return 409 even under full_control, got %d", code)
	}
	// Audit count must not have grown for policy-rejected captures.
	if n := auditCount(); n != 2 {
		t.Fatalf("policy-blocked captures must not create extra completed audit rows; got %d", n)
	}

	// 6. screen_capture_owner_only -> operator grantee gets 403 owner_only, owner succeeds.
	pol.ScreenCaptureApproval = false
	pol.ScreenCaptureOwnerOnly = true
	_, _ = doJSON(t, hc, "PATCH", ts.URL+"/api/v1/devices/"+paired.DeviceID, ownerAuth.Token, map[string]any{"policy": pol})
	full := ts.URL + m1["url"].(string)
	for _, target := range []string{imageURL, full, full + "&thumb=1", ts.URL + "/api/v1/devices/" + paired.DeviceID + "/screen-preview"} {
		if status, _ := doJSON(t, hc, "GET", target, opAuth.Token, nil); status != 403 {
			t.Fatalf("owner-only preview %s returned %d to operator", target, status)
		}
	}
	code, mo := capScreen(opAuth.Token, map[string]any{"monitor_index": 1})
	if code != http.StatusForbidden || mo["code"] != "owner_only" {
		t.Fatalf("owner_only expected 403 owner_only for non-owner operator, got %d %v", code, mo)
	}
	code, _ = capScreen(ownerAuth.Token, map[string]any{"monitor_index": 2, "skip_unchanged": false})
	if code != 200 {
		t.Fatalf("owner must still be allowed to capture when owner_only=true, got %d", code)
	}
	_ = opAuth.User
}
