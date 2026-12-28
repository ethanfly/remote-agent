package executor

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type journal struct {
	sync.Mutex
	dir, token string
}

func (e *Executor) ProjectHistory(dir, token string) {
	e.revisions.dir = dir
	e.revisions.token = token
}

type revision struct {
	ID, Task, Session, Path, State string
	At                             int64
	Before, After                  []byte
}

func digest(b []byte) string {
	if b == nil {
		return "missing"
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func (j *journal) load(s *proto.ProjectScope, root string) ([]revision, func([]revision) error, error) {
	var rows []revision
	scope, _ := json.Marshal([]string{s.Device, s.User, s.Project, root})
	save := func(v []revision) error { return errors.New("历史未配置") }
	if j.dir == "" || j.token == "" {
		return nil, save, errors.New("历史未配置")
	}
	k := sha256.Sum256([]byte("remote-agent/project/v1/" + j.token))
	block, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, save, err
	}
	a, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, save, err
	}
	path := filepath.Join(j.dir, digest(scope)+".bin")
	save = func(v []revision) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if len(b) > 32<<20 {
			return errors.New("历史容量不足")
		}
		if err = os.MkdirAll(j.dir, 0700); err != nil {
			return err
		}
		return atomicWriteFile(path, a.Seal(nil, nil, b, scope))
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, save, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 33<<20 {
		return nil, save, errors.New("历史文件异常")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, save, err
	}
	b, err = a.Open(nil, nil, b, scope)
	if err != nil {
		return nil, save, err
	}
	err = json.Unmarshal(b, &rows)
	return rows, save, err
}
func snapshot(p string) ([]byte, error) {
	info, err := os.Lstat(p)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxReadFileBytes {
		return nil, errors.New("仅支持 2 MiB 以内的普通文件")
	}
	return os.ReadFile(p)
}
func textFile(b []byte) bool { return utf8.Valid(b) && !bytes.Contains(b, []byte{0}) }
func (e *Executor) projectRun(ctx context.Context, c proto.ToolCallPayload, chunk ChunkCallback) (json.RawMessage, *int, bool, error) {
	fail := func(err error) (json.RawMessage, *int, bool, error) { return nil, nil, false, wrapErr(err) }
	ok := func(v any) (json.RawMessage, *int, bool, error) { b, err := json.Marshal(v); return b, nil, false, err }
	denied := guard.ErrPathDenied
	s := c.Workspace
	var q struct{ Path, Action, Content, Version, ID, Pattern string }
	if s == nil || s.User == "" || s.Project == "" || s.Device == "" || s.Session == "" || json.Unmarshal(c.Args, &q) != nil || q.Path == "" {
		return fail(denied)
	}
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	root, err := e.guard.ResolvePath(s.Root)
	if err != nil {
		return fail(err)
	}
	p, err := e.guard.ResolvePath(q.Path)
	if err != nil {
		return fail(err)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || !filepath.IsLocal(rel) || filepath.Clean(q.Path) != p || guard.IsSensitivePath(p) {
		return fail(denied)
	}
	read := c.Tool == proto.ToolProjectRead
	change := c.Tool == proto.ToolProjectChange
	if strings.HasPrefix(q.Action, "git.") {
		if p != root || (!read && !change) {
			return fail(denied)
		}
		result, err := projectGit(ctx, root, change, q.Action, q.ID, q.Content, q.Version)
		if err != nil {
			return fail(err)
		}
		return ok(result)
	}
	if read && q.Action == "tree" {
		v, err := e.fsList(proto.FSListArgs{Path: p, MaxDepth: 1})
		if err != nil {
			return fail(err)
		}
		return ok(v)
	}
	if read && q.Action == "search" {
		if len(q.Pattern) == 0 || len(q.Pattern) > 256 {
			return fail(denied)
		}
		var hits []proto.GrepMatch
		err = filepath.WalkDir(root, func(name string, d os.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return err
			}
			if d.IsDir() {
				if ignoredDirs[d.Name()] || guard.IsSensitivePath(name) {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || guard.IsSensitivePath(name) {
				return nil
			}
			resolved, err := e.guard.ResolvePath(name)
			if err != nil || resolved != name {
				return nil
			}
			b, err := snapshot(name)
			if err != nil || !textFile(b) {
				return nil
			}
			line := 0
			for l := range strings.SplitSeq(string(b), "\n") {
				line++
				if strings.Contains(l, q.Pattern) {
					r, _ := filepath.Rel(root, name)
					hits = append(hits, proto.GrepMatch{Path: filepath.ToSlash(r), Line: line, Text: l[:min(len(l), 300)]})
					if len(hits) >= 100 {
						return filepath.SkipAll
					}
				}
			}
			return nil
		})
		if err != nil {
			return fail(err)
		}
		return ok(hits)
	}
	if read && q.Action == "open" {
		b, err := snapshot(p)
		if err != nil {
			return fail(err)
		}
		if !textFile(b) || len(b) > 256<<10 {
			return fail(errors.New("仅编辑 256 KiB 以内 UTF-8 文本"))
		}
		return ok(map[string]string{"Content": string(b), "Version": digest(b)})
	}
	rows, save, err := e.revisions.load(s, root)
	if err != nil {
		return fail(err)
	}
	if read && q.Action == "history" {
		for i := range rows {
			rows[i].Before = nil
			rows[i].After = nil
		}
		return ok(rows)
	}
	if read || change && q.Action != "save" {
		for i := range rows {
			r := &rows[i]
			if r.ID != q.ID || r.Path != rel {
				continue
			}
			if read && q.Action == "diff" {
				if !textFile(r.Before) || !textFile(r.After) {
					return ok("二进制文件 " + digest(r.Before) + " → " + digest(r.After))
				}
				diff := simpleDiff(p, string(r.Before), string(r.After), 2000)
				if diff == "" {
					diff = digest(r.Before) + " → " + digest(r.After)
				}
				if len(diff) > 300000 {
					diff = diff[:300000] + "…已截断"
				}
				return ok(diff)
			}
			if !change || (r.State != "pending" && !(r.State == "prepared" && q.Action == "keep")) || q.Action != "keep" && q.Action != "undo" {
				return fail(errors.New("记录已处理或不可操作"))
			}
			current, err := snapshot(p)
			if err != nil {
				return fail(err)
			}
			if q.Action == "undo" && digest(current) != digest(r.After) {
				return fail(errors.New("文件已变化，拒绝覆盖"))
			}
			if ctx.Err() != nil {
				return fail(ctx.Err())
			}
			if q.Action == "undo" {
				if r.Before == nil {
					err = os.Remove(p)
				} else {
					err = atomicWriteFile(p, r.Before)
				}
				if err != nil {
					return fail(err)
				}
			}
			r.State = q.Action
			if err = save(rows); err != nil {
				return fail(err)
			}
			return ok(r.State)
		}
		return fail(denied)
	}
	before, err := snapshot(p)
	if err != nil {
		return fail(err)
	}
	if change && (digest(before) != q.Version || len(q.Content) > 256<<10 || !textFile([]byte(q.Content))) {
		return fail(errors.New("版本冲突或内容超限，请重新打开"))
	}
	if c.Tool == proto.ToolFSWrite && len(q.Content) > maxReadFileBytes {
		return fail(errors.New("file too large"))
	}
	if c.Tool == proto.ToolFSWriteBase64 {
		var a proto.FSWriteBase64Args
		if json.Unmarshal(c.Args, &a) != nil || a.Append && len(before)+len(a.ContentBase64)*3/4 > maxReadFileBytes {
			return fail(errors.New("invalid or oversized append"))
		}
	}
	// Reserve room for both images before touching the file. Never evict an undecided change.
	reserve := maxReadFileBytes
	if change {
		reserve = len(q.Content)
	}
	if c.Tool == proto.ToolFSRemove {
		reserve = 0
	}
	used := len(before) + reserve
	for _, r := range rows {
		used += len(r.Before) + len(r.After)
	}
	for used > 22<<20 || len(rows) >= 100 {
		idx := -1
		for i, r := range rows {
			if r.State == "keep" || r.State == "undo" {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fail(errors.New("history full"))
		}
		used -= len(rows[idx].Before) + len(rows[idx].After)
		rows = append(rows[:idx], rows[idx+1:]...)
	}
	if len(c.Args) > 2500000 {
		return fail(errors.New("项目修改过大"))
	}
	for _, r := range rows {
		if r.ID == c.CallID {
			return fail(errors.New("重复调用"))
		}
	}
	rows = append(rows, revision{ID: c.CallID, Task: s.Task, Session: s.Session, Path: rel, Before: before, At: time.Now().UnixMilli(), State: "prepared"})
	if err = save(rows); err != nil {
		return fail(err)
	}
	if ctx.Err() != nil {
		if err := save(rows[:len(rows)-1]); err != nil {
			return fail(err)
		}
		return fail(ctx.Err())
	}
	current, err := snapshot(p)
	if err != nil || digest(current) != digest(before) {
		if err := save(rows[:len(rows)-1]); err != nil {
			return fail(err)
		}
		return fail(errors.New("文件已变化"))
	}
	var out json.RawMessage
	var code *int
	var truncated bool
	if change {
		err = atomicWriteFile(p, []byte(q.Content))
		out, _ = json.Marshal(digest([]byte(q.Content)))
	} else {
		out, code, truncated, err = e.run(ctx, c, chunk)
	}
	after, check := snapshot(p)
	if check != nil {
		return fail(check)
	}
	if change && err == nil && digest(after) != digest([]byte(q.Content)) {
		return fail(errors.New("concurrent write detected"))
	}
	if digest(before) == digest(after) {
		rows = rows[:len(rows)-1]
	} else {
		r := &rows[len(rows)-1]
		r.After = after
		r.State = "pending"
	}
	if e := save(rows); e != nil {
		return fail(e)
	}
	return out, code, truncated, err
}
