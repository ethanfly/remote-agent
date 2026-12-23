package updater

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethanfly/remote-agent/proto"
)

func TestSwapAndRollbackBinary(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "agentd-test.exe")
	tmpNew := filepath.Join(dir, ".new-tmp")
	oldPath := filepath.Join(dir, "agentd-test.exe.old.4242")

	if err := os.WriteFile(exe, []byte("OLD-V1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmpNew, []byte("NEW-V2"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := swapBinaryFiles(exe, tmpNew, oldPath); err != nil {
		t.Fatalf("swapBinaryFiles: %v", err)
	}
	b, _ := os.ReadFile(exe)
	if string(b) != "NEW-V2" {
		t.Fatalf("expected new binary active, got %q", b)
	}
	bOld, _ := os.ReadFile(oldPath)
	if string(bOld) != "OLD-V1" {
		t.Fatalf("expected backup binary preserved, got %q", bOld)
	}

	// Simulate pending state + rollback.
	statePath := filepath.Join(dir, "update-pending.json")
	p := PendingUpdate{
		FromVersion: "1.3.2", ToVersion: "1.4.0",
		OldBinary: oldPath, ExePath: exe, RestartArgs: []string{"run"}, StartedAt: 12345,
	}
	if err := WritePending(statePath, p); err != nil {
		t.Fatal(err)
	}
	got, err := ReadPending(statePath)
	if err != nil || got.ToVersion != "1.4.0" || got.OldBinary != oldPath {
		t.Fatalf("ReadPending mismatch: %+v err=%v", got, err)
	}
	if err := rollbackPending(statePath, "unit test rollback", false, nil); err != nil {
		t.Fatalf("rollbackPending: %v", err)
	}
	bAfter, _ := os.ReadFile(exe)
	if string(bAfter) != "OLD-V1" {
		t.Fatalf("expected OLD-V1 restored after rollback, got %q", bAfter)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Fatalf("pending state file should be removed after rollback")
	}
	notice, err := ConsumeRollbackNotice(statePath)
	if err != nil || notice == nil || notice.ToVersion != "1.4.0" || notice.Reason != "unit test rollback" {
		t.Fatalf("expected rollback notice, got %+v err=%v", notice, err)
	}
	// Second consume returns nil (already consumed).
	notice2, _ := ConsumeRollbackNotice(statePath)
	if notice2 != nil {
		t.Fatalf("expected notice consumed once")
	}
	// Failed new binary is moved aside to .failed.<ts> for forensics.
	matches, _ := filepath.Glob(exe + ".failed.*")
	if len(matches) != 1 {
		t.Fatalf("expected failed binary preserved as .failed.<ts>, found %v", matches)
	}
	fb, _ := os.ReadFile(matches[0])
	if string(fb) != "NEW-V2" {
		t.Fatalf("expected .failed file to hold the rejected new binary, got %q", fb)
	}
}

func TestRollbackFailsWhenBackupMissingKeepsState(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "agentd.exe")
	if err := os.WriteFile(exe, []byte("BROKEN-NEW"), 0o755); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "update-pending.json")
	_ = WritePending(statePath, PendingUpdate{
		FromVersion: "1.3.2", ToVersion: "1.4.0",
		OldBinary: filepath.Join(dir, "does-not-exist.old"), ExePath: exe,
	})
	err := rollbackPending(statePath, "missing backup", false, nil)
	if err == nil {
		t.Fatal("expected error when old binary missing")
	}
	// State file must still exist for manual `agentd recover` once backup restored.
	if _, serr := os.Stat(statePath); serr != nil {
		t.Fatalf("state file must be preserved when rollback fails: %v", serr)
	}
}

func TestFetchManifestTargetVersionAndFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		ver := q.Get("version")
		m := proto.UpdateManifest{Version: "1.4.0", OS: "windows", Arch: "amd64", SHA256: "abc"}
		if ver != "" {
			switch ver {
			case "1.3.2":
				m.Version = "1.3.2"
			case "current":
				m.Version = "9.9.9"
			default:
				w.WriteHeader(http.StatusNotFound)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(m)
	}))
	defer srv.Close()

	ctx := context.Background()
	m, err := FetchManifest(ctx, srv.URL, "1.0.0", "1.3.2")
	if err != nil || m == nil || m.Version != "1.3.2" {
		t.Fatalf("expected explicit 1.3.2 manifest, got %+v err=%v", m, err)
	}
	// Unknown version falls back to latest (1.4.0).
	m, err = FetchManifest(ctx, srv.URL, "1.0.0", "unknown-ver")
	if err != nil || m == nil || m.Version != "1.4.0" {
		t.Fatalf("expected fallback to latest 1.4.0, got %+v err=%v", m, err)
	}
	// Already at current version returns nil.
	m, err = FetchManifest(ctx, srv.URL, "1.4.0")
	if err != nil || m != nil {
		t.Fatalf("expected nil when already current, got %+v err=%v", m, err)
	}
}

func TestSweepOldFilesCleansUniqueOldNames(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	fakeOld := exe + ".old.987654321"
	fakeOldPlain := exe + ".old"
	_ = os.WriteFile(fakeOld, []byte("x"), 0o600)
	_ = os.WriteFile(fakeOldPlain, []byte("x"), 0o600)
	defer os.Remove(fakeOld)
	defer os.Remove(fakeOldPlain)

	sweepOldFiles(0)
	if _, err := os.Stat(fakeOld); !os.IsNotExist(err) {
		t.Fatalf(".old.<pid> leftover was not removed")
	}
	if _, err := os.Stat(fakeOldPlain); !os.IsNotExist(err) {
		t.Fatalf(".old leftover was not removed")
	}
}
