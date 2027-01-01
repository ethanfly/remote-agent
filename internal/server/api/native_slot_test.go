package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/localagents"
)

func TestNativeHistoryID(t *testing.T) {
	if !localagents.ValidHistoryID(strings.Repeat("af05", 16)) {
		t.Fatal("valid history key rejected")
	}
	for _, key := range []string{"", strings.Repeat("0", 63), strings.Repeat("x", 64), strings.Repeat("A", 64), strings.Repeat("b", 65)} {
		if localagents.ValidHistoryID(key) {
			t.Errorf("invalid history key accepted: %q", key)
		}
	}
}

func TestNativeRunSlot(t *testing.T) {
	r := &nativeRun{deviceID: "pc", provider: localagents.Codex, root: "/project"}
	q := localagents.Chat{Device: r.deviceID, Provider: r.provider, Root: r.root}
	if !r.occupies(q) {
		t.Fatal("overlapping new conversations would make recovery ambiguous")
	}
	for _, change := range []func(*localagents.Chat){
		func(c *localagents.Chat) { c.Device = "laptop" },
		func(c *localagents.Chat) { c.Provider = localagents.Claude },
		func(c *localagents.Chat) { c.Root = "/other" },
		func(c *localagents.Chat) { c.Root = "/Project" },
		func(c *localagents.Chat) { c.ID = "history" },
	} {
		other := q
		change(&other)
		if r.occupies(other) {
			t.Fatal("unrelated conversation blocked", other)
		}
	}
	q.Root = "/project/./"
	if !r.occupies(q) {
		t.Fatal("alternate spelling of the same project")
	}
	r.root, q.Root = `D:\Work\repo`, "d:/work/repo/"
	if !r.occupies(q) {
		t.Fatal("alternate spelling of the same Windows project")
	}
	q.ID, r.sessionID = "history", "history"
	if !r.occupies(q) {
		t.Fatal("history ID must remain exclusive")
	}
	r.finished = time.Now()
	if r.occupies(q) {
		t.Fatal("completed turn blocked follow-up")
	}
}
