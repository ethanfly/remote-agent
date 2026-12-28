package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const taskSchema = `CREATE TABLE IF NOT EXISTS service_health (owner_id TEXT NOT NULL, monitor TEXT NOT NULL, observed BIGINT NOT NULL, health TEXT NOT NULL, PRIMARY KEY(owner_id,monitor));
 CREATE TABLE IF NOT EXISTS schedules(id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, revision BIGINT NOT NULL, enabled INTEGER NOT NULL, data TEXT NOT NULL);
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
	Summary                       string `json:"Summary,omitempty"`
	Health                        string `json:"Health,omitempty"`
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
	var tx *sql.Tx
	if t.ScheduleID != "" && len(t.Plan) == 1 && t.Plan[0].Health != "" && (state == "failed" || state == "completed") {
		if t.Revision == 0 || len(t.Input.Workflow) != 1 {
			return errors.New("invalid monitor checkpoint")
		}
		var err error
		tx, err = s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		v := t.Input.Workflow[0]
		key := t.ScheduleID + "/" + v.Device + "/" + v.Session + "/" + v.ProjectHash
		// Serialize concurrent observations even when this is the first sample.
		_, err = tx.Exec(s.q("INSERT INTO service_health(owner_id,monitor,observed,health) VALUES(?,?,-1,'') ON CONFLICT(owner_id,monitor) DO NOTHING"), t.Owner, key)
		if err != nil {
			return err
		}
		query := "SELECT health FROM service_health WHERE owner_id=? AND monitor=?"
		if s.dialect == "postgres" {
			query += " FOR UPDATE"
		}
		var previous string
		err = tx.QueryRow(s.q(query), t.Owner, key).Scan(&previous)
		if err != nil {
			return err
		}
		r, err := tx.Exec(s.q("UPDATE service_health SET observed=?,health=? WHERE owner_id=? AND monitor=? AND observed<?"), t.Created, t.Plan[0].Health, t.Owner, key, t.Created)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			next.Plan[0].Health = "stale"
			next.Log[len(next.Log)-1] += "（旧样本，未更新状态）"
		} else if previous == "down" && t.Plan[0].Health == "up" {
			next.Plan[0].Health = "recovered"
			next.Log[len(next.Log)-1] += "，服务已恢复"
		}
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
		exec := s.db.Exec
		if tx != nil {
			exec = tx.Exec
		}
		result, err := exec(s.q("UPDATE background_tasks SET state=?,revision=?,details=?,payload=? WHERE id=? AND owner_id=? AND revision=?"), state, next.Revision, string(details), string(payload), t.ID, t.Owner, t.Revision)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return errors.New("task revision conflict")
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			return err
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

func (s *Store) WorkReport(ctx context.Context, owner, id string, at int64) (string, error) {
	if owner == "" {
		return "", errors.New("owner required")
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT state,COUNT(*) FROM background_tasks WHERE owner_id=? AND created>=? AND created<=? AND id<>? GROUP BY state"), owner, at-86400000, at, id)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	counts := map[string]int{}
	total := 0
	for rows.Next() {
		var state string
		var n int
		if err := rows.Scan(&state, &n); err != nil {
			return "", err
		}
		counts[state] = n
		total += n
	}
	return fmt.Sprintf("工作报告 · 截至 %s 前24小时创建的本人任务共 %d 项，当前完成 %d，失败 %d，取消 %d，待确认 %d，其他进行中或暂停 %d", time.UnixMilli(at).UTC().Format(time.RFC3339), total, counts["completed"], counts["failed"], counts["cancelled"], counts["confirm"], total-counts["completed"]-counts["failed"]-counts["cancelled"]-counts["confirm"]), rows.Err()
}
