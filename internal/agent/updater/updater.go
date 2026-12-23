// Package updater verifies SHA-256 and Ed25519 signatures and performs safe
// in-place binary replacement on Windows (rename running exe -> unique .old.<pid>,
// move new into place), plus an external watchdog that rolls back automatically
// when the updated daemon crashes or cannot reach the server.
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
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/proto"
)

// CleanupOld removes leftover .old* / legacy backup binaries from previous
// self-updates. Files still locked by an exiting predecessor are skipped and
// retried later via ScheduleCleanup.
func CleanupOld() {
	sweepOldFiles(0)
}

// ScheduleOldCleanup retries removing leftover .old.* backups after a delay so
// once the previous process exits, its image file lock is released and cleaned up.
func ScheduleOldCleanup() {
	go func() {
		for _, delay := range []time.Duration{20 * time.Second, 60 * time.Second, 5 * time.Minute} {
			select {
			case <-time.After(delay):
			}
			sweepOldFiles(5 * time.Minute)
		}
	}()
}

func sweepOldFiles(minAge time.Duration) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	_ = os.Remove(exe + ".old")
	patterns := []string{exe + ".old.*"}
	if minAge > 0 {
		patterns = append(patterns, exe+".failed.*")
	}
	now := time.Now()
	for _, pat := range patterns {
		matches, _ := filepath.Glob(pat)
		for _, m := range matches {
			if minAge > 0 {
				if st, err := os.Stat(m); err != nil || now.Sub(st.ModTime()) < minAge {
					continue
				}
			}
			_ = os.Remove(m)
		}
	}
}

// FetchManifest asks the control plane for the signed release for this platform.
// When targetVersion is supplied (non-empty), it requests that specific release
// version (allowing rollbacks to an archived release); if the server does not
// know that version, it falls back to the latest published release.
// Returns (nil, nil) when nothing is published or version already matches.
func FetchManifest(ctx context.Context, serverURL, currentVersion string, targetVersion ...string) (*proto.UpdateManifest, error) {
	base := config.NormalizeHTTPURL(serverURL)
	target := ""
	if len(targetVersion) > 0 {
		target = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(targetVersion[0])), "v")
	}

	buildURL := func(withVersion bool) string {
		u := fmt.Sprintf("%s/api/v1/agent/latest?os=%s&arch=%s", base, runtime.GOOS, runtime.GOARCH)
		if withVersion && target != "" {
			u += "&version=" + url.QueryEscape(target)
		}
		return u
	}

	fetchOnce := func(u string) (*proto.UpdateManifest, int, error) {
		client := &http.Client{Timeout: 30 * time.Second}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, 0, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			return nil, resp.StatusCode, nil
		}
		var m proto.UpdateManifest
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
			return nil, resp.StatusCode, err
		}
		return &m, resp.StatusCode, nil
	}

	m, code, err := fetchOnce(buildURL(true))
	if err != nil {
		return nil, err
	}
	if code == http.StatusNotFound && target != "" {
		// Older server without version archive support: fall back to latest.
		m, code, err = fetchOnce(buildURL(false))
		if err != nil {
			return nil, err
		}
	}
	if code == http.StatusNotFound {
		return nil, nil
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("update check returned %d", code)
	}
	if m == nil || m.Version == "" || m.Version == currentVersion {
		return nil, nil
	}
	return m, nil
}

// ApplyOptions customizes Apply behavior for supervised in-place updates.
type ApplyOptions struct {
	FromVersion string
	OnProgress  func(phase, message string, pct int)
	PendingFile string // when set, writes rollback state and launches the external watchdog
}

// Apply downloads, verifies (SHA-256 + Ed25519), swaps the running binary, and
// optionally relaunches the new executable with restartArgs.
func Apply(ctx context.Context, serverURL string, m *proto.UpdateManifest, pubKeyHex string, restartArgs []string) error {
	return ApplyWithOptions(ctx, serverURL, m, pubKeyHex, restartArgs, ApplyOptions{})
}

