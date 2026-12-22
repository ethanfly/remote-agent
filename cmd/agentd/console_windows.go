//go:build windows

package main

import (
	"os"

	"golang.org/x/sys/windows"
)

var (
	k32               = windows.NewLazySystemDLL("kernel32.dll")
	procAttachConsole = k32.NewProc("AttachConsole")
)

const attachParentProcess = ^uintptr(0) // (DWORD)-1

// attachConsoleForCLI reconnects stdout/stderr to the caller's terminal when
// agentd.exe is built with -H=windowsgui and invoked with a CLI subcommand.
// Double-clicking the exe or running via launch-silent.vbs never pops a console.
func attachConsoleForCLI(sub string) {
	if sub == "" || sub == "run" {
		return
	}
	// If stdout is already redirected/piped, keep the inherited handles intact.
	if h, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		return
	}
	if r, _, _ := procAttachConsole.Call(attachParentProcess); r == 0 {
		return
	}
	if out, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout = out
		os.Stderr = out
		_ = windows.SetStdHandle(windows.STD_OUTPUT_HANDLE, windows.Handle(out.Fd()))
		_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(out.Fd()))
	}
}
