package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"

	"github.com/ethanfly/remote-agent/migrations"
	"github.com/ethanfly/remote-agent/proto"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

type Store struct {
	db         *sql.DB
	dialect    string // "sqlite" | "postgres"
	sqlitePath string // absolute file path for SQLite (empty for :memory: or postgres)
}

// Open opens either a pure-Go SQLite database (default) or a PostgreSQL database
// depending on the DSN scheme.
func Open(ctx context.Context, dsn string) (*Store, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		dsn = "sqlite://./data/remote-agent.db"
	}

	var (
		driver  string
		connStr string
		dialect string
		schema  string
	)

	switch {
	case strings.HasPrefix(dsn, "postgres://"), strings.HasPrefix(dsn, "postgresql://"):
		driver = "pgx"
		connStr = dsn
		dialect = "postgres"
		schema = migrations.PostgresSchema
	case strings.HasPrefix(dsn, "sqlite://"):
		path := strings.TrimPrefix(dsn, "sqlite://")
		if path != ":memory:" && !strings.HasPrefix(path, "file:") {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return nil, fmt.Errorf("mkdir sqlite dir: %w", err)
			}
		}
		driver = "sqlite"
		connStr = path
		dialect = "sqlite"
		schema = migrations.SQLiteSchema
	default:
		if dsn != ":memory:" {
			if err := os.MkdirAll(filepath.Dir(dsn), 0o755); err != nil {
				return nil, fmt.Errorf("mkdir sqlite dir: %w", err)
			}
		}
		driver = "sqlite"
		connStr = dsn
		dialect = "sqlite"
		schema = migrations.SQLiteSchema
	}

	db, err := sql.Open(driver, connStr)
	if err != nil {
		return nil, fmt.Errorf("open %s db: %w", dialect, err)
	}
	if dialect == "sqlite" {
		// Single writer avoids SQLITE_BUSY under concurrent SSE/WSS updates.
		db.SetMaxOpenConns(1)
		for _, pragma := range []string{
			"PRAGMA foreign_keys = ON;",
			"PRAGMA journal_mode = WAL;",
			"PRAGMA busy_timeout = 5000;",
		} {
			if _, err := db.ExecContext(ctx, pragma); err != nil {
				_ = db.Close()
				return nil, fmt.Errorf("sqlite pragma %q: %w", pragma, err)
			}
		}
	} else {
		db.SetMaxOpenConns(25)
		db.SetMaxIdleConns(5)
		db.SetConnMaxLifetime(30 * time.Minute)
	}

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping %s db: %w", dialect, err)
	}

	if err := runSchema(ctx, db, schema+";"+taskSchema+";"+weixinSchema+";"+monitorSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate %s schema: %w", dialect, err)
	}
	// Additive column migrations for existing databases.
	for _, stmt := range []string{
		"ALTER TABLE model_profiles ADD COLUMN endpoint_id TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE model_profiles ADD COLUMN endpoint_name TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE model_profiles ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT 'auto'",
		"ALTER TABLE model_profiles ADD COLUMN reasoning_hint TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE chat_sessions ADD COLUMN project_json TEXT NOT NULL DEFAULT 'null'",
		"ALTER TABLE chat_sessions ADD COLUMN agent_engine TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE chat_sessions ADD COLUMN bash_target TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE messages ADD COLUMN trace_json TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE messages ADD COLUMN attachments_json TEXT NOT NULL DEFAULT '[]'",
		"ALTER TABLE devices ADD COLUMN group_name TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE devices ADD COLUMN tags_json TEXT NOT NULL DEFAULT '[]'",
		"ALTER TABLE devices ADD COLUMN pending_update_version TEXT NOT NULL DEFAULT ''",
		"ALTER TABLE devices ADD COLUMN update_state_json TEXT NOT NULL DEFAULT ''",
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			msg := strings.ToLower(err.Error())
			if !strings.Contains(msg, "duplicate column") && !strings.Contains(msg, "already exists") {
				_ = db.Close()
				return nil, fmt.Errorf("migrate column: %w", err)
			}
		}
	}

	return &Store{db: db, dialect: dialect, sqlitePath: resolveSQLitePath(dsn, dialect)}, nil
}

func runSchema(ctx context.Context, db *sql.DB, schema string) error {
	stmts := strings.Split(schema, ";")
	for _, stmt := range stmts {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("exec %q: %w", firstLine(stmt), err)
		}
	}
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) Dialect() string {
	return s.dialect
}

func (s *Store) q(query string) string {
	if s.dialect != "postgres" {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 16)
	idx := 1
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(idx))
			idx++
		} else {
			b.WriteByte(query[i])
		}
	}
	return b.String()
}

func isUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "primary key")
}

// ---------- Users & Auth ----------

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM users`)).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

func (s *Store) CreateUser(ctx context.Context, u *User) error {
	if u.CreatedAt == 0 {
		u.CreatedAt = time.Now().UnixMilli()
	}
	_, err := s.db.ExecContext(ctx, s.q(`
		INSERT INTO users (id, username, display_name, password_hash, role, totp_secret, totp_enabled, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`), u.ID, strings.ToLower(u.Username), u.DisplayName, u.PasswordHash, u.Role, u.TOTPSecret, u.TOTPEnabled, u.CreatedAt)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT id, username, display_name, password_hash, role, totp_secret, totp_enabled, created_at
		FROM users WHERE username = ?
	`), strings.ToLower(strings.TrimSpace(username)))
	return scanUser(row)
}

