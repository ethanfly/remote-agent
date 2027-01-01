package executor

import (
	"image"
	"image/color"
	"testing"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

func TestScreenCaptureSkipUnchangedCache(t *testing.T) {
	pol := proto.DefaultDevicePolicy()
	pol.BlockScreenCapture = false
	g := guard.New([]string{"*"}, pol)
	ex := New(g)

	curImg := image.NewRGBA(image.Rect(0, 0, 320, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 320; x++ {
			curImg.SetRGBA(x, y, color.RGBA{R: uint8(x % 255), G: uint8(y % 255), B: 100, A: 255})
		}
	}
	ScreenCaptureHook = func(a proto.ScreenCaptureArgs) (image.Image, int, int, int, int, error) {
		mi := a.MonitorIndex
		if mi <= 0 {
			mi = 1
		}
		return curImg, 2, mi, 0, 0, nil
	}
	t.Cleanup(func() { ScreenCaptureHook = nil })

	// 1. First capture always returns full image.
	r1, err := ex.screenCapture(proto.ScreenCaptureArgs{MonitorIndex: 1, MaxWidth: 800, SkipUnchanged: true})
	if err != nil {
		t.Fatal(err)
	}
	if r1.Unchanged || r1.DataBase64 == "" || r1.Bytes == 0 || r1.SHA256 == "" {
		t.Fatalf("first capture must return full data, got %+v", r1)
	}

	// 2. Same pixels + skip_unchanged=true returns Unchanged without base64 bytes.
	r2, err := ex.screenCapture(proto.ScreenCaptureArgs{MonitorIndex: 1, MaxWidth: 800, SkipUnchanged: true})
	if err != nil {
		t.Fatal(err)
	}
	if !r2.Unchanged || r2.DataBase64 != "" || r2.Bytes != 0 || r2.SHA256 != r1.SHA256 {
		t.Fatalf("expected unchanged short-circuit, got %+v", r2)
	}

	// 3. Manual refresh (skip_unchanged=false) bypasses cache and returns full bytes again.
	r3, err := ex.screenCapture(proto.ScreenCaptureArgs{MonitorIndex: 1, MaxWidth: 800, SkipUnchanged: false})
	if err != nil || r3.Unchanged || r3.DataBase64 == "" {
		t.Fatalf("manual refresh must return full frame, err=%v unchanged=%v", err, r3.Unchanged)
	}

	// 4. Changing pixels must NOT be skipped even with skip_unchanged=true.
	curImg.SetRGBA(10, 10, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	r4, err := ex.screenCapture(proto.ScreenCaptureArgs{MonitorIndex: 1, MaxWidth: 800, SkipUnchanged: true})
	if err != nil || r4.Unchanged || r4.DataBase64 == "" {
		t.Fatalf("changed pixels must produce new frame, err=%v unchanged=%v", err, r4.Unchanged)
	}

	// 5. Different monitor_index with identical pixels uses a separate cache entry.
	r5, err := ex.screenCapture(proto.ScreenCaptureArgs{MonitorIndex: 2, MaxWidth: 800, SkipUnchanged: true})
	if err != nil || r5.Unchanged {
		t.Fatalf("different monitor must not reuse primary cache key, err=%v unchanged=%v", err, r5.Unchanged)
	}

	// 6. block_screen_capture hard-blocks even with FullControl enabled locally.
	pol.BlockScreenCapture = true
	pol.FullControl = true
	g.SetPolicy(pol)
	if _, err := ex.screenCapture(proto.ScreenCaptureArgs{MonitorIndex: 1, MaxWidth: 800, SkipUnchanged: true}); err == nil {
		t.Fatal("block_screen_capture must hard-block capture regardless of full_control")
	}
}

// Keep OS capture and transport out of the measurement. Both cases start
// with a 1080p RGBA desktop and request a 1280px preview.
func BenchmarkScreenPreview(b *testing.B) {
	for _, changing := range []bool{false, true} {
		name := "static"
		if changing {
			name = "changing"
		}
		b.Run(name, func(b *testing.B) {
			img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
			for i := 0; i < len(img.Pix); i += 4 {
				img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(i/64), byte(i/img.Stride), 80, 255
			}
			ScreenCaptureHook = func(proto.ScreenCaptureArgs) (image.Image, int, int, int, int, error) {
				return img, 1, 1, 0, 0, nil
			}
			b.Cleanup(func() { ScreenCaptureHook = nil })
			ex := New(guard.New(nil, proto.DefaultDevicePolicy()))
			args := proto.ScreenCaptureArgs{MaxWidth: 1280, Quality: 70, SkipUnchanged: true}
			if _, err := ex.screenCapture(args); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if changing {
					for i := 0; i < img.Stride*16; i += 4 {
						img.Pix[i] ^= 255
					}
				}
				res, err := ex.screenCapture(args)
				if err != nil || res.Unchanged == changing {
					b.Fatalf("unexpected capture: %v", err)
				}
			}
		})
	}
}
