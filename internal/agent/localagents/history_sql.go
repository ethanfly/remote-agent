package localagents

import (
	"database/sql"
	"encoding/json"
	"errors"
	_ "modernc.org/sqlite"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func (r *reader) database(p, source string) error {
	if !trustedFile(p, false) {
		return os.ErrPermission
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(p + suffix); !os.IsNotExist(err) && !trustedFile(p+suffix, false) {
			return os.ErrPermission
		}
	}
	path := filepath.ToSlash(p)
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(1200)&_pragma=query_only(1)&_pragma=trusted_schema(0)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(r.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if r.Provider == Antigravity {
		return r.summaries(tx, source)
	}
	var v2 int
	if err = tx.QueryRowContext(r.ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='session_v2'").Scan(&v2); err != nil {
		return err
	}
	query := `SELECT id,directory,coalesce(title,''),coalesce(time_updated,time_created) FROM session`
	messages := `SELECT json_extract(m.data,'$.role'),p.data FROM message m JOIN part p ON m.id=p.message_id AND m.session_id=p.session_id WHERE m.session_id=? AND json_valid(m.data) AND json_valid(p.data) AND json_extract(p.data,'$.type')='text' AND length(p.data)<=1048576`
	order := []string{"m.time_created", "m.id", "p.id"}
	if v2 != 0 {
		query += "_v2"
		messages = `SELECT m.type,p.data FROM session_message m JOIN session_part p ON m.id=p.message_id AND m.session_id=p.session_id WHERE m.session_id=? AND p.type='text' AND length(p.data)<=1048576`
		order = []string{"m.seq", "p.ordinal"}
	}
	if r.ID == "" {
		// Lists need only the most recent visible text per session.
		for i := range order {
			order[i] += " DESC"
		}
	}
	messages += " ORDER BY " + strings.Join(order, ",")
	rows, err := tx.QueryContext(r.ctx, query+" ORDER BY time_updated DESC,id LIMIT 1001")
	if err != nil {
		return err
	}
	defer rows.Close()
	for i := 0; rows.Next(); i++ {
		if i == 1000 || len(r.Items) >= 1000 {
			r.Limited = true
			break
		}
		var s Summary
		var id string
		var t any
		if err = rows.Scan(&id, &s.Project, &s.Title, &t); err != nil {
			return err
		}
		if !ValidSessionID(id) || !within(r.Root, s.Project) {
			continue
		}
		s.native, s.path = id, source
		s.ID = r.key(source, id, s.Project)
		if r.ID != "" && r.ID != s.ID {
			continue
		}
		s.Title = Clean(s.Title, 160)
		s.Updated = timestamp(t)
		if err = r.parts(tx, messages, id, &s); err != nil {
			return err
		}
		r.Items = append(r.Items, s)
	}
	return rows.Err()
}

func (r *reader) parts(tx *sql.Tx, query, id string, s *Summary) error {
	rows, err := tx.QueryContext(r.ctx, query, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var role string
		var data []byte
		if err = rows.Scan(&role, &data); err != nil {
			return err
		}
		if !VisibleText(role, "text") {
			continue
		}
		m := decode(data)
		if m["synthetic"] == true || m["ignored"] == true || str(m, "type") != "" && str(m, "type") != "text" {
			continue
		}
		text := str(m, "text")
		if m == nil {
			if json.Unmarshal(data, &text) != nil && !json.Valid(data) {
				text = string(data)
			}
		}
		r.message(s, role, "text", text)
		if r.More || r.ID == "" && s.Preview != "" {
			break
		}
	}
	return rows.Err()
}

func (r *reader) summaries(tx *sql.Tx, source string) error {
	rows, err := tx.QueryContext(r.ctx, `SELECT conversation_id,coalesce(title,''),coalesce(preview,''),workspace_uris,last_modified_time FROM conversation_summaries ORDER BY last_modified_time DESC LIMIT 1001`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for i := 0; rows.Next(); i++ {
		if i == 1000 {
			r.Limited = true
			break
		}
		var id string
		var raw []byte
		var t any
		var s Summary
		if err = rows.Scan(&id, &s.Title, &s.Preview, &raw, &t); err != nil {
			return err
		}
		project, err := r.workspace(raw)
		if err != nil || !ValidSessionID(id) {
			continue
		}
		s.native, s.path = id, source
		s.ID = r.key(source, id, project)
		if r.ID != "" && r.ID != s.ID {
			continue
		}
		s.Project = project
		s.Title = Clean(s.Title, 160)
		s.Preview = Clean(s.Preview, 240)
		s.Updated = timestamp(t)
		r.Items = append(r.Items, s)
	}
	return rows.Err()
}

func (r *reader) workspace(raw []byte) (string, error) {
	var uris []string
	if json.Unmarshal(raw, &uris) != nil {
		uris = []string{string(raw)}
	}
	var projects []string
	for _, uri := range uris {
		u, e := url.Parse(uri)
		if e != nil || u.Scheme != "file" || u.Host != "" || u.User != nil {
			return "", os.ErrPermission
		}
		path := u.Path
		if runtime.GOOS == "windows" {
			path = strings.TrimPrefix(path, "/")
		}
		path = filepath.FromSlash(path)
		if !within(r.Root, path) {
			return "", os.ErrPermission
		}
		projects = append(projects, path)
	}
	if len(projects) == 0 {
		return "", errors.New("missing workspace")
	}
	return strings.Join(projects, " · "), nil
}
