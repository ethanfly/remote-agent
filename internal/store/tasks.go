package store

import (
	"encoding/json"
	"errors"
	"time"
)

const taskSchema = `CREATE TABLE IF NOT EXISTS schedules(id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, revision BIGINT NOT NULL, enabled INTEGER NOT NULL, data TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS background_tasks (
 id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, state TEXT NOT NULL,
 created BIGINT NOT NULL, revision BIGINT NOT NULL, details TEXT NOT NULL, payload TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS task_queue_idx ON background_tasks(state,created);
 CREATE INDEX IF NOT EXISTS task_owner_idx ON background_tasks(owner_id,created);
 CREATE TABLE IF NOT EXISTS notification_claims(event_id TEXT PRIMARY KEY, created BIGINT NOT NULL)`

func (s *Store) ClaimNotification(id string) bool {
	now := time.Now()
	_, _ = s.db.Exec(s.q("DELETE FROM notification_claims WHERE created < ?"), now.AddDate(0, -1, 0).UnixMilli())
	result, err := s.db.Exec(s.q("INSERT INTO notification_claims(event_id,created) VALUES(?,?) ON CONFLICT(event_id) DO NOTHING"), id, now.UnixMilli())
	if err != nil {
		return false
	}
	count, err := result.RowsAffected()
	return err == nil && count == 1
}

type TaskInput struct {
	Workflow            []WorkflowStep
	RequestHash         string
	Steps               []string
	ModelID, Model, URL string
}
type TaskStep struct {
	Failed                        bool
	Optional, Skipped, Supplement bool
	Started, Elapsed              int64
}

type Task struct {
	ScheduleID                string
	Plan                      []TaskStep
	ID, Owner, Session, State string
	Title                     string
	Created, Revision         int64
	Done, Total               int
	Log                       []string
	Input                     TaskInput `json:"-"`
}

func (s *Store) SaveTask(t *Task, state, reason string) error {
	next := *t
	next.State = state
	next.Revision++
	next.Log = append(next.Log, time.Now().UTC().Format(time.RFC3339)+" "+reason)
	if len(next.Log) > 100 {
		next.Log = next.Log[len(next.Log)-100:]
	}
	details, err := json.Marshal(next)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(t.Input)
	if err != nil {
		return err
	}
	if t.Revision == 0 {
		_, err = s.db.Exec(s.q("INSERT INTO background_tasks(id,owner_id,state,created,revision,details,payload) VALUES(?,?,?,?,?,?,?)"), t.ID, t.Owner, state, t.Created, next.Revision, string(details), string(payload))
		if err != nil {
			return err
		}
	} else {
		result, err := s.db.Exec(s.q("UPDATE background_tasks SET state=?,revision=?,details=?,payload=? WHERE id=? AND owner_id=? AND revision=?"), state, next.Revision, string(details), string(payload), t.ID, t.Owner, t.Revision)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return errors.New("task revision conflict")
		}
	}
	*t = next
	return nil
}

// Empty owner is reserved for the scheduler.
func (s *Store) Tasks(owner, state, id string) ([]Task, error) {
	query := "SELECT details,payload FROM background_tasks WHERE 1=1"
	args := []any{}
	if owner != "" {
		query += " AND owner_id=?"
		args = append(args, owner)
	} else if state == "" {
		query += " AND state IN ('running','pausing','cancelling')"
	}
	if state != "" {
		query += " AND state=?"
		args = append(args, state)
	}
	if id != "" {
		query += " AND id=?"
		args = append(args, id)
	}
	if owner == "" {
		query += " ORDER BY created,id"
	} else {
		query += " ORDER BY created DESC,id LIMIT 100"
	}
	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := []Task{}
	for rows.Next() {
		var details, payload string
		var t Task
		if err := rows.Scan(&details, &payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(details), &t); err != nil {
			return nil, err
		}
		if len(t.Plan) == 0 {
			t.Plan = make([]TaskStep, t.Total)
		}
		if owner == "" || id != "" {
			if err := json.Unmarshal([]byte(payload), &t.Input); err != nil {
				return nil, err
			}
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}
