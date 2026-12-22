//go:build !windows

package executor

import (
	"os/exec"
	"sync"
	"syscall"
)

func DetectShell() ShellInfo {
	if p, err := exec.LookPath("bash"); err == nil {
		return ShellInfo{Name: "bash", Path: p}
	}
	if p, err := exec.LookPath("sh"); err == nil {
		return ShellInfo{Name: "sh", Path: p}
	}
	return ShellInfo{Name: "sh", Path: "/bin/sh"}
}

func buildShellCommand(sh ShellInfo, command string) *exec.Cmd {
	return exec.Command(sh.Path, "-c", command)
}

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func hideSubprocessWindow(_ *exec.Cmd) {}

func attachProcessTree(cmd *exec.Cmd) (kill func(), cleanup func()) {
	var once sync.Once
	killFn := func() {
		once.Do(func() {
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		})
	}
	return killFn, func() {}
}
