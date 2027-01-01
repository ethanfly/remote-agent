//go:build windows && (amd64 || arm64)

package executor

import (
	"errors"
	"image"
	"unsafe"

	"github.com/ethanfly/remote-agent/proto"
)

var (
	createDIB     = gdi32DLL.NewProc("CreateDIBSection")
	stretchBlt    = gdi32DLL.NewProc("StretchBlt")
	gdiFlush      = gdi32DLL.NewProc("GdiFlush")
	getCursorInfo = user32DLL.NewProc("GetCursorInfo")
	getIconInfo   = user32DLL.NewProc("GetIconInfo")
	drawIconEx    = user32DLL.NewProc("DrawIconEx")
)

type desktopVideo struct {
	info                    proto.VideoInfo
	encoder                 *h264Encoder
	box                     monitorBox
	unlock                  func()
	desktop, memory, bitmap uintptr
	pixels                  []byte
	synthetic               func() ([]byte, error)
}

func videoGeometry(r proto.VideoRequest, b monitorBox, count int) proto.VideoInfo {
	w, h := b.w, b.h
	if w > r.MaxWidth {
		w, h = r.MaxWidth, h*r.MaxWidth/w
	}
	if limit := r.MaxWidth * 9 / 16; h > limit {
		w, h = w*limit/h, limit
	}
	return proto.VideoInfo{Width: b.w, Height: b.h, OriginX: b.x, OriginY: b.y, Monitor: r.Monitor,
		Monitors: count, OutWidth: w &^ 1, OutHeight: h &^ 1}
}

func OpenScreenVideo(r proto.VideoRequest) (ScreenVideo, error) {
	if !r.Valid() || !videoAvailable() {
		return nil, errScreenUnsupported
	}
	v := &desktopVideo{unlock: lockDesktopThread()}
	if err := v.open(r); err != nil {
		v.Close()
		return nil, err
	}
	return v, nil
}

func (v *desktopVideo) open(r proto.VideoRequest) error {
	if capture := ScreenCaptureHook; capture != nil {
		// Use the same in-memory test fixture as the screenshot tests. Never
		// access a desktop or cursor when a test supplies its own image.
		v.synthetic = func() ([]byte, error) {
			im, count, _, x, y, err := capture(proto.ScreenCaptureArgs{MonitorIndex: r.Monitor, MaxWidth: r.MaxWidth})
			if err != nil {
				return nil, err
			}
			rgba, ok := im.(*image.RGBA)
			if !ok {
				return nil, errors.New("expected RGBA fixture")
			}
			info := videoGeometry(r, monitorBox{x: x, y: y, w: rgba.Rect.Dx(), h: rgba.Rect.Dy()}, count)
			if info.OutWidth != info.Width || info.OutHeight != info.Height || rgba.Stride != info.Width*4 || v.info.Width != 0 && info != v.info {
				return nil, errors.New("invalid video fixture geometry")
			}
			v.info = info
			pixels := append([]byte(nil), rgba.Pix...)
			for i := 0; i < len(pixels); i += 4 {
				pixels[i], pixels[i+2] = pixels[i+2], pixels[i]
			}
			return pixels, nil
		}
		if _, err := v.synthetic(); err != nil {
			return err
		}
	} else {
		if err := checkInteractiveDesktop(); err != nil {
			return err
		}
		b, count, err := desktopBox(r.Monitor)
		if err != nil {
			return err
		}
		v.box, v.info = b, videoGeometry(r, b, count)
	}
	if !v.info.Valid(r) {
		return errors.New("unsupported video geometry")
	}
	w, h := v.info.OutWidth, v.info.OutHeight
	encoder, err := newH264Encoder(w, h, proto.VideoFPS)
	if err != nil {
		return err
	}
	v.encoder = encoder
	if v.synthetic != nil {
		return nil
	}
	// Keep a top-down DIB selected for the life of the stream: no GetDIBits,
	// per-frame bitmap allocation, RGBA conversion or CPU-side resampling.
	v.desktop, _, _ = procGetDC.Call(0)
	if v.desktop == 0 {
		return errors.New("GetDC failed")
	}
	v.memory, _, _ = procCreateCompatibleDC.Call(v.desktop)
	if v.memory == 0 {
		return errors.New("CreateCompatibleDC failed")
	}
	bi := bitmapInfo{Header: bitmapInfoHeader{BiSize: uint32(unsafe.Sizeof(bitmapInfoHeader{})), BiWidth: int32(w), BiHeight: int32(-h), BiPlanes: 1, BiBitCount: 32}}
	var ptr *byte
	v.bitmap, _, _ = createDIB.Call(v.desktop, uintptr(unsafe.Pointer(&bi)), dibRGBColors, uintptr(unsafe.Pointer(&ptr)), 0, 0)
	if v.bitmap == 0 || ptr == nil {
		return errors.New("CreateDIBSection failed")
	}
	if prev, _, err := procSelectObject.Call(v.memory, v.bitmap); prev == 0 {
		return captureGDIError("SelectObject", err)
	}
	v.pixels = unsafe.Slice(ptr, w*h*4)
	return nil
}

