package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const monitorSchema = `CREATE TABLE IF NOT EXISTS model_prices(owner_id TEXT NOT NULL,model TEXT NOT NULL,rates TEXT NOT NULL,PRIMARY KEY(owner_id,model));
CREATE TABLE IF NOT EXISTS diagnosis_usage(id TEXT PRIMARY KEY,owner_id TEXT NOT NULL,created BIGINT NOT NULL,data TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS diagnosis_owner ON diagnosis_usage(owner_id,created)`

type Price struct{ Input, Output, Cache float64 }

func (s *Store) SetPrice(ctx context.Context, owner, model string, p Price) error {
	b, e := json.Marshal(p)
	if e != nil {
		return e
	}
	_, e = s.db.ExecContext(ctx, s.q("INSERT INTO model_prices(owner_id,model,rates) VALUES(?,?,?) ON CONFLICT(owner_id,model) DO UPDATE SET rates=excluded.rates"), owner, model, string(b))
	return e
}
func (s *Store) RecordDiagnosis(id, owner string, created int64, data []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, e := s.db.ExecContext(ctx, s.q("INSERT INTO diagnosis_usage(id,owner_id,created,data) VALUES(?,?,?,?) ON CONFLICT(id) DO NOTHING"), id, owner, created, string(data))
	return e
}
func (s *Store) Monitor(ctx context.Context, owner string, from, to int64, visit func(int64, string) error) error {
	rows, e := s.db.QueryContext(ctx, s.q(`SELECT m.created_at,m.trace_json FROM messages m JOIN chat_sessions c ON c.id=m.session_id WHERE c.user_id=? AND m.created_at>=? AND m.created_at<? AND m.role='assistant' AND m.trace_json<>'' UNION ALL SELECT created,data FROM diagnosis_usage WHERE owner_id=? AND created>=? AND created<? LIMIT 50001`), owner, from, to, owner, from, to)
	if e != nil {
		return e
	}
	defer rows.Close()
	for n := 0; rows.Next(); n++ {
		if n >= 50000 {
			return errors.New("range too large")
		}
		var ts int64
		var data string
		if e = rows.Scan(&ts, &data); e != nil {
			return e
		}
		if e = visit(ts, data); e != nil {
			return e
		}
	}
	return rows.Err()
}
func (s *Store) Prices(ctx context.Context, owner string) (map[string]Price, error) {
	rows, e := s.db.QueryContext(ctx, s.q("SELECT model,rates FROM model_prices WHERE owner_id=?"), owner)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := map[string]Price{}
	for rows.Next() {
		var name, data string
		var p Price
		if e = rows.Scan(&name, &data); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(data), &p); e != nil {
			return nil, e
		}
		out[name] = p
	}
	return out, rows.Err()
}
