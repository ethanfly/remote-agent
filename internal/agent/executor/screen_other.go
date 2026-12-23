//go:build !windows

package executor

import "image"

func captureScreen(allMonitors bool) (image.Image, int, error) {
	return nil, 0, errScreenUnsupported
}
