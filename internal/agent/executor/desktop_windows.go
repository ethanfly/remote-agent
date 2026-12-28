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
	var buf [256]uint16
	ok, _, _ := procGetUserObjectInfoW.Call(hDesk, uoiName, uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&needed)))
	return validateInputDesktop(ok != 0, buf[:], needed)
}

func validateInputDesktop(ok bool, buf []uint16, size uint32) error {
	// UOI_NAME returns a byte count including the UTF-16 terminator.
	n := int(size / 2)
	if !ok || size%2 != 0 || n < 2 || n > len(buf) || buf[n-1] != 0 {
		return &ToolError{Code: "screen_locked", Message: "无法确认交互桌面，请解锁并在本机检查桌面权限后重试"}
	}
	name := string(utf16.Decode(buf[:n-1]))
	if !equalFoldASCII(name, "Default") {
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
