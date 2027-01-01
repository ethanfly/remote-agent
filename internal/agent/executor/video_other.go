//go:build !windows || (!amd64 && !arm64)

package executor

import "github.com/ethanfly/remote-agent/proto"

func videoAvailable() bool { return false }

func OpenScreenVideo(proto.VideoRequest) (ScreenVideo, error) {
	return nil, errScreenUnsupported
}
