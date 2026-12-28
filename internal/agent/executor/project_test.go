package executor

import (
	"context"
	"encoding/json"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectJournal(t *testing.T) {
	root := t.TempDir()
	dir := t.TempDir()
	g := guard.New([]string{root, dir}, proto.DefaultDevicePolicy())
	e := New(g)
	e.ProjectHistory(dir, "fixture")
	s := &proto.ProjectScope{Device: "D", Project: "P", Session: "one", User: "U", Root: root, Task: "task"}
	p := filepath.Join(root, "note.txt")
	ctx := context.Background()
	run := func(tool, id, action, path, content, version, target string, wantErr bool) string {
		t.Helper()
		b, _ := json.Marshal(map[string]string{"action": action, "path": path, "content": content, "version": version, "id": target, "pattern": "needle"})
		out, _, _, err := e.Run(ctx, proto.ToolCallPayload{Workspace: s, CallID: id, Tool: tool, Args: b}, nil)
		if (err != nil) != wantErr {
			t.Fatalf("%s %s %s %v", tool, action, out, err)
		}
		return string(out)
	}
	const read = proto.ToolProjectRead
	const change = proto.ToolProjectChange
	run(change, "1", "save", p, "needle", "missing", "", false)
	run(change, "2", "save", p, "lost", "missing", "", true)
	for _, action := range []string{"tree", "search"} {
		if !strings.Contains(run(read, "", action, root, "", "", "", false), "note.txt") {
			t.Fatal(action)
		}
	}
	run(proto.ToolFSWrite, "3", "", p, "second", "", "", false)
	e = New(g)
	e.ProjectHistory(dir, "fixture")
	s.Session = "two"
	if !strings.Contains(run(read, "", "history", root, "", "", "", false), "task") {
		t.Fatal("history")
	}
	if !strings.Contains(run(read, "", "diff", p, "", "", "3", false), "-needle") {
		t.Fatal("diff")
	}
	s.User = "other"
	run(change, "", "undo", p, "", "", "3", true)
	s.User = "U"
	run(read, "", "open", filepath.Join(dir, "outside"), "", "", "", true)
	run(change, "", "undo", p, "", "", "1", true)
	run(change, "", "undo", p, "", "", "3", false)
	run(change, "", "undo", p, "", "", "3", true)
	if b, _ := os.ReadFile(p); string(b) != "needle" {
		t.Fatal(string(b))
	}
	run(change, "", "undo", p, "", "", "1", false)
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	run(change, "4", "save", p, "kept", "missing", "", false)
	run(change, "", "keep", p, "", "", "4", false)
	run(change, "", "undo", p, "", "", "4", true)
	var cancel context.CancelFunc
	ctx, cancel = context.WithCancel(ctx)
	cancel()
	run(proto.ToolFSWrite, "5", "", p, "bad", "", "", true)
	if b, _ := os.ReadFile(p); string(b) != "kept" {
		t.Fatal(string(b))
	}
}
