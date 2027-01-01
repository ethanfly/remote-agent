//go:build windows && (amd64 || arm64)

package executor

import (
	"bytes"
	"runtime"
	"testing"

	"github.com/ethanfly/remote-agent/proto"
)

func TestNV12(t *testing.T) {
	dst := make([]byte, 6)
	bgraToNV12(dst, bytes.Repeat([]byte{0, 0, 255, 0}, 4), 2, 2)
	if !bytes.Equal(dst, []byte{82, 82, 82, 82, 90, 240}) {
		t.Fatalf("red: %v", dst)
	}
}

func TestScreenVideoGeometry(t *testing.T) {
	if !videoAvailable() {
		t.Skip("Media Foundation unavailable")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for _, tc := range []struct{ w, h, limit, outW, outH int }{
		{3840, 2160, 1920, 1920, 1080},
		{1920, 1080, 1280, 1280, 720},
		{1366, 768, 1920, 1366, 768},
		{1080, 1920, 1920, 606, 1080},
		{3840, 1080, 1920, 1920, 540},
		{1281, 721, 1920, 1280, 720},
	} {
		r := proto.VideoRequest{DeviceID: "dev", UserID: "user", ExpiresAt: 1, MaxWidth: tc.limit, Monitor: 2}
		v := videoGeometry(r, monitorBox{x: -tc.w, w: tc.w, h: tc.h}, 2)
		if !v.Valid(r) || v.OriginX != -tc.w || v.OutWidth != tc.outW || v.OutHeight != tc.outH {
			t.Fatalf("unexpected geometry %+v", v)
		}
		e, err := newH264Encoder(v.OutWidth, v.OutHeight, proto.VideoFPS)
		if err != nil {
			t.Fatalf("init %+v: %v", v, err)
		}
		_, err = e.encode(make([]byte, v.OutWidth*v.OutHeight*4))
		e.close()
		if err != nil {
			t.Fatalf("encode %+v: %v", v, err)
		}
	}
}

func testEncoder(t testing.TB) (*h264Encoder, []byte) {
	t.Helper()
	if !videoAvailable() {
		t.Skip("Media Foundation unavailable")
	}
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	e, err := newH264Encoder(1920, 1080, proto.VideoFPS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.close)
	img := make([]byte, e.w*e.h*4)
	for i := 0; i < len(img); i += 4 {
		img[i], img[i+1], img[i+2] = 80, byte(i/(4*e.w)), byte(i/64)
	}
	return e, img
}

func TestH264AnnexB(t *testing.T) {
	e, img := testEncoder(t)
	frames := 0
	for i := 0; i < 12; i++ {
		data, err := e.encode(img)
		if err != nil {
			t.Fatal(err)
		}
		if len(data) == 0 {
			continue
		}
		if frames == 0 {
			t.Logf("first output after %d inputs, %d bytes: %x", i+1, len(data), data[:min(48, len(data))])
			for _, n := range []byte{7, 8, 5} {
				if !hasNAL(data, n) {
					t.Fatalf("missing NAL %d", n)
				}
			}
		}
		frames++
	}
	if frames < 9 {
		t.Fatalf("excessive encoder buffering: %d outputs", frames)
	}
}

func hasNAL(data []byte, kind byte) bool {
	for i := 3; i < len(data); i++ {
		if data[i-3] == 0 && data[i-2] == 0 && data[i-1] == 1 && data[i]&31 == kind {
			return true
		}
	}
	return false
}

func BenchmarkScreenH264(b *testing.B) {
	e, img := testEncoder(b)
	b.ReportAllocs()
	for b.Loop() {
		for i := 0; i < e.w*4*16; i += 4 {
			img[i+2] ^= 255
		}
		if _, err := e.encode(img); err != nil {
			b.Fatal(err)
		}
	}
}
