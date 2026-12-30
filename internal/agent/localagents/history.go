package localagents

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type HistoryQuery struct {
	Provider         Provider
	Device, Root, ID string
	Offset           int
	Latest           bool
}
type Summary struct {
	native, path                string
	ID, Project, Title, Preview string
	Updated                     int64
	Archived, Partial           bool
	ReadOnly                    bool
}
type Message struct{ Role, Text string }
type History struct {
	Items         []Summary
	Messages      []Message
	More, Limited bool
	Start         int
	DefaultRoot   string
}

var hidden = regexp.MustCompile(`(?is)-----BEGIN [^-]*PRIVATE KEY-----.*?(?:-----END [^-]*PRIVATE KEY-----|$)|(?:authorization|bearer|cookie|password|passwd|api[_-]?key|access[_-]?key|secret|token|密码|密钥)["']?\s*[:= ]+[^\r\n]*|(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-|glpat-|npm_|pypi-)[a-z0-9_-]{6,}|(?-i:(?:AKIA|ASIA)[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{30,}|eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})|://[^/\s]+@|<(?:think|thinking|reasoning)>.*?(?:</(?:think|thinking|reasoning)>|$)`)

func Clean(s string, n int) string {
	s = strings.TrimSpace(hidden.ReplaceAllString(s, "[已隐藏]"))
	if len(s) <= n {
		return s
	}
	for !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func timestamp(v any) int64 {
	switch t := v.(type) {
	case float64:
		if t < 1e11 {
			return int64(t * 1000)
		}
		for t > 1e14 {
			t /= 1000
		}
		return int64(t)
	case int64:
		return timestamp(float64(t))
	case string:
		if d, e := time.Parse(time.RFC3339Nano, t); e == nil {
			return d.UnixMilli()
		}
	}
	return 0
}

func storage(d Definition) []string {
	paths := []string{d.History}
	switch d.ID {
	case Codex:
		paths = append(paths, ".codex/archived_sessions")
	case Valimart:
		paths = append(paths, ".local/share/valimart-harness/opencode-local.db")
	}
	return paths
}

func plainDir(p string) bool {
	if !filepath.IsAbs(p) || strings.HasPrefix(p, "\\\\") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\x00\r\n") || strings.Contains("/"+strings.ReplaceAll(p, "\\", "/")+"/", "/../") {
		return false
	}
	for p = filepath.Clean(p); ; p = filepath.Dir(p) {
		st, e := os.Lstat(p)
		if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if p == filepath.Dir(p) {
			return true
		}
	}
}

func within(root, p string) bool {
	rel, e := filepath.Rel(root, p)
	return e == nil && filepath.IsLocal(rel) && plainDir(p)
}

// A wildcard is accepted only for history browsing, never for CLI execution.
func (r *reader) includes(p string) bool {
	if r.Root == "*" {
		return plainDir(p)
	}
	return within(r.Root, p)
}

type reader struct {
	HistoryQuery
	History
	ctx   context.Context
	count int
}

func (r *reader) key(source, id, project string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{r.Device, string(r.Provider), source, id, project}, "\x00"))))
}

func (r *reader) message(s *Summary, role, kind, value string) {
	if !VisibleText(role, kind) || strings.TrimSpace(value) == "" {
		return
	}
	if s.Title == "" {
		s.Title = Clean(value, 160)
	}
	s.Preview = Clean(value, 240)
	if r.ID == "" {
		return
	}
	r.count++
	if r.count <= r.Offset {
		return
	}
	if len(r.Messages) >= 20 {
		if !r.Latest {
			r.More = true
			return
		}
		copy(r.Messages, r.Messages[1:])
		r.Messages = r.Messages[:19]
	}
	if len(value) > 16384 {
		s.Partial = true
	}
	r.Messages = append(r.Messages, Message{role, Clean(value, 16384)})
}

func ReadHistory(ctx context.Context, q HistoryQuery, roots []string) (History, error) {
	r := reader{HistoryQuery: q, ctx: ctx}
	d, e := Lookup(q.Provider)
	home, err := os.UserHomeDir()
	denied := errors.New("history unavailable")
	if e != nil || err != nil || q.Device == "" || q.Offset < 0 || q.Offset > 1000000 || !plainDir(home) {
		return History{}, denied
	}
	allowed := false
	for _, root := range roots {
		if root == "*" && (q.Root == "*" || plainDir(q.Root)) || filepath.IsAbs(root) && within(root, q.Root) {
			allowed = true
			break
		}
	}
	if !allowed {
		return History{}, denied
	}
	if q.Root == "*" {
		r.DefaultRoot = home
	}
	for _, source := range storage(d) {
		p := filepath.Join(home, source)
		if _, e := os.Lstat(p); os.IsNotExist(e) {
			continue
		}
		if strings.HasSuffix(p, ".db") {
			err = r.database(p, source)
		} else {
			err = r.files(p, source)
		}
		if err != nil {
			return History{}, denied
		}
	}
	if ctx.Err() != nil || q.ID != "" && len(r.Items) != 1 {
		return History{}, denied
	}
	if q.Latest {
		r.Start = max(0, r.count-len(r.Messages))
	} else {
		r.Start = q.Offset
	}
	for i, s := range r.Items {
		r.Items[i].ReadOnly = s.Partial || s.Archived || (usesACP(q.Provider) && s.path != d.History) || (!usesACP(q.Provider) && !uuid.MatchString(s.native)) || !plainDir(s.Project)
	}
	sort.SliceStable(r.Items, func(i, j int) bool { return r.Items[i].Updated > r.Items[j].Updated })
	return r.History, nil
}

func decode(data []byte) map[string]any {
	var v map[string]any
	if json.Unmarshal(data, &v) != nil {
		return nil
	}
	return v
}

func str(m map[string]any, k string) string { v, _ := m[k].(string); return v }
