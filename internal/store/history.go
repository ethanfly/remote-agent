package store

import (
	"context"
	"fmt"
	"strings"
)

// Select only keys before fetching payloads. Tool messages duplicate call output.
func (s *Store) History(ctx context.Context, id string, ts int64, before string, limit int) ([]Message, []ToolCallRecord, string, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT id, created_at, kind FROM (
 SELECT id, created_at, 'm' AS kind FROM messages WHERE session_id=? AND
 (role='user' OR (role='assistant' AND (content<>'' OR trace_json<>'')))
 UNION ALL SELECT id, created_at, 't' AS kind FROM tool_calls WHERE session_id=?
 ) AS timeline WHERE created_at < ? OR (created_at = ? AND id < ?) ORDER BY created_at DESC,id DESC LIMIT ?`), id, id, ts, ts, before, limit+1)
	if err != nil {
		return nil, nil, "", err
	}
	defer rows.Close()
	keys := map[string][]any{"m": {id}, "t": {id}}
	next := ""
	for i := 0; rows.Next(); i++ {
		var key, kind string
		var created int64
		if err := rows.Scan(&key, &created, &kind); err != nil {
			return nil, nil, "", err
		}
		if i == limit {
			next = fmt.Sprintf("%d:%s", ts, before)
			break
		}
		ts, before = created, key
		keys[kind] = append(keys[kind], key)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, "", err
	}
	var messages []Message
	var calls []ToolCallRecord
	if args := keys["m"]; len(args) > 1 {
		messages, err = s.queryMessages(ctx, `
		SELECT id, session_id, role, content, '', tool_call_id, attachments_json, created_at,trace_json
		FROM messages WHERE session_id=? AND id IN (?`+strings.Repeat(",?", len(args)-2)+") ORDER BY created_at,id", args...)
		if err != nil {
			return nil, nil, "", err
		}
	}
	if args := keys["t"]; len(args) > 1 {
		calls, err = s.queryCalls(ctx, `
		SELECT t.id, t.session_id, t.device_id, COALESCE(d.name, ''), t.user_id, COALESCE(u.username, ''),
		       t.tool, t.args_json, t.args_hash, t.risk_level, t.status, t.approval_id,
		       CASE WHEN t.output_text <> '' THEN '1' ELSE '' END, t.exit_code, t.error_text, t.started_at, t.finished_at, t.created_at
		FROM tool_calls t
		LEFT JOIN devices d ON d.id = t.device_id
		LEFT JOIN users u ON u.id = t.user_id
		WHERE t.session_id=? AND t.id IN (?`+strings.Repeat(",?", len(args)-2)+") ORDER BY t.created_at,t.id", args...)
		for i := range calls {
			calls[i].OutputPending = calls[i].OutputText != ""
			calls[i].OutputText = ""
		}
	}
	return messages, calls, next, err
}
