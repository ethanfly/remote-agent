package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

func TestFileAndSearchTools(t *testing.T) {
	root := t.TempDir()
	g := guard.New([]string{root}, proto.DefaultDevicePolicy())
	ex := New(g)
	ctx := context.Background()

	// Write
	wArgs, _ := json.Marshal(proto.FSWriteArgs{Path: "src/hello.txt", Content: "line1\nhello world\nline3\n"})
	raw, _, _, err := ex.Run(ctx, proto.ToolCallPayload{CallID: "1", Tool: proto.ToolFSWrite, Args: wArgs}, nil)
	if err != nil {
		t.Fatalf("fs.write failed: %v", err)
	}
	var wRes proto.FSWriteResult
	_ = json.Unmarshal(raw, &wRes)
	if !wRes.Created {
		t.Fatalf("expected created=true")
	}

	// Edit
	eArgs, _ := json.Marshal(proto.FSEditArgs{Path: "src/hello.txt", OldString: "hello world", NewString: "hello remote-agent"})
	raw, _, _, err = ex.Run(ctx, proto.ToolCallPayload{CallID: "2", Tool: proto.ToolFSEdit, Args: eArgs}, nil)
	if err != nil {
		t.Fatalf("fs.edit failed: %v", err)
	}
	var eRes proto.FSEditResult
	_ = json.Unmarshal(raw, &eRes)
	if eRes.Replacements != 1 || !strings.Contains(eRes.Diff, "+hello remote-agent") {
		t.Fatalf("unexpected edit result: %+v", eRes)
	}

	// Read
	rArgs, _ := json.Marshal(proto.FSReadArgs{Path: "src/hello.txt", Offset: 2, Limit: 1})
	raw, _, _, err = ex.Run(ctx, proto.ToolCallPayload{CallID: "3", Tool: proto.ToolFSRead, Args: rArgs}, nil)
	if err != nil {
		t.Fatalf("fs.read failed: %v", err)
	}
	var rRes proto.FSReadResult
	_ = json.Unmarshal(raw, &rRes)
	if !strings.Contains(rRes.Content, "2: hello remote-agent") {
		t.Fatalf("unexpected read content: %q", rRes.Content)
	}

	// List
	lArgs, _ := json.Marshal(proto.FSListArgs{Path: root, MaxDepth: 2})
	raw, _, _, err = ex.Run(ctx, proto.ToolCallPayload{CallID: "4", Tool: proto.ToolFSList, Args: lArgs}, nil)
	if err != nil {
		t.Fatalf("fs.list failed: %v", err)
	}
	var lRes proto.FSListResult
	_ = json.Unmarshal(raw, &lRes)
	if len(lRes.Entries) < 2 {
		t.Fatalf("expected >=2 entries, got %+v", lRes.Entries)
	}

	// Glob
	gArgs, _ := json.Marshal(proto.SearchGlobArgs{Pattern: "**/*.txt", Path: root})
	raw, _, _, err = ex.Run(ctx, proto.ToolCallPayload{CallID: "5", Tool: proto.ToolSearchGlob, Args: gArgs}, nil)
	if err != nil {
		t.Fatalf("search.glob failed: %v", err)
	}
	var gRes proto.SearchGlobResult
	_ = json.Unmarshal(raw, &gRes)
	if len(gRes.Matches) != 1 || gRes.Matches[0] != "src/hello.txt" {
		t.Fatalf("unexpected glob matches: %+v", gRes.Matches)
	}

	// Grep
	grArgs, _ := json.Marshal(proto.SearchGrepArgs{Pattern: "remote-agent", Path: root})
	raw, _, _, err = ex.Run(ctx, proto.ToolCallPayload{CallID: "6", Tool: proto.ToolSearchGrep, Args: grArgs}, nil)
	if err != nil {
		t.Fatalf("search.grep failed: %v", err)
	}
	var grRes proto.SearchGrepResult
	_ = json.Unmarshal(raw, &grRes)
	if len(grRes.Matches) != 1 || grRes.Matches[0].Line != 2 {
		t.Fatalf("unexpected grep matches: %+v", grRes.Matches)
	}

	// Escape rejected
	badArgs, _ := json.Marshal(proto.FSReadArgs{Path: filepath.Join(root, "..", "escape.txt")})
	if _, _, _, err := ex.Run(ctx, proto.ToolCallPayload{CallID: "7", Tool: proto.ToolFSRead, Args: badArgs}, nil); err == nil {
		t.Fatalf("expected path escape error")
	}
}

