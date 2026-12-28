package localagents

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSignedInstall(t *testing.T) {
	key := ed25519.NewKeyFromSeed(make([]byte, 32))
	t.Setenv("REMOTE_AGENT_INSTALL_PUBLIC_KEY", hex.EncodeToString(key.Public().(ed25519.PublicKey)))
	for _, d := range Catalog() {
		t.Run(string(d.ID), func(t *testing.T) {
			home := t.TempDir()
			base := packageDir(home, d.ID)
			if err := os.MkdirAll(base, 0700); err != nil {
				t.Fatal(err)
			}
			write := func(name string, data []byte) {
				if err := os.WriteFile(filepath.Join(base, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			payload := make([]byte, 128)
			copy(payload, "MZ")
			payload[60] = 64
			copy(payload[64:], "PE")
			payload[68] = 0x64
			payload[69] = 0x86
			if runtime.GOARCH == "arm64" {
				payload[69] = 0xaa
			}
			if runtime.GOOS == "linux" {
				copy(payload, "\x7fELF")
				payload[4] = 2
				payload[5] = 1
				payload[18] = 62
				if runtime.GOARCH == "arm64" {
					payload[18] = 183
				}
			}
			r := release{d.ID, runtime.GOOS + "/" + runtime.GOARCH, "1.2.3", fmt.Sprintf("%x", sha256.Sum256(payload))}
			sign := func() {
				data, _ := json.Marshal(r)
				write("release.json", data)
				write("release.sig", ed25519.Sign(key, data))
			}
			sign()
			q := InstallRequest{Provider: d.ID}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			allowed := true
			emit := func(string) {}
			versionResult := "0.0.1"
			run := func(apply bool, want string) {
				t.Helper()
				result := install(ctx, home, q, apply, func() bool { return allowed }, emit, func(context.Context, string) string { return versionResult })
				if result.Status != want {
					t.Fatalf("%+v want %s", result, want)
				}
			}
			name := binaryName(d.ID)
			write(name, append(payload, 1))
			run(false, "integrity")
			write(name, payload)
			write("release.sig", nil)
			run(false, "unconfigured")
			sign()
			run(false, "ready")
			q.Version = r.Version
			q.SHA256 = r.SHA256
			allowed = false
			run(true, "denied")
			allowed = true
			emit = func(stage string) {
				if stage == "stage" {
					run(true, "busy")
				}
			}
			run(true, "dependency")
			if path, _ := managedCLI(ctx, home, d.ID); path != "" {
				t.Fatal(path)
			}
			versionResult = r.Version
			run(true, "installed")
			run(true, "installed")
			old, v := managedCLI(ctx, home, d.ID)
			if v != r.Version {
				t.Fatal(v)
			}
			r.Version = "1.3.0"
			sign()
			run(true, "changed")
			q.Version = r.Version
			versionResult = r.Version
			emit = func(stage string) {
				if stage == "recheck" {
					cancel()
				}
			}
			run(true, "denied")
			ctx = context.Background()
			emit = func(string) {}
			run(true, "installed")
			if path, v := managedCLI(ctx, home, d.ID); path == old || v != r.Version || !trustedFile(old, true) {
				t.Fatal(path, v)
			}
		})
	}
}
