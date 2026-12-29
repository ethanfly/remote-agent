package wsclient

import (
	"strings"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/proto"
)

func TestWindowsTerminalExternalCommand(t *testing.T) {
	c := terminalClient(t)
	s := &c.terminals
	grant, err := c.confirmTerminal(t.Context(), "alice", "test", time.Minute, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	defer grant.cancel()
	control, err := s.attach("alice", "test", false)
	if err != nil {
		t.Fatal(err)
	}
	console, err := s.startConsole("test", control, 118, 29)
	if err != nil {
		t.Fatal(err)
	}
	if err := console.apply(control, proto.TerminalAction{Op: "resize", Cols: 118, Rows: 29}); err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	var cursor int64
	wait := func(marker string) {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for time.Now().Before(deadline) {
			frames, gap, err := s.replay("test", control, cursor)
			if err != nil || gap {
				t.Fatalf("replay: %v gap=%t", err, gap)
			}
			for _, frame := range frames {
				cursor = frame.Seq
				text.WriteString(frame.Data)
			}
			if strings.Contains(text.String(), marker) {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("missing %q, frames=%d, bytes=%d", marker, cursor, text.Len())
	}
	wait("> ")
	for _, step := range []struct{ command, marker string }{
		{"ipconfig /?\r", "/all"},
		{"set /a 731*83\r", "60673"},
	} {
		for _, key := range step.command {
			if err := console.apply(control, proto.TerminalAction{Op: "input", Data: string(key)}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(15 * time.Millisecond)
		}
		wait(step.marker)
	}
	if strings.ContainsRune(text.String(), 0) {
		t.Fatal("unexpected NUL in ConPTY output")
	}
}
