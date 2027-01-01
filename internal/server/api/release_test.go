package api_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/api"
	srvcfg "github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func newReleaseServer(t *testing.T) (*httptest.Server, *srvcfg.Config) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg := &srvcfg.Config{
		ListenAddr:        "127.0.0.1:0",
		DatabaseURL:       "sqlite://:memory:",
		SecretKey:         "test-secret-key-at-least-32-bytes-long-0123456789",
		AllowRegistration: true,
		SessionTTL:        time.Hour,
		PairingTTLSec:     300,
		AgentUpdateDir:    t.TempDir(),
	}
	broker := sse.NewBroker()
	h := hub.New(st, "test-1.3.2", nil)
	coord := agent.NewCoordinator(cfg, st, h, broker)
	srv := api.New(cfg, st, h, broker, coord, "test-1.3.2", nil, nil)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, cfg
}

func registerUser(t *testing.T, hc *http.Client, base, username string) string {
	t.Helper()
	code, data := doJSON(t, hc, "POST", base+"/api/v1/auth/register", "", map[string]string{
		"username": username, "display_name": username, "password": "password123",
	})
	if code != http.StatusCreated {
		t.Fatalf("register %s: %d %s", username, code, data)
	}
	var out struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(data, &out)
	return out.Token
}

func fakeAgentBinary(version string) []byte {
	// Minimal "MZ" stub carrying the version literal the publisher checks for.
	b := []byte{0x4d, 0x5a, 0x90, 0x00, 0x03, 0x00, 0x00, 0x00}
	b = append(b, make([]byte, 64)...)
	return append(b, []byte("main.Version="+version+"\x00")...)
}

func publishMultipart(t *testing.T, hc *http.Client, base, token string, payload []byte, fields map[string]string) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "agentd-windows-amd64.exe")
	_, _ = fw.Write(payload)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	req, _ := http.NewRequest("POST", base+"/api/v1/agent/publish", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data := _readAll(t, resp)
	return resp.StatusCode, data
}

