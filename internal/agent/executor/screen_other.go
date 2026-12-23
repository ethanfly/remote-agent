//go:build !windows && !linux

package executor

import "github.com/ethanfly/remote-agent/proto"

func capturePlatformScreen(a proto.ScreenCaptureArgs) (*capturedRegion, error) {
	return nil, errScreenUnsupported
}
