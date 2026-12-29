package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckAgentSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cmd", "agentd", "main.go")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"1.13.0", "1.17.0", ""} {
		if err := os.WriteFile(path, []byte("package main\n// var Version = \"1.17.0\"\nvar Version = \""+v+"\""), 0600); err != nil {
			t.Fatal(err)
		}
		if (checkAgentSource(dir, "1.17.0") == nil) != (v == "1.17.0") {
			t.Fatal(v)
		}
	}
}

func TestSuggestClientVersion(t *testing.T) {
	cases := []struct{ server, latest, want string }{
		{"1.9.0", "1.4.0", "1.9.0"},
		{"1.9.0", "", "1.9.0"},
		{"1.9.0", "1.9.0", "1.9.1"},
		{"1.9.0", "1.10.2", "1.10.3"},
	}
	for _, tc := range cases {
		if got := suggestClientVersion(tc.server, tc.latest); got != tc.want {
			t.Fatalf("suggestClientVersion(%q,%q)=%q want %q", tc.server, tc.latest, got, tc.want)
		}
	}
}

func TestParseNumericVersion(t *testing.T) {
	if compareVersions("1.10.0", "1.9.9") <= 0 {
		t.Fatal("1.10.0 should be greater than 1.9.9")
	}
	if compareVersions("1.9.0-rc1", "1.9.0") != 0 {
		t.Fatal("pre-release suffix should compare equal on numeric core")
	}
	if bumpPatchVersion("1.9.9") != "1.9.10" {
		t.Fatal("bumpPatchVersion failed")
	}
}

func TestParseRemoteAgentConfigAndSameBaseURL(t *testing.T) {
	cfg := parseRemoteAgentConfig("warning: something\n{\n  \"server_url\": \"https://agent.example.com/\",\n  \"device_id\": \"dev_abc\"\n}\n")
	if cfg.DeviceID != "dev_abc" {
		t.Fatalf("device_id=%q", cfg.DeviceID)
	}
	if !sameBaseURL(cfg.ServerURL, "https://agent.example.com") {
		t.Fatal("expected normalized base URLs to match")
	}
	if sameBaseURL("https://other.example", "https://agent.example.com") {
		t.Fatal("different base URLs must not match")
	}
	if got := parseRemoteAgentConfig(""); got.DeviceID != "" || got.ServerURL != "" {
		t.Fatalf("empty input parsed unexpectedly: %+v", got)
	}
}

func TestShellQuoteAndPairCommand(t *testing.T) {
	if got := shellQuote("a'b c"); got != `'a'\''b c'` {
		t.Fatalf("shellQuote=%q", got)
	}
	cmd := buildPairCommand("/home/a b/bin/agentd", "https://example.test", "ABC123", "my 'linux'", []string{"/home/user"})
	for _, want := range []string{`'/home/a b/bin/agentd'`, `'my '\''linux'\'''`, `'--server'`} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("pair command %q missing %q", cmd, want)
		}
	}
}
