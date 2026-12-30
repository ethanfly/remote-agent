package localagents

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestValimartBundle(t *testing.T) {
	home := t.TempDir()
	cli := filepath.Join(home, "AppData", "Local", "Programs", "Valimart Harness", "opencode-cli.exe")
	if !valimartBundle(home, cli, "valimart v5.0.16\n", "5.0.16") ||
		valimartBundle(home, cli, "opencode v5.0.16", "5.0.16") ||
		valimartBundle(home, cli, "valimart v5.0.16", "5.0.15") ||
		valimartBundle(home, filepath.Join(home, "opencode-cli.exe"), "valimart v5.0.16", "5.0.16") {
		t.Fatal("incorrect Valimart bundle identity")
	}
}

func TestACP(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	fake := filepath.Join(bin, "fixture"+ext)
	if out, err := exec.Command("go", "build", "-o", fake, "./testdata/acp.go").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", bin)
	keys := map[string]bool{}
	for _, provider := range []Provider{OpenCode, Antigravity, Valimart} {
		t.Run(string(provider), func(t *testing.T) {
			d, _ := Lookup(provider)
			name := d.CLI
			if provider == Valimart {
				name = "valimart"
			}
			if err := os.Link(fake, filepath.Join(bin, name+ext)); err != nil {
				t.Fatal(err)
			}
			db := filepath.Join(home, d.History)
			if err := os.MkdirAll(filepath.Dir(db), 0700); err != nil {
				t.Fatal(err)
			}
			fixtureDB(t, filepath.Join(home, name+".fixture"), provider, home)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			q := Chat{Device: "pc", Root: home, Provider: provider, Prompt: "test $(literal)"}
			allowed := true
			run := func(emit func(string)) (Answer, error) {
				return RunChat(ctx, q, []string{home}, func() bool { return allowed }, emit)
			}
			noop := func(string) {}
			a, err := run(noop)
			if err != nil || a.Text != "hello" || keys[a.ID] {
				t.Fatal(a, err)
			}
			keys[a.ID] = true
			q.ID = a.ID
			if b, err := run(noop); err != nil || a != b {
				t.Fatal(b, err)
			}
			q.Device = "other"
			if _, err := run(noop); err == nil {
				t.Fatal("foreign device")
			}
			q.Device = "pc"
			allowed = false
			if _, err := run(noop); err == nil {
				t.Fatal("revoked")
			}
			allowed = true
			if provider != OpenCode {
				marker := filepath.Join(home, "wrong-vendor")
				if err := os.WriteFile(marker, nil, 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := run(noop); err == nil {
					t.Fatal("wrong vendor")
				}
				if err := os.Remove(marker); err != nil {
					t.Fatal(err)
				}
			}
			turn, stop := context.WithCancel(ctx)
			defer stop()
			q.Prompt = "wait"
			if _, err := RunChat(turn, q, []string{home}, func() bool { return allowed }, func(string) { stop() }); err == nil {
				t.Fatal("not cancelled")
			}
			q.Prompt = "test $(literal)"
			if reopened, err := run(noop); err != nil || reopened != a {
				t.Fatal("reopen", reopened, err)
			}
			if _, err := os.Stat(filepath.Join(home, name+".cancel")); err != nil {
				t.Fatal(err)
			}
			// Verify ACP tool/plan progress events and policy-gated permission handling.
			q.Prompt = "tools-and-perm"
			var deniedSteps []ProgressStep
			if _, err := RunChatWithOptions(ctx, q, []string{home}, func() bool { return allowed }, ChatOptions{
				OnStep:         func(s ProgressStep) { deniedSteps = append(deniedSteps, s) },
				AutoApproveACP: false,
			}); err == nil {
				t.Fatal("expected permission denial when AutoApproveACP is false")
			} else if code, _ := ChatErrorInfo(err); code != "permission_denied" {
				t.Fatalf("expected permission_denied code, got %q (%v)", code, err)
			}
			if len(deniedSteps) < 3 {
				t.Fatalf("expected plan + tool + cancelled permission steps, got %+v", deniedSteps)
			}
			var approvedSteps []ProgressStep
			ans, err := RunChatWithOptions(ctx, q, []string{home}, func() bool { return allowed }, ChatOptions{
				OnStep:         func(s ProgressStep) { approvedSteps = append(approvedSteps, s) },
				AutoApproveACP: true,
			})
			if err != nil || ans.Text != "approved-done" {
				t.Fatalf("expected auto-approved ACP turn to succeed, got ans=%+v err=%v", ans, err)
			}
			if len(approvedSteps) < 4 {
				t.Fatalf("expected plan + tool + allowed permission + tool_call_update steps, got %+v", approvedSteps)
			}
		})
	}
}
