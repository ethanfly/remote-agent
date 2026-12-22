//go:build windows

package winenv

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procMessageBoxW = user32.NewProc("MessageBoxW")

const (
	mbOK        = 0x00000000
	mbIconError = 0x00000010
	mbIconInfo  = 0x00000040
	mbTopMost   = 0x00040000
)

func NotifyPopup(title, body string, isErr bool) {
	tPtr, _ := windows.UTF16PtrFromString(title)
	bPtr, _ := windows.UTF16PtrFromString(body)
	flags := uintptr(mbOK | mbTopMost | mbIconInfo)
	if isErr {
		flags = uintptr(mbOK | mbTopMost | mbIconError)
	}
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(bPtr)), uintptr(unsafe.Pointer(tPtr)), flags)
}
