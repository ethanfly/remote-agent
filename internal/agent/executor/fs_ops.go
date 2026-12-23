package executor

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

const maxFSReadChunk = 2 * 1024 * 1024

func (e *Executor) fsReadBase64(a proto.FSReadBase64Args) (*proto.FSReadBase64Result, error) {
	p, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("path is a directory: %s", p)
	}
	size := info.Size()
	offset := a.Offset
	if offset < 0 {
		offset = 0
	}
	length := a.Length
	if length <= 0 {
		length = 768 * 1024
	}
	if length > maxFSReadChunk {
		length = maxFSReadChunk
	}
	res := &proto.FSReadBase64Result{Path: p, Size: size, Offset: offset}
	if offset >= size {
		res.EOF = true
		return res, nil
	}
	remain := size - offset
	if int64(length) > remain {
		length = int(remain)
	}
	buf := make([]byte, length)
	n, rerr := f.ReadAt(buf, offset)
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return nil, rerr
	}
	res.Bytes = n
	res.DataBase64 = base64.StdEncoding.EncodeToString(buf[:n])
	res.EOF = offset+int64(n) >= size
	return res, nil
}

func (e *Executor) isProtectedRoot(p string) bool {
	clean := filepath.Clean(p)
	if filepath.Dir(clean) == clean {
		return true // filesystem root / drive root
	}
	for _, r := range e.guard.Roots() {
		if r != "*" && filepath.Clean(r) == clean {
			return true // allowed-root mount point itself
		}
	}
	return false
}

func (e *Executor) fsMkdir(a proto.FSMkdirArgs) (*proto.FSMkdirResult, error) {
	if strings.TrimSpace(a.Path) == "" {
		return nil, fmt.Errorf("%w: path is required", guard.ErrBadPath)
	}
	p, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(p); err == nil {
		if !info.IsDir() {
			return nil, fmt.Errorf("a file with that name already exists: %s", p)
		}
		return &proto.FSMkdirResult{Path: p, Created: false}, nil
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		return nil, err
	}
	return &proto.FSMkdirResult{Path: p, Created: true}, nil
}

func (e *Executor) fsRename(a proto.FSRenameArgs) (*proto.FSRenameResult, error) {
	if strings.TrimSpace(a.Path) == "" || strings.TrimSpace(a.NewPath) == "" {
		return nil, fmt.Errorf("%w: path and new_path are required", guard.ErrBadPath)
	}
	src, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	newRaw := strings.TrimSpace(a.NewPath)
	// Bare new name (no separators) means rename in place within the same directory.
	if filepath.Base(newRaw) == newRaw && filepath.Clean(newRaw) == newRaw {
		newRaw = filepath.Join(filepath.Dir(src), newRaw)
	}
	dst, err := e.guard.ResolvePath(newRaw)
	if err != nil {
		return nil, err
	}
	if e.isProtectedRoot(src) {
		return nil, fmt.Errorf("%w: refusing to rename a drive root or allowed root directory", guard.ErrPathDenied)
	}
	if src == dst {
		return &proto.FSRenameResult{Path: src, NewPath: dst}, nil
	}
	if _, err := os.Stat(src); err != nil {
		return nil, err
	}
	if _, err := os.Stat(dst); err == nil {
		return nil, fmt.Errorf("destination already exists: %s", dst)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return nil, err
	}
	if err := os.Rename(src, dst); err != nil {
		return nil, err
	}
	return &proto.FSRenameResult{Path: src, NewPath: dst}, nil
}

func (e *Executor) fsRemove(a proto.FSRemoveArgs) (*proto.FSRemoveResult, error) {
	if strings.TrimSpace(a.Path) == "" {
		return nil, fmt.Errorf("%w: path is required", guard.ErrBadPath)
	}
	p, err := e.guard.ResolvePath(a.Path)
	if err != nil {
		return nil, err
	}
	if e.isProtectedRoot(p) {
		return nil, fmt.Errorf("%w: refusing to delete a filesystem root or allowed root directory", guard.ErrPathDenied)
	}
	info, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		if a.Recursive {
			err = os.RemoveAll(p)
		} else {
			err = os.Remove(p)
		}
	} else {
		err = os.Remove(p)
	}
	if err != nil {
		return nil, err
	}
	return &proto.FSRemoveResult{Path: p, Removed: true, Recursive: a.Recursive}, nil
}