// ApplyWithOptions is Apply with progress reporting, rollback state recording,
// immediate rollback on relaunch failure, and external watchdog supervision.
func ApplyWithOptions(ctx context.Context, serverURL string, m *proto.UpdateManifest, pubKeyHex string, restartArgs []string, opts ApplyOptions) error {
	report := func(phase, msg string, pct int) {
		if opts.OnProgress != nil {
			opts.OnProgress(phase, msg, pct)
		}
	}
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
	report(proto.UpdatePhaseDownloading, "正在下载执行端 v"+m.Version, 2)
	dlReq, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return err
	}
	dlResp, err := (&http.Client{Timeout: 3 * time.Minute}).Do(dlReq)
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
	var reader io.Reader = dlResp.Body
	if m.Size > 0 {
		reader = &progressReader{r: dlResp.Body, total: m.Size, report: func(pct int) {
			report(proto.UpdatePhaseDownloading, "正在下载执行端 v"+m.Version, pct)
		}}
	} else {
		report(proto.UpdatePhaseDownloading, "正在下载执行端 v"+m.Version, 40)
	}
	if _, err := io.Copy(io.MultiWriter(tmpFile, h), reader); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	report(proto.UpdatePhaseVerifying, "正在校验 SHA-256 与 Ed25519 签名", 82)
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

	report(proto.UpdatePhaseApplying, "正在替换执行端二进制文件", 90)
	// Unique backup name per process: never overwrites a locked ".old" image left
	// behind by an earlier still-running process.
	oldPath := fmt.Sprintf("%s.old.%d", exePath, os.Getpid())
	pending := PendingUpdate{
		FromVersion: opts.FromVersion,
		ToVersion:   m.Version,
		TargetSHA:   m.SHA256,
		OldBinary:   oldPath,
		ExePath:     exePath,
		RestartArgs: append([]string(nil), restartArgs...),
		StartedAt:   time.Now().UnixMilli(),
	}
	if opts.PendingFile != "" {
		if err := WritePending(opts.PendingFile, pending); err != nil {
			return fmt.Errorf("write rollback state: %w", err)
		}
	}
	if err := swapBinaryFiles(exePath, tmpPath, oldPath); err != nil {
		if opts.PendingFile != "" {
			_ = os.Remove(opts.PendingFile)
		}
		return err
	}
	cleanupTmp = false

	if len(restartArgs) > 0 {
		report(proto.UpdatePhaseRestarting, "正在启动新版本进程", 96)
		cmd := exec.Command(exePath, restartArgs...)
		hideWindow(cmd)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			// Immediate rollback if the new process cannot even be spawned.
			_ = rollbackSwap(exePath, oldPath)
			if opts.PendingFile != "" {
				_ = os.Remove(opts.PendingFile)
			}
			relaunchOld(exePath, restartArgs)
			return fmt.Errorf("updated to %s but failed to relaunch (rolled back): %w", m.Version, err)
		}
		pending.NewPID = cmd.Process.Pid
		_ = cmd.Process.Release()

		if opts.PendingFile != "" {
			_ = WritePending(opts.PendingFile, pending)
			// Launch an independent, job-breakaway watchdog that survives our exit
			// and restores .old.<pid> if the new process crashes or never connects.
			if err := startWatchdog(exePath, opts.PendingFile); err != nil {
				// Non-fatal: in-process connection watchdog still runs in new daemon.
				report(proto.UpdatePhaseRestarting, "外部看门狗启动失败（将使用进程内看门狗兜底）: "+err.Error(), 97)
			}
		}
	}
	report(proto.UpdatePhaseRestarting, "已切换到 v"+m.Version+"，等待新版本上线确认", 100)
	return nil
}

type progressReader struct {
	r      io.Reader
	total  int64
	read   int64
	lastP  int
	report func(int)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += int64(n)
	if p.total > 0 && p.report != nil {
		// Map download progress into 5..75%.
		pct := 5 + int(p.read*70/p.total)
		if pct > 75 {
			pct = 75
		}
		if pct >= p.lastP+10 {
			p.lastP = pct
			p.report(pct)
		}
	}
	return n, err
}

// swapBinaryFiles renames the running binary to a unique .old.<pid> path and moves
// the verified new binary into place. If moving the new binary fails, it restores
// the old binary immediately.
func swapBinaryFiles(exePath, newTmpPath, oldPath string) error {
	// Windows forbids overwriting a running executable, but allows renaming it.
	if err := os.Rename(exePath, oldPath); err != nil {
		return fmt.Errorf("backup running binary: %w", err)
	}
	if err := os.Rename(newTmpPath, exePath); err != nil {
		_ = os.Rename(oldPath, exePath)
		return fmt.Errorf("activate new binary: %w", err)
	}
	return nil
}

func rollbackSwap(exePath, oldPath string) error {
	failedPath := fmt.Sprintf("%s.failed.%d", exePath, time.Now().UnixMilli())
	_ = os.Rename(exePath, failedPath)
	if err := os.Rename(oldPath, exePath); err != nil {
		// Try to put the previous binary back so the device is not left empty.
		_ = os.Rename(failedPath, exePath)
		return err
	}
	return nil
}

func relaunchOld(exePath string, restartArgs []string) {
	if len(restartArgs) == 0 {
		restartArgs = []string{"run"}
	}
	cmd := exec.Command(exePath, restartArgs...)
	_ = detachProcessStart(cmd)
	if cmd.Process != nil {
		_ = cmd.Process.Release()
	}
}

func startWatchdog(exePath, statePath string) error {
	wcmd := exec.Command(exePath, "watchdog", "--state", statePath)
	logPath := statePath + ".watchdog.log"
	if lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		wcmd.Stdout = lf
		wcmd.Stderr = lf
		defer lf.Close()
	}
	if err := detachProcessStart(wcmd); err != nil {
		return err
	}
	if wcmd.Process != nil {
		_ = wcmd.Process.Release()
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
