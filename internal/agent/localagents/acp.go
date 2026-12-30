package localagents

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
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
	in          *json.Encoder
	out         *bufio.Scanner
	seq         int
	session     string
	text        strings.Builder
	emit        func(string)
	onStep      func(ProgressStep)
	autoApprove bool
	deniedPerms int
	last        time.Time
}

func (c *acpClient) emitStep(step ProgressStep) {
	if c.onStep == nil {
		return
	}
	step.Title = strings.TrimSpace(Clean(step.Title, 160))
	if step.Title == "" {
		return
	}
	step.ID = Clean(step.ID, 64)
	step.Status = Clean(step.Status, 32)
	c.onStep(step)
}

func selectAllowOnceOption(params object) string {
	opts, _ := params["options"].([]any)
	for _, raw := range opts {
		opt, _ := raw.(object)
		if opt == nil {
			continue
		}
		if str(opt, "kind") == "allow_once" {
			if id := str(opt, "optionId"); id != "" {
				return id
			}
		}
	}
	return ""
}

func (c *acpClient) handlePermission(id any, params object) error {
	tc := field(params, "toolCall")
	title := str(tc, "title")
	if title == "" {
		title = str(params, "title")
	}
	if title == "" {
		title = "本机工具操作"
	}
	if c.autoApprove {
		if optID := selectAllowOnceOption(params); optID != "" {
			if c.in.Encode(object{"jsonrpc": "2.0", "id": id, "result": object{"outcome": object{"outcome": "selected", "optionId": optID}}}) != nil {
				return newChatErr("acp_error", "ACP 权限响应写入失败")
			}
			c.emitStep(ProgressStep{ID: str(tc, "toolCallId"), Kind: "permission", Title: title, Status: "allowed"})
			return nil
		}
	}
	c.deniedPerms++
	if c.in.Encode(object{"jsonrpc": "2.0", "id": id, "result": object{"outcome": object{"outcome": "cancelled"}}}) != nil {
		return newChatErr("acp_error", "ACP 权限拒绝响应写入失败")
	}
	c.emitStep(ProgressStep{ID: str(tc, "toolCallId"), Kind: "permission", Title: title, Status: "cancelled"})
	return nil
}