func (s *Store) GetUserByID(ctx context.Context, id string) (*User, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT id, username, display_name, password_hash, role, totp_secret, totp_enabled, created_at
		FROM users WHERE id = ?
	`), id)
	return scanUser(row)
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT id, username, display_name, password_hash, role, totp_secret, totp_enabled, created_at
		FROM users ORDER BY created_at ASC
	`))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateUserTOTP(ctx context.Context, userID, secret string, enabled bool) error {
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE users SET totp_secret = ?, totp_enabled = ? WHERE id = ?
	`), secret, enabled, userID)
	return err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanUser(sc scanner) (*User, error) {
	var u User
	err := sc.Scan(&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &u.TOTPSecret, &u.TOTPEnabled, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Store) CreateUserSession(ctx context.Context, sess *UserSession) error {
	if sess.CreatedAt == 0 {
		sess.CreatedAt = time.Now().UnixMilli()
	}
	_, err := s.db.ExecContext(ctx, s.q(`
		INSERT INTO user_sessions (id, user_id, token_hash, user_agent, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`), sess.ID, sess.UserID, sess.TokenHash, sess.UserAgent, sess.ExpiresAt, sess.CreatedAt)
	return err
}

func (s *Store) GetUserBySessionTokenHash(ctx context.Context, tokenHash string, nowMS int64) (*User, *UserSession, error) {
	var u User
	var sess UserSession
	err := s.db.QueryRowContext(ctx, s.q(`
		SELECT u.id, u.username, u.display_name, u.password_hash, u.role, u.totp_secret, u.totp_enabled, u.created_at,
		       s.id, s.user_id, s.token_hash, s.user_agent, s.expires_at, s.created_at
		FROM user_sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?
	`), tokenHash, nowMS).Scan(
		&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &u.TOTPSecret, &u.TOTPEnabled, &u.CreatedAt,
		&sess.ID, &sess.UserID, &sess.TokenHash, &sess.UserAgent, &sess.ExpiresAt, &sess.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	return &u, &sess, nil
}

func (s *Store) DeleteUserSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, s.q(`DELETE FROM user_sessions WHERE token_hash = ?`), tokenHash)
	return err
}

func (s *Store) CleanupExpiredSessions(ctx context.Context, nowMS int64) error {
	_, err := s.db.ExecContext(ctx, s.q(`DELETE FROM user_sessions WHERE expires_at <= ?`), nowMS)
	return err
}

// ---------- Pairing & Devices ----------

func (s *Store) CreatePairingCode(ctx context.Context, pc *PairingCode) error {
	roots, err := json.Marshal(pc.AllowedRoots)
	if err != nil {
		return err
	}
	if pc.CreatedAt == 0 {
		pc.CreatedAt = time.Now().UnixMilli()
	}
	_, err = s.db.ExecContext(ctx, s.q(`
		INSERT INTO pairing_codes (code_hash, owner_id, device_name, allowed_roots_json, expires_at, used_at, device_id, created_at)
		VALUES (?, ?, ?, ?, ?, 0, '', ?)
	`), pc.CodeHash, pc.OwnerID, pc.DeviceName, string(roots), pc.ExpiresAt, pc.CreatedAt)
	return err
}

// ConsumePairingCode atomically marks a valid pairing code as used and inserts the device.
func (s *Store) ConsumePairingCode(ctx context.Context, codeHash string, nowMS int64, d *Device) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var ownerID, deviceName, rootsJSON string
	var expiresAt, usedAt int64
	err = tx.QueryRowContext(ctx, s.q(`
		SELECT owner_id, device_name, allowed_roots_json, expires_at, used_at
		FROM pairing_codes WHERE code_hash = ?
	`), codeHash).Scan(&ownerID, &deviceName, &rootsJSON, &expiresAt, &usedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if usedAt != 0 || expiresAt <= nowMS {
		return ErrNotFound
	}

	res, err := tx.ExecContext(ctx, s.q(`
		UPDATE pairing_codes SET used_at = ?, device_id = ?
		WHERE code_hash = ? AND used_at = 0 AND expires_at > ?
	`), nowMS, d.ID, codeHash, nowMS)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff != 1 {
		return ErrNotFound
	}

	d.OwnerID = ownerID
	if d.Name == "" {
		d.Name = deviceName
	}
	if len(d.AllowedRoots) == 0 {
		_ = json.Unmarshal([]byte(rootsJSON), &d.AllowedRoots)
	}
	if d.AllowedRoots == nil {
		d.AllowedRoots = []string{}
	}
	rootsBytes, _ := json.Marshal(d.AllowedRoots)
	policyBytes, _ := json.Marshal(d.Policy.Normalize())
	if d.CreatedAt == 0 {
		d.CreatedAt = nowMS
	}

	_, err = tx.ExecContext(ctx, s.q(`
		INSERT INTO devices (id, owner_id, name, hostname, os, arch, version, shell, token_hash, allowed_roots_json, policy_json, status, paused, last_seen_at, created_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'offline', ?, 0, ?, 0)
	`), d.ID, d.OwnerID, d.Name, d.Hostname, d.OS, d.Arch, d.Version, d.Shell, d.TokenHash, string(rootsBytes), string(policyBytes), d.Paused, d.CreatedAt)
	if err != nil {
		return err
	}

	return tx.Commit()
}

func (s *Store) GetDeviceByID(ctx context.Context, id string) (*Device, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT id, owner_id, name, hostname, os, arch, version, shell, token_hash,
		       allowed_roots_json, policy_json, status, paused, last_seen_at, created_at, revoked_at,
		       group_name, tags_json, pending_update_version, update_state_json
		FROM devices WHERE id = ?
	`), id)
	return scanDevice(row)
}

func (s *Store) GetDeviceByTokenHash(ctx context.Context, tokenHash string) (*Device, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT id, owner_id, name, hostname, os, arch, version, shell, token_hash,
		       allowed_roots_json, policy_json, status, paused, last_seen_at, created_at, revoked_at,
		       group_name, tags_json, pending_update_version, update_state_json
		FROM devices WHERE token_hash = ? AND revoked_at = 0
	`), tokenHash)
	return scanDevice(row)
}

func scanDevice(sc scanner) (*Device, error) {
	var d Device
	var rootsJSON, policyJSON, tagsJSON, updateStateJSON string
	err := sc.Scan(&d.ID, &d.OwnerID, &d.Name, &d.Hostname, &d.OS, &d.Arch, &d.Version, &d.Shell,
		&d.TokenHash, &rootsJSON, &policyJSON, &d.Status, &d.Paused, &d.LastSeenAt, &d.CreatedAt, &d.RevokedAt,
		&d.GroupName, &tagsJSON, &d.PendingUpdateVersion, &updateStateJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(rootsJSON), &d.AllowedRoots)
	d.storedRoots = rootsJSON
	if d.AllowedRoots == nil {
		d.AllowedRoots = []string{}
	}
	d.Policy = proto.DefaultDevicePolicy()
	d.storedPolicy = policyJSON
	if policyJSON != "" && policyJSON != "{}" {
		_ = json.Unmarshal([]byte(policyJSON), &d.Policy)
	}
	d.Policy = d.Policy.Normalize()
	d.Tags = []string{}
	if tagsJSON != "" {
		_ = json.Unmarshal([]byte(tagsJSON), &d.Tags)
	}
	if updateStateJSON != "" {
		var st proto.UpdateProgressPayload
		if json.Unmarshal([]byte(updateStateJSON), &st) == nil && st.Phase != "" {
			d.UpdateState = &st
		}
	}
	return &d, nil
}

// GetUserDeviceRole returns the effective role of a user on a device.
func (s *Store) GetUserDeviceRole(ctx context.Context, user *User, device *Device) (proto.DeviceRole, bool) {
	if device == nil || user == nil {
		return "", false
	}
	if device.OwnerID == user.ID {
		return proto.RoleOwner, true
	}
	var role string
	err := s.db.QueryRowContext(ctx, s.q(`
		SELECT role FROM device_grants WHERE device_id = ? AND user_id = ?
	`), device.ID, user.ID).Scan(&role)
	if err == nil {
		if r, ok := proto.ParseDeviceRole(role); ok {
			return r, true
		}
	}
	if user.Role == "admin" {
		return proto.RoleOwner, true
	}
	return "", false
}

func (s *Store) ListDevicesForUser(ctx context.Context, user *User) ([]Device, error) {
	var rows *sql.Rows
	var err error
	if user.Role == "admin" {
		rows, err = s.db.QueryContext(ctx, s.q(`
			SELECT id, owner_id, name, hostname, os, arch, version, shell, token_hash,
			       allowed_roots_json, policy_json, status, paused, last_seen_at, created_at, revoked_at,
		       group_name, tags_json, pending_update_version, update_state_json
			FROM devices WHERE revoked_at = 0 ORDER BY created_at DESC
		`))
	} else {
		rows, err = s.db.QueryContext(ctx, s.q(`
			SELECT DISTINCT d.id, d.owner_id, d.name, d.hostname, d.os, d.arch, d.version, d.shell, d.token_hash,
			       d.allowed_roots_json, d.policy_json, d.status, d.paused, d.last_seen_at, d.created_at, d.revoked_at,
			       d.group_name, d.tags_json, d.pending_update_version, d.update_state_json
			FROM devices d
			LEFT JOIN device_grants g ON g.device_id = d.id AND g.user_id = ?
			WHERE d.revoked_at = 0 AND (d.owner_id = ? OR g.user_id IS NOT NULL)
			ORDER BY d.created_at DESC
		`), user.ID, user.ID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range list {
		if r, ok := s.GetUserDeviceRole(ctx, user, &list[i]); ok {
			list[i].MyRole = r
		}
	}
	return list, nil
}

func (s *Store) UpdateDeviceRuntime(ctx context.Context, id, hostname, osName, arch, version, shell, status string, paused bool, lastSeenAt int64) error {
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE devices
		SET hostname = ?, os = ?, arch = ?, version = ?, shell = ?, status = ?, paused = ?, last_seen_at = ?
		WHERE id = ? AND revoked_at = 0
	`), hostname, osName, arch, version, shell, status, paused, lastSeenAt, id)
	return err
}

