// Package executor implements the local file, search, and shell tools for agentd.
package executor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ethanfly/remote-agent/internal/agent/encoding"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/agent/localagents"
	"github.com/ethanfly/remote-agent/proto"
)

const (
	maxReadFileBytes   = 2 * 1024 * 1024
	maxShellOutput     = 512 * 1024
	defaultReadLimit   = 400
	defaultListEntries = 300
	defaultSearchLimit = 100
)

var ignoredDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	".venv":        true,
	"__pycache__":  true,
}

type ChunkCallback func(stream, data string)

type Executor struct {
	revisions     journal
	guard         *guard.Guard
	shell         ShellInfo
	screenMu      sync.Mutex
	lastScreenKey string
	lastScreenSHA string
}

type ShellInfo struct {
	Name string // "pwsh" | "powershell" | "bash" | "sh"
	Path string
}

func New(g *guard.Guard) *Executor {
	return &Executor{
		guard: g,
		shell: DetectShell(),
	}
}

func (e *Executor) Shell() ShellInfo {
	return e.shell
}

type ToolError struct {
	Code     string
	Message  string
	ExitCode *int
}

func (te *ToolError) Error() string { return te.Message }

func (e *Executor) Run(ctx context.Context, call proto.ToolCallPayload, onChunk ChunkCallback) (json.RawMessage, *int, bool, error) {
	switch call.Tool {
	case proto.ToolProjectRead, proto.ToolProjectChange, proto.ToolFSWrite, proto.ToolFSEdit, proto.ToolFSWriteBase64, proto.ToolFSRemove:
		e.revisions.Lock()
		defer e.revisions.Unlock()
		if call.Workspace != nil || call.Tool == proto.ToolProjectRead || call.Tool == proto.ToolProjectChange {
			return e.projectRun(ctx, call, onChunk)
		}
	}
	return e.run(ctx, call, onChunk)
}
func (e *Executor) run(ctx context.Context, call proto.ToolCallPayload, onChunk ChunkCallback) (json.RawMessage, *int, bool, error) {
	switch call.Tool {
	case proto.AgentPreview, proto.AgentInstall:
		var q localagents.InstallRequest
		apply := call.Tool == proto.AgentInstall
		allowed := func() bool { return call.RequesterID != "" && call.RequesterID == e.guard.Policy().AgentCenterOwner }
		if !allowed() || json.Unmarshal(call.Args, &q) != nil || !q.Valid(apply) {
			return nil, nil, false, &ToolError{Code: "denied", Message: "installation disabled"}
		}
		result := localagents.Install(ctx, q, apply, allowed, func(stage string) {
			if onChunk != nil {
				onChunk("stdout", stage)
			}
		})
		if !allowed() || ctx.Err() != nil {
			return nil, nil, false, &ToolError{Code: "cancelled", Message: "installation interrupted"}
		}
		raw, err := json.Marshal(result)
		return raw, nil, false, err
	case proto.AgentChat:
		var q localagents.Chat
		roots := e.guard.Roots()
		authorized := func() bool {
			return call.RequesterID != "" && call.RequesterID == e.guard.Policy().AgentCenterOwner && slices.Equal(roots, e.guard.Roots())
		}
		if !authorized() || json.Unmarshal(call.Args, &q) != nil {
			return nil, nil, false, &ToolError{Code: "denied", Message: "chat disabled"}
		}
		pol := e.guard.Policy()
		result, err := localagents.RunChatWithOptions(ctx, q, roots, authorized, localagents.ChatOptions{
			Emit: func(s string) {
				if onChunk != nil {
					onChunk("stdout", s)
				}
			},
			OnStep: func(step localagents.ProgressStep) {
				if onChunk != nil {
					if b, merr := json.Marshal(step); merr == nil {
						onChunk("progress", string(b))
					}
				}
			},
			AutoApproveACP: pol.FullControl && !pol.RequireLocalHighRisk,
		})
		if err != nil {
			code, msg := localagents.ChatErrorInfo(err)
			return nil, nil, false, &ToolError{Code: code, Message: msg}
		}
		if !authorized() {
			return nil, nil, false, &ToolError{Code: "denied", Message: "设备 Agent 中心授权已变更"}
		}
		raw, err := json.Marshal(result)
		return raw, nil, false, err
	case proto.AgentHistory:
		var q localagents.HistoryQuery
		if call.RequesterID == "" || call.RequesterID != e.guard.Policy().AgentCenterOwner || json.Unmarshal(call.Args, &q) != nil {
			return nil, nil, false, &ToolError{Code: "denied", Message: "history disabled"}
		}
		roots := e.guard.Roots()
		result, err := localagents.ReadHistory(ctx, q, roots)
		if err != nil || call.RequesterID != e.guard.Policy().AgentCenterOwner || !slices.Equal(roots, e.guard.Roots()) {
			return nil, nil, false, &ToolError{Code: "denied", Message: "history unavailable"}
		}
		raw, err := json.Marshal(result)
		return raw, nil, false, err
	case proto.AgentProbe:
		if call.RequesterID == "" || call.RequesterID != e.guard.Policy().AgentCenterOwner || string(call.Args) != "{}" {
			return nil, nil, false, &ToolError{Code: "denied", Message: "agent center disabled"}
		}
		cards, err := localagents.Probe(ctx)
		if err != nil || e.guard.Policy().AgentCenterOwner != call.RequesterID {
			return nil, nil, false, &ToolError{Code: "denied", Message: "probe interrupted"}
		}
		raw, err := json.Marshal(cards)
		return raw, nil, false, err
	case proto.ToolFSRead:
		var a proto.FSReadArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.fsRead(a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, res.Truncated, nil

	case proto.ToolFSWrite:
		var a proto.FSWriteArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.fsWrite(a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, false, nil

	case proto.ToolFSWriteBase64:
		var a proto.FSWriteBase64Args
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.fsWriteBase64(a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, false, nil

	case proto.ToolFSEdit:
		var a proto.FSEditArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.fsEditBounded(a, call.Workspace != nil)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, false, nil

	case proto.ToolFSList:
		var a proto.FSListArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.fsList(a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, res.Truncated, nil

	case proto.ToolFSReadBase64:
		var a proto.FSReadBase64Args
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.fsReadBase64(a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, false, nil

	case proto.ToolFSMkdir:
		var a proto.FSMkdirArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.fsMkdir(a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, false, nil

	case proto.ToolFSRename:
		var a proto.FSRenameArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.fsRename(a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, false, nil

	case proto.ToolFSRemove:
		var a proto.FSRemoveArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.fsRemove(a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, false, nil

	case proto.ToolInputControl:
		var a proto.InputControlArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.inputControl(a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, false, nil

	case proto.ToolSearchGlob:
		var a proto.SearchGlobArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.searchGlob(a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, res.Truncated, nil

	case proto.ToolSearchGrep:
		var a proto.SearchGrepArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.searchGrep(ctx, a)
		if err != nil {
			return nil, nil, false, wrapErr(err)
		}
		b, _ := json.Marshal(res)
		return b, nil, res.Truncated, nil

	case proto.ToolShellExec:
		var a proto.ShellExecArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		if call.TimeoutMS > 0 && (a.TimeoutMS <= 0 || call.TimeoutMS < a.TimeoutMS) {
			a.TimeoutMS = call.TimeoutMS
		}
		res, err := e.shellExec(ctx, a, onChunk)
		exit := 0
		if res != nil {
			exit = res.ExitCode
		}
		if err != nil {
			var te *ToolError
			if errors.As(err, &te) {
				if te.ExitCode == nil && res != nil {
					te.ExitCode = &exit
				}
				return nil, te.ExitCode, false, te
			}
			return nil, &exit, false, &ToolError{Code: "exec_error", Message: err.Error(), ExitCode: &exit}
		}
		b, _ := json.Marshal(res)
		return b, &exit, res.Truncated, nil

	case proto.ToolScreenCapture:
		var a proto.ScreenCaptureArgs
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return nil, nil, false, &ToolError{Code: "invalid_args", Message: err.Error()}
		}
		res, err := e.screenCapture(a)
		if err != nil {
			if errors.Is(err, errScreenUnsupported) {
				return nil, nil, false, &ToolError{Code: "unsupported", Message: err.Error()}
			}
			return nil, nil, false, &ToolError{Code: "exec_error", Message: err.Error()}
		}
		b, _ := json.Marshal(res)
		return b, nil, false, nil

	default:
		return nil, nil, false, &ToolError{Code: "invalid_args", Message: "unknown tool: " + call.Tool}
	}
}

func wrapErr(err error) *ToolError {
	var te *ToolError
	if errors.As(err, &te) {
		return te
	}
	if errors.Is(err, guard.ErrPathDenied) {
		return &ToolError{Code: "path_denied", Message: err.Error()}
	}
	if errors.Is(err, guard.ErrBadPath) {
		return &ToolError{Code: "invalid_args", Message: err.Error()}
	}
	return &ToolError{Code: "exec_error", Message: err.Error()}
}

func (e *Executor) fsRead(a proto.FSReadArgs) (*proto.FSReadResult, error) {
	p, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("path is a directory; use fs.list instead")
	}
	if info.Size() > maxReadFileBytes*4 {
		return nil, fmt.Errorf("file too large (%d bytes)", info.Size())
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	truncated := false
	if len(raw) > maxReadFileBytes {
		raw = raw[:maxReadFileBytes]
		truncated = true
	}
	if bytes.IndexByte(raw[:min(len(raw), 4096)], 0) >= 0 {
		return nil, fmt.Errorf("binary file cannot be read as text")
	}
	text := encoding.DecodeBytes(raw)
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" && strings.HasSuffix(text, "\n") {
		lines = lines[:len(lines)-1]
	}

	offset := a.Offset
	if offset <= 0 {
		offset = 1
	}
	limit := a.Limit
	if limit <= 0 || limit > 2000 {
		limit = defaultReadLimit
	}
	total := len(lines)
	if total == 0 {
		return &proto.FSReadResult{Path: p, Content: "", TotalLines: 0, StartLine: 0, EndLine: 0}, nil
	}
	if offset > total {
		return &proto.FSReadResult{Path: p, Content: "", TotalLines: total, StartLine: offset, EndLine: total}, nil
	}
	end := min(offset-1+limit, total)
	if end < total {
		truncated = true
	}
	var b strings.Builder
	for i := offset - 1; i < end; i++ {
		fmt.Fprintf(&b, "%d: %s\n", i+1, lines[i])
	}
	return &proto.FSReadResult{
		Path:       p,
		Content:    b.String(),
		TotalLines: total,
		StartLine:  offset,
		EndLine:    end,
		Truncated:  truncated,
	}, nil
}

func (e *Executor) fsWrite(a proto.FSWriteArgs) (*proto.FSWriteResult, error) {
	if strings.TrimSpace(a.Path) == "" {
		return nil, fmt.Errorf("%w: path is required", guard.ErrBadPath)
	}
	p, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	var oldText string
	created := true
	if raw, err := os.ReadFile(p); err == nil {
		created = false
		oldText = encoding.DecodeBytes(raw)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	if err := atomicWriteFile(p, []byte(a.Content)); err != nil {
		return nil, err
	}
	return &proto.FSWriteResult{
		Path:         p,
		BytesWritten: len(a.Content),
		Created:      created,
		Diff:         simpleDiff(p, oldText, a.Content, 80),
	}, nil
}

func (e *Executor) fsWriteBase64(a proto.FSWriteBase64Args) (*proto.FSWriteResult, error) {
	a.Path = guard.ExpandEnv(strings.TrimSpace(a.Path))
	if strings.TrimSpace(a.Path) == "" {
		return nil, fmt.Errorf("%w: path is required", guard.ErrBadPath)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(a.ContentBase64))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid content_base64: %v", guard.ErrBadPath, err)
	}
	limit := 32 * 1024 * 1024
	if a.Append {
		limit = 2 * 1024 * 1024 // 2MB raw -> ~2.8MB base64, safely under the 4MB WSS frame limit
	}
	if len(raw) > limit {
		return nil, fmt.Errorf("%w: payload exceeds %dMB limit", guard.ErrBadPath, limit/(1024*1024))
	}
	p, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return nil, err
	}
	created := true
	if info, err := os.Stat(p); err == nil {
		if info.IsDir() {
			return nil, fmt.Errorf("path is a directory: %s", p)
		}
		if !a.Overwrite && !a.Append {
			return nil, fmt.Errorf("file already exists: %s", p)
		}
		created = false
	}
	if a.Append {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
		if err != nil {
			return nil, err
		}
		_, werr := f.Write(raw)
		cerr := f.Close()
		if werr != nil {
			return nil, werr
		}
		if cerr != nil {
			return nil, cerr
		}
	} else if err := atomicWriteFile(p, raw); err != nil {
		return nil, err
	}
	return &proto.FSWriteResult{
		Path:         p,
		BytesWritten: len(raw),
		Created:      created,
	}, nil
}

func (e *Executor) fsEdit(a proto.FSEditArgs) (*proto.FSEditResult, error) {
	return e.fsEditBounded(a, false)
}
func (e *Executor) fsEditBounded(a proto.FSEditArgs, bounded bool) (*proto.FSEditResult, error) {
	if strings.TrimSpace(a.Path) == "" {
		return nil, fmt.Errorf("%w: path is required", guard.ErrBadPath)
	}
	if a.OldString == "" {
		return nil, fmt.Errorf("%w: old_string cannot be empty", guard.ErrBadPath)
	}
	if a.OldString == a.NewString {
		return nil, fmt.Errorf("%w: new_string must differ from old_string", guard.ErrBadPath)
	}
	p, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("file is not valid UTF-8")
	}
	content := string(raw)
	useCRLF := strings.Contains(content, "\r\n") && !strings.Contains(a.OldString, "\r\n")
	normContent := content
	oldStr := a.OldString
	newStr := a.NewString
	if useCRLF {
		normContent = strings.ReplaceAll(content, "\r\n", "\n")
		oldStr = strings.ReplaceAll(oldStr, "\r\n", "\n")
		newStr = strings.ReplaceAll(newStr, "\r\n", "\n")
	}
	count := strings.Count(normContent, oldStr)
	if count == 0 {
		return nil, fmt.Errorf("old_string not found in %s", p)
	}
	if count > 1 && !a.ReplaceAll {
		return nil, fmt.Errorf("old_string matched %d times; provide more context or set replace_all=true", count)
	}
	if bounded && len(normContent)+count*(len(newStr)-len(oldStr)) > maxReadFileBytes {
		return nil, errors.New("file too large")
	}
	var updated string
	replacements := count
	if a.ReplaceAll {
		updated = strings.ReplaceAll(normContent, oldStr, newStr)
	} else {
		updated = strings.Replace(normContent, oldStr, newStr, 1)
		replacements = 1
	}
	if useCRLF {
		updated = strings.ReplaceAll(updated, "\n", "\r\n")
	}
	if bounded && len(updated) > maxReadFileBytes {
		return nil, errors.New("file too large")
	}
	if err := atomicWriteFile(p, []byte(updated)); err != nil {
		return nil, err
	}
	return &proto.FSEditResult{
		Path:         p,
		Replacements: replacements,
		Diff:         simpleDiff(p, content, updated, 80),
	}, nil
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".ra-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Preserve permissions if target exists.
	if info, err := os.Stat(path); err == nil {
		_ = os.Chmod(tmpName, info.Mode().Perm())
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (e *Executor) fsList(a proto.FSListArgs) (*proto.FSListResult, error) {
	root, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	maxDepth := a.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 2
	}
	if maxDepth > 6 {
		maxDepth = 6
	}
	limit := a.Limit
	if limit <= 0 {
		limit = defaultListEntries
	}
	if limit > 2000 {
		limit = 2000
	}
	parent := filepath.Dir(root)
	if parent == root {
		parent = ""
	}

	entryFromInfo := func(rel, name string, isDir bool, info os.FileInfo) proto.FSEntry {
		ent := proto.FSEntry{
			Path:  filepath.ToSlash(rel),
			Name:  name,
			IsDir: isDir,
		}
		if info != nil {
			if !isDir {
				ent.Size = info.Size()
			}
			ent.ModTime = info.ModTime().Format(time.RFC3339)
		}
		return ent
	}

	// Fast path: single-level listing (used by the file manager UI).
	if maxDepth == 1 {
		info, err := os.Stat(root)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("not a directory: %s", root)
		}
		dirEntries, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		entries := make([]proto.FSEntry, 0, len(dirEntries))
		truncated := false
		for _, de := range dirEntries {
			if len(entries) >= limit {
				truncated = true
				break
			}
			fi, ierr := de.Info()
			if ierr != nil {
				continue
			}
			rel, _ := filepath.Rel(root, filepath.Join(root, de.Name()))
			entries = append(entries, entryFromInfo(rel, de.Name(), de.IsDir(), fi))
		}
		return &proto.FSListResult{Root: root, Parent: parent, Entries: entries, Truncated: truncated}, nil
	}

	var entries []proto.FSEntry
	truncated := false
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		depth := strings.Count(rel, string(filepath.Separator)) + 1
		if d.IsDir() && !a.All && ignoredDirs[d.Name()] {
			return filepath.SkipDir
		}
		if depth > maxDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if len(entries) >= limit {
			truncated = true
			return fs.SkipAll
		}
		var info os.FileInfo
		if fi, ierr := d.Info(); ierr == nil {
			info = fi
		}
		entries = append(entries, entryFromInfo(rel, d.Name(), d.IsDir(), info))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &proto.FSListResult{Root: root, Parent: parent, Entries: entries, Truncated: truncated}, nil
}

func (e *Executor) searchGlob(a proto.SearchGlobArgs) (*proto.SearchGlobResult, error) {
	if strings.TrimSpace(a.Pattern) == "" {
		return nil, fmt.Errorf("%w: pattern is required", guard.ErrBadPath)
	}
	root, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	limit := a.Limit
	if limit <= 0 || limit > 500 {
		limit = defaultSearchLimit
	}
	re, err := globToRegexp(a.Pattern)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid glob: %v", guard.ErrBadPath, err)
	}
	var matches []string
	truncated := false
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return nil
		}
		if d.IsDir() {
			if ignoredDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		slashed := filepath.ToSlash(rel)
		if re.MatchString(slashed) {
			if len(matches) >= limit {
				truncated = true
				return fs.SkipAll
			}
			matches = append(matches, slashed)
		}
		return nil
	})
	sort.Strings(matches)
	return &proto.SearchGlobResult{Root: root, Matches: matches, Truncated: truncated}, nil
}

func (e *Executor) searchGrep(ctx context.Context, a proto.SearchGrepArgs) (*proto.SearchGrepResult, error) {
	if a.Pattern == "" {
		return nil, fmt.Errorf("%w: pattern is required", guard.ErrBadPath)
	}
	root, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	limit := a.Limit
	if limit <= 0 || limit > 500 {
		limit = defaultSearchLimit
	}
	caseSensitive := true
	if a.CaseSensitive != nil {
		caseSensitive = *a.CaseSensitive
	}

	if rgPath, err := exec.LookPath("rg"); err == nil {
		if res, ok := runRipgrep(ctx, rgPath, root, a, caseSensitive, limit); ok {
			return res, nil
		}
	}
	return runBuiltinGrep(root, a, caseSensitive, limit)
}

func runRipgrep(ctx context.Context, rgPath, root string, a proto.SearchGrepArgs, caseSensitive bool, limit int) (*proto.SearchGrepResult, bool) {
	args := []string{"--line-number", "--no-heading", "--color=never", "--max-filesize", "1M"}
	if a.Literal {
		args = append(args, "--fixed-strings")
	}
	if !caseSensitive {
		args = append(args, "--ignore-case")
	}
	if a.Glob != "" {
		args = append(args, "--glob", a.Glob)
	}
	args = append(args, "-e", a.Pattern, "--", root)

	cmd := exec.CommandContext(ctx, rgPath, args...)
	hideSubprocessWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return &proto.SearchGrepResult{Root: root, Engine: "rg", Matches: []proto.GrepMatch{}}, true
		}
		return nil, false
	}

	var matches []proto.GrepMatch
	truncated := false
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
	for sc.Scan() {
		line := encoding.DecodeBytes(sc.Bytes())
		// Parse "path:line:text" safely even when path has Windows drive "C:\...".
		offset := 0
		if len(line) >= 2 && line[1] == ':' {
			offset = 2
		}
		first := strings.IndexByte(line[offset:], ':')
		if first < 0 {
			continue
		}
		first += offset
		second := strings.IndexByte(line[first+1:], ':')
		if second < 0 {
			continue
		}
		second += first + 1
		filePath := line[:first]
		lineNum, convErr := strconv.Atoi(line[first+1 : second])
		if convErr != nil {
			continue
		}
		text := line[second+1:]
		if len(text) > 300 {
			text = text[:300] + "..."
		}
		if rel, rErr := filepath.Rel(root, filePath); rErr == nil {
			filePath = filepath.ToSlash(rel)
		}
		if len(matches) >= limit {
			truncated = true
			break
		}
		matches = append(matches, proto.GrepMatch{Path: filePath, Line: lineNum, Text: text})
	}
	return &proto.SearchGrepResult{Root: root, Engine: "rg", Matches: matches, Truncated: truncated}, true
}

func runBuiltinGrep(root string, a proto.SearchGrepArgs, caseSensitive bool, limit int) (*proto.SearchGrepResult, error) {
	pat := a.Pattern
	if a.Literal {
		pat = regexp.QuoteMeta(pat)
	}
	if !caseSensitive {
		pat = "(?i)" + pat
	}
	re, err := regexp.Compile(pat)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid regex: %v", guard.ErrBadPath, err)
	}
	var globRe *regexp.Regexp
	if a.Glob != "" {
		globRe, err = globToRegexp(a.Glob)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid glob: %v", guard.ErrBadPath, err)
		}
	}

	var matches []proto.GrepMatch
	truncated := false
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && ignoredDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rErr := filepath.Rel(root, path)
		if rErr != nil {
			return nil
		}
		slashed := filepath.ToSlash(rel)
		if globRe != nil && !globRe.MatchString(slashed) && !globRe.MatchString(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 1024*1024 {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil || bytes.IndexByte(raw[:min(len(raw), 1024)], 0) >= 0 {
			return nil
		}
		lines := strings.Split(strings.ReplaceAll(encoding.DecodeBytes(raw), "\r\n", "\n"), "\n")
		for idx, line := range lines {
			if re.MatchString(line) {
				if len(matches) >= limit {
					truncated = true
					return fs.SkipAll
				}
				txt := line
				if len(txt) > 300 {
					txt = txt[:300] + "..."
				}
				matches = append(matches, proto.GrepMatch{Path: slashed, Line: idx + 1, Text: txt})
			}
		}
		return nil
	})
	return &proto.SearchGrepResult{Root: root, Engine: "builtin", Matches: matches, Truncated: truncated}, nil
}

