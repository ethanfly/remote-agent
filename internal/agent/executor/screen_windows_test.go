//go:build windows

package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

func TestScreenCapturePrimary(t *testing.T) {
	ex := New(guard.New([]string{"*"}, proto.DefaultDevicePolicy()))
	if !contains(ex.Capabilities(), proto.ToolScreenCapture) {
		t.Fatalf("windows executor must advertise screen.capture")
	}
	raw, _, _, err := ex.Run(context.Background(), proto.ToolCallPayload{
		CallID: "scr1",
		Tool:   proto.ToolScreenCapture,
		Args:   json.RawMessage(`{"max_width":800,"quality":75}`),
	}, nil)
	if err != nil {
		t.Fatalf("screen.capture failed: %v", err)
	}
	var res proto.ScreenCaptureResult
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("bad result json: %v", err)
	}
	if res.Width <= 0 || res.Height <= 0 {
		t.Fatalf("native size not reported: %+v", res)
	}
	if res.OutWidth > 800 || res.OutWidth <= 0 {
		t.Fatalf("expected downscale to <=800px wide, got %dx%d", res.OutWidth, res.OutHeight)
	}
	if res.MIME != "image/jpeg" || res.Bytes <= 0 || res.DataBase64 == "" {
		t.Fatalf("invalid payload metadata: %+v", res)
	}
	jpg, err := base64.StdEncoding.DecodeString(res.DataBase64)
	if err != nil || len(jpg) != res.Bytes {
		t.Fatalf("base64 payload mismatch: err=%v len=%d want=%d", err, len(jpg), res.Bytes)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(jpg))
	if err != nil {
		t.Fatalf("payload is not a decodable JPEG: %v", err)
	}
	if cfg.Width != res.OutWidth || cfg.Height != res.OutHeight {
		t.Fatalf("jpeg dims %dx%d != reported %dx%d", cfg.Width, cfg.Height, res.OutWidth, res.OutHeight)
	}
	if res.Monitors < 1 {
		t.Fatalf("expected at least one monitor, got %d", res.Monitors)
	}
	if os.Getenv("RA_SCREEN_DUMP") == "1" {
		out := filepath.Join(os.TempDir(), "ra-screen-test.jpg")
		if err := os.WriteFile(out, jpg, 0o644); err == nil {
			t.Logf("wrote %s (%dx%d native, %d bytes)", out, res.Width, res.Height, res.Bytes)
		}
	}
}

func contains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
