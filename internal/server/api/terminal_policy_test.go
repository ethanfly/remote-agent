package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
	"github.com/go-chi/chi/v5"
)

func TestTerminalPolicyAudit(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	owner := &store.User{ID: "alice", Username: "alice"}
	if err = db.CreateUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	_, err = db.RawDB().ExecContext(ctx, `INSERT INTO devices (id,owner_id,name,hostname,os,arch,version,shell,token_hash,allowed_roots_json,policy_json,status,paused,last_seen_at,created_at,revoked_at) VALUES ('dev','alice','pc','','windows','amd64','','','fixture','["*"]','{}','offline',0,0,1,0)`)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{store: db, hub: hub.New(db, "test", nil)}
	router := chi.NewRouter()
	router.Patch("/devices/{id}", srv.handleUpdateDevice)
	patch := func(user *store.User, target, root string, want int) {
		t.Helper()
		policy := proto.DefaultDevicePolicy()
		policy.FullControl = true
		policy.TerminalOwner = target
		data, _ := json.Marshal(map[string]any{"policy": policy, "allowed_roots": []string{root}})
		req := httptest.NewRequestWithContext(context.WithValue(ctx, ctxUserKey, user), http.MethodPatch, "/devices/dev", bytes.NewReader(data))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("got %d want %d: %s", w.Code, want, w.Body.String())
		}
	}
	admin := &store.User{ID: "bob", Role: "admin"}
	patch(admin, "alice", "*", 403)
	patch(owner, "bob", "*", 403)
	patch(owner, "alice", "restricted", 403)
	old, err := db.GetDeviceByID(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	patch(owner, "alice", "*", 200)
	patch(owner, "alice", "*", 200)
	patch(admin, "", "*", 403)
	if err = db.UpdateDeviceConfig(ctx, old, "old", old.AllowedRoots, old.Policy, nil); err != store.ErrConflict {
		t.Fatalf("stale write: %v", err)
	}
	patch(owner, "alice", "restricted", 200)
	beforeRoots, err := db.GetDeviceByID(ctx, "dev")
	if err != nil {
		t.Fatal(err)
	}
	patch(owner, "", "narrower", 200)
	if err := db.UpdateDeviceConfig(ctx, beforeRoots, "stale", beforeRoots.AllowedRoots, beforeRoots.Policy, nil); err != store.ErrConflict {
		t.Fatalf("stale roots: %v", err)
	}
	rows, err := db.ListAuditLogs(ctx, owner, store.AuditFilter{Tool: "terminal.policy"})
	if err != nil || len(rows) != 2 {
		t.Fatalf("audit: %v %v", rows, err)
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[string(row.Args)] = true
	}
	if !seen[`{"enabled":true}`] || !seen[`{"enabled":false}`] {
		t.Fatal(seen)
	}
	_, err = db.RawDB().ExecContext(ctx, `CREATE TRIGGER fail_audit BEFORE INSERT ON tool_calls BEGIN SELECT RAISE(ABORT,'offline'); END`)
	if err != nil {
		t.Fatal(err)
	}
	patch(owner, "alice", "*", 500)
	latest, err := db.GetDeviceByID(ctx, "dev")
	if err != nil || latest.Policy.TerminalOwner != "" || latest.AllowedRoots[0] != "narrower" {
		t.Fatalf("rollback: %v %v", latest, err)
	}
}
