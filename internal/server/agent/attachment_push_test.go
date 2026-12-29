package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethanfly/remote-agent/internal/agent/executor"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func TestAttachmentSafeFileName(t *testing.T) {
	cases := []string{".env", "CON", "NUL.txt", "../../etc/passwd", `..\..\secret.key`, "报表 数据(1).xlsx", "", strings.Repeat("长", 200) + ".zip"}
	for _, name := range cases {
		got := attachmentSafeFileName(name, "att_abcdef1234567890")
		if got == "" || strings.HasPrefix(got, ".") || strings.ContainsAny(got, `/\ `) || strings.Contains(got, "..") {
			t.Fatalf("unsafe file name %q from %q", got, name)
		}
		if !strings.HasPrefix(got, "att_abcdef12-") {
			t.Fatalf("expected id prefix for %q, got %q", name, got)
		}
	}
	if got := attachmentSafeFileName("报表.xlsx", "att_1"); !strings.HasSuffix(got, ".xlsx") || !strings.Contains(got, "报表") {
		t.Fatalf("extension/chinese not preserved: %q", got)
	}
}

func TestWriteAttachmentViaFSRealExecutor(t *testing.T) {
	root := t.TempDir()
	g := guard.New([]string{root}, proto.DefaultDevicePolicy())
	ex := executor.New(g)
	ctx := context.Background()

	var calls []string
	denyChunk := -1
	call := func(tool string, args []byte) (*store.ToolCallRecord, error) {
		calls = append(calls, tool)
		if tool == proto.ToolFSWriteBase64 {
			var a proto.FSWriteBase64Args
			_ = json.Unmarshal(args, &a)
			if denyChunk >= 0 && a.Append && strings.HasSuffix(a.Path, ".part") {
				denyChunk--
				if denyChunk < 0 {
					return &store.ToolCallRecord{Status: proto.CallStatusDenied, ErrorText: "approval denied by test"}, nil
				}
			}
		}
		raw, _, _, err := ex.Run(ctx, proto.ToolCallPayload{CallID: "c1", Tool: tool, Args: args, RequesterID: "u"}, nil)
		if err != nil {
			return &store.ToolCallRecord{Status: proto.CallStatusFailed, ErrorText: err.Error()}, err
		}
		return &store.ToolCallRecord{Status: proto.CallStatusSucceeded, OutputText: string(raw), RawOutput: raw}, nil
	}

	// 1. Small file: single atomic write, no rename, lands under DefaultRoot (shell default cwd).
	small := []byte("hello 附件\nline2\n")
	calls = nil
	p1, err := writeAttachmentViaFS(ctx, call, attachmentUploadDirName+"/att_1-hello.txt", "att_1-hello.txt", small)
	if err != nil {
		t.Fatal(err)
	}
	wantDir := filepath.Join(root, attachmentUploadDirName)
	if filepath.Dir(p1) != wantDir || filepath.Base(p1) != "att_1-hello.txt" {
		t.Fatalf("unexpected saved path %q (want dir %q)", p1, wantDir)
	}
	if got, _ := os.ReadFile(p1); !bytes.Equal(got, small) {
		t.Fatalf("content mismatch: %q", got)
	}
	if len(calls) != 1 || calls[0] != proto.ToolFSWriteBase64 {
		t.Fatalf("small file should use one write call, got %v", calls)
	}

	// 2. Large binary (~4.5MB > 2 chunks): .part chunks + rename, no leftover .part.
	large := make([]byte, 2*attachmentChunkRawBytes+12345)
	for i := range large {
		large[i] = byte((i*131 + 17) % 256)
	}
	calls = nil
	p2, err := writeAttachmentViaFS(ctx, call, attachmentUploadDirName+"/att_2-pkg.bin", "att_2-pkg.bin", large)
	if err != nil {
		t.Fatalf("large push: %v", err)
	}
	if filepath.Dir(p2) != wantDir || filepath.Base(p2) != "att_2-pkg.bin" {
		t.Fatalf("unexpected large saved path %q", p2)
	}
	got, err := os.ReadFile(p2)
	if err != nil || !bytes.Equal(got, large) {
		t.Fatalf("large bytes mismatch (len=%d err=%v)", len(got), err)
	}
	if _, err := os.Stat(p2 + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial .part file must not remain: %v", err)
	}
	wantWrites := (len(large) + attachmentChunkRawBytes - 1) / attachmentChunkRawBytes
	if len(calls) != wantWrites+1 || calls[len(calls)-1] != proto.ToolFSRename {
		t.Fatalf("expected %d writes + rename, got %v", wantWrites, calls)
	}

	// 3. Mid-upload failure: returns error and removes partial .part, final path absent.
	calls = nil
	denyChunk = 1 // first Append chunk is denied
	_, err = writeAttachmentViaFS(ctx, call, attachmentUploadDirName+"/att_3-fail.bin", "att_3-fail.bin", large)
	if err == nil || !strings.Contains(err.Error(), "拒绝") {
		t.Fatalf("expected denial error, got %v", err)
	}
	if _, stErr := os.Stat(filepath.Join(wantDir, "att_3-fail.bin")); !errors.Is(stErr, os.ErrNotExist) {
		t.Fatalf("failed upload must not leave final file: %v", stErr)
	}
	entries, _ := os.ReadDir(wantDir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			t.Fatalf("failed upload left partial file %s", e.Name())
		}
	}
}

