// Package maintenance provides SQLite online backups (VACUUM INTO), signing key
// archival, audit retention cleanup, and orphan attachment cleanup.
package maintenance

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/store"
)

const (
	auditRetentionKey = "audit_retention_days"
	stateKey          = "maintenance_state"
	keepBackups       = 7
)

type State struct {
	LastBackupAt           int64  `json:"last_backup_at,omitempty"`
	LastBackupFile         string `json:"last_backup_file,omitempty"`
	LastBackupSize         int64  `json:"last_backup_size,omitempty"`
	LastBackupError        string `json:"last_backup_error,omitempty"`
	LastKeyBackupFile      string `json:"last_key_backup_file,omitempty"`
	LastCleanupAt          int64  `json:"last_cleanup_at,omitempty"`
	LastCleanupToolCalls   int64  `json:"last_cleanup_tool_calls,omitempty"`
	LastCleanupApprovals   int64  `json:"last_cleanup_approvals,omitempty"`
	LastCleanupAttachments int64  `json:"last_cleanup_attachments,omitempty"`
}

type BackupInfo struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
	Kind      string `json:"kind"` // db | key
}

type Overview struct {
	Dialect            string       `json:"dialect"`
	DBSizeBytes        int64        `json:"db_size_bytes"`
	Backups            []BackupInfo `json:"backups"`
	AuditRetentionDays int          `json:"audit_retention_days"`
	State              State        `json:"state"`
}

var mu sync.Mutex

func BackupsDir(st *store.Store, cfg *config.Config) string {
	if p := st.SQLitePath(); p != "" {
		return filepath.Join(filepath.Dir(p), "backups")
	}
	if cfg.AgentUpdateDir != "" {
		return filepath.Join(filepath.Dir(cfg.AgentUpdateDir), "backups")
	}
	return filepath.Join(os.TempDir(), "remote-agent-backups")
}

func AuditRetentionDays(ctx context.Context, st *store.Store) int {
	days := 30
	_, _ = st.GetSetting(ctx, auditRetentionKey, &days)
	if days < 1 {
		days = 1
	}
	if days > 3650 {
		days = 3650
	}
	return days
}

func SetAuditRetentionDays(ctx context.Context, st *store.Store, days int) error {
	if days < 1 || days > 3650 {
		return errors.New("audit_retention_days 必须在 1 到 3650 之间")
	}
	return st.SetSetting(ctx, auditRetentionKey, days)
}

func loadState(ctx context.Context, st *store.Store) State {
	var s State
	_, _ = st.GetSetting(ctx, stateKey, &s)
	return s
}

func GetOverview(ctx context.Context, st *store.Store, cfg *config.Config) Overview {
	ov := Overview{
		Dialect:            st.Dialect(),
		Backups:            []BackupInfo{},
		AuditRetentionDays: AuditRetentionDays(ctx, st),
		State:              loadState(ctx, st),
	}
	if p := st.SQLitePath(); p != "" {
		if fi, err := os.Stat(p); err == nil {
			ov.DBSizeBytes = fi.Size()
		}
	}
	dir := BackupsDir(st, cfg)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			kind := ""
			if strings.HasPrefix(name, "remote-agent-") && strings.HasSuffix(name, ".db") {
				kind = "db"
			} else if strings.HasPrefix(name, "signing-") && strings.HasSuffix(name, ".key") {
				kind = "key"
			} else {
				continue
			}
			if fi, err := e.Info(); err == nil {
				ov.Backups = append(ov.Backups, BackupInfo{Name: name, Size: fi.Size(), CreatedAt: fi.ModTime().UnixMilli(), Kind: kind})
			}
		}
	}
	sort.Slice(ov.Backups, func(i, j int) bool { return ov.Backups[i].CreatedAt > ov.Backups[j].CreatedAt })
	return ov
}

