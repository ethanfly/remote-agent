package localagents

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStandaloneCodex(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, ".codex", "packages", "standalone")
	for _, dir := range []string{filepath.Join(base, "releases", "0.180.0-x86_64-pc-windows-msvc"), filepath.Join(home, "project")} {
		bin := filepath.Join(dir, "bin", "codex.exe")
		if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin, []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(base, "current")
		if err := os.Symlink(dir, link); err != nil {
			t.Skip(err)
		}
		want := bin
		if filepath.Base(dir) == "project" {
			want = ""
		}
		if got := standaloneCodex(home); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProbeLayouts(t *testing.T) {
	for _, platform := range []string{"windows", "linux"} {
		t.Run(platform, func(t *testing.T) {
			home := filepath.Clean(t.TempDir())
			put := func(rel string) {
				p := filepath.Join(home, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("fixture"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			put("project/pi.exe")
			put("project/pi")
			for _, dir := range trustedPath(home, filepath.Join(home, "project")) {
				if strings.HasSuffix(dir, "project") {
					t.Fatal(dir)
				}
			}
			if platform == "windows" {
				put("AppData/Local/Programs/Valimart Harness/Valimart Harness.exe")
			}
			check := func(ctx context.Context, path string) string {
				if !strings.HasPrefix(path, home) || strings.Contains(path, "Harness.exe") {
					t.Fatal(path)
				}
				return "1.2.3"
			}
			cards, err := scan(context.Background(), platform, home, nil, check)
			if err != nil || !ValidInventory(cards) || cards[0].CLI || cards[5].CLI || platform == "windows" && !cards[5].Desktop {
				t.Fatal(cards, err)
			}
			if platform == "windows" {
				put("AppData/Roaming/npm/node_modules/@mariozechner/pi-coding-agent/dist/cli.js")
				cards, _ = scan(context.Background(), platform, home, nil, check)
				if !cards[0].CLI {
					t.Fatal(cards)
				}
			}
			for _, d := range Catalog() {
				name := d.CLI
				if d.ID == Valimart {
					name = "valimart"
				}
				if platform == "windows" {
					if d.WindowsCLI != "" {
						put("AppData/Local/" + d.WindowsCLI)
						continue
					}
					name += ".exe"
				}
				put(".local/bin/" + name)
			}
			cards, err = scan(context.Background(), platform, home, nil, check)
			if err != nil || !ValidInventory(cards) {
				t.Fatal(cards, err)
			}
			for _, c := range cards {
				if !c.CLI || c.Version != "1.2.3" || c.Read || c.Write {
					t.Fatal(c)
				}
			}
			if platform == "windows" {
				put("AppData/Local/Programs/Valimart Harness 5/valimart.exe")
				cards, _ = scan(context.Background(), platform, home, nil, func(ctx context.Context, p string) string {
					if filepath.Base(p) == "valimart.exe" {
						return "5.0.0"
					}
					return ""
				})
				if cards[5].Version != "5.0.0" {
					t.Fatal(cards)
				}
			}
			cards[0].Version = "1.2.3 private"
			if ValidInventory(cards) {
				t.Fatal("unsafe response")
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := scan(ctx, platform, home, nil, check); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}
