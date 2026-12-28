package executor

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectGit(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Dir = root
		c.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "HOME=" + root}
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatal(args, string(out), err)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-b", "main")
	git("config", "user.name", "Fixture")
	git("config", "user.email", "fixture@example.invalid")
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	call := func(change bool, a, n, version string, bad bool) gitView {
		t.Helper()
		v, err := projectGit(ctx, root, change, "git."+a, n, "fixture", version)
		if (err != nil) != bad {
			t.Fatalf("%s %v %v", a, v, err)
		}
		return v
	}
	read := func(a, contains string) {
		t.Helper()
		if !strings.Contains(call(false, a, "", "", false).Text, contains) {
			t.Fatal(a)
		}
	}
	write("a", "one\n")
	git("add", "a")
	read("staged", "+one")
	v := call(false, "previewCommit", "", "", false)
	call(true, "commit", "", "", true)
	write("a", "two\n")
	git("add", "a")
	call(true, "commit", "", v.Version, true)
	v = call(false, "previewCommit", "", "", false)
	call(true, "commit", "", v.Version, false)
	call(true, "commit", "", v.Version, true)
	read("history", "fixture")
	call(false, "create", "topic", "", true)
	call(true, "create", "--bad", "", true)
	call(true, "create", "topic", "", false)
	read("branches", "topic")
	call(true, "switch", "topic", "", false)
	read("status", "topic")
	call(true, "addTree", "../bad", "", true)
	call(true, "addTree", "aux1", "", false)
	read("worktrees", "ra-wt-aux1")
	write("ra-wt-aux1/a", "unsaved")
	call(true, "removeTree", "aux1", "", true)
	write("ra-wt-aux1/a", "two\n")
	call(true, "removeTree", "aux1", "", false)
	git("remote", "add", "origin", "https://example.invalid/no")
	call(false, "previewPush", "", "", true)
	remote := filepath.Join(root, "fake.git")
	git("init", "--bare", remote)
	git("remote", "set-url", "origin", filepath.ToSlash(remote))
	v = call(false, "previewPush", "", "", false)
	call(true, "push", "", "", true)
	call(true, "push", "", v.Version, false)
	call(true, "push", "", v.Version, true)
	if git("--git-dir="+remote, "rev-parse", "refs/heads/topic") != git("rev-parse", "HEAD") {
		t.Fatal("push")
	}
	write("a", "api_key field")
	read("diff", "已脱敏")
	write("a", "topic edit")
	git("add", "a")
	git("commit", "-m", "topic edit")
	git("switch", "main")
	write("a", "main edit")
	git("add", "a")
	git("commit", "-m", "main edit")
	merge := exec.Command("git", "merge", "topic")
	merge.Dir = root
	merge.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	if merge.Run() == nil {
		t.Fatal("expected conflict")
	}
	read("conflicts", "topic edit")
	write(".env", "x")
	git("add", ".env")
	call(false, "staged", "", "", true)
	git("config", "core.fsmonitor", "false")
	call(false, "status", "", "", true)
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	call(false, "status", "", "", true)
}
