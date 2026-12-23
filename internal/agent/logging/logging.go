// Package logging provides local rolling log files for agentd. On Windows the
// daemon is built as a GUI subsystem executable (no console), so stdout logs are
// otherwise lost — these files give operators local diagnostics.
package logging

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxFileBytes = 16 * 1024 * 1024 // rotate at 16MB to <name>.<HHMMSS>.log
	keepDays     = 7
)

// safeConsoleWriter swallows write errors from os.Stdout. Windows GUI-subsystem
// executables launched without a console (e.g. Scheduled Tasks) have an invalid
// stdout handle; with plain io.MultiWriter(os.Stdout, file) that first error would
// abort the MultiWriter and silently drop every log line from the file.
type safeConsoleWriter struct {
	w io.Writer
}

func (s safeConsoleWriter) Write(p []byte) (int, error) {
	_, _ = s.w.Write(p)
	return len(p), nil
}

// SafeWriter wraps w so write errors never abort an io.MultiWriter chain.
func SafeWriter(w io.Writer) io.Writer { return safeConsoleWriter{w} }

// SafeConsoleWriter returns an os.Stdout wrapper that never returns write errors.
func SafeConsoleWriter() io.Writer { return safeConsoleWriter{os.Stdout} }

// DefaultDir returns <UserConfigDir>/remote-agent/logs (e.g. %APPDATA%\remote-agent\logs).
func DefaultDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "remote-agent-logs")
	}
	return filepath.Join(base, "remote-agent", "logs")
}

type DailyFile struct {
	mu   sync.Mutex
	dir  string
	day  string
	size int64
	file *os.File
}

func OpenDefault() (*DailyFile, error) {
	return OpenDir(DefaultDir())
}

func OpenDir(dir string) (*DailyFile, error) {
	perm := os.FileMode(0o700)
	if err := os.MkdirAll(dir, perm); err != nil {
		return nil, err
	}
	CleanupOldLogs(dir, keepDays)
	d := &DailyFile{dir: dir}
	if err := d.rotateLocked(); err != nil {
		return nil, err
	}
	return d, nil
}

func (d *DailyFile) currentName(day string) string {
	return filepath.Join(d.dir, "agentd-"+day+".log")
}

func (d *DailyFile) rotateLocked() error {
	if d.file != nil {
		_ = d.file.Close()
		d.file = nil
	}
	day := time.Now().Format("20060102")
	path := d.currentName(day)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_ = f.Chmod(0o600)
	st, _ := f.Stat()
	var sz int64
	if st != nil {
		sz = st.Size()
	}
	d.day = day
	d.size = sz
	d.file = f
	return nil
}

func (d *DailyFile) Write(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	today := time.Now().Format("20060102")
	if d.file == nil || d.day != today {
		if err := d.rotateLocked(); err != nil {
			return 0, err
		}
	}
	if d.size > maxFileBytes {
		// Archive the full file alongside with timestamp and start fresh.
		archive := filepath.Join(d.dir, fmt.Sprintf("agentd-%s-%s.log", d.day, time.Now().Format("150405")))
		_ = d.file.Close()
		if err := os.Rename(d.currentName(d.day), archive); err != nil {
			return 0, err
		}
		d.file = nil
		if err := d.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := d.file.Write(p)
	d.size += int64(n)
	return n, err
}

func (d *DailyFile) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.file != nil {
		err := d.file.Close()
		d.file = nil
		return err
	}
	return nil
}

// CleanupOldLogs deletes agentd-*.log files older than maxDays (by mod time).
func CleanupOldLogs(dir string, maxDays int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-time.Duration(maxDays) * 24 * time.Hour)
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "agentd-") || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		info, err := e.Info()
		if err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