// RunBackup performs an online consistent SQLite backup via VACUUM INTO and also
// archives the release signing key into the protected backups directory.
func RunBackup(ctx context.Context, st *store.Store, cfg *config.Config) (string, error) {
	mu.Lock()
	defer mu.Unlock()

	state := loadState(ctx, st)
	ts := time.Now().Format("20060102-150405.000000000")
	dir := BackupsDir(st, cfg)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	_ = os.Chmod(dir, 0o700)

	if st.Dialect() != "sqlite" {
		err := errors.New("当前数据库不是 SQLite，跳过 VACUUM INTO 备份")
		state.LastBackupError = err.Error()
		_ = st.SetSetting(ctx, stateKey, state)
		return "", err
	}

	dest := filepath.Join(dir, "remote-agent-"+ts+".db")
	if err := st.BackupSQLite(ctx, dest); err != nil {
		state.LastBackupError = err.Error()
		_ = st.SetSetting(ctx, stateKey, state)
		return "", err
	}
	var size int64
	if fi, err := os.Stat(dest); err == nil {
		size = fi.Size()
	}
	state.LastBackupAt = time.Now().UnixMilli()
	state.LastBackupFile = filepath.Base(dest)
	state.LastBackupSize = size
	state.LastBackupError = ""

	// Also back up the Ed25519 signing key (critical for release signing continuity).
	if cfg.AgentUpdateDir != "" {
		keySrc := filepath.Join(cfg.AgentUpdateDir, "signing.key")
		if kb, err := os.ReadFile(keySrc); err == nil {
			keyDst := filepath.Join(dir, "signing-"+ts+".key")
			if err := write0600(keyDst, kb); err == nil {
				state.LastKeyBackupFile = filepath.Base(keyDst)
			}
		}
	}

	_ = st.SetSetting(ctx, stateKey, state)
	pruneBackups(dir)
	return dest, nil
}

func write0600(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	return os.Rename(tmp, path)
}

func pruneBackups(dir string) {
	for _, prefixSuffix := range [][2]string{{"remote-agent-", ".db"}, {"signing-", ".key"}} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		var names []string
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			n := e.Name()
			if strings.HasPrefix(n, prefixSuffix[0]) && strings.HasSuffix(n, prefixSuffix[1]) {
				names = append(names, n)
			}
		}
		sort.Strings(names) // timestamps sort chronologically
		for len(names) > keepBackups {
			_ = os.Remove(filepath.Join(dir, names[0]))
			names = names[1:]
		}
	}
}

// CleanupAudit deletes tool_calls and non-pending approvals older than retentionDays,
// and removes orphan files on disk under uploadRootDir not referenced in attachments.
func CleanupAudit(ctx context.Context, st *store.Store, cfg *config.Config, retentionDays int, uploadRoot string) (tcDeleted, apDeleted, orphanDeleted int64, err error) {
	mu.Lock()
	defer mu.Unlock()

	if retentionDays <= 0 {
		retentionDays = AuditRetentionDays(ctx, st)
	}
	cutoff := time.Now().Add(-time.Duration(retentionDays) * 24 * time.Hour).UnixMilli()
	tcDeleted, apDeleted, err = st.CleanupAuditBefore(ctx, cutoff)
	if err != nil {
		return tcDeleted, apDeleted, 0, err
	}

	if uploadRoot != "" {
		if known, kerr := st.ListAttachmentStoragePaths(ctx); kerr == nil {
			cutoffTime := time.Now().Add(-7 * 24 * time.Hour)
			_ = filepath.WalkDir(uploadRoot, func(path string, d os.DirEntry, walkErr error) error {
				if walkErr != nil || d == nil || d.IsDir() {
					return nil
				}
				fi, ierr := d.Info()
				if ierr != nil || fi.ModTime().After(cutoffTime) {
					return nil
				}
				abs, _ := filepath.Abs(path)
				cleanAbs := filepath.Clean(abs)
				cleanPath := filepath.Clean(path)
				if !known[cleanAbs] && !known[cleanPath] {
					// Fallback: check by base filename (att_xxx.ext) to handle relative path records.
					base := filepath.Base(path)
					found := false
					for k := range known {
						if filepath.Base(k) == base {
							found = true
							break
						}
					}
					if !found {
						if os.Remove(path) == nil {
							orphanDeleted++
						}
					}
				}
				return nil
			})
		}
	}

	state := loadState(ctx, st)
	state.LastCleanupAt = time.Now().UnixMilli()
	state.LastCleanupToolCalls = tcDeleted
	state.LastCleanupApprovals = apDeleted
	state.LastCleanupAttachments = orphanDeleted
	_ = st.SetSetting(ctx, stateKey, state)
	return tcDeleted, apDeleted, orphanDeleted, nil
}

// RandomSuffix is used when callers need unique IDs without importing auth.
func RandomSuffix() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// RunDailyLoop runs the first maintenance pass 10 minutes after startup and then
// once every 24 hours.
func RunDailyLoop(ctx context.Context, st *store.Store, cfg *config.Config, uploadRoot string, logf func(msg string, args ...any)) {
	timer := time.NewTimer(10 * time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if _, err := RunBackup(ctx, st, cfg); err != nil {
				if logf != nil {
					logf("daily sqlite backup failed", "err", err)
				}
			} else if logf != nil {
				logf("daily sqlite backup completed")
			}
			_, _, _, err := CleanupAudit(ctx, st, cfg, 0, uploadRoot)
			if err != nil && logf != nil {
				logf("daily audit cleanup failed", "err", err)
			}
			timer.Reset(24 * time.Hour)
		}
	}
}