func (s *Store) UpdateDeviceStatus(ctx context.Context, id, status string, paused bool, lastSeenAt int64) error {
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE devices SET status = ?, paused = ?, last_seen_at = ?
		WHERE id = ? AND revoked_at = 0
	`), status, paused, lastSeenAt, id)
	return err
}

func (s *Store) MarkAllDevicesOffline(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE devices SET status = 'offline' WHERE status = 'online' AND revoked_at = 0
	`))
	return err
}

func (s *Store) UpdateDeviceConfig(ctx context.Context, device *Device, name string, allowedRoots []string, policy proto.DevicePolicy, audits ...*ToolCallRecord) error {
	if allowedRoots == nil {
		allowedRoots = []string{}
	}
	rootsJSON, err := json.Marshal(allowedRoots)
	if err != nil {
		return err
	}
	policyJSON, err := json.Marshal(policy.Normalize())
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, s.q(`
		UPDATE devices SET name = ?, allowed_roots_json = ?, policy_json = ?
		WHERE id = ? AND owner_id = ? AND policy_json = ? AND allowed_roots_json = ? AND revoked_at = 0
	`), name, string(rootsJSON), string(policyJSON), device.ID, device.OwnerID, device.storedPolicy, device.storedRoots)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return ErrConflict
	}
	for tool, changed := range map[string]bool{
		"terminal.policy":         policy.TerminalOwner != device.Policy.TerminalOwner,
		"input.unattended.policy": policy.UnattendedInputOwner != device.Policy.UnattendedInputOwner,
	} {
		if !changed {
			continue
		}
		var audit *ToolCallRecord
		for _, record := range audits {
			if record != nil && record.Tool == tool {
				audit = record
				break
			}
		}
		if audit == nil || audit.DeviceID != device.ID || audit.UserID != device.OwnerID {
			return ErrConflict
		}
		if err := s.insertToolCall(ctx, tx, audit); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) RevokeDevice(ctx context.Context, id string, nowMS int64) error {
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE devices SET status = 'revoked', revoked_at = ? WHERE id = ?
	`), nowMS, id)
	return err
}

// ---------- Device Grants ----------

func (s *Store) UpsertDeviceGrant(ctx context.Context, g *DeviceGrant) error {
	if g.CreatedAt == 0 {
		g.CreatedAt = time.Now().UnixMilli()
	}
	_, err := s.db.ExecContext(ctx, s.q(`
		INSERT INTO device_grants (device_id, user_id, role, granted_by, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (device_id, user_id) DO UPDATE SET role = excluded.role, granted_by = excluded.granted_by
	`), g.DeviceID, g.UserID, string(g.Role), g.GrantedBy, g.CreatedAt)
	return err
}

func (s *Store) DeleteDeviceGrant(ctx context.Context, deviceID, userID string) error {
	_, err := s.db.ExecContext(ctx, s.q(`
		DELETE FROM device_grants WHERE device_id = ? AND user_id = ?
	`), deviceID, userID)
	return err
}

func (s *Store) ListDeviceGrants(ctx context.Context, deviceID string) ([]DeviceGrant, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT g.device_id, g.user_id, u.username, u.display_name, g.role, g.granted_by, g.created_at
		FROM device_grants g
		JOIN users u ON u.id = g.user_id
		WHERE g.device_id = ?
		ORDER BY g.created_at ASC
	`), deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeviceGrant
	for rows.Next() {
		var g DeviceGrant
		var role string
		if err := rows.Scan(&g.DeviceID, &g.UserID, &g.Username, &g.DisplayName, &role, &g.GrantedBy, &g.CreatedAt); err != nil {
			return nil, err
		}
		g.Role = proto.DeviceRole(role)
		out = append(out, g)
	}
	return out, rows.Err()
}

// ---------- Chat Sessions & Messages ----------

func (s *Store) CreateChatSession(ctx context.Context, cs *ChatSession) error {
	now := time.Now().UnixMilli()
	if cs.CreatedAt == 0 {
		cs.CreatedAt = now
	}
	if cs.UpdatedAt == 0 {
		cs.UpdatedAt = now
	}
	_, err := s.db.ExecContext(ctx, s.q(`
		INSERT INTO chat_sessions (id, user_id, device_id, title, created_at, updated_at, project_json, agent_engine, bash_target)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), cs.ID, cs.UserID, cs.DeviceID, cs.Title, cs.CreatedAt, cs.UpdatedAt, projectJSON(cs.Project), cs.AgentEngine, cs.BashTarget)
	return err
}

func (s *Store) GetChatSession(ctx context.Context, id string) (*ChatSession, error) {
	var cs ChatSession
	err := s.db.QueryRowContext(ctx, s.q(`
		SELECT id, user_id, device_id, title, created_at, updated_at, project_json, agent_engine, bash_target
		FROM chat_sessions WHERE id = ?
	`), id).Scan(&cs.ID, &cs.UserID, &cs.DeviceID, &cs.Title, &cs.CreatedAt, &cs.UpdatedAt, projectScanner{&cs.Project}, &cs.AgentEngine, &cs.BashTarget)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &cs, nil
}

func (s *Store) ListChatSessions(ctx context.Context, userID, deviceID string) ([]ChatSession, error) {
	return s.listSessions(ctx, userID, deviceID, false)
}

// ListProjectSessions keeps ordinary chat traffic from displacing older grants.
func (s *Store) ListProjectSessions(ctx context.Context, userID string) ([]ChatSession, error) {
	return s.listSessions(ctx, userID, "", true)
}

func (s *Store) listSessions(ctx context.Context, userID, deviceID string, projectsOnly bool) ([]ChatSession, error) {
	query := `SELECT id, user_id, device_id, title, created_at, updated_at, project_json, agent_engine, bash_target FROM chat_sessions WHERE user_id = ?`
	args := []any{userID}
	if deviceID != "" {
		query += ` AND device_id = ?`
		args = append(args, deviceID)
	}
	if projectsOnly {
		query += ` AND project_json <> 'null' ORDER BY updated_at DESC`
	} else {
		query += ` ORDER BY updated_at DESC LIMIT 100`
	}
	rows, err := s.db.QueryContext(ctx, s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ChatSession
	for rows.Next() {
		var cs ChatSession
		if err := rows.Scan(&cs.ID, &cs.UserID, &cs.DeviceID, &cs.Title, &cs.CreatedAt, &cs.UpdatedAt, projectScanner{&cs.Project}, &cs.AgentEngine, &cs.BashTarget); err != nil {
			return nil, err
		}
		out = append(out, cs)
	}
	return out, rows.Err()
}

// UpdateChatSessionAgentConfig persists the per-session agent engine and bash execution target.
func (s *Store) UpdateChatSessionAgentConfig(ctx context.Context, id, engine, target string) error {
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE chat_sessions SET agent_engine = ?, bash_target = ? WHERE id = ?`), engine, target, id)
	return err
}

