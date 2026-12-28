package api

import (
	"github.com/ethanfly/remote-agent/internal/store"
	"path/filepath"
	"testing"
	"time"
)

func TestScheduleCalendar(t *testing.T) {
	for _, c := range []struct {
		zone, at, utc, date string
		week, exact         bool
	}{
		{"Asia/Shanghai", "08:00", "2026-12-28T00:00:00Z", "2026-12-28", true, true},
		{"Asia/Shanghai", "08:00", "2026-12-27T00:00:00Z", "2026-12-25", true, false},
		{"America/New_York", "01:30", "2026-11-01T05:30:00Z", "2026-11-01", false, true},
		{"America/New_York", "01:30", "2026-11-01T06:30:00Z", "2026-11-01", false, true},
		{"America/New_York", "02:30", "2026-03-08T07:00:00Z", "2026-03-08", false, false},
		{"bad/zone", "10:00", "2026-12-28T00:00:00Z", "", false, false},
	} {
		now, _ := time.Parse(time.RFC3339, c.utc)
		date, exact := latestSlot(store.Schedule{Zone: c.zone, At: c.at, Weekdays: c.week}, now)
		if date != c.date || exact != c.exact {
			t.Fatal(c, date, exact)
		}
	}
}
func TestScheduleRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	open := func() *store.Store {
		db, e := store.Open(t.Context(), path)
		if e != nil {
			t.Fatal(e)
		}
		return db
	}
	s := Server{store: open()}
	a := store.Schedule{ID: "a", Enabled: true, Zone: "UTC", At: "08:00", Steps: []store.WorkflowStep{{Session: "s", Kind: "test"}}}
	if e := s.store.SaveSchedule("alice", a, false, nil); e != nil {
		t.Fatal(e)
	}
	a.Revision = 1
	now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	if s.enqueueSlot("alice", a, now) {
		t.Fatal("missed must skip")
	}
	items, _ := s.store.Schedules("alice")
	a = items[0]
	if a.History[0].Task != "" {
		t.Fatal(a)
	}
	a.CatchUp = true
	now = now.AddDate(0, 0, 4)
	if !s.enqueueSlot("alice", a, now) || s.enqueueSlot("alice", a, now) {
		t.Fatal("stale enqueue")
	}
	s.store.Close()
	s.store = open()
	defer s.store.Close()
	items, _ = s.store.Schedules("alice")
	if s.enqueueSlot("alice", items[0], now) {
		t.Fatal("restart replay")
	}
	tasks, e := s.store.Tasks("alice", "", "")
	if e != nil || len(tasks) != 1 {
		t.Fatal(e, tasks)
	}
	if e = s.store.SaveSchedule("bob", items[0], true, nil); e == nil {
		t.Fatal("cross tenant")
	}
	if taskTransition(tasks[0].State, "cancel") != "cancelled" {
		t.Fatal("cancel")
	}
}
func TestScheduleDependencies(t *testing.T) {
	task := store.Task{Session: "a", Total: 4, Plan: make([]store.TaskStep, 4), Input: store.TaskInput{Workflow: []store.WorkflowStep{{Continue: true}, {Depends: 1}, {Depends: 2}, {Session: "b"}}}}
	state, _ := advanceFlow(&task, "failed")
	if state != "queued" || task.Session != "b" || task.Done != 3 || !task.Plan[2].Skipped {
		t.Fatal(task)
	}
	if state, _ = advanceFlow(&task, ""); state != "failed" {
		t.Fatal("hidden failure")
	}
	task.Done = 0
	task.Input.Workflow[0].Continue = false
	if state, _ = advanceFlow(&task, "failed"); state != "failed" || task.Done != 0 {
		t.Fatal("must stop")
	}
}
