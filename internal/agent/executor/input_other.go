//go:build !windows && !linux

package executor

import "github.com/ethanfly/remote-agent/proto"

func sendPlatformInput(a proto.InputControlArgs) (string, error) {
	return "", errInputUnsupported
}
