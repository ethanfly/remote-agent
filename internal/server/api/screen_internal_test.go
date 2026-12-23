package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func makeTestJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 0x40, A: 0xff})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestPersistToolOutputScreenCapture verifies the OutputSink contract: the
// base64 payload lands on disk (full + thumbnail), and only a compact summary
// is returned for the audit row.
func TestPersistToolOutputScreenCapture(t *testing.T) {
	dir := t.TempDir()
	s := &Server{
		cfg: &config.Config{UploadDir: filepath.Join(dir, "data", "uploads")},
	}
	device := &store.Device{ID: "dev_abc123", Name: "ETHAN-OFFICE"}
	user := &store.User{Username: "ethan", DisplayName: "Ethan"}

	// Non-screen tools pass through untouched.
	if summary, err := s.persistToolOutput(user, device, "", proto.ToolShellExec, json.RawMessage(`{"stdout":"hi"}`)); err != nil || summary != "" {
		t.Fatalf("expected passthrough for other tools, got %q err=%v", summary, err)
	}

	jpg := makeTestJPEG(t, 1200, 700)
	res := proto.ScreenCaptureResult{
		Width: 1920, Height: 1200, OutWidth: 1200, OutHeight: 700, Monitors: 1,
		MIME: "image/jpeg", Bytes: len(jpg), DataBase64: base64.StdEncoding.EncodeToString(jpg),
	}
	raw, _ := json.Marshal(res)
	summary, err := s.persistToolOutput(user, device, "", proto.ToolScreenCapture, raw)
	if err != nil {
		t.Fatalf("persist: %v", err)
	}
	if strings.Contains(summary, "data_base64") || len(summary) > 1024 {
		t.Fatalf("summary must not carry the payload: %d bytes", len(summary))
	}
	var pv ScreenPreview
	if err := json.Unmarshal([]byte(summary), &pv); err != nil {
		t.Fatalf("summary json: %v", err)
	}
	if pv.DeviceID != device.ID || pv.Width != 1920 || pv.OutWidth != 1200 || pv.Bytes != len(jpg) || pv.CapturedBy != "Ethan" || pv.CapturedAt == 0 {
		t.Fatalf("unexpected summary: %+v", pv)
	}

	screenDir := filepath.Join(dir, "data", "screenshots", device.ID)
	stored, err := os.ReadFile(filepath.Join(screenDir, "latest.jpg"))
	if err != nil || !bytes.Equal(stored, jpg) {
		t.Fatalf("latest.jpg not stored verbatim: %v", err)
	}
	if _, err := os.Stat(filepath.Join(screenDir, "latest_thumb.jpg")); err != nil {
		t.Fatalf("expected thumbnail for >480px image: %v", err)
	}
	entries, _ := os.ReadDir(screenDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".ra-write-") {
			t.Fatalf("temp file leaked: %s", e.Name())
		}
	}

	// Loaded back + URLs.
	loaded, err := s.loadScreenPreview(device)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	loaded.withURLs()
	if !strings.Contains(loaded.URL, "/api/v1/devices/dev_abc123/screen-preview/image?v=") || !strings.HasSuffix(loaded.ThumbURL, "&thumb=1") {
		t.Fatalf("unexpected urls: %+v", loaded)
	}

	// Bad base64 / empty payload / hostile device id are rejected.
	if _, err := s.persistToolOutput(user, device, "", proto.ToolScreenCapture, json.RawMessage(`{"data_base64":"!!!"}`)); err == nil {
		t.Fatalf("expected error for invalid base64")
	}
	if _, err := s.persistToolOutput(user, device, "", proto.ToolScreenCapture, json.RawMessage(`{"data_base64":""}`)); err == nil {
		t.Fatalf("expected error for empty payload")
	}
	if _, err := s.persistToolOutput(user, &store.Device{ID: "../escape"}, "", proto.ToolScreenCapture, raw); err == nil {
		t.Fatalf("expected error for hostile device id")
	}
}
