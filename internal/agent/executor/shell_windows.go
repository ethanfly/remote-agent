//go:build windows

package executor

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func DetectShell() ShellInfo {
	if p, err := exec.LookPath("pwsh"); err == nil {
		return ShellInfo{Name: "pwsh", Path: p}
	}
	if p, err := exec.LookPath("powershell.exe"); err == nil {
		return ShellInfo{Name: "powershell", Path: p}
	}
	if p, err := exec.LookPath("cmd.exe"); err == nil {
		return ShellInfo{Name: "cmd", Path: p}
	}
	return ShellInfo{Name: "powershell", Path: "powershell.exe"}
}

func buildShellCommand(sh ShellInfo, command string) *exec.Cmd {
	if sh.Name == "cmd" {
		return exec.Command(sh.Path, "/C", "chcp 65001>nul & "+command)
	}
	// Force UTF-8 output so Chinese file names and CLI messages don't garble.
	script := "[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false); $OutputEncoding = [Console]::OutputEncoding; " + command
	return exec.Command(sh.Path, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
}

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
	}
}

func hideSubprocessWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}

// attachProcessTree places the spawned shell into a Windows Job Object with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so cancelling kills the entire child tree
// (node, go run, dev servers, etc.) with zero orphan processes.
func attachProcessTree(cmd *exec.Cmd) (kill func(), cleanup func()) {
	var once sync.Once
	fallbackKill := func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
	if cmd.Process == nil {
		return fallbackKill, func() {}
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return func() { once.Do(fallbackKill) }, func() {}
	}

	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return func() { once.Do(fallbackKill) }, func() {}
	}

	procHandle, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(cmd.Process.Pid),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return func() { once.Do(fallbackKill) }, func() {}
	}
	defer func() { _ = windows.CloseHandle(procHandle) }()

	if err := windows.AssignProcessToJobObject(job, procHandle); err != nil {
		_ = windows.CloseHandle(job)
		return func() { once.Do(fallbackKill) }, func() {}
	}

	closeJob := func() {
		once.Do(func() {
			_ = windows.CloseHandle(job)
		})
	}
	return closeJob, closeJob
}
