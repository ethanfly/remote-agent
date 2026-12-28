package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

const maxSandboxOutput = 4 * 1024 * 1024

func combineOutput(stdout, stderr string) string {
	if stdout == "" {
		return stderr
	}
	if stderr == "" {
		return stdout
	}
	if strings.HasSuffix(stdout, "\n") {
		return stdout + stderr
	}
	return stdout + "\n" + stderr
}

func exitCodePtr(v int) *int { return &v }

// runFreeHandDeviceBash forwards a FreeHand bash request to the remote device via the
// existing Coordinator.ExecuteToolWithID pipeline (policy, risk, approval center, audit, streaming chunks).
func (c *Coordinator) runFreeHandDeviceBash(execCtx context.Context, turn *freeHandActiveTurn, command, workdir string, timeoutS int, callID string, capped bool, maxSec int) map[string]any {
	args := map[string]any{
		"command":    command,
		"timeout_ms": timeoutS * 1000,
	}
	if strings.TrimSpace(workdir) != "" {
		args["cwd"] = strings.TrimSpace(workdir)
	}
	argsJSON, _ := json.Marshal(args)

	rec, err := c.ExecuteToolWithID(execCtx, turn.user, turn.device, turn.session.ID, proto.ToolShellExec, argsJSON, callID)
	noteExtra := ""
	if capped {
		noteExtra = fmt.Sprintf("timeout capped to %ds by device policy", maxSec)
	}

	if rec == nil {
		msg := "执行失败"
		if err != nil {
			msg = err.Error()
		}
		return map[string]any{"ok": false, "exit_code": 1, "output": msg, "note": appendNote("device execution failed", noteExtra)}
	}

	switch rec.Status {
	case proto.CallStatusSucceeded:
		var sr proto.ShellExecResult
		text := ""
		rc := 0
		shell := ""
		truncated := false
		if len(rec.RawOutput) > 0 && json.Unmarshal(rec.RawOutput, &sr) == nil && (sr.Shell != "" || sr.Stdout != "" || sr.Stderr != "" || sr.ExitCode != 0) {
			text = combineOutput(sr.Stdout, sr.Stderr)
			rc = sr.ExitCode
			shell = sr.Shell
			truncated = sr.Truncated
		} else if json.Unmarshal([]byte(rec.OutputText), &sr) == nil && (sr.Shell != "" || sr.Stdout != "" || sr.Stderr != "" || sr.ExitCode != 0) {
			text = combineOutput(sr.Stdout, sr.Stderr)
			rc = sr.ExitCode
			shell = sr.Shell
			truncated = sr.Truncated
		} else {
			text = rec.OutputText
		}
		if rec.ExitCode != nil {
			rc = *rec.ExitCode
		}
		notes := []string{}
		if shell != "" {
			notes = append(notes, "shell: "+shell)
		}
		if truncated {
			notes = append(notes, "output truncated by device")
		}
		if noteExtra != "" {
			notes = append(notes, noteExtra)
		}
		return map[string]any{
			"ok":        true,
			"exit_code": rc,
			"output":    text,
			"note":      strings.Join(notes, "; "),
		}
	case proto.CallStatusTimeout:
		out := rec.OutputText
		if rec.ErrorText != "" && !strings.Contains(out, rec.ErrorText) {
			out = combineOutput(out, rec.ErrorText)
		}
		return map[string]any{
			"ok":        false,
			"timed_out": true,
			"timeout_s": timeoutS,
			"exit_code": 124,
			"output":    out,
			"note":      appendNote("device command timed out", noteExtra),
		}
	case proto.CallStatusDenied:
		msg := rec.ErrorText
		if msg == "" {
			msg = "denied by policy or approval"
		}
		return map[string]any{
			"ok":        false,
			"exit_code": 1,
			"output":    msg,
			"note":      "denied (policy/approval); do not retry the same command without changing approach",
		}
	case proto.CallStatusCancelled:
		return map[string]any{
			"ok":        false,
			"exit_code": 130,
			"output":    "command cancelled by user",
			"note":      "cancelled",
		}
	default:
		out := rec.OutputText
		msg := rec.ErrorText
		if err != nil && err.Error() != "" {
			msg = appendNote(msg, err.Error())
		}
		if msg != "" && !strings.Contains(out, msg) {
			out = combineOutput(out, msg)
		}
		if out == "" {
			out = "device command failed"
		}
		rc := 1
		if rec.ExitCode != nil {
			rc = *rec.ExitCode
		}
		return map[string]any{
			"ok":        false,
			"exit_code": rc,
			"output":    out,
			"note":      appendNote("device execution failed", noteExtra),
		}
	}
}