func (v *desktopVideo) Info() proto.VideoInfo { return v.info }

func (v *desktopVideo) Next() ([]byte, error) {
	if v.synthetic != nil {
		p, err := v.synthetic()
		if err != nil {
			return nil, err
		}
		return v.encoder.encode(p)
	}
	if err := checkInteractiveDesktop(); err != nil {
		return nil, err
	}
	b, n, err := desktopBox(v.info.Monitor)
	if err != nil || b != v.box || n != v.info.Monitors {
		return nil, errors.New("display layout changed")
	}
	w, h := uintptr(v.info.OutWidth), uintptr(v.info.OutHeight)
	ok, _, err := stretchBlt.Call(v.memory, 0, 0, w, h, v.desktop, uintptr(b.x), uintptr(b.y), uintptr(b.w), uintptr(b.h), srccopy)
	if ok == 0 {
		return nil, captureGDIError("StretchBlt", err)
	}
	v.drawCursor()
	if ok, _, err := gdiFlush.Call(); ok == 0 {
		return nil, captureGDIError("GdiFlush", err)
	}
	data, err := v.encoder.encode(v.pixels)
	if err != nil {
		return nil, err
	}
	if err := checkInteractiveDesktop(); err != nil {
		return nil, err
	}
	return data, nil
}

func (v *desktopVideo) drawCursor() {
	var c struct {
		size, flags uint32
		handle      uintptr
		x, y        int32
	}
	c.size = uint32(unsafe.Sizeof(c))
	if ok, _, _ := getCursorInfo.Call(uintptr(unsafe.Pointer(&c))); ok == 0 || c.flags != 1 {
		return
	}
	var icon struct {
		isIcon, hotX, hotY uint32
		mask, color        uintptr
	}
	if ok, _, _ := getIconInfo.Call(c.handle, uintptr(unsafe.Pointer(&icon))); ok == 0 {
		return
	}
	if icon.mask != 0 {
		defer procDeleteObject.Call(icon.mask)
	}
	if icon.color != 0 {
		defer procDeleteObject.Call(icon.color)
	}
	b := v.box
	x := (int(c.x)-b.x)*v.info.OutWidth/b.w - int(icon.hotX)
	y := (int(c.y)-b.y)*v.info.OutHeight/b.h - int(icon.hotY)
	drawIconEx.Call(v.memory, uintptr(x), uintptr(y), c.handle, 0, 0, 0, 0, 3)
}

func (v *desktopVideo) Close() {
	if v.memory != 0 {
		procDeleteDC.Call(v.memory)
	}
	if v.bitmap != 0 {
		procDeleteObject.Call(v.bitmap)
	}
	if v.desktop != 0 {
		procReleaseDC.Call(0, v.desktop)
	}
	if v.encoder != nil {
		v.encoder.close()
	}
	v.unlock()
}
