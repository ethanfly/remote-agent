package store

import (
	"encoding/json"
	"errors"
)

type WorkflowStep struct {
	Session, Kind, Text                               string
	Depends                                           int
	Continue                                          bool
	Device, ProjectHash, ModelID, Model, EndpointHash string
}
type Occurrence struct{ Date, Task, Status string }
type Schedule struct {
	ID, Name, Zone, At, Last   string
	Weekdays, CatchUp, Enabled bool
	Revision                   int64
	Steps                      []WorkflowStep
	History                    []Occurrence
}

func (s *Store) Schedules(owner string) ([]Schedule, error) {
	rows, e := s.db.Query(s.q("SELECT data FROM schedules WHERE owner_id=?"), owner)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Schedule{}
	for rows.Next() {
		var data string
		var item Schedule
		if e = rows.Scan(&data); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(data), &item); e != nil {
			return nil, e
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
func (s *Store) ScheduleOwners() ([]string, error) {
	rows, e := s.db.Query("SELECT DISTINCT owner_id FROM schedules WHERE enabled=1")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return nil, e
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Advance the calendar and enqueue atomically, conditional on the original revision.
func (s *Store) SaveSchedule(owner string, a Schedule, remove bool, t *Task) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	old := a.Revision
	a.Revision++
	data, e := json.Marshal(a)
	if e != nil {
		return e
	}
	enabled := 0
	if a.Enabled {
		enabled = 1
	}
	if old == 0 && !remove {
		_, e = tx.Exec(s.q("INSERT INTO schedules(id,owner_id,revision,enabled,data) VALUES(?,?,?,?,?)"), a.ID, owner, a.Revision, enabled, string(data))
		if e != nil {
			return e
		}
	} else {
		query := "UPDATE schedules SET data=?,revision=?,enabled=? WHERE id=? AND owner_id=? AND revision=?"
		args := []any{string(data), a.Revision, enabled, a.ID, owner, old}
		if remove {
			query = "DELETE FROM schedules WHERE id=? AND owner_id=? AND revision=?"
			args = args[3:]
		}
		r, e := tx.Exec(s.q(query), args...)
		if e != nil {
			return e
		}
		if n, e := r.RowsAffected(); e != nil || n != 1 {
			return errors.New("schedule conflict")
		}
	}
	if t != nil {
		t.State = "queued"
		t.Revision = 1
		t.Log = []string{"定时工作流已入队"}
		details, e := json.Marshal(t)
		if e != nil {
			return e
		}
		payload, e := json.Marshal(t.Input)
		if e != nil {
			return e
		}
		_, e = tx.Exec(s.q("INSERT INTO background_tasks(id,owner_id,state,created,revision,details,payload) VALUES(?,?,?,?,?,?,?)"), t.ID, owner, t.State, t.Created, 1, string(details), string(payload))
		if e != nil {
			return e
		}
	}
	return tx.Commit()
}