func (s *Store) TouchChatSession(ctx context.Context, id string, nowMS int64) error {
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE chat_sessions SET updated_at = ? WHERE id = ?`), nowMS, id)
	return err
}

func (s *Store) UpdateChatSessionTitle(ctx context.Context, id, title string) error {
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE chat_sessions SET title = ? WHERE id = ?`), title, id)
	return err
}

func (s *Store) DeleteChatSession(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, s.q(`DELETE FROM chat_sessions WHERE id = ?`), id)
	return err
}

func (s *Store) AppendMessage(ctx context.Context, m *Message) error {
	if m.CreatedAt == 0 {
		m.CreatedAt = time.Now().UnixMilli()
	}
	// Previous streaming steps can be several milliseconds ahead of the wall clock.
	if m.Role == "user" {
		var last int64
		if err := s.db.QueryRowContext(ctx, s.q("SELECT COALESCE(MAX(created_at),0) FROM messages WHERE session_id = ?"), m.SessionID).Scan(&last); err != nil {
			return err
		}
		m.CreatedAt = max(m.CreatedAt, last+1)
	}
	tc := ""
	if len(m.ToolCalls) > 0 {
		tc = string(m.ToolCalls)
	}
	attJSON := "[]"
	if len(m.Attachments) > 0 {
		b, err := json.Marshal(m.Attachments)
		if err == nil {
			attJSON = string(b)
		}
	}
	_, err := s.db.ExecContext(ctx, s.q(`
		INSERT INTO messages (id, session_id, role, content, tool_calls_json, tool_call_id, attachments_json, created_at,trace_json)
  VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), m.ID, m.SessionID, m.Role, m.Content, tc, m.ToolCallID, attJSON, m.CreatedAt, string(m.Trace))
	if err != nil {
		return err
	}
	return s.TouchChatSession(ctx, m.SessionID, m.CreatedAt)
}

func (s *Store) ListMessages(ctx context.Context, sessionID string) ([]Message, error) {
	return s.queryMessages(ctx, `
		SELECT id, session_id, role, content, tool_calls_json, tool_call_id, attachments_json, created_at,trace_json
		FROM messages WHERE session_id = ? ORDER BY created_at ASC
	`, sessionID)
}

func (s *Store) queryMessages(ctx context.Context, query string, args ...any) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx, s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	var ids []string
	for rows.Next() {
		var m Message
		var tc, attJSON, trace string
		if err := rows.Scan(&m.ID, &m.SessionID, &m.Role, &m.Content, &tc, &m.ToolCallID, &attJSON, &m.CreatedAt, &trace); err != nil {
			return nil, err
		}
		if trace != "" {
			m.Trace = json.RawMessage(trace)
		}
		if tc != "" {
			m.ToolCalls = json.RawMessage(tc)
		}
		if attJSON != "" {
			var atts []Attachment
			if err := json.Unmarshal([]byte(attJSON), &atts); err == nil {
				for i := range atts {
					atts[i].URL = "/api/v1/attachments/" + atts[i].ID
					if atts[i].Kind == "image" {
						atts[i].ThumbURL = "/api/v1/attachments/" + atts[i].ID + "?thumb=1"
					}
				}
				m.Attachments = atts
				for _, a := range atts {
					ids = append(ids, a.ID)
				}
			}
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) > 0 {
		fresh, err := s.GetAttachmentsByIDs(ctx, ids)
		if err == nil {
			byID := make(map[string]Attachment, len(fresh))
			for _, a := range fresh {
				byID[a.ID] = a
			}
			for i := range out {
				for j := range out[i].Attachments {
					if full, ok := byID[out[i].Attachments[j].ID]; ok {
						out[i].Attachments[j] = full
					}
				}
			}
		}
	}
	return out, nil
}

// ---------- Attachments ----------

func (s *Store) CreateAttachment(ctx context.Context, a *Attachment) error {
	if a.CreatedAt == 0 {
		a.CreatedAt = time.Now().UnixMilli()
	}
	_, err := s.db.ExecContext(ctx, s.q(`
		INSERT INTO attachments (id, user_id, session_id, kind, name, mime, size, sha256, storage_path, thumb_path, text_preview, width, height, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), a.ID, a.UserID, a.SessionID, a.Kind, a.Name, a.MIME, a.Size, a.SHA256, a.StoragePath, a.ThumbPath, a.TextPreview, a.Width, a.Height, a.CreatedAt)
	return err
}

func (s *Store) scanAttachment(row interface{ Scan(...any) error }) (*Attachment, error) {
	var a Attachment
	if err := row.Scan(&a.ID, &a.UserID, &a.SessionID, &a.Kind, &a.Name, &a.MIME, &a.Size, &a.SHA256, &a.StoragePath, &a.ThumbPath, &a.TextPreview, &a.Width, &a.Height, &a.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.URL = "/api/v1/attachments/" + a.ID
	if a.Kind == "image" {
		a.ThumbURL = "/api/v1/attachments/" + a.ID + "?thumb=1"
	}
	return &a, nil
}

const attachmentCols = `id, user_id, session_id, kind, name, mime, size, sha256, storage_path, thumb_path, text_preview, width, height, created_at`

func (s *Store) GetAttachment(ctx context.Context, id string) (*Attachment, error) {
	row := s.db.QueryRowContext(ctx, s.q(`SELECT `+attachmentCols+` FROM attachments WHERE id = ?`), id)
	return s.scanAttachment(row)
}

func (s *Store) GetAttachmentsByIDs(ctx context.Context, ids []string) ([]Attachment, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT `+attachmentCols+` FROM attachments WHERE id IN (`+strings.Join(placeholders, ",")+`)`), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attachment
	for rows.Next() {
		a, err := s.scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *Store) BindAttachmentsToMessage(ctx context.Context, userID string, ids []string, sessionID string) error {
	for _, id := range ids {
		if _, err := s.db.ExecContext(ctx, s.q(`UPDATE attachments SET session_id = ? WHERE id = ? AND user_id = ?`), sessionID, id, userID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) UpdateAttachmentText(ctx context.Context, id, text string) error {
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE attachments SET text_preview = ? WHERE id = ?`), text, id)
	return err
}

// ---------- Tool Calls (Audit) ----------

func (s *Store) CreateToolCall(ctx context.Context, tc *ToolCallRecord) error {
	return s.insertToolCall(ctx, s.db, tc)
}

