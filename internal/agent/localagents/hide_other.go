//go:build !windows

package localagents

import "os/exec"

func hideWindow(*exec.Cmd) {}