func TestPushAttachmentToSandbox(t *testing.T) {
	m := &freeHandManager{rootDir: t.TempDir()}
	raw := []byte{0x00, 0x01, 0xff, 0x7f, 0x00}
	att := &store.Attachment{ID: "att_sandbox123", Name: "样本 数据.bin", Kind: "file", Size: int64(len(raw))}

	cpath, err := pushAttachmentToSandbox(m, "sess_ok123", raw, att)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cpath, "/fhdata/workspace/sess_ok123/remote-agent-uploads/") || strings.Contains(cpath, "\\") {
		t.Fatalf("unexpected container path %q", cpath)
	}
	safe := attachmentSafeFileName(att.Name, att.ID)
	hostFile := filepath.Join(m.workspaceDir("sess_ok123"), attachmentUploadDirName, safe)
	if got, err := os.ReadFile(hostFile); err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("sandbox host file mismatch: %v", err)
	}
	if !strings.HasSuffix(cpath, safe) {
		t.Fatalf("container path and host name mismatch: %q vs %q", cpath, safe)
	}

	// Overwrite atomically with new content and leave no temp files.
	raw2 := []byte("updated")
	if _, err := pushAttachmentToSandbox(m, "sess_ok123", raw2, att); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(hostFile); !bytes.Equal(got, raw2) {
		t.Fatalf("overwrite mismatch: %q", got)
	}
	entries, _ := os.ReadDir(filepath.Join(m.workspaceDir("sess_ok123"), attachmentUploadDirName))
	if len(entries) != 1 {
		t.Fatalf("expected only final file, got %v", entries)
	}

	// Zero-byte file must also be created.
	emptyAtt := &store.Attachment{ID: "att_empty", Name: "empty.txt"}
	if _, err := pushAttachmentToSandbox(m, "sess_ok123", nil, emptyAtt); err != nil {
		t.Fatal(err)
	}

	// Traversal session ID rejected.
	if _, err := pushAttachmentToSandbox(m, "../escape", raw, att); err == nil {
		t.Fatal("unsafe session id accepted")
	}
}

func TestBuildFreeHandAttachmentDeliverySandboxAndOffline(t *testing.T) {
	m := &freeHandManager{rootDir: t.TempDir()}
	tmp := t.TempDir()
	p := filepath.Join(tmp, "pkg.zip")
	content := bytes.Repeat([]byte("PK\x03\x04binary"), 500)
	_ = os.WriteFile(p, content, 0o644)
	atts := []store.Attachment{{ID: "att_zip1", Name: "pkg.zip", Kind: "file", MIME: "application/zip", Size: int64(len(content)), StoragePath: p}}

	note, imgs := (&Coordinator{}).buildFreeHandAttachmentDelivery(context.Background(), m, nil, nil, &store.ChatSession{ID: "sess_fh1"}, TargetSandbox, atts, 12)
	if len(imgs) != 0 {
		t.Fatal("zip should not produce vision images")
	}
	wantContainer := "/fhdata/workspace/sess_fh1/remote-agent-uploads/" + attachmentSafeFileName("pkg.zip", "att_zip1")
	if !strings.Contains(note, wantContainer) || strings.Contains(note, "未能写入：远程设备") {
		t.Fatalf("sandbox delivery note missing path or wrong env:\n%s", note)
	}

	// Device target offline -> explicit failure reason, never pretends file exists.
	dev := &store.Device{ID: "dev_off", Name: "PC", OS: "windows"}
	note2, _ := (&Coordinator{}).buildFreeHandAttachmentDelivery(context.Background(), m, nil, dev, &store.ChatSession{ID: "sess_fh2"}, TargetDevice, atts, 12)
	if !strings.Contains(note2, "未能写入") || !strings.Contains(note2, "远程设备") {
		t.Fatalf("offline device delivery must report failure clearly:\n%s", note2)
	}
}
