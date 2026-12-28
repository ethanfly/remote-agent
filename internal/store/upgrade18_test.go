package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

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