func (s *Store) insertToolCall(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, tc *ToolCallRecord) error {
	if tc.CreatedAt == 0 {
		tc.CreatedAt = time.Now().UnixMilli()
	}
	argsStr := "{}"
	if len(tc.Args) > 0 {
		argsStr = string(tc.Args)
	}
	_, err := db.ExecContext(ctx, s.q(`
		INSERT INTO tool_calls (id, session_id, device_id, user_id, tool, args_json, args_hash, risk_level, status, approval_id, output_text, exit_code, error_text, started_at, finished_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), tc.ID, tc.SessionID, tc.DeviceID, tc.UserID, tc.Tool, argsStr, tc.ArgsHash, string(tc.RiskLevel), tc.Status, tc.ApprovalID, tc.OutputText, tc.ExitCode, tc.ErrorText, tc.StartedAt, tc.FinishedAt, tc.CreatedAt)
	return err
}

func (s *Store) GetToolCall(ctx context.Context, id string) (*ToolCallRecord, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT t.id, t.session_id, t.device_id, d.name, t.user_id, COALESCE(u.username, ''),
		       t.tool, t.args_json, t.args_hash, t.risk_level, t.status, t.approval_id,
		       t.output_text, t.exit_code, t.error_text, t.started_at, t.finished_at, t.created_at
		FROM tool_calls t
		LEFT JOIN devices d ON d.id = t.device_id
		LEFT JOIN users u ON u.id = t.user_id
		WHERE t.id = ?
	`), id)
	return scanToolCall(row)
}

func (s *Store) UpdateToolCallStatus(ctx context.Context, id, status, outputText, errorText string, exitCode *int, startedAt, finishedAt int64) error {
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE tool_calls
		SET status = ?, output_text = ?, error_text = ?, exit_code = ?,
		    started_at = CASE WHEN ? > 0 THEN ? ELSE started_at END,
		    finished_at = CASE WHEN ? > 0 THEN ? ELSE finished_at END
		WHERE id = ?
	`), status, outputText, errorText, exitCode, startedAt, startedAt, finishedAt, finishedAt, id)
	return err
}

func (s *Store) SetToolCallApproval(ctx context.Context, callID, approvalID string) error {
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE tool_calls SET approval_id = ? WHERE id = ?
	`), approvalID, callID)
	return err
}

func (s *Store) ListToolCallsBySession(ctx context.Context, sessionID string) ([]ToolCallRecord, error) {
	return s.queryCalls(ctx, `
		SELECT t.id, t.session_id, t.device_id, COALESCE(d.name, ''), t.user_id, COALESCE(u.username, ''),
		       t.tool, t.args_json, t.args_hash, t.risk_level, t.status, t.approval_id,
		       t.output_text, t.exit_code, t.error_text, t.started_at, t.finished_at, t.created_at
		FROM tool_calls t
		LEFT JOIN devices d ON d.id = t.device_id
		LEFT JOIN users u ON u.id = t.user_id
		WHERE t.session_id = ?
		ORDER BY t.created_at ASC
	`, sessionID)
}

func (s *Store) queryCalls(ctx context.Context, query string, args ...any) ([]ToolCallRecord, error) {
	rows, err := s.db.QueryContext(ctx, s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ToolCallRecord
	for rows.Next() {
		tc, err := scanToolCall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *tc)
	}
	return out, rows.Err()
}

func (s *Store) ListAuditLogs(ctx context.Context, user *User, f AuditFilter) ([]ToolCallRecord, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	var conds []string
	var args []any

	if user.Role != "admin" {
		conds = append(conds, `(d.owner_id = ? OR EXISTS (SELECT 1 FROM device_grants g WHERE g.device_id = t.device_id AND g.user_id = ?))`)
		args = append(args, user.ID, user.ID)
	}
	if f.DeviceID != "" {
		conds = append(conds, `t.device_id = ?`)
		args = append(args, f.DeviceID)
	}
	if f.Status != "" {
		conds = append(conds, `t.status = ?`)
		args = append(args, f.Status)
	}
	if f.Tool != "" {
		conds = append(conds, `t.tool = ?`)
		args = append(args, f.Tool)
	}

	query := `
		SELECT t.id, t.session_id, t.device_id, COALESCE(d.name, ''), t.user_id, COALESCE(u.username, ''),
		       t.tool, t.args_json, t.args_hash, t.risk_level, t.status, t.approval_id,
		       t.output_text, t.exit_code, t.error_text, t.started_at, t.finished_at, t.created_at
		FROM tool_calls t
		LEFT JOIN devices d ON d.id = t.device_id
		LEFT JOIN users u ON u.id = t.user_id
	`
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY t.created_at DESC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	rows, err := s.db.QueryContext(ctx, s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ToolCallRecord
	for rows.Next() {
		tc, err := scanToolCall(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *tc)
	}
	return out, rows.Err()
}

func scanToolCall(sc scanner) (*ToolCallRecord, error) {
	var tc ToolCallRecord
	var argsStr, risk string
	var exitCode sql.NullInt64
	err := sc.Scan(&tc.ID, &tc.SessionID, &tc.DeviceID, &tc.DeviceName, &tc.UserID, &tc.Username,
		&tc.Tool, &argsStr, &tc.ArgsHash, &risk, &tc.Status, &tc.ApprovalID,
		&tc.OutputText, &exitCode, &tc.ErrorText, &tc.StartedAt, &tc.FinishedAt, &tc.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	tc.Args = json.RawMessage(argsStr)
	tc.RiskLevel = proto.RiskLevel(risk)
	if exitCode.Valid {
		v := int(exitCode.Int64)
		tc.ExitCode = &v
	}
	return &tc, nil
}

// ---------- Approvals ----------

func (s *Store) CreateApproval(ctx context.Context, a *Approval) error {
	if a.CreatedAt == 0 {
		a.CreatedAt = time.Now().UnixMilli()
	}
	argsStr := "{}"
	if len(a.Args) > 0 {
		argsStr = string(a.Args)
	}
	_, err := s.db.ExecContext(ctx, s.q(`
		INSERT INTO approvals (id, call_id, session_id, device_id, requested_by, tool, args_json, args_hash, risk_level, reason, require_local, state, decided_by, decided_channel, decided_at, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', '', '', 0, ?, ?)
	`), a.ID, a.CallID, a.SessionID, a.DeviceID, a.RequestedBy, a.Tool, argsStr, a.ArgsHash, string(a.RiskLevel), a.Reason, a.RequireLocal, a.ExpiresAt, a.CreatedAt)
	return err
}

func (s *Store) GetApproval(ctx context.Context, id string) (*Approval, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT a.id, a.call_id, a.session_id, a.device_id, COALESCE(d.name, ''), a.requested_by, COALESCE(u.username, ''),
		       a.tool, a.args_json, a.args_hash, a.risk_level, a.reason, a.require_local,
		       a.state, a.decided_by, a.decided_channel, a.decided_at, a.expires_at, a.created_at
		FROM approvals a
		LEFT JOIN devices d ON d.id = a.device_id
		LEFT JOIN users u ON u.id = a.requested_by
		WHERE a.id = ?
	`), id)
	return scanApproval(row)
}

func (s *Store) ListApprovalsForUser(ctx context.Context, user *User, state string) ([]Approval, error) {
	return s.ApprovalsWithTarget(ctx, user, state, "")
}

func (s *Store) ApprovalsWithTarget(ctx context.Context, user *User, state, target string) ([]Approval, error) {
	var conds []string
	var args []any
	if user.Role != "admin" {
		conds = append(conds, `(d.owner_id = ? OR EXISTS (SELECT 1 FROM device_grants g WHERE g.device_id = a.device_id AND g.user_id = ?))`)
		args = append(args, user.ID, user.ID)
	}
	if state != "" {
		conds = append(conds, `a.state = ?`)
		args = append(args, state)
	}
	query := `
		SELECT a.id, a.call_id, a.session_id, a.device_id, COALESCE(d.name, ''), a.requested_by, COALESCE(u.username, ''),
		       a.tool, a.args_json, a.args_hash, a.risk_level, a.reason, a.require_local,
		       a.state, a.decided_by, a.decided_channel, a.decided_at, a.expires_at, a.created_at
		FROM approvals a
		LEFT JOIN devices d ON d.id = a.device_id
		LEFT JOIN users u ON u.id = a.requested_by
	`
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	if target != "" {
		query += " ORDER BY CASE WHEN a.id = ? THEN 0 ELSE 1 END, a.created_at DESC LIMIT 101"
		args = append(args, target)
	} else {
		query += " ORDER BY a.created_at DESC LIMIT 100"
	}

	rows, err := s.db.QueryContext(ctx, s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Approval
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// DecideApproval atomically resolves a pending approval (first-writer-wins across phone and tray).
func (s *Store) DecideApproval(ctx context.Context, id string, state proto.ApprovalState, decidedBy, channel string, nowMS int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, s.q(`
		UPDATE approvals
		SET state = ?, decided_by = ?, decided_channel = ?, decided_at = ?
		WHERE id = ? AND state = 'pending' AND expires_at > ?
	`), string(state), decidedBy, channel, nowMS, id, nowMS)
	if err != nil {
		return false, err
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return aff == 1, nil
}

func (s *Store) ExpirePendingApprovals(ctx context.Context, nowMS int64) (int64, error) {
	res, err := s.db.ExecContext(ctx, s.q(`
		UPDATE approvals SET state = 'expired', decided_channel = 'system', decided_at = ?
		WHERE state = 'pending' AND expires_at <= ?
	`), nowMS, nowMS)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanApproval(sc scanner) (*Approval, error) {
	var a Approval
	var argsStr, risk, state string
	err := sc.Scan(&a.ID, &a.CallID, &a.SessionID, &a.DeviceID, &a.DeviceName, &a.RequestedBy, &a.RequesterName,
		&a.Tool, &argsStr, &a.ArgsHash, &risk, &a.Reason, &a.RequireLocal,
		&state, &a.DecidedBy, &a.DecidedChannel, &a.DecidedAt, &a.ExpiresAt, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.Args = json.RawMessage(argsStr)
	a.RiskLevel = proto.RiskLevel(risk)
	a.State = proto.ApprovalState(state)
	return &a, nil
}

// ---------- Model Profiles (vLLM / OpenAI-compatible) ----------

const modelColumns = `id, name, provider, base_url, api_key_enc, model, temperature, max_tokens, system_prompt, is_default, created_by, created_at, updated_at, endpoint_id, endpoint_name, reasoning_effort, reasoning_hint`

func (s *Store) ListModelProfiles(ctx context.Context) ([]ModelProfile, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT `+modelColumns+`
		FROM model_profiles
		ORDER BY is_default DESC, updated_at DESC, id
	`))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModelProfile
	for rows.Next() {
		mp, err := scanModelProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *mp)
	}
	return out, rows.Err()
}

