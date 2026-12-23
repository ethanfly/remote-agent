package updater

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// PendingUpdate is persisted next to agent.json before swapping binaries so an
// external watchdog (or next startup) can restore the previous binary if the
// updated daemon never reaches "online & registered".
type PendingUpdate struct {
	FromVersion string   `json:"from_version"`
	ToVersion   string   `json:"to_version"`
	TargetSHA   string   `json:"target_sha256,omitempty"`
	OldBinary   string   `json:"old_binary"` // renamed backup path (<exe>.old.<pid>)
	ExePath     string   `json:"exe_path"`   // canonical executable path
	RestartArgs []string `json:"restart_args"`
	StartedAt   int64    `json:"started_at"` // unix ms
	NewPID      int      `json:"new_pid,omitempty"`
}

// RollbackNotice is left behind after an automatic rollback so the restored old
// daemon can report the failure reason to the server on its next connection.
type RollbackNotice struct {
	FromVersion string `json:"from_version"`
	ToVersion   string `json:"to_version"`
	Reason      string `json:"reason"`
	At          int64  `json:"at"`
}

func WritePending(path string, p PendingUpdate) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic0600(path, b)
}

func ReadPending(path string) (*PendingUpdate, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var p PendingUpdate
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// DefaultPendingPath returns <config-dir>/update-pending.json next to agent.json.
func DefaultPendingPath(configPath string) string {
	dir := filepath.Dir(configPath)
	if configPath == "" || dir == "" || dir == "." {
		return "update-pending.json"
	}
	return filepath.Join(dir, "update-pending.json")
}

func writeFileAtomic0600(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ra-rollback-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	return os.Rename(tmpName, path)
}

func rollbackNoticePath(statePath string) string {
	return filepath.Join(filepath.Dir(statePath), "last-update-rollback.json")
}

// ConsumeRollbackNotice reads and deletes any pending rollback notice for the
// given state path so the daemon can report it once after reconnecting.
func ConsumeRollbackNotice(statePath string) (*RollbackNotice, error) {
	p := rollbackNoticePath(statePath)
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	_ = os.Remove(p)
	var n RollbackNotice
	if err := json.Unmarshal(b, &n); err != nil {
		return nil, err
	}
	return &n, nil
}

// RollbackPending restores the previous binary and relaunches it (used by the
// external watchdog subprocess and `agentd recover`).
func RollbackPending(statePath, reason string) error {
	return rollbackPending(statePath, reason, true, slog.Default())
}

func rollbackPending(statePath, reason string, relaunch bool, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	p, err := ReadPending(statePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // nothing pending (already rolled back or confirmed)
		}
		return err
	}
	// Claim ownership of this rollback atomically by renaming the state file.
	claimPath := statePath + ".doing"
	_ = os.Remove(claimPath)
	if err := os.Rename(statePath, claimPath); err != nil {
		return fmt.Errorf("claim pending update state: %w", err)
	}
	defer os.Remove(claimPath)

	if err := rollbackSwap(p.ExePath, p.OldBinary); err != nil {
		// Put state back so another attempt / startup check can still recover.
		_ = WritePending(statePath, *p)
		return fmt.Errorf("restore previous binary: %w", err)
	}
	notice := RollbackNotice{
		FromVersion: p.FromVersion,
		ToVersion:   p.ToVersion,
		Reason:      reason,
		At:          time.Now().UnixMilli(),
	}
	if nb, err := json.MarshalIndent(notice, "", "  "); err == nil {
		_ = writeFileAtomic0600(rollbackNoticePath(statePath), nb)
	}
	logger.Warn("rolled back agent update", "from", p.FromVersion, "to", p.ToVersion, "reason", reason)
	if relaunch {
		relaunchOld(p.ExePath, p.RestartArgs)
	}
	return nil
}

// RunWatchdog runs the standalone `agentd watchdog` loop. It exits immediately
// when the state file disappears (confirmed online by the new daemon), rolls back
// right away if the new daemon process dies before confirming, and rolls back
// after timeout if it never confirms connectivity.
func RunWatchdog(statePath string, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	deadline := time.Now().Add(150 * time.Second)
	for {
		if _, err := os.Stat(statePath); errors.Is(err, os.ErrNotExist) {
			logger.Info("pending update confirmed by new daemon; watchdog exiting")
			return nil
		}
		p, err := ReadPending(statePath)
		if err == nil && p.NewPID > 0 {
			if !processAlive(p.NewPID) {
				logger.Warn("new daemon process exited before confirming update; rolling back", "pid", p.NewPID)
				return rollbackPending(statePath, "new daemon process exited before confirming server connection (exit/panic)", true, logger)
			}
		}
		if time.Now().After(deadline) {
			logger.Warn("update confirmation timed out; rolling back", "state", statePath)
			if p != nil && p.NewPID > 0 {
				killProcess(p.NewPID)
				// Give the OS a few seconds to release the process image lock.
				for i := 0; i < 20; i++ {
					if !processAlive(p.NewPID) {
						break
					}
					time.Sleep(250 * time.Millisecond)
				}
			}
			return rollbackPending(statePath, "new daemon failed to connect and register within 150s watchdog window", true, logger)
		}
		time.Sleep(2 * time.Second)
	}
}
