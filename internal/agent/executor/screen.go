package executor

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"runtime"

	"golang.org/x/image/draw"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

const (
	defaultCaptureMaxWidth = 1600
	maxCaptureMaxWidth     = 3840
	defaultCaptureQuality  = 80
	// Keep the base64 payload well under the 4MB WSS frame limit on both ends.
	maxCaptureJPEGBytes = 1536 * 1024
)

var (
	errScreenUnsupported = errors.New("screen.capture is not supported on this platform")
	errInputUnsupported  = errors.New("input.control is not supported on this platform")
)

type capturedRegion struct {
	img          image.Image
	monitors     int // total active monitors on the device
	monitorIndex int // 0 = virtual desktop / all monitors, otherwise 1-based selected monitor
	originX      int // X offset of captured region in virtual-screen coordinates
	originY      int // Y offset of captured region in virtual-screen coordinates
}

// capturePlatformScreen (implemented per-OS in screen_windows.go / screen_linux.go /
// screen_other.go) grabs raw pixels for the requested monitor selection.

// ScreenCaptureHook, when non-nil, replaces OS-level screen grabbing in tests so
// frame dedup (skip_unchanged) can be verified deterministically regardless of
// live desktop animation. Production leaves it nil.
var ScreenCaptureHook func(a proto.ScreenCaptureArgs) (img image.Image, monitors, monitorIndex, originX, originY int, err error)

// Capabilities lists the tools this daemon can actually execute on the current
// platform; it is advertised in the register frame so the server never
// dispatches screen.capture or input.control to an unsupported daemon.
func (e *Executor) Capabilities() []string {
	caps := proto.ToolsForPlatform(runtime.GOOS)
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		caps = append(caps, proto.AgentProbe, proto.AgentHistory, proto.AgentHistoryV2, proto.AgentChat, proto.AgentPreview, proto.AgentInstall)
	}
	if videoAvailable() {
		caps = append(caps, proto.ScreenVideoCapability)
	}
	return caps
}

// ScreenVideo is owned by a single goroutine from open through Close.
type ScreenVideo interface {
	Info() proto.VideoInfo
	Next() ([]byte, error)
	Close()
}

func (e *Executor) screenCapture(a proto.ScreenCaptureArgs) (*proto.ScreenCaptureResult, error) {
	if !guard.CanScreenCapture(e.guard.Policy()) {
		return nil, &ToolError{Code: "denied", Message: "screen capture is disabled by this device's policy (block_screen_capture)"}
	}
	if a.MonitorIndex < -1 {
		return nil, &ToolError{Code: "invalid_args", Message: "invalid monitor_index (use 0 for primary, 1..N for a specific monitor, -1 for all monitors)"}
	}
	var region *capturedRegion
	if ScreenCaptureHook != nil {
		im, mons, mi, ox, oy, herr := ScreenCaptureHook(a)
		if herr != nil {
			return nil, herr
		}
		region = &capturedRegion{img: im, monitors: mons, monitorIndex: mi, originX: ox, originY: oy}
	} else {
		var err error
		region, err = capturePlatformScreen(a)
		if err != nil {
			return nil, err
		}
	}
	img := region.img

	maxWidth := a.MaxWidth
	if maxWidth <= 0 {
		maxWidth = defaultCaptureMaxWidth
	}
	if maxWidth > maxCaptureMaxWidth {
		maxWidth = maxCaptureMaxWidth
	}
	quality := a.Quality
	if quality <= 0 {
		quality = defaultCaptureQuality
	}
	if quality > 100 {
		quality = 100
	}

	bounds := img.Bounds()
	origW, origH := bounds.Dx(), bounds.Dy()
	out := image.Image(img)
	if origW > maxWidth {
		nw := maxWidth
		nh := max(1, origH*maxWidth/origW)
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, bounds, draw.Over, nil)
		out = dst
	}

	// Encode, then trade quality and resolution for size until it fits the budget.
	var buf bytes.Buffer
	for attempt := 0; attempt < 4; attempt++ {
		buf.Reset()
		if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: quality}); err != nil {
			return nil, err
		}
		if buf.Len() <= maxCaptureJPEGBytes {
			break
		}
		if quality > 55 {
			quality -= 15
			continue
		}
		ob := out.Bounds()
		nw, nh := ob.Dx()*3/4, ob.Dy()*3/4
		if nw < 640 {
			break
		}
		dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), out, ob, draw.Over, nil)
		out = dst
	}

	ob := out.Bounds()
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	shaHex := hex.EncodeToString(sum[:])

	res := &proto.ScreenCaptureResult{
		Width:        origW,
		Height:       origH,
		OutWidth:     ob.Dx(),
		OutHeight:    ob.Dy(),
		Monitors:     region.monitors,
		MonitorIndex: region.monitorIndex,
		OriginX:      region.originX,
		OriginY:      region.originY,
		SHA256:       shaHex,
		MIME:         "image/jpeg",
		Bytes:        len(raw),
	}

	e.screenMu.Lock()
	cacheKey := fmt.Sprintf("%d|%v|%d|%d", res.MonitorIndex, a.AllMonitors, maxWidth, a.Quality)
	unchanged := a.SkipUnchanged && e.lastScreenKey == cacheKey && e.lastScreenSHA == shaHex
	e.lastScreenKey = cacheKey
	e.lastScreenSHA = shaHex
	e.screenMu.Unlock()

	if unchanged {
		res.Unchanged = true
		res.Bytes = 0
		return res, nil
	}
	res.DataBase64 = base64.StdEncoding.EncodeToString(raw)
	return res, nil
}