func (s *Store) GetModelProfile(ctx context.Context, id string) (*ModelProfile, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT `+modelColumns+`
		FROM model_profiles WHERE id = ?
	`), id)
	return scanModelProfile(row)
}

func (s *Store) GetDefaultModelProfile(ctx context.Context) (*ModelProfile, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT `+modelColumns+`
		FROM model_profiles
		ORDER BY is_default DESC, updated_at DESC, id
		LIMIT 1
	`))
	return scanModelProfile(row)
}

func (s *Store) CreateModelProfile(ctx context.Context, mp *ModelProfile) error {
	now := time.Now().UnixMilli()
	if mp.CreatedAt == 0 {
		mp.CreatedAt = now
	}
	mp.UpdatedAt = now
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var cnt int
	_ = tx.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM model_profiles`)).Scan(&cnt)
	if cnt == 0 {
		mp.IsDefault = true
	}
	if mp.IsDefault {
		if _, err := tx.ExecContext(ctx, s.q(`UPDATE model_profiles SET is_default = ?`), false); err != nil {
			return err
		}
	}
	if err := s.insertModel(ctx, tx, mp); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) insertModel(ctx context.Context, tx *sql.Tx, mp *ModelProfile) error {
	if mp.ReasoningEffort == "" {
		mp.ReasoningEffort = "auto"
	}
	_, err := tx.ExecContext(ctx, s.q(`INSERT INTO model_profiles (`+modelColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		mp.ID, mp.Name, mp.Provider, mp.BaseURL, mp.APIKeyEnc, mp.Model, mp.Temperature, mp.MaxTokens, mp.SystemPrompt, mp.IsDefault, mp.CreatedBy, mp.CreatedAt, mp.UpdatedAt, mp.EndpointID, mp.EndpointName, mp.ReasoningEffort, mp.ReasoningHint)
	return err
}

func (s *Store) UpdateModelProfile(ctx context.Context, mp *ModelProfile) error {
	mp.UpdatedAt = time.Now().UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if mp.IsDefault {
		if _, err := tx.ExecContext(ctx, s.q(`UPDATE model_profiles SET is_default = ?`), false); err != nil {
			return err
		}
	}
	if err := s.updateModel(ctx, tx, mp); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) updateModel(ctx context.Context, tx *sql.Tx, mp *ModelProfile) error {
	res, err := tx.ExecContext(ctx, s.q(`UPDATE model_profiles SET name=?, provider=?, base_url=?, api_key_enc=?, model=?, temperature=?, max_tokens=?, system_prompt=?, is_default=?, updated_at=?, endpoint_id=?, endpoint_name=?, reasoning_effort=?, reasoning_hint=? WHERE id=?`),
		mp.Name, mp.Provider, mp.BaseURL, mp.APIKeyEnc, mp.Model, mp.Temperature, mp.MaxTokens, mp.SystemPrompt, mp.IsDefault, mp.UpdatedAt, mp.EndpointID, mp.EndpointName, mp.ReasoningEffort, mp.ReasoningHint, mp.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	return nil
}

// SaveModelEndpoint commits the whole selection together and keeps existing profile IDs stable.
func (s *Store) SaveModelEndpoint(ctx context.Context, before, selected []ModelProfile) error {
	if len(selected) == 0 {
		return ErrConflict
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM model_profiles`).Scan(&count); err != nil {
		return err
	}
	old := map[string]ModelProfile{}
	for _, m := range before {
		var version int64
		var active bool
		if err := tx.QueryRowContext(ctx, s.q(`SELECT updated_at,is_default FROM model_profiles WHERE id=?`), m.ID).Scan(&version, &active); err != nil || version != m.UpdatedAt || active != m.IsDefault {
			return ErrConflict
		}
		old[m.ID] = m
	}
	if count == 0 {
		selected[0].IsDefault = true
		for i := 1; i < len(selected); i++ {
			if selected[i].IsDefault {
				selected[0].IsDefault = false
			}
		}
	}
	for _, m := range selected {
		if m.IsDefault {
			if _, err := tx.ExecContext(ctx, s.q(`UPDATE model_profiles SET is_default=? WHERE is_default=?`), false, true); err != nil {
				return err
			}
			break
		}
	}
	now := time.Now().UnixMilli()
	for i := range selected {
		m := &selected[i]
		if prev, ok := old[m.ID]; ok {
			m.UpdatedAt = max(now, prev.UpdatedAt+1)
			delete(old, m.ID)
			err = s.updateModel(ctx, tx, m)
		} else {
			m.CreatedAt, m.UpdatedAt = now, now
			err = s.insertModel(ctx, tx, m)
		}
		if err != nil {
			return err
		}
	}
	for id := range old {
		if _, err := tx.ExecContext(ctx, s.q(`DELETE FROM model_profiles WHERE id=?`), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) SetDefaultModelProfile(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var exists int
	if err := tx.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM model_profiles WHERE id = ?`), id).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, s.q(`UPDATE model_profiles SET is_default = ?`), false); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, s.q(`UPDATE model_profiles SET is_default = ?, updated_at = ? WHERE id = ?`), true, time.Now().UnixMilli(), id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteModelProfile(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM model_profiles WHERE id = ?`), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) PairingCodeValid(ctx context.Context, codeHash string, nowMS int64) bool {
	var usedAt, expiresAt int64
	err := s.db.QueryRowContext(ctx, s.q(`
		SELECT used_at, expires_at FROM pairing_codes WHERE code_hash = ?
	`), codeHash).Scan(&usedAt, &expiresAt)
	return err == nil && usedAt == 0 && expiresAt > nowMS
}

func scanModelProfile(sc scanner) (*ModelProfile, error) {
	var mp ModelProfile
	err := sc.Scan(&mp.ID, &mp.Name, &mp.Provider, &mp.BaseURL, &mp.APIKeyEnc, &mp.Model,
		&mp.Temperature, &mp.MaxTokens, &mp.SystemPrompt, &mp.IsDefault, &mp.CreatedBy, &mp.CreatedAt, &mp.UpdatedAt, &mp.EndpointID, &mp.EndpointName, &mp.ReasoningEffort, &mp.ReasoningHint)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	mp.HasAPIKey = mp.APIKeyEnc != ""
	return &mp, nil
}

// ---------- Agent Skills ----------

func (s *Store) ListAgentSkills(ctx context.Context) ([]AgentSkill, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT id, name, description, content, source, source_uri, enabled, created_by, created_at, updated_at
		FROM agent_skills ORDER BY enabled DESC, name ASC
	`))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentSkill
	for rows.Next() {
		sk, err := scanAgentSkill(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sk)
	}
	return out, rows.Err()
}

func (s *Store) ListEnabledAgentSkills(ctx context.Context) ([]AgentSkill, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT id, name, description, content, source, source_uri, enabled, created_by, created_at, updated_at
		FROM agent_skills WHERE enabled = ? ORDER BY name ASC
	`), true)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AgentSkill
	for rows.Next() {
		sk, err := scanAgentSkill(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sk)
	}
	return out, rows.Err()
}

