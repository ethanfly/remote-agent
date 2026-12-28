//go:build windows || linux

package wsclient

import (
	"context"
	"os"
	"sync"

	"github.com/ethanfly/remote-agent/proto"
)

// The console is owned by the grant, not by an individual browser attachment.
type terminalConsole struct {
	inputMu       sync.Mutex
	mu            sync.Mutex
	registry      *terminalSessions
	done          chan struct{}
	session       *terminalSession
	input, output *os.File
	native        nativeConsole
	closed        bool
}

func (s *terminalSessions) startConsole(id string, controller context.Context, cols, rows int) (terminalIO, error) {
	dir, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	c, err := s.allocate(id, controller, cols, rows)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed || controller.Err() != nil {
		c.mu.Unlock()
		return nil, errTerminalDenied
	}
	err = c.startNative(dir)
	c.mu.Unlock()
	if err != nil {
		c.close()
		return nil, err
	}
	go func() {
		defer c.session.cancel()
		data := make([]byte, 4096)
		for {
			n, err := c.output.Read(data)
			if n > 0 && s.appendOutput(id, c.session, string(data[:n])) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return c, nil
}

func (c *terminalConsole) apply(controller context.Context, a proto.TerminalAction) error {
	if !a.Valid(false) {
		return errTerminalDenied
	}
	if a.Op == "resize" {
		return c.registry.resize(c, controller, a.Cols, a.Rows)
	}
	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	c.registry.mu.Lock()
	valid := a.Op == "input" && controller != nil && c.session.controller == controller && controller.Err() == nil
	c.registry.mu.Unlock()
	if !valid {
		return errTerminalDenied
	}
	_, err := c.input.WriteString(a.Data)
	return err
}

func validTerminalSize(cols, rows int) bool {
	return cols >= 2 && cols <= 500 && rows >= 2 && rows <= 250
}

func (s *terminalSessions) allocate(id string, controller context.Context, cols, rows int) (*terminalConsole, error) {
	s.mu.Lock()
	t := s.active[id]
	if t == nil || controller == nil || controller != t.controller || controller.Err() != nil || !validTerminalSize(cols, rows) || t.allocated {
		s.mu.Unlock()
		return nil, errTerminalDenied
	}
	t.allocated = true
	s.mu.Unlock()

	// Native allocation may block. Keep emergency stop independent of it.
	console := &terminalConsole{session: t, registry: s, done: make(chan struct{})}
	err := console.open(cols, rows)
	s.mu.Lock()
	if err != nil || controller.Err() != nil {
		t.allocated = false
		s.mu.Unlock()
		if err != nil {
			return nil, err
		}
		console.close()
		return nil, errTerminalDenied
	}
	context.AfterFunc(t.ctx, console.close)
	s.mu.Unlock()
	return console, nil
}

func (s *terminalSessions) resize(console *terminalConsole, controller context.Context, cols, rows int) error {
	if console == nil || console.registry != s || controller == nil || !validTerminalSize(cols, rows) {
		return errTerminalDenied
	}
	console.mu.Lock()
	defer console.mu.Unlock()
	s.mu.Lock()
	valid := controller == console.session.controller && controller.Err() == nil
	s.mu.Unlock()
	if !valid {
		return errTerminalDenied
	}
	if console.closed {
		return os.ErrClosed
	}
	return console.resizeNative(cols, rows)
}

func (c *terminalConsole) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	c.input.Close()
	if c.output != c.input {
		c.output.Close()
	}
	c.closeNative()
	close(c.done)
}