func (c *acpClient) call(method string, params object) (object, error) {
	c.seq++
	if c.in.Encode(object{"jsonrpc": "2.0", "id": c.seq, "method": method, "params": params}) != nil {
		return nil, newChatErr("acp_error", "ACP 请求发送失败")
	}
	for c.out.Scan() {
		m := decode(c.out.Bytes())
		if m["jsonrpc"] != "2.0" {
			return nil, newChatErr("acp_error", "ACP 响应格式无效")
		}
		name := str(m, "method")
		if name == "" {
			if m["error"] != nil {
				errMsg := ""
				if errObj := field(m, "error"); errObj != nil {
					errMsg = str(errObj, "message")
				}
				if detail := classifyFailureDetail(errMsg); detail != "" {
					return nil, newChatErr("acp_error", detail)
				}
				return nil, newChatErr("acp_error", fmt.Sprintf("ACP 调用 %s 返回错误", method))
			}
			result := field(m, "result")
			if m["id"] != float64(c.seq) || result == nil {
				return nil, newChatErr("acp_error", fmt.Sprintf("ACP 调用 %s 响应不匹配", method))
			}
			return result, nil
		}
		// Never expose client filesystem or terminal callbacks; policy-gate permission requests.
		if m["id"] != nil {
			if name != "session/request_permission" {
				return nil, newChatErr("acp_error", "ACP 发起了未授权的客户端回调："+Clean(name, 48))
			}
			if err := c.handlePermission(m["id"], field(m, "params")); err != nil {
				return nil, err
			}
			continue
		}
		if method != "session/prompt" || name != "session/update" {
			continue
		}
		p := field(m, "params")
		if str(p, "sessionId") != c.session {
			return nil, newChatErr("acp_error", "ACP 更新事件的会话标识不匹配")
		}
		u := field(p, "update")
		switch str(u, "sessionUpdate") {
		case "agent_message_chunk":
			content := field(u, "content")
			if str(content, "type") == "text" {
				c.text.WriteString(str(content, "text"))
				if c.text.Len() > 128<<10 {
					return nil, newChatErr("acp_error", "本机回复超出 128KB 传输上限")
				}
				if time.Since(c.last) >= 100*time.Millisecond {
					c.emit(Clean(c.text.String(), 128<<10))
					c.last = time.Now()
				}
			}
		case "tool_call", "tool_call_update":
			title := str(u, "title")
			if title == "" {
				title = str(u, "kind")
			}
			if title == "" {
				title = "工具调用"
			}
			status := str(u, "status")
			if status == "" {
				status = "in_progress"
			}
			c.emitStep(ProgressStep{
				ID:     str(u, "toolCallId"),
				Kind:   "tool",
				Title:  title,
				Status: status,
			})
		case "plan":
			entries, _ := u["entries"].([]any)
			for i, raw := range entries {
				if i >= 8 {
					break
				}
				entry, _ := raw.(object)
				if entry == nil {
					continue
				}
				content := str(entry, "content")
				if content == "" {
					continue
				}
				status := str(entry, "status")
				if status == "" {
					status = "pending"
				}
				c.emitStep(ProgressStep{
					ID:     fmt.Sprintf("plan-%d", i+1),
					Kind:   "plan",
					Title:  content,
					Status: status,
				})
			}
		}
	}
	return nil, newChatErr("acp_error", "ACP 进程意外断开连接")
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

func (q Chat) acp(ctx context.Context, program string, prev Summary, opts ChatOptions) (Answer, error) {
	d, _ := Lookup(q.Provider)
	if prev.native != "" && prev.path != d.History || !supportsACP(ctx, program) {
		return Answer{}, newChatErr("acp_error", "当前本机 CLI 不支持 ACP 协议或会话路径不匹配")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Answer{}, newChatErr("exec_error", "无法获取设备用户目录")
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
	var stderrBuf stderrCapture
	cmd.Stderr = &stderrBuf
	out, err := cmd.StdoutPipe()
	if err != nil {
		return Answer{}, newChatErr("exec_error", "无法建立 ACP 输出通道")
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return Answer{}, newChatErr("exec_error", "无法建立 ACP 输入通道")
	}
	c := acpClient{
		in:          json.NewEncoder(in),
		out:         bufio.NewScanner(out),
		emit:        opts.Emit,
		onStep:      opts.OnStep,
		autoApprove: opts.AutoApproveACP,
		session:     prev.native,
	}
	c.out.Buffer(nil, 1<<20)
	// Close the reader to interrupt a blocked scan, then allow a brief protocol cancellation.
	cmd.Cancel = func() error { return out.Close() }
	cmd.WaitDelay = 500 * time.Millisecond
	if cmd.Start() != nil {
		return Answer{}, newChatErr("exec_error", "无法启动本机 ACP 进程")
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
	if err != nil {
		if detail := classifyFailureDetail(string(stderrBuf)); detail != "" {
			return Answer{}, newChatErr("acp_error", detail)
		}
		return Answer{}, err
	}
	agent := strings.ToLower(str(field(init, "agentInfo"), "name"))
	identity := agent == string(q.Provider) || q.Provider == Antigravity && (agent == "agy" || agent == "antigravity cli") || q.Provider == Valimart && (agent == "valimart-harness" || agent == "valimart harness")
	if q.Provider == Valimart && agent == "opencode" {
		identity = valimartBundle(home, program, inspectCLI(ctx, program, "--version"), str(field(init, "agentInfo"), "version"))
	}
	if init["protocolVersion"] != float64(1) || !identity {
		return Answer{}, newChatErr("acp_error", "ACP 协议版本或代理身份校验失败")
	}
	caps := field(init, "agentCapabilities")
	sessions := field(caps, "sessionCapabilities")
	if field(sessions, "resume") == nil && caps["loadSession"] != true {
		return Answer{}, newChatErr("acp_error", "本机 ACP 代理不支持恢复或加载会话")
	}
	params := object{"cwd": q.Root, "mcpServers": []any{}}
	method := "session/new"
	if c.session != "" {
		if field(sessions, "list") != nil && !c.listed(q.Root) {
			return Answer{}, newChatErr("not_found", "ACP 会话未在当前工作目录列表中找到，无法续聊")
		}
		params["sessionId"] = c.session
		switch {
		case field(sessions, "resume") != nil:
			method = "session/resume"
		case caps["loadSession"] == true:
			method = "session/load"
		default:
			return Answer{}, newChatErr("acp_error", "本机 ACP 代理不支持恢复会话")
		}
	}
	result, err := c.call(method, params)
	if err != nil {
		return Answer{}, err
	}
	id := str(result, "sessionId")
	if c.session == "" {
		c.session = id
	}
	if !ValidSessionID(c.session) || id != "" && id != c.session {
		return Answer{}, newChatErr("acp_error", "ACP 返回了无效的会话标识")
	}
	if q.Model != "" {
		if _, err = c.call("session/set_model", object{"sessionId": c.session, "modelId": q.Model}); err != nil {
			return Answer{}, newChatErr("cli_error", "设置模型失败，请检查该模型名是否受当前本机 Agent 支持")
		}
	}
	if ctx.Err() != nil {
		return Answer{}, ctx.Err()
	}
	result, err = c.call("session/prompt", object{"sessionId": c.session, "prompt": []object{{"type": "text", "text": q.Prompt}}})
	if ctx.Err() != nil {
		c.in.Encode(object{"jsonrpc": "2.0", "method": "session/cancel", "params": object{"sessionId": c.session}})
		in.Close()
		cmd.Wait()
		return Answer{}, ctx.Err()
	}
	if err != nil {
		if detail := classifyFailureDetail(string(stderrBuf)); detail != "" {
			return Answer{}, newChatErr("acp_error", detail)
		}
		return Answer{}, err
	}
	stopReason := str(result, "stopReason")
	if stopReason != "end_turn" || c.text.Len() == 0 {
		if c.deniedPerms > 0 {
			return Answer{}, newChatErr("permission_denied", "本机 Agent 请求了工具权限并被策略拒绝（如需自动允许单次工具操作，请开启完全控制并关闭本机高危确认）")
		}
		if detail := classifyFailureDetail(string(stderrBuf)); detail != "" {
			return Answer{}, newChatErr("acp_error", detail)
		}
		if stopReason != "" && stopReason != "end_turn" {
			return Answer{}, newChatErr("acp_error", "本机 Agent 提前结束（原因："+Clean(stopReason, 32)+"）")
		}
		return Answer{}, newChatErr("acp_error", "本机 Agent 未返回有效文本回复")
	}
	r := reader{HistoryQuery: HistoryQuery{Device: q.Device, Provider: q.Provider}}
	return Answer{ID: r.key(d.History, c.session, q.Root), Text: Clean(c.text.String(), 128<<10)}, nil
}
