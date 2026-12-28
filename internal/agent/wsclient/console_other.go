//go:build !windows && !linux

package wsclient

import "context"

func (*terminalSessions) startConsole(string, context.Context, int, int) (terminalIO, error) {
	return nil, errTerminalDenied
}
