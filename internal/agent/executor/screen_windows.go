//go:build windows

package executor

import (
	"fmt"
	"image"
	"runtime"
	"syscall"
	"unsafe"
)

// Zero-CGO Win32 GDI screen capture: BitBlt from the desktop DC into a
// top-down 32-bit DIB, then convert BGRA -> RGBA.
var (
	user32DLL = syscall.NewLazyDLL("user32.dll")
	gdi32DLL  = syscall.NewLazyDLL("gdi32.dll")

	procGetDC                        = user32DLL.NewProc("GetDC")
	procReleaseDC                    = user32DLL.NewProc("ReleaseDC")
	procGetSystemMetrics             = user32DLL.NewProc("GetSystemMetrics")
	procSetThreadDpiAwarenessContext = user32DLL.NewProc("SetThreadDpiAwarenessContext")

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
	smCMonitors       = 80

	srccopy      = 0x00CC0020
	dibRGBColors = 0
	biRGB        = 0

	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 == (HANDLE)-4
	dpiContextPerMonitorAwareV2 = ^uintptr(3)
)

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

// captureScreen grabs the primary monitor or the whole virtual desktop in
// native pixels. The OS thread is locked because DPI awareness is per-thread.
func captureScreen(allMonitors bool) (image.Image, int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Ask for physical pixels on scaled displays (Win10 1703+); harmless if absent.
	restoreDPI := false
	if procSetThreadDpiAwarenessContext.Find() == nil {
		prev, _, _ := procSetThreadDpiAwarenessContext.Call(dpiContextPerMonitorAwareV2)
		restoreDPI = prev != 0
		defer func() {
			if restoreDPI {
				procSetThreadDpiAwarenessContext.Call(prev)
			}
		}()
	}

	x, y, w, h := 0, 0, systemMetric(smCXScreen), systemMetric(smCYScreen)
	if allMonitors {
		x, y = systemMetric(smXVirtualScreen), systemMetric(smYVirtualScreen)
		w, h = systemMetric(smCXVirtualScreen), systemMetric(smCYVirtualScreen)
	}
	monitors := systemMetric(smCMonitors)
	if monitors <= 0 {
		monitors = 1
	}
	if w <= 0 || h <= 0 {
		return nil, 0, fmt.Errorf("invalid desktop size %dx%d", w, h)
	}

	hDC, _, _ := procGetDC.Call(0)
	if hDC == 0 {
		return nil, 0, fmt.Errorf("GetDC(desktop) failed")
	}
	defer procReleaseDC.Call(0, hDC)

	mDC, _, _ := procCreateCompatibleDC.Call(hDC)
	if mDC == 0 {
		return nil, 0, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(mDC)

	bmp, _, _ := procCreateCompatibleBitmap.Call(hDC, uintptr(w), uintptr(h))
	if bmp == 0 {
		return nil, 0, fmt.Errorf("CreateCompatibleBitmap(%dx%d) failed", w, h)
	}
	defer procDeleteObject.Call(bmp)

	prevObj, _, _ := procSelectObject.Call(mDC, bmp)
	ok, _, _ := procBitBlt.Call(mDC, 0, 0, uintptr(w), uintptr(h), hDC, uintptr(x), uintptr(y), srccopy)
	// Deselect before GetDIBits as required by the Win32 contract.
	procSelectObject.Call(mDC, prevObj)
	if ok == 0 {
		return nil, 0, fmt.Errorf("BitBlt from desktop failed")
	}

	var bi bitmapInfo
	bi.Header.BiSize = uint32(unsafe.Sizeof(bi.Header))
	bi.Header.BiWidth = int32(w)
	bi.Header.BiHeight = int32(-h) // negative => top-down rows
	bi.Header.BiPlanes = 1
	bi.Header.BiBitCount = 32
	bi.Header.BiCompression = biRGB

	bits := make([]byte, w*h*4)
	ret, _, _ := procGetDIBits.Call(mDC, bmp, 0, uintptr(h), uintptr(unsafe.Pointer(&bits[0])), uintptr(unsafe.Pointer(&bi)), dibRGBColors)
	if ret == 0 {
		return nil, 0, fmt.Errorf("GetDIBits failed")
	}

	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		j := i * 4
		rgba.Pix[j] = bits[j+2]   // R
		rgba.Pix[j+1] = bits[j+1] // G
		rgba.Pix[j+2] = bits[j]   // B
		rgba.Pix[j+3] = 0xff      // desktop BitBlt leaves alpha undefined
	}
	return rgba, monitors, nil
}
