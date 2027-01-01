//go:build windows && (amd64 || arm64)

package api

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"io"
	"net/http"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/internal/agent/executor"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/agent/wsclient"
	"github.com/ethanfly/remote-agent/proto"
)

var videoChrome = flag.String("video-chrome", "", "opt-in: Chrome executable for synthetic 1080p screen stream test")

// No desktop access. Exercise the actual encoder, daemon, two WS hops and
// frontend WebCodecs + requestAnimationFrame path using an isolated profile.
func TestScreenVideoChrome(t *testing.T) {
	if *videoChrome == "" {
		t.Skip("provide -video-chrome for browser acceptance")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	script, err := exec.CommandContext(ctx, "node", "--input-type=module", "-e", `import {stripTypeScriptTypes} from 'node:module'; import {readFileSync} from 'node:fs'; process.stdout.write(stripTypeScriptTypes(readFileSync('../../../web/src/screenVideo.ts','utf8')))`).Output()
	videoCheck(t, err)
	result := make(chan string, 1)
	var granted atomic.Int64
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			b, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
			select {
			case result <- string(b):
			default:
			}
			return
		}
		http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Value: "operator", Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><style>body{margin:0}</style><canvas></canvas><script type="module">
%s
const report = v=>fetch('/probe',{method:'POST',body:JSON.stringify(v)})
const samples=[]
try {
  startScreenVideo({device:'dev',grant:%d,monitor:1,width:1920,canvas:document.querySelector('canvas'),allowed:()=>true,
    ready:info=>{if(info.out_width!==1920 || info.out_height!==1080)report('invalid geometry')},
    stats:s=>{samples.push(s);if(samples.length===4)report(samples)},ended:report})
} catch(e){report(String(e))}
</script>`, script, granted.Load())
	})
	s, ts, d, active := videoFixture(t, ctx, mux)
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(i/64), byte(i/img.Stride), 80, 255
	}
	var captures, notices, confirmations atomic.Int32
	executor.ScreenCaptureHook = func(proto.ScreenCaptureArgs) (image.Image, int, int, int, int, error) {
		// Moving region with sharp edges and changing pixel data every frame.
		col := int(captures.Add(1)) * 16 % 1920
		for y := 0; y < 1080; y++ {
			start := y*img.Stride + col*4
			for i := start; i < start+16*4; i += 4 {
				img.Pix[i] ^= 255
				img.Pix[i+1] ^= 255
			}
		}
		return img, 1, 1, 0, 0, nil
	}
	defer func() { executor.ScreenCaptureHook = nil }()
	registered := make(chan struct{}, 1)
	g := guard.New(nil, proto.DefaultDevicePolicy())
	client := wsclient.New(&config.Config{ServerURL: ts.URL, DeviceID: d.ID, DisableDirectIP: true}, "device-token", "test", g, executor.New(g), wsclient.Hooks{
		OnRegistered: func(proto.RegisteredPayload) { registered <- struct{}{} },
		ConfirmLocal: func(call proto.ToolCallPayload, _ proto.RiskLevel, _ string) bool {
			confirmations.Add(1)
			return call.Tool == proto.ToolInputControl
		},
		OnScreenCapture: func(proto.ToolCallPayload) { notices.Add(1) },
	}, nil)
	done := make(chan struct{})
	go func() { defer close(done); _ = client.Run(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case <-registered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Wait for registration's input-state synchronization before granting.
	_, err = s.hub.CallTool(ctx, d.ID, proto.ToolCallPayload{CallID: "barrier", Tool: proto.ToolInputControl, Args: json.RawMessage(`{}`)}, nil)
	videoCheck(t, err)
	grant, err := s.hub.GrantInputControl(ctx, d, "operator", "test", time.Minute, false)
	videoCheck(t, err)
	select {
	case <-active:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	granted.Store(grant.GrantedAt)
	chrome := exec.CommandContext(ctx, *videoChrome, "--headless", "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-extensions", "--disable-sync", "--window-size=1920,1080", "--user-data-dir="+t.TempDir(), ts.URL+"/probe")
	videoCheck(t, chrome.Start())
	defer func() { _ = chrome.Process.Kill(); _ = chrome.Wait() }()
	select {
	case raw := <-result:
		t.Logf("synthetic source calls=%d; Chrome samples: %s", captures.Load(), raw)
		var samples []struct{ Received, Decoded, Painted float64 }
		videoCheck(t, json.Unmarshal([]byte(raw), &samples))
		if len(samples) != 4 || notices.Load() != 1 || confirmations.Load() != 1 {
			t.Fatal("missing samples, screen notice or confirmation")
		}
		for _, sample := range samples {
			if sample.Painted < 30 || sample.Decoded < 30 || sample.Received < 30 {
				t.Fatalf("below 30 fps: %+v", sample)
			}
		}
	case <-ctx.Done():
		t.Fatalf("browser timeout after %d captures", captures.Load())
	}
}
