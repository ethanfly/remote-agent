//go:build windows

package executor

import (
	"fmt"
	"image"
	"runtime"
	"sort"
	"syscall"
	"unsafe"

	"github.com/ethanfly/remote-agent/proto"
)

func captureGDIError(op string, err error) error {
	if code, ok := err.(syscall.Errno); ok && code != 0 {
		return fmt.Errorf("%s 失败（Win32 %d）: %w", op, code, code)
	}
	return fmt.Errorf("%s 失败，系统未提供错误码", op)
}

// Zero-CGO Win32 GDI screen capture: BitBlt from the desktop DC into a
// top-down 32-bit DIB, then convert BGRA -> RGBA.
var (
	user32DLL = syscall.NewLazyDLL("user32.dll")
	gdi32DLL  = syscall.NewLazyDLL("gdi32.dll")

	procGetDC                        = user32DLL.NewProc("GetDC")
	procReleaseDC                    = user32DLL.NewProc("ReleaseDC")
	procGetSystemMetrics             = user32DLL.NewProc("GetSystemMetrics")
	procSetThreadDpiAwarenessContext = user32DLL.NewProc("SetThreadDpiAwarenessContext")
	procEnumDisplayMonitors          = user32DLL.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW              = user32DLL.NewProc("GetMonitorInfoW")

	procCreateCompatibleDC     = gdi32DLL.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32DLL.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32DLL.NewProc("SelectObject")
	procBitBlt                 = gdi32DLL.NewProc("BitBlt")
	procDeleteObject           = gdi32DLL.NewProc("DeleteObject")
	procDeleteDC               = gdi32DLL.NewProc("DeleteDC")
	procGetDIBits              = gdi32DLL.NewProc("GetDIBits")
)

const (
	smCXScreen        = 0
	smCYScreen        = 1
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCXVirtualScreen = 78
	smCYVirtualScreen = 79

	srccopy      = 0x00CC0020
	dibRGBColors = 0
	biRGB        = 0

	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 == (HANDLE)-4
	dpiContextPerMonitorAwareV2 = ^uintptr(3)
)

type rect struct {
	Left, Top, Right, Bottom int32
}

type monitorInfo struct {
	CbSize    uint32
	RCMonitor rect
	RCWork    rect
	DwFlags   uint32
}

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type rgbQuad struct {
	Blue, Green, Red, Reserved byte
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]rgbQuad
}

func systemMetric(idx int) int {
	v, _, _ := procGetSystemMetrics.Call(uintptr(idx))
	return int(int32(v))
}

type monitorBox struct {
	x, y, w, h int
	primary    bool
}

