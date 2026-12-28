//go:build windows

package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

func TestCaptureGDIError(t *testing.T) {
	err := captureGDIError("BitBlt", syscall.ERROR_ACCESS_DENIED)
	if !errors.Is(err, syscall.ERROR_ACCESS_DENIED) || !strings.Contains(err.Error(), "BitBlt 失败（Win32 5）") {
		t.Fatal(err)
	}
	for _, cause := range []error{nil, syscall.Errno(0)} {
		if got := captureGDIError("SelectObject", cause).Error(); got != "SelectObject 失败，系统未提供错误码" {
			t.Fatal(got)
		}
	}
}

func TestValidateInputDesktop(t *testing.T) {
	buf := syscall.StringToUTF16("dEfAuLt")
	if err := validateInputDesktop(true, buf, 16); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		validateInputDesktop(false, buf, 16),
		validateInputDesktop(true, buf, 0),
		validateInputDesktop(true, buf, 15),
		validateInputDesktop(true, buf, 14),
		validateInputDesktop(true, buf, 18),
		validateInputDesktop(true, []uint16{0}, 2),
		validateInputDesktop(true, syscall.StringToUTF16("Winlogon"), 18),
	} {
		var locked *ToolError
		if !errors.As(err, &locked) || locked.Code != "screen_locked" {
			t.Fatalf("expected screen_locked, got %v", err)
		}
	}
}

// Exercise the desktop source independently of monitor enumeration, DPI
// overrides, full-frame allocation and JPEG encoding. Never persist pixels.
func TestDesktopGDIOnePixel(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := checkInteractiveDesktop(); err != nil {
		t.Fatal(err)
	}
	dc, _, err := procGetDC.Call(0)
	if dc == 0 {
		t.Fatal(captureGDIError("GetDC", err))
	}
	defer procReleaseDC.Call(0, dc)
	img, err := copyGDIRegion(dc, 0, 0, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 1, 1) {
		t.Fatal("unexpected desktop sample dimensions")
	}
}

func TestCopyGDIRegionMemory(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	display, _, err := procGetDC.Call(0)
	if display == 0 {
		t.Fatal(err)
	}
	defer procReleaseDC.Call(0, display)
	bmp, _, err := procCreateCompatibleBitmap.Call(display, 3, 3)
	if bmp == 0 {
		t.Fatal(err)
	}
	defer procDeleteObject.Call(bmp)
	dc, _, err := procCreateCompatibleDC.Call(display)
	if dc == 0 {
		t.Fatal(err)
	}
	defer procDeleteDC.Call(dc)
	prev, _, err := procSelectObject.Call(dc, bmp)
	if prev == 0 {
		t.Fatal(err)
	}
	defer procSelectObject.Call(dc, prev)
	set := gdi32DLL.NewProc("SetPixelV")
	for i, color := range []uintptr{0xff, 0xff0000} {
		if ok, _, err := set.Call(dc, 1, uintptr(i+1), color); ok == 0 {
			t.Fatal(err)
		}
	}
	img, err := copyGDIRegion(dc, 1, 1, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img.Pix, []byte{255, 0, 0, 255, 0, 0, 255, 255}) {
		t.Fatalf("pixels %v", img.Pix)
	}
}

func TestDIBRows(t *testing.T) {
	if err := checkDIBRows(0, 100, syscall.ERROR_ACCESS_DENIED); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		t.Fatal(err)
	}
	for _, rows := range []uintptr{1, 99, 101} {
		if checkDIBRows(rows, 100, nil) == nil {
			t.Fatalf("accepted %d rows", rows)
		}
	}
	if err := checkDIBRows(100, 100, syscall.ERROR_ACCESS_DENIED); err != nil {
		t.Fatal(err)
	}
}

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
