//go:build !windows

package agent

import (
	"os"
	"syscall"
)

const sandboxNonblock = syscall.O_NONBLOCK

func hostUIDGID() (int, int) {
	return os.Getuid(), os.Getgid()
}
