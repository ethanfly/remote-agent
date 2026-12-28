//go:build windows || linux

package wsclient

import (
	"strings"
	"testing"
	"time"
)

func TestTerminalLocalProcess(t *testing.T) {
	c := terminalClient(t)
	s := &c.terminals
	session, err := c.confirmTerminal(t.Context(), "alice", "tab", time.Minute, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	control, err := s.attach("alice", "tab", false)
	if err != nil {
		t.Fatal(err)
	}
	console, err := s.allocate("tab", control, 80, 25)
	if err != nil {
		t.Fatal(err)
	}
	defer console.close()
	console.mu.Lock()
	err = console.startNative(t.TempDir())
	console.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan bool, 1)
	go func() {
		data := make([]byte, 4096)
		var text strings.Builder
		for text.Len() < 65536 {
			n, err := console.output.Read(data)
			text.Write(data[:n])
			if strings.Count(text.String(), "terminal-fixture") >= 2 {
				result <- true
				return
			}
			if err != nil {
				break
			}
		}
		result <- false
	}()
	if _, err = console.input.WriteString("echo terminal-fixture\r"); err != nil {
		t.Fatal(err)
	}
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("no echo result")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("terminal timeout")
	}
	s.detach("tab", control, true)
	select {
	case <-console.done:
	case <-time.After(3 * time.Second):
		t.Fatal("console did not stop")
	}
	if session.ctx.Err() == nil {
		t.Fatal("grant still live")
	}
}

func TestTerminalNativeConsole(t *testing.T) {
	c := terminalClient(t)
	s := &c.terminals
	_, err := c.confirmTerminal(t.Context(), "alice", "tab", time.Minute, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.attach("alice", "tab", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.allocate("tab", first, 0, 25); err == nil {
		t.Fatal("invalid size")
	}
	console, err := s.allocate("tab", first, 80, 25)
	if err != nil {
		t.Fatal(err)
	}
	defer console.close()
	other := terminalClient(t)
	if other.terminals.resize(console, first, 80, 25) == nil {
		t.Fatal("cross-device resize")
	}
	if _, err = s.allocate("tab", first, 80, 25); err == nil {
		t.Fatal("duplicate console")
	}
	second, err := s.attach("alice", "tab", true)
	if err != nil {
		t.Fatal(err)
	}
	if s.resize(console, first, 40, 20) == nil || s.resize(console, second, 65536, 24) == nil {
		t.Fatal("invalid resize")
	}
	if err = s.resize(console, second, 40, 20); err != nil {
		t.Fatal(err)
	}
	s.detach("tab", second, true)
	select {
	case <-console.done:
	case <-time.After(3 * time.Second):
		t.Fatal("native console not released after revocation")
	}
	if s.resize(console, second, 80, 25) == nil {
		t.Fatal("resized after revoke")
	}
}