// Windows callback slots are finite and never freed. Reuse a single callback
// and give each synchronous enumeration its own result via LPARAM.
var monitorCallback = syscall.NewCallback(func(hMon, hdc, lprc uintptr, boxes *[]monitorBox) uintptr {
	mi := monitorInfo{CbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	ok, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
	if ok == 0 {
		return 1
	}
	rc := mi.RCMonitor
	if rc.Right-rc.Left <= 0 || rc.Bottom-rc.Top <= 0 {
		return 1
	}
	*boxes = append(*boxes, monitorBox{
		x:       int(rc.Left),
		y:       int(rc.Top),
		w:       int(rc.Right - rc.Left),
		h:       int(rc.Bottom - rc.Top),
		primary: mi.DwFlags&1 != 0,
	})
	return 1 // continue enumeration
})

// enumMonitors returns active monitor rectangles ordered with the primary
// monitor first (so monitor_index=1 always means the primary monitor), then
// remaining monitors sorted by (x, y) for a stable "屏 2 / 屏 3" order.
func enumMonitors() []monitorBox {
	var boxes []monitorBox
	procEnumDisplayMonitors.Call(0, 0, monitorCallback, uintptr(unsafe.Pointer(&boxes)))

	if len(boxes) == 0 {
		return []monitorBox{{x: 0, y: 0, w: systemMetric(smCXScreen), h: systemMetric(smCYScreen), primary: true}}
	}
	sort.SliceStable(boxes, func(i, j int) bool {
		if boxes[i].primary != boxes[j].primary {
			return boxes[i].primary
		}
		if boxes[i].x != boxes[j].x {
			return boxes[i].x < boxes[j].x
		}
		return boxes[i].y < boxes[j].y
	})
	return boxes
}

func checkDIBRows(got uintptr, height int, err error) error {
	if got == 0 {
		return captureGDIError("GetDIBits", err)
	}
	if got != uintptr(height) {
		return fmt.Errorf("GetDIBits 返回行数异常（%d/%d）", got, height)
	}
	return nil
}

// Read the same physical coordinates for GDI capture and mouse mapping, even
// when monitors use different scaling. Restore the thread before Go reuses it.
func lockDesktopThread() func() {
	runtime.LockOSThread()
	var prev uintptr
	if procSetThreadDpiAwarenessContext.Find() == nil {
		prev, _, _ = procSetThreadDpiAwarenessContext.Call(dpiContextPerMonitorAwareV2)
	}
	return func() {
		if prev != 0 {
			procSetThreadDpiAwarenessContext.Call(prev)
		}
		runtime.UnlockOSThread()
	}
}

// capturePlatformScreen grabs a specific monitor (1-based; 0 = primary) or the
// whole virtual desktop in native pixels.
func capturePlatformScreen(a proto.ScreenCaptureArgs) (*capturedRegion, error) {
	unlock := lockDesktopThread()
	defer unlock()
	if err := checkInteractiveDesktop(); err != nil {
		return nil, err
	}

	selIndex := max(1, a.MonitorIndex)
	if a.AllMonitors || a.MonitorIndex == -1 {
		selIndex = 0
	}
	b, count, err := desktopBox(selIndex)
	if err != nil {
		return nil, err
	}

	hDC, _, _ := procGetDC.Call(0)
	if hDC == 0 {
		return nil, fmt.Errorf("GetDC(desktop) failed")
	}
	defer procReleaseDC.Call(0, hDC)
	img, err := copyGDIRegion(hDC, b.x, b.y, b.w, b.h)
	if err != nil {
		return nil, err
	}
	return &capturedRegion{
		img:          img,
		monitors:     count,
		monitorIndex: selIndex,
		originX:      b.x,
		originY:      b.y,
	}, nil
}

func desktopBox(index int) (monitorBox, int, error) {
	boxes := enumMonitors()
	var b monitorBox
	if index <= 0 {
		b.x, b.y = systemMetric(smXVirtualScreen), systemMetric(smYVirtualScreen)
		b.w, b.h = systemMetric(smCXVirtualScreen), systemMetric(smCYVirtualScreen)
	} else if index <= len(boxes) {
		b = boxes[index-1]
	} else {
		return b, 0, &ToolError{Code: "invalid_args", Message: fmt.Sprintf("monitor_index %d out of range: device has %d monitor(s)", index, len(boxes))}
	}
	if b.w <= 0 || b.h <= 0 {
		return b, 0, fmt.Errorf("invalid desktop size %dx%d", b.w, b.h)
	}
	return b, len(boxes), nil
}

func copyGDIRegion(hDC uintptr, x, y, w, h int) (*image.RGBA, error) {
	mDC, _, _ := procCreateCompatibleDC.Call(hDC)
	if mDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	bmp, _, _ := procCreateCompatibleBitmap.Call(hDC, uintptr(w), uintptr(h))
	if bmp == 0 {
		procDeleteDC.Call(mDC)
		return nil, fmt.Errorf("CreateCompatibleBitmap(%dx%d) failed", w, h)
	}
	// Release the DC first in case restoring its previous bitmap fails.
	defer procDeleteObject.Call(bmp)
	defer procDeleteDC.Call(mDC)

	prevObj, _, selectErr := procSelectObject.Call(mDC, bmp)
	if prevObj == 0 {
		return nil, captureGDIError("SelectObject", selectErr)
	}

	ok, _, bltErr := procBitBlt.Call(mDC, 0, 0, uintptr(w), uintptr(h), hDC, uintptr(x), uintptr(y), srccopy)
	// GetDIBits requires the source bitmap to be deselected, even on a memory DC.
	restored, _, restoreErr := procSelectObject.Call(mDC, prevObj)
	if ok == 0 {
		return nil, captureGDIError("BitBlt", bltErr)
	}
	if restored == 0 {
		return nil, captureGDIError("SelectObject(restore)", restoreErr)
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bi := bitmapInfo{
		Header: bitmapInfoHeader{
			BiSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
			BiWidth:       int32(w),
			BiHeight:      int32(-h), // negative = top-down DIB
			BiPlanes:      1,
			BiBitCount:    32,
			BiCompression: biRGB,
		},
	}
	got, _, readErr := procGetDIBits.Call(mDC, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&bi)), dibRGBColors)
	if err := checkDIBRows(got, h, readErr); err != nil {
		return nil, err
	}

	// Convert BGRA -> RGBA in place.
	for i := 0; i+3 < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
		img.Pix[i+3] = 255
	}

	return img, nil
}
