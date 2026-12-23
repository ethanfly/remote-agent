//go:build windows

package executor

import (
	"fmt"
	"unicode/utf16"
	"unsafe"
)

var (
	procOpenInputDesktop   = user32DLL.NewProc("OpenInputDesktop")
	procCloseDesktop       = user32DLL.NewProc("CloseDesktop")
	procGetUserObjectInfoW = user32DLL.NewProc("GetUserObjectInformationW")
)

const (
	desktopReadObjects = 0x0001
	uoiName            = 2
)

// checkInteractiveDesktop verifies that the thread's input desktop is the
// default interactive desktop ("Default"). When the user session is locked or a
// UAC elevation prompt (secure desktop "Winlogon") is showing, BitBlt returns a
// black frame or fails and SendInput would be dropped — surface a clear error
// instead so the UI can explain what is happening.
func checkInteractiveDesktop() error {
	hDesk, _, callErr := procOpenInputDesktop.Call(0, 0, desktopReadObjects)
	if hDesk == 0 {
		return &ToolError{
			Code:    "screen_locked",
			Message: fmt.Sprintf("当前无法打开交互桌面（可能处于锁屏或 UAC 安全桌面）：%v", callErr),
		}
	}
	defer procCloseDesktop.Call(hDesk)

	var needed uint32
	procGetUserObjectInfoW.Call(hDesk, uoiName, 0, 0, uintptr(unsafe.Pointer(&needed)))
	if needed == 0 || needed > 512 {
		// Fallback: if we cannot query the desktop name, allow capture.
		return nil
	}
	buf := make([]uint16, needed/2+2)
	ok, _, _ := procGetUserObjectInfoW.Call(hDesk, uoiName, uintptr(unsafe.Pointer(&buf[0])), uintptr(needed), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return nil
	}
	name := string(utf16.Decode(buf))
	for len(name) > 0 && name[len(name)-1] == 0 {
		name = name[:len(name)-1]
	}
	if name != "" && !equalFoldASCII(name, "Default") {
		return &ToolError{
			Code:    "screen_locked",
			Message: fmt.Sprintf("当前桌面处于非默认交互状态（桌面名称 %q：屏幕已锁定或正在显示 UAC 提权确认），解锁并确认后再试", name),
		}
	}
	return nil
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 32
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 32
		}
		if ca != cb {
			return false
		}
	}
	return true
}
