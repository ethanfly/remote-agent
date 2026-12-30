package localagents

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type object = map[string]any

func field(m object, key string) object { v, _ := m[key].(object); return v }
func usesACP(p Provider) bool           { return p == OpenCode || p == Antigravity || p == Valimart }

type acpClient struct {
	in      *json.Encoder
	out     *bufio.Scanner
	seq     int
	session string
	text    strings.Builder
	emit    func(string)
	last    time.Time
}

func (c *acpClient) call(method string, params object) (object, error) {
	c.seq++
	if c.in.Encode(object{"jsonrpc": "2.0", "id": c.seq, "method": method, "params": params}) != nil {
		return nil, chatDenied
	}
	for c.out.Scan() {
		m := decode(c.out.Bytes())
		if m["jsonrpc"] != "2.0" {
			return nil, chatDenied
		}
		name := str(m, "method")
		if name == "" {
			result := field(m, "result")
			if m["id"] != float64(c.seq) || result == nil || m["error"] != nil {
				return nil, chatDenied
			}
			return result, nil
		}
		// No client filesystem, terminal or permission grants.
		if m["id"] != nil {
			if name != "session/request_permission" || c.in.Encode(object{"jsonrpc": "2.0", "id": m["id"], "result": object{"outcome": object{"outcome": "cancelled"}}}) != nil {
				return nil, chatDenied
			}
			continue
		}
		if method != "session/prompt" || name != "session/update" {
			continue
		}
		p := field(m, "params")
		if str(p, "sessionId") != c.session {
			return nil, chatDenied
		}
		u := field(p, "update")
		content := field(u, "content")
		if str(u, "sessionUpdate") == "agent_message_chunk" && str(content, "type") == "text" {
			c.text.WriteString(str(content, "text"))
			if c.text.Len() > 128<<10 {
				return nil, chatDenied
			}
			if time.Since(c.last) >= 100*time.Millisecond {
				c.emit(Clean(c.text.String(), 128<<10))
				c.last = time.Now()
			}
		}
	}
	return nil, chatDenied
}
func (c *acpClient) listed(root string) bool {
	params := object{"cwd": root}
	for page := 0; page < 50; page++ {
		result, err := c.call("session/list", params)
		if err != nil {
			return false
		}
		sessions, _ := result["sessions"].([]any)
		for _, raw := range sessions {
			item, _ := raw.(object)
			if str(item, "sessionId") == c.session {
				return str(item, "cwd") == root
			}
		}
		cursor := str(result, "nextCursor")
		if cursor == "" || len(cursor) > 4096 {
			return false
		}
		params["cursor"] = cursor
	}
	return false
}
// The Valimart Windows bundle identifies its ACP engine as OpenCode. Require
// both the bundled CLI path and matching branded version for this alias.
func valimartBundle(home, program, release, reported string) bool {
	d, _ := Lookup(Valimart)
	return program == filepath.Join(home, "AppData", "Local", d.WindowsCLI) && reported != "" && strings.TrimSpace(release) == "valimart v"+reported
}

func (q Chat) acp(ctx context.Context, program string, prev Summary, emit func(string)) (Answer, error) {
	d, _ := Lookup(q.Provider)
	if prev.native != "" && prev.path != d.History || !supportsACP(ctx, program) {
		return Answer{}, chatDenied
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Answer{}, chatDenied
	}
	cmd := exec.CommandContext(ctx, program, "acp")
	hideWindow(cmd)
	cmd.Dir = q.Root
	// Use the same home as the read-only history resolver. Do not inherit
	// provider tokens, database overrides or command startup hooks.
	cmd.Env = []string{"HOME=" + home, "USERPROFILE=" + home, "XDG_DATA_HOME=" + filepath.Join(home, ".local", "share")}
	for _, key := range []string{"PATH", "SystemRoot", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "TMPDIR", "LANG"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return Answer{}, chatDenied
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return Answer{}, chatDenied
	}
	c := acpClient{in: json.NewEncoder(in), out: bufio.NewScanner(out), emit: emit, session: prev.native}
	c.out.Buffer(nil, 1<<20)
	// Close the reader to interrupt a blocked scan, then allow a brief protocol cancellation.
	cmd.Cancel = func() error { return out.Close() }
	cmd.WaitDelay = 500 * time.Millisecond
	if cmd.Start() != nil {
		return Answer{}, chatDenied
	}
	defer func() {
		in.Close()
		out.Close()
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	init, err := c.call("initialize", object{"protocolVersion": 1, "clientCapabilities": object{}})
	agent := strings.ToLower(str(field(init, "agentInfo"), "name"))
	identity := agent == string(q.Provider) || q.Provider == Antigravity && (agent == "agy" || agent == "antigravity cli") || q.Provider == Valimart && (agent == "valimart-harness" || agent == "valimart harness")
	if q.Provider == Valimart && agent == "opencode" {
		identity = valimartBundle(home, program, inspectCLI(ctx, program, "--version"), str(field(init, "agentInfo"), "version"))
	}
	if err != nil || init["protocolVersion"] != float64(1) || !identity {
		return Answer{}, chatDenied
	}
	caps := field(init, "agentCapabilities")
	sessions := field(caps, "sessionCapabilities")
	if field(sessions, "resume") == nil && caps["loadSession"] != true {
		return Answer{}, chatDenied
	}
	params := object{"cwd": q.Root, "mcpServers": []any{}}
	method := "session/new"
	if c.session != "" {
		if field(sessions, "list") != nil && !c.listed(q.Root) {
			return Answer{}, chatDenied
		}
		params["sessionId"] = c.session
		switch {
		case field(sessions, "resume") != nil:
			method = "session/resume"
		case caps["loadSession"] == true:
			method = "session/load"
		default:
			return Answer{}, chatDenied
		}
	}
	result, err := c.call(method, params)
	id := str(result, "sessionId")
	if c.session == "" {
		c.session = id
	}
	if err != nil || !ValidSessionID(c.session) || id != "" && id != c.session {
		return Answer{}, chatDenied
	}
	if q.Model != "" {
		if _, err = c.call("session/set_model", object{"sessionId": c.session, "modelId": q.Model}); err != nil {
			return Answer{}, chatDenied
		}
	}
	if ctx.Err() != nil {
		return Answer{}, chatDenied
	}
	result, err = c.call("session/prompt", object{"sessionId": c.session, "prompt": []object{{"type": "text", "text": q.Prompt}}})
	if ctx.Err() != nil {
		c.in.Encode(object{"jsonrpc": "2.0", "method": "session/cancel", "params": object{"sessionId": c.session}})
		in.Close()
		cmd.Wait()
		return Answer{}, ctx.Err()
	}
	if err != nil || str(result, "stopReason") != "end_turn" || c.text.Len() == 0 {
		return Answer{}, chatDenied
	}
	r := reader{HistoryQuery: HistoryQuery{Device: q.Device, Provider: q.Provider}}
	return Answer{ID: r.key(d.History, c.session, q.Root), Text: Clean(c.text.String(), 128<<10)}, nil
}