func globToRegexp(glob string) (*regexp.Regexp, error) {
	glob = filepath.ToSlash(strings.TrimSpace(glob))
	var b strings.Builder
	b.WriteString("(?i)^")
	i := 0
	for i < len(glob) {
		ch := glob[i]
		switch ch {
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				if i+2 < len(glob) && glob[i+2] == '/' {
					b.WriteString("(?:.*/)?")
					i += 3
					continue
				}
				b.WriteString(".*")
				i += 2
				continue
			}
			b.WriteString("[^/]*")
		case '?':
			b.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '^', '$', '{', '}', '[', ']', '\\':
			b.WriteByte('\\')
			b.WriteByte(ch)
		default:
			b.WriteByte(ch)
		}
		i++
	}
	b.WriteByte('$')
	return regexp.Compile(b.String())
}

// simpleDiff produces a concise unified-like preview capped at maxLines.
func simpleDiff(path, oldText, newText string, maxLines int) string {
	oldLines := strings.Split(strings.ReplaceAll(oldText, "\r\n", "\n"), "\n")
	newLines := strings.Split(strings.ReplaceAll(newText, "\r\n", "\n"), "\n")
	var out []string
	out = append(out, "--- a/"+filepath.Base(path))
	out = append(out, "+++ b/"+filepath.Base(path))

	// Common prefix & suffix trimming for compact preview.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd, newEnd := len(oldLines), len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}
	if prefix == oldEnd && prefix == newEnd {
		return ""
	}
	ctxStart := max(0, prefix-2)
	oldCtxEnd := min(len(oldLines), oldEnd+2)
	newCtxEnd := min(len(newLines), newEnd+2)
	out = append(out, fmt.Sprintf("@@ -%d,%d +%d,%d @@", ctxStart+1, oldCtxEnd-ctxStart, ctxStart+1, newCtxEnd-ctxStart))
	for i := ctxStart; i < prefix; i++ {
		out = append(out, " "+oldLines[i])
	}
	for i := prefix; i < oldEnd; i++ {
		out = append(out, "-"+oldLines[i])
	}
	for i := prefix; i < newEnd; i++ {
		out = append(out, "+"+newLines[i])
	}
	for i := oldEnd; i < oldCtxEnd; i++ {
		out = append(out, " "+oldLines[i])
	}
	if len(out) > maxLines {
		out = append(out[:maxLines], "... (diff truncated)")
	}
	return strings.Join(out, "\n")
}
