package localagents

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestChat(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	fake := filepath.Join(bin, "codex"+ext)
	if out, err := exec.Command("go", "build", "-o", fake, "./testdata/fake.go").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	for _, provider := range []Provider{Claude, Pi, Codex} {
		if provider != Codex {
			if err := os.Link(fake, filepath.Join(bin, string(provider)+ext)); err != nil {
				t.Fatal(err)
			}
		}
		q := Chat{Device: "local", Root: home, Provider: provider, Prompt: "test $(literal)", Model: "demo"}
		run := func(ctx context.Context, q Chat, emit func(string)) (Answer, error) {
			return RunChat(ctx, q, []string{home}, func() bool { return true }, emit)
		}
		noop := func(string) {}
		first, err := run(ctx, q, noop)
		if err != nil || first.Text != "hello" || len(first.ID) != 64 {
			t.Fatal(provider, first, err)
		}
		q.ID = first.ID
		second, err := run(ctx, q, noop)
		if err != nil || second != first {
			t.Fatal(provider, second, err)
		}
		bad := q
		bad.Device = "other"
		if _, err = run(ctx, bad, noop); err == nil {
			t.Fatal("cross device")
		}
		bad = q
		bad.Root = filepath.Dir(home)
		if _, err = run(ctx, bad, noop); err == nil {
			t.Fatal("cross project")
		}
		bad = q
		bad.Model = "--flag"
		if _, err = run(ctx, bad, noop); err == nil {
			t.Fatal("option injection")
		}
		bad = q
		bad.ID = strings.Repeat("f", 64)
		if _, err = run(ctx, bad, noop); err == nil {
			t.Fatal("missing resume became new")
		}
		{
			turn, stop := context.WithCancel(ctx)
			q.Prompt = "wait"
			seen := false
			_, err = run(turn, q, func(piece string) {
				seen = piece == "hello"
				if _, e := run(ctx, q, noop); e == nil {
					t.Error("concurrent resume")
				}
				stop()
			})
			stop()
			if err == nil || !seen || ctx.Err() != nil {
				t.Fatal(provider, "cancel", err)
			}
			q.Prompt = "test $(literal)"
			if reopened, err := run(ctx, q, noop); err != nil || reopened != first {
				t.Fatal(provider, "reopen", reopened, err)
			}
		}
	}
}
