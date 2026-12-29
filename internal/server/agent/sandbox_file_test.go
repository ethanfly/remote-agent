package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveSandboxWorkspacePath(t *testing.T) {
	base := t.TempDir()
	sid := "sess_dl123"
	wdir := filepath.Join(base, "workspace", sid)
	if err := os.MkdirAll(wdir, 0o755); err != nil {
		t.Fatal(err)
	}
	pic := filepath.Join(wdir, "子目录", "图 1.png")
	if err := os.MkdirAll(filepath.Dir(pic), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pic, []byte("png-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(base, "secret.txt")
	_ = os.WriteFile(secret, []byte("outside"), 0o644)

	cases := []string{
		"./子目录/图 1.png",
		"子目录/图 1.png",
		"/fhdata/workspace/" + sid + "/子目录/图 1.png",
	}
	for _, p := range cases {
		got, err := resolveSandboxWorkspacePath(wdir, sid, p)
		if err != nil || got != pic {
			t.Fatalf("expected ok for %q, got %q err=%v", p, got, err)
		}
	}

	// Symlink inside workspace pointing outside must be rejected.
	link := filepath.Join(wdir, "link.txt")
	if err := os.Symlink(secret, link); err == nil {
		if _, err := resolveSandboxWorkspacePath(wdir, sid, link); err == nil {
			t.Fatal("symlink escape must be rejected")
		}
	}

	bad := []string{
		"../secret.txt",
		"/fhdata/workspace/" + sid + "/../secret.txt",
		"/tmp/outside.png",
		"/etc/passwd",
		"file:///etc/passwd",
		"",
	}
	for _, p := range bad {
		if _, err := resolveSandboxWorkspacePath(wdir, sid, p); err == nil {
			t.Fatalf("unsafe path accepted: %q", p)
		}
	}

	// file:// URL inside workspace decodes URL-escaped characters.
	got, err := resolveSandboxWorkspacePath(wdir, sid, "file:///fhdata/workspace/"+sid+"/%E5%AD%90%E7%9B%AE%E5%BD%95/%E5%9B%BE%201.png")
	if err != nil || got != pic {
		t.Fatalf("file:// workspace path failed: %q %v", got, err)
	}
}
