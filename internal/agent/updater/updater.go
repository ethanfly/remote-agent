// Package updater verifies SHA-256 and Ed25519 signatures and performs safe
// in-place binary replacement on Windows (rename running exe -> .old, move new).
package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/proto"
)

// CleanupOld removes any leftover ".old" binary from a previous self-update.
func CleanupOld() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	_ = os.Remove(exe + ".old")
}

// FetchManifest asks the control plane for the latest signed release for this
// platform. It returns (nil, nil) when nothing is published or when the
// manifest version already matches currentVersion.
func FetchManifest(ctx context.Context, serverURL, currentVersion string) (*proto.UpdateManifest, error) {
	base := config.NormalizeHTTPURL(serverURL)
	url := fmt.Sprintf("%s/api/v1/agent/latest?os=%s&arch=%s", base, runtime.GOOS, runtime.GOARCH)

	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("update check returned %d", resp.StatusCode)
	}
	var m proto.UpdateManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
		return nil, err
	}
	if m.Version == "" || m.Version == currentVersion {
		return nil, nil
	}
	return &m, nil
}

// Apply downloads, verifies (SHA-256 + Ed25519), swaps the running binary, and
// optionally relaunches the new executable with restartArgs.
func Apply(ctx context.Context, serverURL string, m *proto.UpdateManifest, pubKeyHex string, restartArgs []string) error {
	if pubKeyHex == "" {
		return errors.New("refusing unsigned self-update: no update_pubkey configured")
	}
	pubBytes, err := hex.DecodeString(strings.TrimSpace(pubKeyHex))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return errors.New("invalid Ed25519 update_pubkey")
	}

	base := config.NormalizeHTTPURL(serverURL)
	dlURL := m.DownloadURL
	if strings.HasPrefix(dlURL, "/") {
		dlURL = base + dlURL
	}
	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return err
	}
	dlResp, err := (&http.Client{Timeout: 2 * time.Minute}).Do(dlReq)
	if err != nil {
		return err
	}
	defer dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned %d", dlResp.StatusCode)
	}

	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	exePath, _ = filepath.EvalSymlinks(exePath)
	tmpFile, err := os.CreateTemp(filepath.Dir(exePath), ".agentd-update-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmpFile, h), dlResp.Body); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	sum := h.Sum(nil)
	if !strings.EqualFold(hex.EncodeToString(sum), strings.TrimSpace(m.SHA256)) {
		return errors.New("downloaded binary SHA-256 mismatch")
	}
	sig, err := hex.DecodeString(strings.TrimSpace(m.SignatureEd25519))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("invalid Ed25519 signature encoding")
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), sum, sig) {
		return errors.New("downloaded binary Ed25519 signature verification failed")
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(tmpPath, 0o755)
	}

	// Windows forbids overwriting a running executable, but allows renaming it.
	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)
	if err := os.Rename(exePath, oldPath); err != nil {
		return fmt.Errorf("backup running binary: %w", err)
	}
	if err := os.Rename(tmpPath, exePath); err != nil {
		_ = os.Rename(oldPath, exePath)
		return fmt.Errorf("activate new binary: %w", err)
	}
	cleanupTmp = false

	if len(restartArgs) > 0 {
		cmd := exec.Command(exePath, restartArgs...)
		hideWindow(cmd)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("updated to %s but failed to relaunch: %w", m.Version, err)
		}
	}
	return nil
}

// CheckAndApply is the one-shot form used by `agentd update`.
func CheckAndApply(ctx context.Context, serverURL, currentVersion, pubKeyHex string, restartArgs []string) (bool, string, error) {
	m, err := FetchManifest(ctx, serverURL, currentVersion)
	if err != nil {
		return false, "", err
	}
	if m == nil {
		return false, currentVersion, nil
	}
	if err := Apply(ctx, serverURL, m, pubKeyHex, restartArgs); err != nil {
		return false, "", err
	}
	return true, m.Version, nil
}