func _readAll(t *testing.T, resp *http.Response) []byte {
	t.Helper()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAgentDownloadArtifactsOnly(t *testing.T) {
	ts, cfg := newReleaseServer(t)
	for _, tc := range []struct {
		name string
		want int
	}{
		{"agentd-windows-amd64.exe", http.StatusOK},
		{"agentd-linux-amd64", http.StatusOK},
		{"agentd-darwin-arm64", http.StatusOK},
		{"agentd-linux-amd64.bak", http.StatusNotFound},
		{"internal.txt", http.StatusNotFound},
	} {
		if err := os.WriteFile(filepath.Join(cfg.AgentUpdateDir, tc.name), []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
		resp, err := ts.Client().Get(ts.URL + "/api/v1/agent/download/" + tc.name)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
	}
}

func TestAgentReleasePublishAndSign(t *testing.T) {
	ts, cfg := newReleaseServer(t)
	hc := ts.Client()
	alice := registerUser(t, hc, ts.URL, "alice")
	bob := registerUser(t, hc, ts.URL, "bob")

	// No signing key yet: publishing is refused with guidance, releases empty.
	code, data := doJSON(t, hc, "GET", ts.URL+"/api/v1/agent/releases", alice, nil)
	if code != http.StatusOK {
		t.Fatalf("releases: %d %s", code, data)
	}
	var relInfo struct {
		SigningKeyConfigured bool             `json:"signing_key_configured"`
		PublicKey            string           `json:"public_key"`
		Releases             []map[string]any `json:"releases"`
		ServerVersion        string           `json:"server_version"`
	}
	_ = json.Unmarshal(data, &relInfo)
	if relInfo.SigningKeyConfigured || relInfo.PublicKey != "" || len(relInfo.Releases) != 0 || relInfo.ServerVersion != "test-1.3.2" {
		t.Fatalf("unexpected initial releases payload: %+v", relInfo)
	}
	code, data = publishMultipart(t, hc, ts.URL, alice, fakeAgentBinary("1.3.2"), map[string]string{"version": "1.3.2"})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 without signing key, got %d %s", code, data)
	}

	// Non-admin cannot generate a key.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/agent/signing-key", bob, map[string]string{})
	if code != http.StatusForbidden {
		t.Fatalf("expected bob forbidden from signing key, got %d", code)
	}
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/agent/signing-key", alice, map[string]string{})
	if code != http.StatusCreated {
		t.Fatalf("signing-key: %d %s", code, data)
	}
	var key struct {
		PublicKey string `json:"public_key"`
	}
	_ = json.Unmarshal(data, &key)
	pubBytes, err := hex.DecodeString(key.PublicKey)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		t.Fatalf("bad public key %q", key.PublicKey)
	}
	// Key file persisted with 0600; second generation refused (rotation protection).
	if fi, err := os.Stat(filepath.Join(cfg.AgentUpdateDir, "signing.key")); err != nil || fi.Size() == 0 {
		t.Fatalf("signing key not written: %v", err)
	}
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/agent/signing-key", alice, map[string]string{})
	if code != http.StatusConflict {
		t.Fatalf("expected rotation refused, got %d", code)
	}

	// Meta now advertises the derived public key (also handed to pairing daemons).
	code, data = doJSON(t, hc, "GET", ts.URL+"/api/v1/meta", "", nil)
	if code != http.StatusOK {
		t.Fatalf("meta: %d", code)
	}
	var meta struct {
		UpdatePubKey string `json:"update_pubkey"`
	}
	_ = json.Unmarshal(data, &meta)
	if meta.UpdatePubKey != key.PublicKey {
		t.Fatalf("meta update_pubkey=%q want %q", meta.UpdatePubKey, key.PublicKey)
	}

	// Label mismatch is rejected before anything is written.
	code, data = publishMultipart(t, hc, ts.URL, alice, fakeAgentBinary("1.3.2"), map[string]string{"version": "9.9.9"})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for version mismatch, got %d %s", code, data)
	}
	// Garbage bytes rejected.
	code, _ = publishMultipart(t, hc, ts.URL, alice, []byte("not-a-pe-binary-1.3.2"), map[string]string{"version": "1.3.2"})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-PE, got %d", code)
	}
	// Non-admin cannot publish.
	code, _ = publishMultipart(t, hc, ts.URL, bob, fakeAgentBinary("1.3.2"), map[string]string{"version": "1.3.2"})
	if code != http.StatusForbidden {
		t.Fatalf("expected bob forbidden from publish, got %d", code)
	}

	// Successful publish.
	payload := fakeAgentBinary("1.3.2")
	code, data = publishMultipart(t, hc, ts.URL, alice, payload, map[string]string{"version": "1.3.2", "notes": "screen preview"})
	if code != http.StatusCreated {
		t.Fatalf("publish: %d %s", code, data)
	}
	var manifest proto.UpdateManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version != "1.3.2" || manifest.OS != "windows" || manifest.Arch != "amd64" || manifest.Filename != "agentd-windows-amd64.exe" {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	sum := sha256.Sum256(payload)
	sig, _ := hex.DecodeString(manifest.SignatureEd25519)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), sum[:], sig) {
		t.Fatalf("manifest signature does not verify against published public key")
	}
	if manifest.SHA256 != hex.EncodeToString(sum[:]) || manifest.Size != int64(len(payload)) {
		t.Fatalf("manifest digest/size mismatch: %+v", manifest)
	}
	written, err := os.ReadFile(filepath.Join(cfg.AgentUpdateDir, "agentd-windows-amd64.exe"))
	if err != nil || !bytes.Equal(written, payload) {
		t.Fatalf("binary not stored verbatim: %v", err)
	}

	// Public (unauthenticated) endpoints used by daemons serve the manifest + binary.
	code, data = doJSON(t, hc, "GET", ts.URL+"/api/v1/agent/latest?os=windows&arch=amd64", "", nil)
	if code != http.StatusOK {
		t.Fatalf("agent/latest: %d", code)
	}
	var latest proto.UpdateManifest
	_ = json.Unmarshal(data, &latest)
	if latest.SHA256 != manifest.SHA256 || latest.SignatureEd25519 != manifest.SignatureEd25519 {
		t.Fatalf("agent/latest mismatch: %+v", latest)
	}
	resp, err := hc.Get(ts.URL + "/api/v1/agent/download/agentd-windows-amd64.exe")
	if err != nil {
		t.Fatal(err)
	}
	dl := _readAll(t, resp)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(dl, payload) {
		t.Fatalf("download mismatch: status=%d len=%d", resp.StatusCode, len(dl))
	}

	// Releases listing is readable by every authenticated user (device owners need it).
	code, data = doJSON(t, hc, "GET", ts.URL+"/api/v1/agent/releases", bob, nil)
	if code != http.StatusOK {
		t.Fatalf("bob releases: %d", code)
	}
	_ = json.Unmarshal(data, &relInfo)
	if !relInfo.SigningKeyConfigured || len(relInfo.Releases) != 1 || relInfo.Releases[0]["available"] != true {
		t.Fatalf("unexpected releases after publish: %+v", relInfo)
	}

	// Push to an unknown device is 404.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/dev_missing/push-update", alice, nil)
	if code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing device push, got %d", code)
	}
}

