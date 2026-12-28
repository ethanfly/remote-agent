package api

import (
	"context"
	"github.com/ethanfly/remote-agent/internal/store"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScheduleCalendar(t *testing.T) {
	for _, c := range []struct {
		zone, at, utc, date string
		week, exact         bool
	}{
		{"America/Sao_Paulo", "09:00", "2018-11-05T02:30:00Z", "2018-11-04", false, false},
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

func TestServiceSignals(t *testing.T) {
	unexpected := func(string) string { t.Fatal("unexpected analysis"); return "" }
	for _, raw := range []string{"", `{"stdout":"UP secret"}`, `{"stdout":"DOWN","truncated":true}`, `{"stdout":"DOWN","stderr":"error"}`} {
		var step store.TaskStep
		if inspectService(t.Context(), []byte(raw), &step, true, unexpected) == "" || step.Health != "" {
			t.Fatal(raw)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var step store.TaskStep
	raw := []byte(`{"stdout":"DOWN"}`)
	if inspectService(ctx, raw, &step, true, unexpected) == "" || step.Health != "" {
		t.Fatal(step)
	}
	if inspectService(t.Context(), raw, &step, false, unexpected) == "" || step.Health != "down" {
		t.Fatal(step)
	}
}
func TestServiceConcurrentRecovery(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "parallel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	start := make(chan struct{})
	results := make(chan string, 2)
	for i, id := range []string{"down", "up1", "up2"} {
		task := store.Task{ID: id, ScheduleID: "daily", Owner: "alice", Created: int64(i + 1), Plan: make([]store.TaskStep, 1), Input: store.TaskInput{Workflow: []store.WorkflowStep{{Kind: "health"}}}}
		if err := db.SaveTask(&task, "running", "start"); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			task.Plan[0].Health = "down"
			if err := db.SaveTask(&task, "failed", "end"); err != nil {
				t.Fatal(err)
			}
			continue
		}
		go func() {
			<-start
			task.Plan[0].Health = "up"
			if err := db.SaveTask(&task, "completed", "end"); err != nil {
				t.Error(err)
			}
			results <- taskEvent(task)
		}()
	}
	close(start)
	if a, b := <-results, <-results; a+b != "recovered" {
		t.Fatal(a, b)
	}
}

func TestServiceRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	for _, c := range []struct {
		id, user, health, event string
		at                      int64
	}{
		{"a", "alice", "down", "down", 100000000}, {"b", "bob", "up", "", 100000001}, {"c", "alice", "up", "", 1}, {"d", "alice", "up", "recovered", 100000002}, {"e", "alice", "up", "", 100000003},
	} {
		db, err := store.Open(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		task := store.Task{ID: c.id, ScheduleID: "probe", Owner: c.user, Created: c.at, Plan: make([]store.TaskStep, 1), Input: store.TaskInput{Workflow: []store.WorkflowStep{{Kind: "health"}}}}
		if err := db.SaveTask(&task, "running", "start"); err != nil {
			t.Fatal(err)
		}
		task.Plan[0].Health = c.health
		state := "completed"
		if c.health == "down" {
			state = "failed"
		}
		duplicate := task
		if err := db.SaveTask(&task, state, "end"); err != nil || taskEvent(task) != c.event {
			t.Fatal(err, task)
		}
		if db.SaveTask(&duplicate, state, "end") == nil {
			t.Fatal("duplicate")
		}
		if c.id == "e" {
			summary, err := db.WorkReport(t.Context(), "alice", "e", c.at)
			if err != nil || !strings.Contains(summary, "共 2 项，当前完成 1，失败 1") {
				t.Fatal(err, summary)
			}
			task.Input.Workflow[0].Kind = "report"
			task.Plan[0].Health = ""
			if taskEvent(task) != "report" {
				t.Fatal("missing report event")
			}
		}
		db.Close()
	}
}