func TestShellExecStreamAndCancel(t *testing.T) {
	root := t.TempDir()
	g := guard.New([]string{root}, proto.DefaultDevicePolicy())
	ex := New(g)

	var mu sync.Mutex
	var streamed strings.Builder
	sArgs, _ := json.Marshal(proto.ShellExecArgs{Command: "echo hello-from-shell", Cwd: root})
	raw, exit, _, err := ex.Run(context.Background(), proto.ToolCallPayload{CallID: "s1", Tool: proto.ToolShellExec, Args: sArgs}, func(stream, data string) {
		mu.Lock()
		streamed.WriteString(data)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("shell.exec failed: %v", err)
	}
	if exit == nil || *exit != 0 {
		t.Fatalf("expected exit 0, got %v", exit)
	}
	var res proto.ShellExecResult
	_ = json.Unmarshal(raw, &res)
	if !strings.Contains(res.Stdout, "hello-from-shell") || !strings.Contains(streamed.String(), "hello-from-shell") {
		t.Fatalf("missing output stdout=%q streamed=%q", res.Stdout, streamed.String())
	}

	// Cancel long-running sleep
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	sleepCmd := "Start-Sleep -Seconds 30"
	if ex.Shell().Name == "sh" || ex.Shell().Name == "bash" {
		sleepCmd = "sleep 30"
	} else if ex.Shell().Name == "cmd" {
		sleepCmd = "ping -n 30 127.0.0.1 >nul"
	}
	slArgs, _ := json.Marshal(proto.ShellExecArgs{Command: sleepCmd, Cwd: root})
	start := time.Now()
	_, _, _, err = ex.Run(ctx, proto.ToolCallPayload{CallID: "s2", Tool: proto.ToolShellExec, Args: slArgs}, nil)
	if err == nil {
		t.Fatalf("expected timeout error")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("cancellation took too long: %s", time.Since(start))
	}
}

func TestFSWriteBase64Tool(t *testing.T) {
	root := t.TempDir()
	g := guard.New([]string{root}, proto.DefaultDevicePolicy())
	ex := New(g)
	ctx := context.Background()

	payload := []byte{0x00, 0x01, 0xff, 0xfe, 'h', 'i', 0x00, 0x7f}
	args, _ := json.Marshal(map[string]any{
		"path":           "sub/dir/blob.bin",
		"content_base64": base64.StdEncoding.EncodeToString(payload),
		"overwrite":      false,
	})
	raw, _, _, err := ex.Run(ctx, proto.ToolCallPayload{CallID: "b1", Tool: proto.ToolFSWriteBase64, Args: args}, nil)
	if err != nil {
		t.Fatalf("fs.write_base64 failed: %v", err)
	}
	var res proto.FSWriteResult
	_ = json.Unmarshal(raw, &res)
	if !res.Created || res.BytesWritten != len(payload) {
		t.Fatalf("unexpected write result: %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(root, "sub", "dir", "blob.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("binary content mismatch: %v %v", got, err)
	}

	// Existing file without overwrite must fail.
	_, _, _, err = ex.Run(ctx, proto.ToolCallPayload{CallID: "b2", Tool: proto.ToolFSWriteBase64, Args: args}, nil)
	if err == nil {
		t.Fatalf("expected overwrite=false error on existing file")
	}

	// Overwrite allowed when requested.
	args2, _ := json.Marshal(map[string]any{
		"path":           filepath.Join(root, "sub", "dir", "blob.bin"),
		"content_base64": base64.StdEncoding.EncodeToString([]byte("new")),
		"overwrite":      true,
	})
	_, _, _, err = ex.Run(ctx, proto.ToolCallPayload{CallID: "b3", Tool: proto.ToolFSWriteBase64, Args: args2}, nil)
	if err != nil {
		t.Fatalf("overwrite failed: %v", err)
	}

	// %USERPROFILE% expansion must produce an absolute path inside the profile, not cwd\%USERPROFILE%.
	t.Setenv("USERPROFILE", root)
	envArgs, _ := json.Marshal(map[string]any{
		"path":           `%USERPROFILE%\remote-agent-uploads\env-test.txt`,
		"content_base64": base64.StdEncoding.EncodeToString([]byte("env-ok")),
		"overwrite":      true,
	})
	eraw, _, _, err := ex.Run(ctx, proto.ToolCallPayload{CallID: "b5", Tool: proto.ToolFSWriteBase64, Args: envArgs}, nil)
	if err != nil {
		t.Fatalf("env path write failed: %v", err)
	}
	var eres proto.FSWriteResult
	_ = json.Unmarshal(eraw, &eres)
	if strings.Contains(eres.Path, "%USERPROFILE%") || !filepath.IsAbs(eres.Path) {
		t.Fatalf("expected resolved absolute path, got %q", eres.Path)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "remote-agent-uploads", "env-test.txt")); string(b) != "env-ok" {
		t.Fatalf("expected file in expanded USERPROFILE dir, got %q", b)
	}

	// Outside roots must be rejected by guard.
	outside, _ := json.Marshal(map[string]any{
		"path":           filepath.Join(t.TempDir(), "escape.bin"),
		"content_base64": base64.StdEncoding.EncodeToString([]byte("x")),
	})
	if _, _, _, err := ex.Run(ctx, proto.ToolCallPayload{CallID: "b4", Tool: proto.ToolFSWriteBase64, Args: outside}, nil); err == nil {
		t.Fatalf("expected path guard denial outside roots")
	}
}
