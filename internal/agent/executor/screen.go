package executor

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/jpeg"
	"runtime"

	"golang.org/x/image/draw"

	"github.com/ethanfly/remote-agent/proto"
)

const (
	defaultCaptureMaxWidth = 1600
	maxCaptureMaxWidth     = 3840
	defaultCaptureQuality  = 80
	// Keep the base64 payload well under the 4MB WSS frame limit on both ends.
	maxCaptureJPEGBytes = 1536 * 1024
)

var errScreenUnsupported = errors.New("screen.capture is not supported on this platform")

// Capabilities lists the tools this daemon can actually execute on the current
// platform; it is advertised in the register frame so the server never
// dispatches screen.capture to a Linux daemon.
func (e *Executor) Capabilities() []string {
	return proto.ToolsForPlatform(runtime.GOOS)
}

func (e *Executor) screenCapture(a proto.ScreenCaptureArgs) (*proto.ScreenCaptureResult, error) {
	img, monitors, err := captureScreen(a.AllMonitors)
	if err != nil {
		return nil, err
	}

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
	return &proto.ScreenCaptureResult{
		Width:      origW,
		Height:     origH,
		OutWidth:   ob.Dx(),
		OutHeight:  ob.Dy(),
		Monitors:   monitors,
		MIME:       "image/jpeg",
		Bytes:      buf.Len(),
		DataBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
	}, nil
}
