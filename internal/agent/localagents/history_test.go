package localagents

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := t.TempDir()
	roots := []string{root}
	for _, d := range Catalog() {
		t.Run(string(d.ID), func(t *testing.T) {
			for _, src := range storage(d) {
				path := filepath.Join(home, src)
				if !strings.HasSuffix(path, ".db") {
					path = filepath.Join(path, "nested", "session.jsonl")
				}
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if strings.HasSuffix(path, ".db") {
					fixtureDB(t, path, d.ID, root)
					continue
				}
				cwd, _ := json.Marshal(root)
				msg := `{"role":"assistant","content":[{"type":"thinking","text":"private"},{"type":"text","text":"answer token=private"}]}`
				var data string
				switch d.ID {
				case Pi:
					data = fmt.Sprintf(`{"type":"session","cwd":%s,"id":"abc"}`, cwd) + "\n" + `{"type":"message","message":` + msg + "}"
				case Claude:
					data = fmt.Sprintf(`{"type":"assistant","cwd":%s,"sessionId":"abc","message":%s}`, cwd, msg)
				case Codex:
					data = fmt.Sprintf(`{"type":"session_meta","payload":{"cwd":%s,"id":"abc"}}`, cwd) + "\n" + `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer token=private"}]}}`
				}
				if err := os.WriteFile(path, []byte(strings.Repeat("x", 1100000)+"\n"+data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			q := HistoryQuery{Device: "pc", Root: root, Provider: d.ID}
			all := q
			all.Root = "*"
			if _, err := ReadHistory(t.Context(), all, roots); err == nil {
				t.Fatal("expanded restricted scope")
			}
			if p, err := ReadHistory(t.Context(), all, []string{"*"}); err != nil || len(p.Items) != len(storage(d)) || p.DefaultRoot != home {
				t.Fatal(p, err)
			}
			page, err := ReadHistory(t.Context(), q, roots)
			if err != nil || len(page.Items) != len(storage(d)) || len(page.Messages) > 0 {
				t.Fatalf("%+v %v", page, err)
			}
			if d.ID == Codex && page.Items[0].Archived == page.Items[1].Archived {
				t.Fatal(page)
			}
			for _, s := range page.Items {
				q.ID = s.ID
				detail, err := ReadHistory(t.Context(), q, roots)
				b, _ := json.Marshal(detail)
				if err != nil || strings.Contains(string(b), "private") || !strings.Contains(s.Preview, "answer") {
					t.Fatal(string(b), err)
				}
				if d.ID == Antigravity {
					if len(detail.Messages) != 0 {
						t.Fatal(detail)
					}
				} else if len(detail.Messages) != 1 || detail.Messages[0].Role != "assistant" {
					t.Fatal(detail)
				}
			}
			if d.ID == Pi {
				file := filepath.Join(home, d.History, "nested", "session.jsonl")
				project, _ := json.Marshal(root)
				other, _ := json.Marshal(home)
				if err := os.WriteFile(filepath.Join(filepath.Dir(file), "mixed.jsonl"), []byte(`{"type":"session","id":"abc","cwd":`+string(project)+"}\n"+`{"type":"message","message":{"role":"user","content":"outside"}}`+"\n"+`{"type":"message","cwd":`+string(other)+"}"), 0600); err != nil {
					t.Fatal(err)
				}
				detail, err := ReadHistory(t.Context(), q, roots)
				if err != nil || len(detail.Messages) != 1 || strings.Contains(detail.Messages[0].Text, "outside") {
					t.Fatal(detail, err)
				}
			}
			q.Device = "other"
			if _, e := ReadHistory(t.Context(), q, roots); e == nil {
				t.Fatal("foreign device")
			}
			q.ID = ""
			if p, e := ReadHistory(t.Context(), q, []string{home}); e == nil || len(p.Items) != 0 {
				t.Fatal("outside root")
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if _, e := ReadHistory(ctx, q, roots); e == nil {
				t.Fatal("cancelled")
			}
		})
	}
	if plainDir(root + "/../" + filepath.Base(root)) {
		t.Fatal("traversal")
	}
	link := filepath.Join(home, "link")
	if os.Symlink(root, link) == nil && plainDir(link) {
		t.Fatal("symlink")
	}
}

func TestCleanPreservesTechnicalIDsAndRedactsSecrets(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	sha := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	uuidStr := "550e8400-e29b-41d4-a716-446655440000"
	ident := "very_long_go_identifier_name_without_secrets_1234"
	input := "commit " + commit + " sha256 " + sha + " uuid " + uuidStr + " id " + ident
	if got := Clean(input, 4096); got != input {
		t.Fatalf("technical IDs were unexpectedly redacted: got %q, want %q", got, input)
	}
	secrets := []string{
		"sk-test1234567890",
		"ghp_abcdef1234567890",
		"AKIAIOSFODNN7EXAMPLE",
		"AIzaSyD-1234567890abcdefghijklmnopqrs",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"token=supersecret",
		"<thinking>internal chain</thinking>",
		"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----",
	}
	for _, s := range secrets {
		got := Clean("prefix "+s+" suffix", 4096)
		if strings.Contains(got, "supersecret") || strings.Contains(got, "EXAMPLE") || strings.Contains(got, "internal chain") || strings.Contains(got, "test1234567890") || strings.Contains(got, "PRIVATE KEY") || strings.Contains(got, "dozjgNryP4") || strings.Contains(got, "AIzaSyD") || strings.Contains(got, "ghp_abcdef") {
			t.Fatalf("secret was not redacted: input=%q got=%q", s, got)
		}
	}
}

func fixtureDB(t *testing.T, path string, id Provider, root string) {
	db, e := sql.Open("sqlite", path)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	exec := func(query string, args ...any) {
		if _, e := db.Exec(query, args...); e != nil {
			t.Fatal(e)
		}
	}
	switch id {
	case Antigravity:
		exec("CREATE TABLE conversation_summaries(conversation_id,title,preview,workspace_uris,last_modified_time,step_count)")
		uri := "file:///" + strings.TrimPrefix(filepath.ToSlash(root), "/")
		uris, _ := json.Marshal([]string{uri})
		exec("INSERT INTO conversation_summaries VALUES('abc','title','answer token=private',?,123,5)", string(uris))
		mixed, _ := json.Marshal([]string{uri, "file:///outside"})
		exec("INSERT INTO conversation_summaries VALUES('bad','private','private',?,123,5)", string(mixed))
	case Valimart:
		exec("CREATE TABLE session_v2(id,directory,title,time_created,time_updated); CREATE TABLE session_message(id,session_id,type,seq); CREATE TABLE session_part(message_id,session_id,ordinal,type,data)")
		exec("INSERT INTO session_v2 VALUES('abc',?,'title',12,13)", root)
		exec(`INSERT INTO session_message VALUES('m','abc','assistant',1); INSERT INTO session_part VALUES('m','abc',1,'text','{"text":"answer"}'),('m','abc',2,'reasoning','private'),('m','bad',3,'text','private')`)
	case OpenCode:
		exec("CREATE TABLE session(id,directory,title,time_created,time_updated); CREATE TABLE message(id,session_id,data,time_created); CREATE TABLE part(id,message_id,session_id,data)")
		exec("INSERT INTO session VALUES('abc',?,'title',12,13)", root)
		exec(`INSERT INTO message VALUES('m','abc','{"role":"assistant"}',1); INSERT INTO part VALUES('1','m','abc','{"type":"text","text":"answer"}'),('2','m','abc','{"type":"tool","text":"private"}')`)
	}
}
