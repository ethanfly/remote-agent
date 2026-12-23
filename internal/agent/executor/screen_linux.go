//go:build linux

package executor

import (
	"fmt"
	"image"
	"sort"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/randr"
	"github.com/jezek/xgb/xproto"

	"github.com/ethanfly/remote-agent/proto"
)

type xRect struct {
	x, y, w, h int
}

func xrandrRects(c *xgb.Conn, root xproto.Window, rootW, rootH int) []xRect {
	var rects []xRect
	if err := randr.Init(c); err == nil {
		res, err := randr.GetScreenResources(c, root).Reply()
		if err == nil {
			for _, crt := range res.Crtcs {
				info, ierr := randr.GetCrtcInfo(c, crt, res.ConfigTimestamp).Reply()
				if ierr != nil || info.Mode == 0 || info.Width == 0 || info.Height == 0 {
					continue
				}
				rects = append(rects, xRect{x: int(info.X), y: int(info.Y), w: int(info.Width), h: int(info.Height)})
			}
		}
	}
	if len(rects) == 0 {
		return []xRect{{x: 0, y: 0, w: rootW, h: rootH}}
	}
	sort.SliceStable(rects, func(i, j int) bool {
		if rects[i].x != rects[j].x {
			return rects[i].x < rects[j].x
		}
		return rects[i].y < rects[j].y
	})
	return rects
}

func capturePlatformScreen(a proto.ScreenCaptureArgs) (*capturedRegion, error) {
	xMu.Lock()
	defer xMu.Unlock()

	c, err := getXConn()
	if err != nil {
		return nil, err
	}
	setup := xproto.Setup(c)
	screen := setup.DefaultScreen(c)
	root := screen.Root
	rootW, rootH := int(screen.WidthInPixels), int(screen.HeightInPixels)

	rects := xrandrRects(c, root, rootW, rootH)
	monitors := len(rects)

	all := a.AllMonitors || a.MonitorIndex == -1
	selIndex := 0
	x, y, w, h := 0, 0, rootW, rootH
	if all {
		x, y, w, h = 0, 0, rootW, rootH
	} else {
		idx := a.MonitorIndex - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(rects) {
			return nil, &ToolError{Code: "invalid_args", Message: fmt.Sprintf("monitor_index %d out of range: device reports %d monitor(s)", idx+1, len(rects))}
		}
		r := rects[idx]
		x, y, w, h = r.x, r.y, r.w, r.h
		selIndex = idx + 1
	}

	// Clamp to root window bounds (XGetImage raises BadMatch outside root drawable).
	if x < 0 {
		w += x
		x = 0
	}
	if y < 0 {
		h += y
		y = 0
	}
	if x+w > rootW {
		w = rootW - x
	}
	if y+h > rootH {
		h = rootH - y
	}
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("capture region is empty or outside X11 root window")
	}

	reply, err := xproto.GetImage(c, xproto.ImageFormatZPixmap, xproto.Drawable(root), int16(x), int16(y), uint16(w), uint16(h), 0xffffffff).Reply()
	if err != nil {
		resetXConn()
		return nil, fmt.Errorf("X11 GetImage failed: %w", err)
	}
	data := reply.Data
	bpp := 4
	if len(data) >= w*h*3 && len(data) < w*h*4 {
		bpp = 3
	}
	stride := len(data) / h
	if stride < w*bpp {
		stride = w * bpp
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	msb := setup.ImageByteOrder == xproto.ImageOrderMSBFirst
	for row := 0; row < h; row++ {
		base := row * stride
		dst := row * w * 4
		for col := 0; col < w; col++ {
			si := base + col*bpp
			di := dst + col*4
			if si+3 <= len(data) && bpp == 4 {
				if msb {
					img.Pix[di], img.Pix[di+1], img.Pix[di+2] = data[si+1], data[si+2], data[si+3]
				} else {
					img.Pix[di], img.Pix[di+1], img.Pix[di+2] = data[si+2], data[si+1], data[si]
				}
			} else if si+3 <= len(data) {
				img.Pix[di], img.Pix[di+1], img.Pix[di+2] = data[si+2], data[si+1], data[si]
			}
			img.Pix[di+3] = 255
		}
	}

	return &capturedRegion{
		img:          img,
		monitors:     monitors,
		monitorIndex: selIndex,
		originX:      x,
		originY:      y,
	}, nil
}