// TestScreenCaptureEndpointPrechecks covers the server-side guards that run
// before any WS traffic: offline device and viewer role.
func TestScreenCaptureEndpointPrechecks(t *testing.T) {
	ts, cfg := newReleaseServer(t)
	_ = cfg
	hc := ts.Client()
	alice := registerUser(t, hc, ts.URL, "alice")
	bob := registerUser(t, hc, ts.URL, "bob")

	// Pair an (offline) device directly through the public pairing flow.
	_, data := doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair-code", alice, map[string]any{"device_name": "PC-1", "allowed_roots": []string{"*"}})
	var pc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(data, &pc)
	code, data := doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/pair", "", map[string]any{
		"code": pc.Code, "name": "PC-1", "os": "windows", "arch": "amd64", "version": "1.3.2",
	})
	if code != http.StatusCreated {
		t.Fatalf("pair: %d %s", code, data)
	}
	var paired struct {
		DeviceID string `json:"device_id"`
	}
	_ = json.Unmarshal(data, &paired)

	// Viewer cannot preview at all.
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/grants", alice, map[string]string{"username": "bob", "role": "viewer"})
	if code != http.StatusOK {
		t.Fatalf("grant: %d", code)
	}
	code, _ = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/screen-capture", bob, map[string]any{})
	if code != http.StatusForbidden {
		t.Fatalf("expected viewer 403, got %d", code)
	}
	code, _ = doJSON(t, hc, "GET", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/screen-preview/image", bob, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected viewer image 403, got %d", code)
	}

	// Owner on an offline device gets a clear 409 instead of dispatching.
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/screen-capture", alice, map[string]any{})
	if code != http.StatusConflict {
		t.Fatalf("expected offline 409, got %d %s", code, data)
	}
	code, _ = doJSON(t, hc, "GET", ts.URL+"/api/v1/devices/"+paired.DeviceID+"/screen-preview", alice, nil)
	if code != http.StatusNotFound {
		t.Fatalf("expected 404 when no preview exists, got %d", code)
	}

	// Device list carries no capabilities while offline.
	code, data = doJSON(t, hc, "GET", ts.URL+"/api/v1/devices", alice, nil)
	if code != http.StatusOK {
		t.Fatalf("devices: %d", code)
	}
	var list []store.Device
	_ = json.Unmarshal(data, &list)
	if len(list) != 1 || len(list[0].Capabilities) != 0 {
		t.Fatalf("unexpected device list: %+v", list)
	}
}
