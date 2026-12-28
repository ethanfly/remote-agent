package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ethanfly/remote-agent/proto"
)

func resolveSQLitePath(dsn, dialect string) string {
	if dialect != "sqlite" {
		return ""
	}
	p := dsn
	if strings.HasPrefix(p, "sqlite://") {
		p = strings.TrimPrefix(p, "sqlite://")
	}
	if p == ":memory:" || strings.HasPrefix(p, "file:") {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err == nil {
		return abs
	}
	return p
}

// SQLitePath returns the on-disk SQLite database path ("" for memory/Postgres).
func (s *Store) SQLitePath() string { return s.sqlitePath }

// RawDB exposes the underlying *sql.DB for VACUUM INTO and maintenance queries.
func (s *Store) RawDB() *sql.DB { return s.db }

// SetDeviceGroupTags updates the operator-facing group name and tag list.
func (s *Store) SetDeviceGroupTags(ctx context.Context, id, group string, tags []string) error {
	if tags == nil {
		tags = []string{}
	}
	// Trim and deduplicate tags, cap at 20 tags of 32 chars each.
	seen := map[string]bool{}
	clean := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		if len([]rune(t)) > 32 {
			t = string([]rune(t)[:32])
		}
		seen[t] = true
		clean = append(clean, t)
		if len(clean) >= 20 {
			break
		}
	}
	group = strings.TrimSpace(group)
	if len([]rune(group)) > 64 {
		group = string([]rune(group)[:64])
	}
	tb, _ := json.Marshal(clean)
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE devices SET group_name = ?, tags_json = ? WHERE id = ? AND revoked_at = 0`),
		group, string(tb), id)
	return err
}

func (s *Store) SetPendingUpdateVersion(ctx context.Context, id, version string) error {
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE devices SET pending_update_version = ? WHERE id = ?`), version, id)
	return err
}

func (s *Store) SetDeviceUpdateState(ctx context.Context, id string, st *proto.UpdateProgressPayload) error {
	val := ""
	if st != nil {
		if st.UpdatedAt == 0 {
			st.UpdatedAt = time.Now().UnixMilli()
		}
		b, err := json.Marshal(st)
		if err != nil {
			return err
		}
		val = string(b)
	}
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE devices SET update_state_json = ? WHERE id = ?`), val, id)
	return err
}

// ListDeviceIDsWithPendingUpdate returns non-revoked devices with a queued update.
func (s *Store) ListDeviceIDsWithPendingUpdate(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT id, owner_id, name, hostname, os, arch, version, shell, token_hash,
		       allowed_roots_json, policy_json, status, paused, last_seen_at, created_at, revoked_at,
		       group_name, tags_json, pending_update_version, update_state_json
		FROM devices WHERE pending_update_version != '' AND revoked_at = 0`))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

// ---------- Generic KV settings (system_settings) ----------

func (s *Store) GetSetting(ctx context.Context, key string, dst any) (bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, s.q(`SELECT value_json FROM system_settings WHERE key = ?`), key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if dst != nil && raw != "" {
		if err := json.Unmarshal([]byte(raw), dst); err != nil {
			return true, err
		}
	}
	return true, nil
}

func (s *Store) SetSetting(ctx context.Context, key string, val any) error {
	b, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.q(`
		INSERT INTO system_settings (key, value_json, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at
	`), key, string(b), time.Now().UnixMilli())
	return err
}

// ---------- Alert events ----------

type AlertEvent struct {
	ID             string            `json:"id"`
	Kind           string            `json:"kind"` // offline | recovery | update_failed | estop | test
	DeviceID       string            `json:"device_id"`
	DeviceName     string            `json:"device_name"`
	Severity       string            `json:"severity"` // info | warning | critical
	Title          string            `json:"title"`
	Message        string            `json:"message"`
	ChannelResults map[string]string `json:"channel_results,omitempty"`
	CreatedAt      int64             `json:"created_at"`
}