func (s *Store) GetAgentSkill(ctx context.Context, id string) (*AgentSkill, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT id, name, description, content, source, source_uri, enabled, created_by, created_at, updated_at
		FROM agent_skills WHERE id = ?
	`), id)
	return scanAgentSkill(row)
}

func (s *Store) GetAgentSkillByName(ctx context.Context, name string) (*AgentSkill, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT id, name, description, content, source, source_uri, enabled, created_by, created_at, updated_at
		FROM agent_skills WHERE name = ?
	`), name)
	return scanAgentSkill(row)
}

func (s *Store) CreateAgentSkill(ctx context.Context, sk *AgentSkill) error {
	now := time.Now().UnixMilli()
	if sk.CreatedAt == 0 {
		sk.CreatedAt = now
	}
	sk.UpdatedAt = now
	if sk.Source == "" {
		sk.Source = "manual"
	}
	_, err := s.db.ExecContext(ctx, s.q(`
		INSERT INTO agent_skills (id, name, description, content, source, source_uri, enabled, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), sk.ID, sk.Name, sk.Description, sk.Content, sk.Source, sk.SourceURI, sk.Enabled, sk.CreatedBy, sk.CreatedAt, sk.UpdatedAt)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) UpdateAgentSkill(ctx context.Context, sk *AgentSkill) error {
	sk.UpdatedAt = time.Now().UnixMilli()
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE agent_skills
		SET name = ?, description = ?, content = ?, source = ?, source_uri = ?, enabled = ?, updated_at = ?
		WHERE id = ?
	`), sk.Name, sk.Description, sk.Content, sk.Source, sk.SourceURI, sk.Enabled, sk.UpdatedAt, sk.ID)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) UpsertAgentSkillByName(ctx context.Context, sk *AgentSkill) error {
	existing, err := s.GetAgentSkillByName(ctx, sk.Name)
	if err == nil && existing != nil {
		sk.ID = existing.ID
		sk.CreatedAt = existing.CreatedAt
		sk.CreatedBy = existing.CreatedBy
		return s.UpdateAgentSkill(ctx, sk)
	}
	return s.CreateAgentSkill(ctx, sk)
}

func (s *Store) DeleteAgentSkill(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM agent_skills WHERE id = ?`), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanAgentSkill(sc scanner) (*AgentSkill, error) {
	var sk AgentSkill
	err := sc.Scan(&sk.ID, &sk.Name, &sk.Description, &sk.Content, &sk.Source, &sk.SourceURI,
		&sk.Enabled, &sk.CreatedBy, &sk.CreatedAt, &sk.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sk, nil
}

// ---------- MCP Servers ----------

func (s *Store) ListMCPServers(ctx context.Context) ([]MCPServer, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT id, name, transport, url, headers_enc, command, args_json, env_enc,
		       enabled, tool_count, last_status, last_error, last_sync_at, created_by, created_at, updated_at
		FROM mcp_servers ORDER BY enabled DESC, name ASC
	`))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MCPServer
	for rows.Next() {
		srv, err := scanMCPServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *srv)
	}
	return out, rows.Err()
}

func (s *Store) ListEnabledMCPServers(ctx context.Context) ([]MCPServer, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`
		SELECT id, name, transport, url, headers_enc, command, args_json, env_enc,
		       enabled, tool_count, last_status, last_error, last_sync_at, created_by, created_at, updated_at
		FROM mcp_servers WHERE enabled = ? ORDER BY name ASC
	`), true)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MCPServer
	for rows.Next() {
		srv, err := scanMCPServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *srv)
	}
	return out, rows.Err()
}