type sandboxRunResult struct {
	Stdout    string
	Stderr    string
	ExitCode  int
	TimedOut  bool
	Cancelled bool
	Truncated bool
	ErrText   string
}

// runFreeHandSandboxBash runs a FreeHand bash command inside this session's isolated Docker sandbox,
// while preserving the platform risk classification, device policy and approval center.
func (c *Coordinator) runFreeHandSandboxBash(execCtx context.Context, turn *freeHandActiveTurn, command, _ string, timeoutS int, callID string) map[string]any {
	m := c.peekFreeHand()
	if m == nil {
		return map[string]any{"ok": false, "exit_code": 1, "output": "FreeHand sandbox unavailable"}
	}
	device, err := c.store.GetDeviceByID(execCtx, turn.device.ID)
	if err != nil || device.RevokedAt != 0 || device.Status == "revoked" || execCtx.Value(wechatApproval{}) != nil {
		return map[string]any{"ok": false, "exit_code": 1, "output": "sandbox authorization unavailable"}
	}
	if role, ok := c.store.GetUserDeviceRole(execCtx, turn.user, device); !ok || !role.CanOperate() {
		return map[string]any{"ok": false, "exit_code": 1, "output": "operator role required"}
	}
	policy := device.Policy.Normalize()
	timeoutS = min(timeoutS, policy.MaxCommandTimeoutSec)

	sid := turn.session.ID
	sbxWorkdir := "/fhdata/workspace/" + sid

	// Register cancellation so the tool card's cancel button works for sandbox calls too.
	execRunCtx, execRunCancel := context.WithCancel(execCtx)
	c.mu.Lock()
	c.cancels[callID] = execRunCancel
	c.mu.Unlock()
	defer func() {
		execRunCancel()
		c.mu.Lock()
		delete(c.cancels, callID)
		c.mu.Unlock()
	}()
	execCtx = execRunCtx

	approvalCwd := readSandboxCwd(m.exchangeDir(sid), sbxWorkdir)
	args := map[string]any{
		"command":    command,
		"cwd":        approvalCwd,
		"timeout_ms": timeoutS * 1000,
		"target":     "sandbox",
	}
	argsJSON, _ := json.Marshal(args)
	argsHash, _ := proto.ComputeArgsHash(callID, device.ID, proto.ToolShellExec, argsJSON)

	risk, reason := guard.ClassifyRisk(proto.ToolShellExec, argsJSON)
	needsApproval, _ := guard.NeedsApproval(proto.ToolShellExec, risk, policy)
	reason = "沙箱容器执行（服务端隔离容器）: " + reason

	initialStatus := proto.CallStatusQueued
	if needsApproval {
		initialStatus = proto.CallStatusPendingApproval
	}
	now := time.Now().UnixMilli()
	rec := &store.ToolCallRecord{
		ID:         callID,
		SessionID:  turn.session.ID,
		DeviceID:   device.ID,
		DeviceName: device.Name,
		UserID:     turn.user.ID,
		Username:   turn.user.Username,
		Tool:       proto.ToolShellExec,
		Args:       argsJSON,
		ArgsHash:   argsHash,
		RiskLevel:  risk,
		Status:     initialStatus,
		CreatedAt:  now,
	}
	if err := c.store.CreateToolCall(context.Background(), rec); err != nil {
		return map[string]any{"ok": false, "exit_code": 1, "output": "failed to record sandbox tool call: " + err.Error()}
	}
	c.broker.PublishSession(turn.session.ID, "tool_created", rec)

	// Approval flow mirrors executeValidated, scoped to the Docker sandbox.
	// Sandbox commands never touch the user's device, so local-tray confirmation does not apply.
	if needsApproval {
		ttl := time.Duration(policy.ApprovalTTLSec) * time.Second
		approvalID := auth.NewID("apr")
		ap := &store.Approval{
			ID:            approvalID,
			CallID:        callID,
			SessionID:     turn.session.ID,
			DeviceID:      device.ID,
			DeviceName:    device.Name + " · 沙箱",
			RequestedBy:   turn.user.ID,
			RequesterName: turn.user.Username,
			Tool:          proto.ToolShellExec,
			Args:          argsJSON,
			ArgsHash:      argsHash,
			RiskLevel:     risk,
			Reason:        reason,
			RequireLocal:  false,
			State:         proto.ApprovalPending,
			ExpiresAt:     time.Now().Add(ttl).UnixMilli(),
			CreatedAt:     time.Now().UnixMilli(),
		}
		waitCh := make(chan approvalResult, 1)
		c.mu.Lock()
		c.waiters[approvalID] = waitCh
		c.mu.Unlock()
		defer func() {
			c.mu.Lock()
			delete(c.waiters, approvalID)
			c.mu.Unlock()
		}()
		if err := c.store.CreateApproval(context.Background(), ap); err != nil {
			_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusFailed, "", "failed to create approval", nil, 0, time.Now().UnixMilli())
			rec.Status = proto.CallStatusFailed
			rec.ErrorText = "failed to create approval"
			c.broker.PublishSession(turn.session.ID, "tool_done", rec)
			return map[string]any{"ok": false, "exit_code": 1, "output": "failed to create approval: " + err.Error()}
		}
		_ = c.store.SetToolCallApproval(context.Background(), callID, approvalID)
		rec.ApprovalID = approvalID

		c.broker.PublishSession(turn.session.ID, "approval_created", ap)
		if c.ApprovalNotice != nil {
			c.ApprovalNotice(turn.user.ID, approvalID)
		}
		c.broker.BroadcastUsers("approval_created", map[string]string{"id": approvalID})

		timer := time.NewTimer(ttl)
		defer timer.Stop()
		denied := ""
		select {
		case res := <-waitCh:
			if res.state != proto.ApprovalApproved {
				denied = "denied by " + res.channel
			}
		case <-timer.C:
			_, _ = c.store.ExpirePendingApprovals(context.Background(), time.Now().UnixMilli())
			denied = "approval expired"
		case <-execCtx.Done():
			_, _ = c.ResolveApproval(context.Background(), ap.ID, proto.ApprovalDenied, "system", "cancelled")
			fin := time.Now().UnixMilli()
			_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusCancelled, "", "cancelled while awaiting approval", nil, 0, fin)
			rec.Status = proto.CallStatusCancelled
			rec.ErrorText = "cancelled while awaiting approval"
			rec.FinishedAt = fin
			c.broker.PublishSession(turn.session.ID, "tool_done", rec)
			return map[string]any{"ok": false, "exit_code": 130, "output": "cancelled while awaiting approval", "note": "cancelled"}
		}
		if denied != "" {
			fin := time.Now().UnixMilli()
			_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusDenied, "", denied, nil, 0, fin)
			rec.Status = proto.CallStatusDenied
			rec.ErrorText = denied
			rec.FinishedAt = fin
			c.broker.PublishSession(turn.session.ID, "tool_done", rec)
			return map[string]any{"ok": false, "exit_code": 1, "output": denied, "note": "denied (policy/approval); do not retry the same command without changing approach"}
		}
	}

	// Approval may have taken several minutes. Check that the device grant and
	// policy still apply before a container receives any session data.
	latest, err := c.store.GetDeviceByID(execCtx, device.ID)
	if err == nil {
		role, ok := c.store.GetUserDeviceRole(execCtx, turn.user, latest)
		if !ok || !role.CanOperate() || latest.RevokedAt != 0 || latest.Status == "revoked" || latest.Policy.Normalize() != policy {
			err = errors.New("device access or policy changed; please submit again")
		}
	}
	var container string
	if err == nil {
		container, err = m.ensureSandbox(execCtx, sid)
	}
	var snapshot []byte
	if err == nil {
		snapshot, err = m.exportTranscript(sid)
	}
	if err != nil {
		fin := time.Now().UnixMilli()
		_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusFailed, "", err.Error(), nil, 0, fin)
		rec.Status = proto.CallStatusFailed
		rec.ErrorText = err.Error()
		rec.FinishedAt = fin
		c.broker.PublishSession(turn.session.ID, "tool_done", rec)
		return map[string]any{"ok": false, "exit_code": 1, "output": "无法启动沙箱容器: " + err.Error(), "note": "sandbox unavailable"}
	}

	defer os.Remove(filepath.Join(m.exchangeDir(sid), "transcript.json"))
	startedAt := time.Now().UnixMilli()
	rec.Status = proto.CallStatusRunning
	rec.StartedAt = startedAt
	_ = c.store.UpdateToolCallStatus(context.Background(), callID, proto.CallStatusRunning, "", "", nil, startedAt, 0)
	c.broker.PublishSession(turn.session.ID, "tool_start", rec)

	res := runSandboxExecOnce(execCtx, m, container, sid, sbxWorkdir, command, callID, timeoutS, func(stream, data string) {
		c.broker.PublishSession(turn.session.ID, "tool_chunk", proto.ToolChunkPayload{
			CallID: callID, Stream: stream, Data: data,
		})
	}, approvalCwd)
	if !res.Cancelled && !res.TimedOut {
		raw, e := readExchangeFile(m.exchangeDir(sid), "transcript.json", 16<<20)
		if e == nil && !bytes.Equal(raw, snapshot) {
			_, e = c.WriteFreeHandContext(turn.contextToken, raw)
		}
		if e != nil {
			res.Stderr = combineOutput(res.Stderr, "Invalid sandbox transcript edit; original retained.")
		}
	}

	fin := time.Now().UnixMilli()
	status := proto.CallStatusSucceeded
	errText := ""
	switch {
	case res.Cancelled:
		status = proto.CallStatusCancelled
		errText = "command cancelled"
	case res.TimedOut:
		status = proto.CallStatusTimeout
		errText = fmt.Sprintf("command timed out after %ds", timeoutS)
	case res.ErrText != "":
		status = proto.CallStatusFailed
		errText = res.ErrText
	case res.ExitCode != 0:
		status = proto.CallStatusFailed
		errText = fmt.Sprintf("exit code %d", res.ExitCode)
	}
	finalCwd := readSandboxCwd(m.exchangeDir(sid), sbxWorkdir)
	result := proto.ShellExecResult{
		Shell:     "bash (sandbox)",
		Cwd:       finalCwd,
		Stdout:    res.Stdout,
		Stderr:    res.Stderr,
		ExitCode:  res.ExitCode,
		Truncated: res.Truncated,
	}
	outputJSON, _ := json.Marshal(result)
	rec.Status = status
	rec.OutputText = string(outputJSON)
	rec.ExitCode = exitCodePtr(res.ExitCode)
	rec.ErrorText = errText
	rec.FinishedAt = fin
	_ = c.store.UpdateToolCallStatus(context.Background(), callID, status, rec.OutputText, errText, rec.ExitCode, startedAt, fin)
	c.broker.PublishSession(turn.session.ID, "tool_done", rec)

	out := combineOutput(res.Stdout, res.Stderr)
	note := "sandbox container (isolated on server; not the remote device)"
	if res.Truncated {
		note += "; output truncated"
	}
	if errText != "" {
		note += "; " + errText
	}
	ret := map[string]any{
		"ok":        status == proto.CallStatusSucceeded,
		"exit_code": res.ExitCode,
		"output":    out,
		"note":      note,
	}
	if res.TimedOut {
		ret["timed_out"] = true
		ret["timeout_s"] = timeoutS
	}
	return ret
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (m *freeHandManager) exportTranscript(sid string) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(m.sessionDir(sid), "transcript.json"))
	if err != nil {
		return nil, err
	}
	if len(raw) > 16<<20 {
		return nil, errors.New("transcript too large for sandbox")
	}
	f, err := os.CreateTemp(m.exchangeDir(sid), ".export-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return nil, errors.Join(err, closeErr)
	}
	return raw, os.Rename(f.Name(), filepath.Join(m.exchangeDir(sid), "transcript.json"))
}

