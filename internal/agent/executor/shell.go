package executor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/encoding"
	"github.com/ethanfly/remote-agent/proto"
)

func (e *Executor) shellExec(ctx context.Context, a proto.ShellExecArgs, onChunk ChunkCallback) (*proto.ShellExecResult, error) {
	if strings.TrimSpace(a.Command) == "" {
		return nil, &ToolError{Code: "invalid_args", Message: "command cannot be empty"}
	}
	cwd, err := e.guard.ResolvePath(a.Cwd)
	if err != nil {
		return nil, err
	}

	maxSec := e.guard.Policy().MaxCommandTimeoutSec
	timeout := time.Duration(maxSec) * time.Second
	if a.TimeoutMS > 0 {
		req := time.Duration(a.TimeoutMS) * time.Millisecond
		if req < timeout {
			timeout = req
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := buildShellCommand(e.shell, a.Command)
	cmd.Dir = cwd
	configureProcessGroup(cmd)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start shell %s: %w", e.shell.Name, err)
	}

	killTree, cleanupTree := attachProcessTree(cmd)
	defer cleanupTree()

	stopCh := make(chan struct{})
	go func() {
		select {
		case <-runCtx.Done():
			killTree()
		case <-stopCh:
		}
	}()

	var (
		wg         sync.WaitGroup
		mu         sync.Mutex
		stdoutBuf  bytes.Buffer
		stderrBuf  bytes.Buffer
		totalBytes int
		truncated  bool
	)

	pump := func(stream string, r io.Reader, dst *bytes.Buffer) {
		defer wg.Done()
		buf := make([]byte, 4096)
		for {
			n, rErr := r.Read(buf)
			if n > 0 {
				chunk := encoding.DecodeBytes(buf[:n])
				mu.Lock()
				remaining := maxShellOutput - totalBytes
				if remaining > 0 {
					if len(chunk) > remaining {
						chunk = chunk[:remaining]
						truncated = true
					}
					dst.WriteString(chunk)
					totalBytes += len(chunk)
				} else {
					truncated = true
				}
				mu.Unlock()
				if onChunk != nil && chunk != "" {
					onChunk(stream, chunk)
				}
			}
			if rErr != nil {
				return
			}
		}
	}

	wg.Add(2)
	go pump("stdout", stdoutPipe, &stdoutBuf)
	go pump("stderr", stderrPipe, &stderrBuf)

	waitErr := cmd.Wait()
	close(stopCh)
	wg.Wait()

	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}

	res := &proto.ShellExecResult{
		Shell:     e.shell.Name,
		Cwd:       cwd,
		Stdout:    stdoutBuf.String(),
		Stderr:    stderrBuf.String(),
		ExitCode:  exitCode,
		Truncated: truncated,
	}

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return res, &ToolError{Code: "timeout", Message: fmt.Sprintf("command timed out after %s", timeout), ExitCode: &exitCode}
	}
	if errors.Is(runCtx.Err(), context.Canceled) {
		return res, &ToolError{Code: "cancelled", Message: "command cancelled", ExitCode: &exitCode}
	}
	return res, nil
}
