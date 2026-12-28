package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethanfly/remote-agent/migrations"
	"github.com/ethanfly/remote-agent/proto"
)

func TestSQLite14BackupUpgradeRollback(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	live := filepath.Join(dir, "live.db")
	backup := filepath.Join(dir, "before's.db")
	openRaw := func(path string) *sql.DB {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	old := openRaw(live)
	// The embedded base schema matches eb14d8d. Open adds the newer tables and columns.
	if err := runSchema(ctx, old, migrations.SQLiteSchema); err != nil {
		t.Fatal(err)
	}
	_, err := old.Exec(`INSERT INTO users VALUES ('a','alice','Alice','','user','',0,1),('b','bob','Bob','','user','',0,1);
	INSERT INTO devices(id,owner_id,name,token_hash,created_at) VALUES('d','a','PC','',1);
	INSERT INTO device_grants VALUES('d','b','viewer','a',1);
	INSERT INTO chat_sessions VALUES('s','a','d','历史',1,1);
	INSERT INTO messages(id,session_id,role,content,created_at) VALUES('m','s','user','旧消息',1);`)
	if err != nil {
		t.Fatal(err)
	}
	source := &Store{db: old, dialect: "sqlite"}
	if err := source.BackupSQLite(ctx, backup); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	checkUpgrade := func(path string) *Store {
		s, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		cs, err := s.GetChatSession(ctx, "s")
		if err != nil || cs == nil || cs.Title != "历史" || cs.Project != nil {
			t.Fatalf("session: %+v %v", cs, err)
		}
		msgs, err := s.ListMessages(ctx, "s")
		if err != nil || len(msgs) != 1 || msgs[0].Content != "旧消息" || len(msgs[0].Trace) != 0 {
			t.Fatalf("messages: %+v %v", msgs, err)
		}
		d, err := s.GetDeviceByID(ctx, "d")
		if err != nil || d == nil || d.OwnerID != "a" {
			t.Fatal("device", err)
		}
		u, err := s.GetUserByID(ctx, "b")
		if err != nil {
			t.Fatal(err)
		}
		if role, ok := s.GetUserDeviceRole(ctx, u, d); !ok || role != proto.RoleViewer {
			t.Fatal("viewer grant", role)
		}
		return s
	}
	up := checkUpgrade(live)
	if err := up.SetPrice(ctx, "a", "model", Price{Input: 2}); err != nil {
		t.Fatal(err)
	}
	if err := up.BackupSQLite(ctx, backup); !errors.Is(err, os.ErrExist) {
		t.Fatal("collision", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	partial := filepath.Join(dir, "partial.db")
	if err := up.BackupSQLite(cancelled, partial); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel", err)
	}
	if _, err := os.Stat(partial); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial backup", err)
	}
	if err := up.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(backup)
	if err != nil || !bytes.Equal(before, data) {
		t.Fatal("snapshot changed", err)
	}
	restored := filepath.Join(dir, "restored.db")
	if err := os.WriteFile(restored, data, 0600); err != nil {
		t.Fatal(err)
	}
	raw := openRaw(restored)
	var integrity, content string
	var additions int
	if err := raw.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatal(integrity, err)
	}
	if err := raw.QueryRow("SELECT content FROM messages WHERE id='m'").Scan(&content); err != nil || content != "旧消息" {
		t.Fatal(content, err)
	}
	if err := raw.QueryRow("SELECT count(*) FROM sqlite_master WHERE name IN ('model_prices','background_tasks')").Scan(&additions); err != nil || additions != 0 {
		t.Fatal(additions, err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	again := checkUpgrade(restored)
	if prices, err := again.Prices(ctx, "a"); err != nil || len(prices) != 0 {
		t.Fatal("post-upgrade data survived rollback", err)
	}
}

func TestUpgrade18SQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	_, err = old.Exec(`CREATE TABLE background_tasks(id TEXT PRIMARY KEY,owner_id TEXT NOT NULL,state TEXT NOT NULL,created BIGINT NOT NULL,revision BIGINT NOT NULL,details TEXT NOT NULL,payload TEXT NOT NULL);
 INSERT INTO background_tasks VALUES('old','alice','completed',1,1,'{"ID":"old","Total":1,"State":"completed"}','{}')`)
	if err != nil {
		t.Fatal(err)
	}
	if err = old.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		db, err := Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		rows, err := db.Tasks("alice", "", "old")
		if err != nil || len(rows) != 1 || rows[0].State != "completed" || len(rows[0].Plan) != 1 {
			t.Fatal(rows, err)
		}
		if i == 0 {
			if err = db.SaveSchedule("alice", Schedule{ID: "daily", Enabled: true}, false, nil); err != nil {
				t.Fatal(err)
			}
			if err = db.SetPrice(t.Context(), "alice", "m", Price{Input: 2}); err != nil {
				t.Fatal(err)
			}
		}
		items, err := db.Schedules("alice")
		if err != nil || len(items) != 1 || items[0].ID != "daily" {
			t.Fatal(items, err)
		}
		prices, err := db.Prices(t.Context(), "alice")
		if err != nil || prices["m"].Input != 2 {
			t.Fatal(prices, err)
		}
		if err = db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
