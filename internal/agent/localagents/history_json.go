package localagents

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func (r *reader) files(base, source string) error {
	if !plainDir(base) {
		return fs.ErrPermission
	}
	entries := 0
	return filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if r.ctx.Err() != nil {
			return r.ctx.Err()
		}
		entries++
		if entries > 20000 || len(r.Items) >= 1000 {
			r.Limited = true
			return fs.SkipAll
		}
		if d.IsDir() {
			if d.Name() == "subagents" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".jsonl") || !trustedFile(p, false) {
			return nil
		}
		// Stage each file until every project marker has been checked.
		candidate := reader{HistoryQuery: r.HistoryQuery, ctx: r.ctx}
		if err := candidate.readFile(p, source); err != nil {
			return err
		}
		if len(candidate.Items) > 0 {
			r.Items = append(r.Items, candidate.Items...)
			if r.ID != "" {
				r.Messages = candidate.Messages
				r.count = candidate.count
				r.More = candidate.More
			}
		}
		return nil
	})
}

func (r *reader) readFile(path, source string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	s := Summary{Archived: strings.Contains(source, "archived_sessions"), Updated: info.ModTime().UnixMilli()}
	input := bufio.NewReaderSize(f, int(min(info.Size()+1, 1024*1024)))
	skipping := false
	var native string
	for r.ctx.Err() == nil {
		data, e := input.ReadSlice('\n')
		if errors.Is(e, bufio.ErrBufferFull) {
			skipping = true
			s.Partial = true
			continue
		}
		if e != nil && e != io.EOF {
			return e
		}
		if skipping {
			skipping = false
			if e == io.EOF {
				break
			}
			continue
		}
		if len(data) == 0 {
			break
		}
		event := decode(data)
		if event == nil {
			s.Partial = true
			continue
		}
		kind := str(event, "type")
		payload, _ := event["payload"].(map[string]any)
		cwd := str(event, "cwd")
		id := str(event, "sessionId")
		switch r.Provider {
		case Pi:
			if kind == "session" {
				id = str(event, "id")
			}
		case Codex:
			if kind == "session_meta" {
				id = str(payload, "id")
				cwd = str(payload, "cwd")
			} else if kind == "turn_context" {
				cwd = str(payload, "cwd")
			}
		case Claude:
			if event["isSidechain"] == true || event["isMeta"] == true {
				continue
			}
		}
		if cwd != "" && cwd != s.Project {
			if s.Project != "" || !r.includes(cwd) {
				return nil
			}
			s.Project = cwd
		}
		if id != "" && id != native {
			if native != "" || !ValidSessionID(id) {
				return nil
			}
			native = id
		}
		if s.Project == "" || native == "" {
			continue
		}
		if s.ID == "" {
			s.native, s.path = native, path
			s.ID = r.key(source, native, s.Project)
			if r.ID != "" && r.ID != s.ID {
				return nil
			}
		}
		if t := timestamp(event["timestamp"]); t > 0 {
			s.Updated = t
		}
		msg, _ := event["message"].(map[string]any)
		switch r.Provider {
		case Codex:
			if kind != "response_item" || str(payload, "type") != "message" || str(payload, "phase") == "reasoning" {
				continue
			}
			msg = payload
		case Pi:
			if kind != "message" {
				continue
			}
		case Claude:
			if kind != "assistant" && kind != "user" || kind != str(msg, "role") {
				continue
			}
		}
		role := str(msg, "role")
		show := func(k, text string) {
			for _, prefix := range []string{"# AGENTS.md instructions", "<environment_context>", "<system-reminder>", "<local-command-", "<command-name>", "<permissions instructions>"} {
				if strings.HasPrefix(strings.TrimSpace(text), prefix) {
					return
				}
			}
			r.message(&s, role, k, text)
		}
		show("text", str(msg, "content"))
		parts, _ := msg["content"].([]any)
		for _, part := range parts {
			m, _ := part.(map[string]any)
			show(str(m, "type"), str(m, "text"))
		}
	}
	if s.ID != "" && s.Preview != "" {
		r.Items = append(r.Items, s)
	}
	return r.ctx.Err()
}