func (s *Store) GetMCPServer(ctx context.Context, id string) (*MCPServer, error) {
	row := s.db.QueryRowContext(ctx, s.q(`
		SELECT id, name, transport, url, headers_enc, command, args_json, env_enc,
		       enabled, tool_count, last_status, last_error, last_sync_at, created_by, created_at, updated_at
		FROM mcp_servers WHERE id = ?
	`), id)
	return scanMCPServer(row)
}

func (s *Store) CreateMCPServer(ctx context.Context, srv *MCPServer) error {
	now := time.Now().UnixMilli()
	if srv.CreatedAt == 0 {
		srv.CreatedAt = now
	}
	srv.UpdatedAt = now
	if srv.Args == nil {
		srv.Args = []string{}
	}
	argsJSON, _ := json.Marshal(srv.Args)
	_, err := s.db.ExecContext(ctx, s.q(`
		INSERT INTO mcp_servers (id, name, transport, url, headers_enc, command, args_json, env_enc,
		                         enabled, tool_count, last_status, last_error, last_sync_at, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), srv.ID, srv.Name, srv.Transport, srv.URL, srv.HeadersEnc, srv.Command, string(argsJSON), srv.EnvEnc,
		srv.Enabled, srv.ToolCount, srv.LastStatus, srv.LastError, srv.LastSyncAt, srv.CreatedBy, srv.CreatedAt, srv.UpdatedAt)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) UpdateMCPServer(ctx context.Context, srv *MCPServer) error {
	srv.UpdatedAt = time.Now().UnixMilli()
	if srv.Args == nil {
		srv.Args = []string{}
	}
	argsJSON, _ := json.Marshal(srv.Args)
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE mcp_servers
		SET name = ?, transport = ?, url = ?, headers_enc = ?, command = ?, args_json = ?, env_enc = ?,
		    enabled = ?, tool_count = ?, last_status = ?, last_error = ?, last_sync_at = ?, updated_at = ?
		WHERE id = ?
	`), srv.Name, srv.Transport, srv.URL, srv.HeadersEnc, srv.Command, string(argsJSON), srv.EnvEnc,
		srv.Enabled, srv.ToolCount, srv.LastStatus, srv.LastError, srv.LastSyncAt, srv.UpdatedAt, srv.ID)
	if isUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func (s *Store) UpdateMCPServerStatus(ctx context.Context, id string, toolCount int, status, lastErr string, syncAt int64) error {
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE mcp_servers SET tool_count = ?, last_status = ?, last_error = ?, last_sync_at = ?, updated_at = ?
		WHERE id = ?
	`), toolCount, status, lastErr, syncAt, syncAt, id)
	return err
}

func (s *Store) DeleteMCPServer(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, s.q(`DELETE FROM mcp_servers WHERE id = ?`), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanMCPServer(sc scanner) (*MCPServer, error) {
	var srv MCPServer
	var argsStr string
	err := sc.Scan(&srv.ID, &srv.Name, &srv.Transport, &srv.URL, &srv.HeadersEnc,
		&srv.Command, &argsStr, &srv.EnvEnc, &srv.Enabled, &srv.ToolCount,
		&srv.LastStatus, &srv.LastError, &srv.LastSyncAt, &srv.CreatedBy, &srv.CreatedAt, &srv.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if argsStr != "" {
		_ = json.Unmarshal([]byte(argsStr), &srv.Args)
	}
	if srv.Args == nil {
		srv.Args = []string{}
	}
	srv.HasHeaders = srv.HeadersEnc != ""
	srv.HasEnv = srv.EnvEnc != ""
	return &srv, nil
}

// ---------- Memory Config (OpenViking) ----------

func DefaultMemoryConfig() *MemoryConfig {
	return &MemoryConfig{
		ID:              "default",
		Provider:        "openviking",
		Enabled:         false,
		AutoRecall:      true,
		AutoSave:        true,
		RecallLimit:     5,
		RecallMaxTokens: 1500,
		SyncSkills:      false,
	}
}

func (s *Store) GetMemoryConfig(ctx context.Context) (*MemoryConfig, error) {
	var mc MemoryConfig
	err := s.db.QueryRowContext(ctx, s.q(`
		SELECT id, provider, enabled, base_url, account, api_key_enc,
		       auto_recall, auto_save, recall_limit, recall_max_tokens, sync_skills, updated_by, updated_at
		FROM memory_config WHERE id = 'default'
	`)).Scan(&mc.ID, &mc.Provider, &mc.Enabled, &mc.BaseURL, &mc.Account, &mc.APIKeyEnc,
		&mc.AutoRecall, &mc.AutoSave, &mc.RecallLimit, &mc.RecallMaxTokens, &mc.SyncSkills, &mc.UpdatedBy, &mc.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultMemoryConfig(), nil
	}
	if err != nil {
		return nil, err
	}
	if mc.RecallLimit <= 0 {
		mc.RecallLimit = 5
	}
	if mc.RecallMaxTokens <= 0 {
		mc.RecallMaxTokens = 1500
	}
	mc.HasAPIKey = mc.APIKeyEnc != ""
	return &mc, nil
}

func (s *Store) SaveMemoryConfig(ctx context.Context, mc *MemoryConfig) error {
	mc.ID = "default"
	if mc.Provider == "" {
		mc.Provider = "openviking"
	}
	if mc.RecallLimit <= 0 {
		mc.RecallLimit = 5
	}
	if mc.RecallLimit > 20 {
		mc.RecallLimit = 20
	}
	if mc.RecallMaxTokens <= 0 {
		mc.RecallMaxTokens = 1500
	}
	if mc.RecallMaxTokens > 16000 {
		mc.RecallMaxTokens = 16000
	}
	mc.UpdatedAt = time.Now().UnixMilli()

	// Upsert works uniformly across SQLite and PostgreSQL.
	var exists int
	_ = s.db.QueryRowContext(ctx, s.q(`SELECT COUNT(*) FROM memory_config WHERE id = 'default'`)).Scan(&exists)
	if exists == 0 {
		_, err := s.db.ExecContext(ctx, s.q(`
			INSERT INTO memory_config (id, provider, enabled, base_url, account, api_key_enc,
			                           auto_recall, auto_save, recall_limit, recall_max_tokens, sync_skills, updated_by, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`), mc.ID, mc.Provider, mc.Enabled, mc.BaseURL, mc.Account, mc.APIKeyEnc,
			mc.AutoRecall, mc.AutoSave, mc.RecallLimit, mc.RecallMaxTokens, mc.SyncSkills, mc.UpdatedBy, mc.UpdatedAt)
		return err
	}
	_, err := s.db.ExecContext(ctx, s.q(`
		UPDATE memory_config
		SET provider = ?, enabled = ?, base_url = ?, account = ?, api_key_enc = ?,
		    auto_recall = ?, auto_save = ?, recall_limit = ?, recall_max_tokens = ?, sync_skills = ?, updated_by = ?, updated_at = ?
		WHERE id = 'default'
	`), mc.Provider, mc.Enabled, mc.BaseURL, mc.Account, mc.APIKeyEnc,
		mc.AutoRecall, mc.AutoSave, mc.RecallLimit, mc.RecallMaxTokens, mc.SyncSkills, mc.UpdatedBy, mc.UpdatedAt)
	return err
}
