package bootstrap

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestTrailerRoundTripAndStrip(t *testing.T) {
	tmp := t.TempDir()
	baseContent := []byte("MZ-FAKE-PE-BINARY-CONTENT-0123456789")
	cfg := EmbeddedConfig{
		ServerURL:    "https://agent.example.com",
		Code:         "ABC234",
		DeviceName:   "Office-PC",
		AllowedRoots: []string{"*"},
	}
	trailer, err := EncodeTrailer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	installer := filepath.Join(tmp, "setup.exe")
	if err := os.WriteFile(installer, append(append([]byte{}, baseContent...), trailer...), 0o755); err != nil {
		t.Fatal(err)
	}
	got, cleanSize, err := ReadFromFile(installer)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Code != "ABC234" || got.ServerURL != "https://agent.example.com" || len(got.AllowedRoots) != 1 || got.AllowedRoots[0] != "*" {
		t.Fatalf("unexpected decoded config: %+v", got)
	}
	if cleanSize != int64(len(baseContent)) {
		t.Fatalf("cleanSize=%d, want %d", cleanSize, len(baseContent))
	}

	cleaned := filepath.Join(tmp, "agentd.exe")
	if err := CopyCleanExecutable(installer, cleaned, cleanSize); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(cleaned)
	if !bytes.Equal(raw, baseContent) {
		t.Fatalf("stripped binary mismatch: got %q", raw)
	}
	none, _, err := ReadFromFile(cleaned)
	if err != nil || none != nil {
		t.Fatalf("expected no trailer in cleaned exe, got %+v err=%v", none, err)
	}
}