func readExchangeFile(dir, name string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("invalid sandbox file")
	}
	f, err := root.OpenFile(name, os.O_RDONLY|sandboxNonblock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("invalid sandbox file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(raw)) > limit {
		return nil, errors.New("oversize sandbox file")
	}
	return raw, err
}

func readSandboxCwd(sessionDir, fallback string) string {
	raw, err := readExchangeFile(sessionDir, ".sandbox-cwd", 4096)
	if err != nil {
		return fallback
	}
	cwd := strings.TrimSpace(string(raw))
	if cwd == "" || !strings.HasPrefix(cwd, "/") || strings.ContainsAny(cwd, "\r\n\x00") {
		return fallback
	}
	return cwd
}

func runSandboxExecOnce(parent context.Context, m *freeHandManager, container, sid, workdir, command, execID string, timeoutS int, onChunk func(stream, data string), prevCwd string) sandboxRunResult {
	var result sandboxRunResult
	runCtx, cancel := context.WithTimeout(parent, time.Duration(timeoutS)*time.Second)
	defer cancel()

	// Persist working directory across bash calls without polluting the workspace folder.
	sessContDir := "/fhdata/sessions/" + sid
	fullScript := fmt.Sprintf("cd %s 2>/dev/null || cd %s\n{\n%s\n}\n_ra_rc=$?\nprintf '%%s' \"$PWD\" > %s/.sandbox-cwd.tmp && mv -f %s/.sandbox-cwd.tmp %s/.sandbox-cwd\nexit $_ra_rc\n",
		shellSingleQuote(prevCwd), shellSingleQuote(workdir), command, sessContDir, sessContDir, sessContDir)

	// Docker exec may already be a process group leader. Keep the script off argv.
	pyBoot := `import os,sys
if os.getpgrp() != os.getpid(): os.setsid()
name='/tmp/.ra-cmd-'+sys.argv[1]+'.sh'
with open(name,'xb') as script: script.write(sys.stdin.buffer.read())
with open('/tmp/.ra-pid-'+sys.argv[1],'x') as f: f.write(str(os.getpid()))
os.execvp('bash',['bash',name])`
	cmd := exec.Command(m.dockerBin, "exec", "-i", "-w", workdir, container, "python3", "-I", "-c", pyBoot, execID)
	cmd.Stdin = strings.NewReader(fullScript)
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		result.ExitCode = 1
		result.ErrText = err.Error()
		cleanupSandboxExec(m, container, execID)
		return result
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		result.ExitCode = 1
		result.ErrText = err.Error()
		cleanupSandboxExec(m, container, execID)
		return result
	}
	if err := cmd.Start(); err != nil {
		result.ExitCode = 1
		result.ErrText = "start sandbox command: " + err.Error()
		cleanupSandboxExec(m, container, execID)
		return result
	}

	var mu sync.Mutex
	var stdout, stderr strings.Builder
	total := 0
	pump := func(stream string, r io.Reader, dst *strings.Builder) {
		buf := make([]byte, 4096)
		for {
			n, rErr := r.Read(buf)
			if n > 0 {
				chunk := string(buf[:n])
				mu.Lock()
				remaining := maxSandboxOutput - total
				if remaining > 0 {
					if len(chunk) > remaining {
						chunk = chunk[:remaining]
						result.Truncated = true
					}
					dst.WriteString(chunk)
					total += len(chunk)
				} else {
					result.Truncated = true
					chunk = ""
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
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); pump("stdout", stdoutPipe, &stdout) }()
	go func() { defer wg.Done(); pump("stderr", stderrPipe, &stderr) }()

	var exitCode int32
	waitErrCh := make(chan error, 1)
	go func() {
		// Wait must not race with pipe reads; wait for pumps first.
		wg.Wait()
		err := cmd.Wait()
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				atomic.StoreInt32(&exitCode, int32(ee.ExitCode()))
			} else {
				atomic.StoreInt32(&exitCode, -1)
			}
		}
		waitErrCh <- err
	}()

	var waitErr error
	select {
	case waitErr = <-waitErrCh:
	case <-runCtx.Done():
		// Kill the in-container process group first, then the docker exec client.
		killSandboxExec(m, container, execID)
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		waitErr = <-waitErrCh
		if parent.Err() != nil {
			result.Cancelled = true
		} else {
			result.TimedOut = true
		}
	}

	mu.Lock()
	result.Stdout = stdout.String()
	result.Stderr = stderr.String()
	mu.Unlock()

	if result.TimedOut {
		result.ExitCode = 124
		result.ErrText = fmt.Sprintf("command timed out after %ds", timeoutS)
	} else if result.Cancelled {
		result.ExitCode = 130
		result.ErrText = "command cancelled"
	} else {
		result.ExitCode = int(atomic.LoadInt32(&exitCode))
		if waitErr != nil && result.ExitCode == 0 {
			result.ExitCode = 1
			result.ErrText = waitErr.Error()
		}
	}
	cleanupSandboxExec(m, container, execID)
	return result
}

func killSandboxExec(m *freeHandManager, container, execID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	script := `import os,sys,time,signal
for i in range(40):
    try:
        with open('/tmp/.ra-pid-'+sys.argv[1]) as f: pid=int(f.read(16))
        if pid>1: os.killpg(pid,signal.SIGKILL)
        break
    except (FileNotFoundError,ValueError): time.sleep(.025)
    except ProcessLookupError: break`
	cmd := exec.CommandContext(ctx, m.dockerBin, "exec", container, "python3", "-I", "-c", script, execID)
	if out, err := cmd.CombinedOutput(); err != nil {
		slog.Debug("kill sandbox exec", "container", container, "exec_id", execID, "err", err, "out", string(out))
	}
}

func cleanupSandboxExec(m *freeHandManager, container, execID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	rm := fmt.Sprintf("rm -f /tmp/.ra-pid-%s /tmp/.ra-cmd-%s.sh", execID, execID)
	_ = exec.CommandContext(ctx, m.dockerBin, "exec", container, "sh", "-c", rm).Run()
}