func (s *Store) InsertAlertEvent(ctx context.Context, e *AlertEvent) error {
	if e.CreatedAt == 0 {
		e.CreatedAt = time.Now().UnixMilli()
	}
	cb, _ := json.Marshal(e.ChannelResults)
	if e.ChannelResults == nil {
		cb = []byte("{}")
	}
	_, err := s.db.ExecContext(ctx, s.q(`
		INSERT INTO alert_events (id, kind, device_id, device_name, severity, title, message, channel_results, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), e.ID, e.Kind, e.DeviceID, e.DeviceName, e.Severity, e.Title, e.Message, string(cb), e.CreatedAt)
	if err != nil {
		return err
	}
	// Keep only the most recent 500 rows so the table never grows unbounded.
	_, _ = s.db.ExecContext(ctx, s.q(`
		DELETE FROM alert_events WHERE id NOT IN (
			SELECT id FROM alert_events ORDER BY created_at DESC LIMIT 500
		)`))
	return nil
}

func (s *Store) ListAlertEvents(ctx context.Context, limit int) ([]AlertEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT id, kind, device_id, device_name, severity, title, message, channel_results, created_at
		FROM alert_events ORDER BY created_at DESC LIMIT ?`), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertEvent{}
	for rows.Next() {
		var e AlertEvent
		var cb string
		if err := rows.Scan(&e.ID, &e.Kind, &e.DeviceID, &e.DeviceName, &e.Severity, &e.Title, &e.Message, &cb, &e.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(cb), &e.ChannelResults)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---------- Audit & attachment maintenance ----------

func (s *Store) DeleteToolCall(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, s.q(`DELETE FROM tool_calls WHERE id = ?`), id)
	return err
}

// CleanupAuditBefore deletes tool_calls and terminal approvals older than cutoffMS.
// Returns (toolCallsDeleted, approvalsDeleted, error).
func (s *Store) CleanupAuditBefore(ctx context.Context, cutoffMS int64) (int64, int64, error) {
	r1, err := s.db.ExecContext(ctx, s.q(`DELETE FROM tool_calls WHERE created_at < ?`), cutoffMS)
	if err != nil {
		return 0, 0, err
	}
	tcDel, _ := r1.RowsAffected()
	r2, err := s.db.ExecContext(ctx, s.q(`
		DELETE FROM approvals WHERE created_at < ? AND state != 'pending'`), cutoffMS)
	if err != nil {
		return tcDel, 0, err
	}
	apDel, _ := r2.RowsAffected()
	return tcDel, apDel, nil
}

// ListAttachmentStoragePaths returns all non-empty storage_path and thumb_path
// values recorded in the attachments table (used to find orphan files on disk).
func (s *Store) ListAttachmentStoragePaths(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT storage_path, thumb_path FROM attachments`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var sp, tp string
		if err := rows.Scan(&sp, &tp); err != nil {
			return nil, err
		}
		if sp != "" {
			abs, err := filepath.Abs(sp)
			if err == nil {
				set[filepath.Clean(abs)] = true
			}
			set[filepath.Clean(sp)] = true
		}
		if tp != "" {
			abs, err := filepath.Abs(tp)
			if err == nil {
				set[filepath.Clean(abs)] = true
			}
			set[filepath.Clean(tp)] = true
		}
	}
	return set, rows.Err()
}

// BackupSQLite performs an online consistent backup using SQLite VACUUM INTO.
// Only available on the SQLite dialect.
func (s *Store) BackupSQLite(ctx context.Context, destPath string) error {
	if s.dialect != "sqlite" {
		return fmt.Errorf("online VACUUM INTO backup is only supported for SQLite (current dialect: %s)", s.dialect)
	}
	abs, err := filepath.Abs(destPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		return err
	}
	// VACUUM INTO accepts an empty file. Reserve it exclusively so a failed
	// backup can never remove a previous snapshot with the same name.
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(abs)
		return err
	}
	escaped := strings.ReplaceAll(abs, `'`, `''`)
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf(`VACUUM INTO '%s'`, escaped)); err != nil {
		_ = os.Remove(abs)
		return fmt.Errorf("VACUUM INTO failed: %w", err)
	}
	return nil
}
