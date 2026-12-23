package executor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

func runTool(t *testing.T, ex *Executor, tool string, args any) (json.RawMessage, error) {
	t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	out, _, _, err := ex.Run(context.Background(), proto.ToolCallPayload{CallID: "test_call", Tool: tool, Args: b}, nil)
	return out, err
}

func TestFileManagerOpsAndChunking(t *testing.T) {
	dir := t.TempDir()
	g := guard.New([]string{dir}, proto.DefaultDevicePolicy())
	ex := New(g)

	sub := filepath.Join(dir, "fm-sub")
	mkOut, err := runTool(t, ex, proto.ToolFSMkdir, proto.FSMkdirArgs{Path: sub})
	if err != nil {
		t.Fatalf("fs.mkdir: %v", err)
	}
	var mkRes proto.FSMkdirResult
	_ = json.Unmarshal(mkOut, &mkRes)
	if !mkRes.Created {
		t.Fatal("expected mkdir created=true")
	}

	chunk1 := bytes.Repeat([]byte("A"), 1000)
	chunk2 := bytes.Repeat([]byte("B"), 1500)
	fpath := filepath.Join(sub, "blob.bin")
	_, err = runTool(t, ex, proto.ToolFSWriteBase64, proto.FSWriteBase64Args{
		Path: fpath, ContentBase64: base64.StdEncoding.EncodeToString(chunk1), Overwrite: true, Append: false,
	})
	if err != nil {
		t.Fatalf("write chunk1: %v", err)
	}
	_, err = runTool(t, ex, proto.ToolFSWriteBase64, proto.FSWriteBase64Args{
		Path: fpath, ContentBase64: base64.StdEncoding.EncodeToString(chunk2), Append: true,
	})
	if err != nil {
		t.Fatalf("append chunk2: %v", err)
	}

	r1Raw, err := runTool(t, ex, proto.ToolFSReadBase64, proto.FSReadBase64Args{Path: fpath, Offset: 0, Length: 1200})
	if err != nil {
		t.Fatalf("read chunk1: %v", err)
	}
	var r1 proto.FSReadBase64Result
	_ = json.Unmarshal(r1Raw, &r1)
	if r1.Bytes != 1200 || r1.EOF || r1.Size != 2500 {
		t.Fatalf("unexpected chunk1 meta: %+v", r1)
	}
	r2Raw, _ := runTool(t, ex, proto.ToolFSReadBase64, proto.FSReadBase64Args{Path: fpath, Offset: 1200, Length: 2000})
	var r2 proto.FSReadBase64Result
	_ = json.Unmarshal(r2Raw, &r2)
	b1, _ := base64.StdEncoding.DecodeString(r1.DataBase64)
	b2, _ := base64.StdEncoding.DecodeString(r2.DataBase64)
	full := append(b1, b2...)
	want := append(append([]byte(nil), chunk1...), chunk2...)
	if !bytes.Equal(full, want) || !r2.EOF {
		t.Fatalf("reassembled bytes mismatch: got %d want %d eof=%v", len(full), len(want), r2.EOF)
	}

	_ = os.WriteFile(filepath.Join(sub, "top.txt"), []byte("x"), 0o644)
	_ = os.MkdirAll(filepath.Join(sub, "nested", "deep"), 0o755)
	_ = os.WriteFile(filepath.Join(sub, "nested", "deep", "hidden.txt"), []byte("x"), 0o644)
	lRaw, err := runTool(t, ex, proto.ToolFSList, proto.FSListArgs{Path: sub, MaxDepth: 1, All: true})
	if err != nil {
		t.Fatalf("fs.list depth=1: %v", err)
	}
	var lr proto.FSListResult
	_ = json.Unmarshal(lRaw, &lr)
	if lr.Parent != filepath.Dir(sub) {
		t.Fatalf("expected parent %q got %q", filepath.Dir(sub), lr.Parent)
	}
	for _, e := range lr.Entries {
		if e.Name == "hidden.txt" {
			t.Fatal("max_depth=1 must not include nested deep files")
		}
	}

	_, err = runTool(t, ex, proto.ToolFSRename, proto.FSRenameArgs{Path: fpath, NewPath: "renamed.bin"})
	if err != nil {
		t.Fatalf("rename: %v", err)
	}
	_, err = runTool(t, ex, proto.ToolFSRename, proto.FSRenameArgs{Path: filepath.Join(sub, "renamed.bin"), NewPath: "top.txt"})
	if err == nil {
		t.Fatal("expected rename to existing target rejected")
	}

	_, err = runTool(t, ex, proto.ToolFSRemove, proto.FSRemoveArgs{Path: dir})
	if err == nil {
		t.Fatal("expected deleting allowed root rejected")
	}

	_, err = runTool(t, ex, proto.ToolFSRemove, proto.FSRemoveArgs{Path: filepath.Join(sub, "nested"), Recursive: false})
	if err == nil {
		t.Fatal("expected non-recursive remove of non-empty dir to fail")
	}
	_, err = runTool(t, ex, proto.ToolFSRemove, proto.FSRemoveArgs{Path: filepath.Join(sub, "nested"), Recursive: true})
	if err != nil {
		t.Fatalf("recursive remove failed: %v", err)
	}
}

func TestExecutorPolicyBlocksScreenAndInput(t *testing.T) {
	g := guard.New([]string{"*"}, proto.DefaultDevicePolicy())
	ex := New(g)

	p := g.Policy()
	p.BlockScreenCapture = true
	g.SetPolicy(p)
	if _, err := runTool(t, ex, proto.ToolScreenCapture, proto.ScreenCaptureArgs{}); err == nil {
		t.Fatal("expected screen.capture denied when block_screen_capture=true")
	}

	p.BlockScreenCapture = false
	p.AllowRemoteInput = false
	g.SetPolicy(p)
	if _, err := runTool(t, ex, proto.ToolInputControl, proto.InputControlArgs{Action: "move", X: 10, Y: 10}); err == nil {
		t.Fatal("expected input.control denied when allow_remote_input=false")
	}
}
