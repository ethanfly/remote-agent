//go:build windows

package agent

const sandboxNonblock = 0

func hostUIDGID() (int, int) {
	// Only used for Docker container ownership mapping on a Linux host.
	return 1000, 1000
}
