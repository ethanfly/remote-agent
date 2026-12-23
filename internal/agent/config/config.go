package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	ServerURL     string   `json:"server_url"`
	DeviceID      string   `json:"device_id"`
	DeviceName    string   `json:"device_name"`
	AllowedRoots  []string `json:"allowed_roots"`
	UpdatePubKey  string   `json:"update_pubkey,omitempty"`
	LastUpdateSHA string   `json:"last_update_sha256,omitempty"` // digest of the last self-update applied; breaks mislabeled-release loops
	// DirectIP optionally pins the server host IP (TCP connect target while
	// keeping TLS SNI/verification on ServerURL's hostname). Useful to bypass
	// fake-IP DNS interception on routers; when empty the daemon automatically
	// falls back to DoH when system DNS returns a fake-IP (198.18.0.0/15).
	DirectIP string `json:"direct_ip,omitempty"`
	// DisableDirectIP turns off automatic fake-IP / DoH direct dialing.
	DisableDirectIP bool `json:"disable_direct_ip,omitempty"`
}

func DefaultPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "remote-agent", "agent.json"), nil
}

func Load(path string) (*Config, error) {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return nil, err
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, err
	}
	if cfg.ServerURL == "" {
		return nil, errors.New("server_url is missing in agent config")
	}
	return &cfg, nil
}

func Save(path string, cfg *Config) error {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// NormalizeWSURL converts an http(s):// server base URL to ws(s)://.../ws/agent.
func NormalizeWSURL(serverURL string) string {
	u := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	switch {
	case strings.HasPrefix(u, "https://"):
		u = "wss://" + strings.TrimPrefix(u, "https://")
	case strings.HasPrefix(u, "http://"):
		u = "ws://" + strings.TrimPrefix(u, "http://")
	}
	if !strings.HasSuffix(u, "/ws/agent") {
		u += "/ws/agent"
	}
	return u
}

// NormalizeHTTPURL converts a ws(s):// URL back to http(s):// server base URL.
func NormalizeHTTPURL(serverURL string) string {
	u := strings.TrimRight(strings.TrimSpace(serverURL), "/")
	u = strings.TrimSuffix(u, "/ws/agent")
	switch {
	case strings.HasPrefix(u, "wss://"):
		u = "https://" + strings.TrimPrefix(u, "wss://")
	case strings.HasPrefix(u, "ws://"):
		u = "http://" + strings.TrimPrefix(u, "ws://")
	}
	return u
}
