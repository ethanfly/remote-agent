package localagents

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

type Chat struct {
	Provider                        Provider
	Device, Root, ID, Model, Prompt string
}
type Answer struct{ ID, Text string }

// ProgressStep describes an intermediate tool call, plan entry, or permission
// decision emitted by a local agent (e.g. ACP session/update).
type ProgressStep struct {
	ID     string `json:"id,omitempty"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Status string `json:"status,omitempty"`
}

// ChatOptions configures streaming callbacks and local policy behavior for RunChatWithOptions.
type ChatOptions struct {
	Emit           func(string)
	OnStep         func(ProgressStep)
	AutoApproveACP bool
}

// ChatError carries a safe, redacted, actionable failure reason.
type ChatError struct {
	Code    string
	Message string
}

func (e *ChatError) Error() string { return e.Message }

func newChatErr(code, msg string) error {
	return &ChatError{Code: code, Message: msg}
}

// ChatErrorInfo extracts a safe error code and user-facing message from a RunChat error.
func ChatErrorInfo(err error) (code, msg string) {
	if err == nil {
		return "", ""
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled", "执行已停止"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", "执行超时"
	}
	var ce *ChatError
	if errors.As(err, &ce) && ce.Message != "" {
		c := ce.Code
		if c == "" {
			c = "exec_error"
		}
		return c, ce.Message
	}
	return "denied", "原生会话不可用"
}

type stderrCapture []byte

func (b *stderrCapture) Write(p []byte) (int, error) {
	const limit = 2048
	if len(*b) < limit {
		*b = append(*b, p[:min(len(p), limit-len(*b))]...)
	}
	return len(p), nil
}

func classifyFailureDetail(raw string) string {
	clean := strings.TrimSpace(Clean(raw, 240))
	if clean == "" {
		return ""
	}
	lower := strings.ToLower(clean)
	switch {
	case strings.Contains(lower, "not logged in") || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "authentication") || strings.Contains(lower, "invalid api key") || strings.Contains(lower, "api_key") || strings.Contains(lower, "login"):
		return "本机 CLI 尚未登录或凭证已失效，请先在设备上完成登录"
	case strings.Contains(lower, "model") && (strings.Contains(lower, "not found") || strings.Contains(lower, "invalid") || strings.Contains(lower, "unsupported") || strings.Contains(lower, "unknown")):
		return "模型名不受当前本机 CLI 支持，请清空模型栏使用默认模型或更换模型"
	case strings.Contains(lower, "not a git repository") || strings.Contains(lower, "trusted directory") || strings.Contains(lower, "untrusted"):
		return "当前工作目录未被本机 CLI 信任（建议使用 Git 仓库目录）"
	case strings.Contains(lower, "rate limit") || strings.Contains(lower, "429") || strings.Contains(lower, "quota"):
		return "模型服务触发限流或配额不足，请稍后重试"
	default:
		if idx := strings.IndexByte(clean, '\n'); idx >= 0 {
			clean = strings.TrimSpace(clean[:idx])
		}
		return Clean(clean, 160)
	}
}

var modelName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._:/-]{0,119}$")
var uuid = regexp.MustCompile("(?i)^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")
var sessionKey = regexp.MustCompile("^[a-f0-9]{64}$")
var chatDenied = errors.New("native session unavailable")
var busy sync.Map

// ValidHistoryID checks the opaque key returned by reader.key. The underlying
// CLI's own session identifier and the browser's run key have different formats.
func ValidHistoryID(id string) bool { return sessionKey.MatchString(id) }

func (q Chat) Valid() bool {
	return (usesACP(q.Provider) || q.Provider == Claude || q.Provider == Codex || q.Provider == Pi) && q.Device != "" && q.Root != "" && (q.ID == "" || ValidHistoryID(q.ID)) && (q.Model == "" || modelName.MatchString(q.Model)) && len(q.Prompt) <= 8000 && strings.TrimSpace(q.Prompt) != "" && !strings.ContainsRune(q.Prompt, 0)
}
func RunChat(parent context.Context, q Chat, roots []string, allowed func() bool, emit func(string)) (Answer, error) {
	return RunChatWithOptions(parent, q, roots, allowed, ChatOptions{Emit: emit})
}
func RunChatWithOptions(parent context.Context, q Chat, roots []string, allowed func() bool, opts ChatOptions) (Answer, error) {
	emit := opts.Emit
	if emit == nil {
		emit = func(string) {}
	}
	opts.Emit = emit
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if !q.Valid() {
		return Answer{}, newChatErr("invalid_args", "参数无效（请检查工作目录、模型名和消息内容）")
	}
	if !allowed() {
		return Answer{}, newChatErr("denied", "设备 Agent 中心未授权或已被停用")
	}
	authorized := false
	for _, root := range roots {
		if root == "*" && plainDir(q.Root) || filepath.IsAbs(root) && within(root, q.Root) {
			authorized = true
		}
	}
	if !authorized {
		return Answer{}, newChatErr("path_denied", "工作目录不在设备授权范围内或目录不存在")
	}
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !allowed() {
					cancel()
					return
				}
			}
		}
	}()
	var previous Summary
	if q.ID != "" {
		page, err := ReadHistory(ctx, HistoryQuery{Device: q.Device, Root: q.Root, Provider: q.Provider, ID: q.ID}, roots)
		if err != nil || len(page.Items) != 1 {
			return Answer{}, newChatErr("not_found", "未找到要继续的原生会话，请刷新历史列表或新建对话")
		}
		previous = page.Items[0]
		if previous.Project != q.Root || previous.Partial || previous.Archived || !ValidSessionID(previous.native) || !usesACP(q.Provider) && !uuid.MatchString(previous.native) {
			return Answer{}, newChatErr("denied", "该原生会话已归档、目录不匹配或不支持续聊")
		}
		lock := string(q.Provider) + previous.native
		if _, loaded := busy.LoadOrStore(lock, true); loaded {
			return Answer{}, newChatErr("busy", "该原生会话正在执行中，请等待完成或先停止")
		}
		defer busy.Delete(lock)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Answer{}, newChatErr("exec_error", "无法获取设备用户目录")
	}
	// Use the same verified CLI as inventory when a desktop launcher and
	// a working CLI are both present. Avoid launching unrelated providers.
	cards, err := scanProvider(ctx, runtime.GOOS, home, trustedPath(home, os.Getenv("PATH")), version, q.Provider)
	if err != nil {
		return Answer{}, err
	}
	for _, card := range cards {
		if card.ID == q.Provider && card.program != "" && card.Version != "" && allowed() {
			answer, err := q.execute(ctx, card.program, previous, opts)
			if err != nil {
				return Answer{}, err
			}
			// Require a readable native record before advertising a resumable session.
			page, err := ReadHistory(ctx, HistoryQuery{Device: q.Device, Root: q.Root, Provider: q.Provider, ID: answer.ID}, roots)
			if err != nil || len(page.Items) != 1 || page.Items[0].Project != q.Root || page.Items[0].Partial {
				return Answer{}, newChatErr("exec_error", "执行已完成，但未在本机历史中校验到新会话记录")
			}
			return answer, nil
		}
	}
	return Answer{}, newChatErr("unavailable", "设备上未找到可用的 "+string(q.Provider)+" CLI，请在「管理」中检查安装")
}
func (q Chat) execute(parent context.Context, program string, prev Summary, opts ChatOptions) (Answer, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if usesACP(q.Provider) {
		return q.acp(ctx, program, prev, opts)
	}
	emit := opts.Emit
	var args []string
	switch q.Provider {
	case Codex:
		args = []string{"exec"}
		if prev.native != "" {
			args = append(args, "resume")
		}
		args = append(args, "--json")
	case Claude:
		args = []string{"-p", "--verbose", "--output-format", "stream-json", "--include-partial-messages"}
		if prev.native != "" {
			args = append(args, "--resume", prev.native)
		}
	case Pi:
		args = []string{"--mode", "rpc", "--no-tools", "--no-extensions", "--no-skills", "--no-prompt-templates"}
		if prev.native != "" {
			args = append(args, "--session", prev.path)
		}
	}
	if q.Model != "" {
		args = append(args, "--model", q.Model)
	}
	if q.Provider == Codex {
		if prev.native != "" {
			args = append(args, prev.native)
		}
		args = append(args, "-")
	}
	if filepath.Ext(program) == ".js" {
		args = append([]string{program}, args...)
		program = "/usr/bin/node"
		if runtime.GOOS == "windows" {
			program = filepath.Join(os.Getenv("ProgramFiles"), "nodejs", "node.exe")
		}
		if !trustedFile(program, true) {
			return Answer{}, newChatErr("unavailable", "缺少受信任的 Node.js 运行环境")
		}
	}
	cmd := exec.CommandContext(ctx, program, args...)
	hideWindow(cmd)
	cmd.Dir = q.Root
	var stderrBuf stderrCapture
	cmd.Stderr = &stderrBuf
	out, err := cmd.StdoutPipe()
	if err != nil {
		return Answer{}, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return Answer{}, err
	}
	if err = cmd.Start(); err != nil {
		return Answer{}, newChatErr("exec_error", "无法启动本机 CLI 进程")
	}
	defer func() {
		cancel()
		in.Close()
		out.Close()
		if cmd.ProcessState == nil {
			cmd.Wait()
		}
	}()
	stop := context.AfterFunc(ctx, func() { out.Close() })
	defer stop()
	rpc := json.NewEncoder(in)
	if q.Provider == Pi {
		err = rpc.Encode(map[string]string{"type": "prompt", "message": q.Prompt})
	} else {
		_, err = in.Write([]byte(q.Prompt))
		in.Close()
	}
	if err != nil {
		return Answer{}, err
	}
	scanner := bufio.NewScanner(out)
	scanner.Buffer(nil, 1<<20)
	var native string
	var answer strings.Builder
	var lastSnapshot time.Time
	var streamErr string
	done := false
	for scanner.Scan() {
		event := decode(scanner.Bytes())
		kind := str(event, "type")
		if kind == "" || kind == "error" || kind == "turn.failed" || event["success"] == false || event["is_error"] == true {
			if msg := str(event, "message"); msg != "" {
				streamErr = msg
			} else if msg := str(event, "error"); msg != "" {
				streamErr = msg
			} else if errObj, _ := event["error"].(map[string]any); errObj != nil {
				streamErr = str(errObj, "message")
			} else if msg := str(event, "result"); msg != "" {
				streamErr = msg
			}
			detail := classifyFailureDetail(streamErr)
			if detail == "" {
				detail = classifyFailureDetail(string(stderrBuf))
			}
			if detail != "" {
				return Answer{}, newChatErr("cli_error", detail)
			}
			return Answer{}, newChatErr("cli_error", "本机 CLI 返回执行错误，请检查登录状态、模型配置和目录权限")
		}
		var id, piece string
		switch q.Provider {
		case Codex:
			if kind == "thread.started" {
				id = str(event, "thread_id")
			}
			if kind == "item.completed" {
				item, _ := event["item"].(map[string]any)
				if str(item, "type") == "agent_message" {
					piece = str(item, "text") + "\n"
				}
			}
			done = done || kind == "turn.completed"
		case Claude:
			id = str(event, "session_id")
			if kind == "stream_event" {
				inner, _ := event["event"].(map[string]any)
				delta, _ := inner["delta"].(map[string]any)
				if str(delta, "type") == "text_delta" {
					piece = str(delta, "text")
				}
			}
			if kind == "result" && str(event, "subtype") == "success" {
				done = true
				if answer.Len() == 0 {
					piece = str(event, "result")
				}
			}
		case Pi:
			if kind == "message_update" {
				delta, _ := event["assistantMessageEvent"].(map[string]any)
				if str(delta, "type") == "text_delta" {
					piece = str(delta, "delta")
				}
			}
			if kind == "agent_end" {
				if rpc.Encode(map[string]string{"type": "get_state"}) != nil {
					return Answer{}, newChatErr("cli_error", "Pi 会话状态读取失败")
				}
			}
			if kind == "response" && str(event, "command") == "get_state" {
				state, _ := event["data"].(map[string]any)
				id = str(state, "sessionId")
				done = true
			}
		}
		if id != "" {
			if !uuid.MatchString(id) || native != "" && native != id || prev.native != "" && prev.native != id {
				return Answer{}, newChatErr("cli_error", "本机 CLI 返回的会话标识与预期不一致")
			}
			native = id
		}
		if piece != "" {
			answer.WriteString(piece)
			if answer.Len() > 128<<10 {
				return Answer{}, newChatErr("cli_error", "本机回复超出 128KB 传输上限")
			}
			if time.Since(lastSnapshot) >= 100*time.Millisecond {
				emit(Clean(answer.String(), 128<<10))
				lastSnapshot = time.Now()
			}
		}
		if done && q.Provider == Pi {
			break
		}
	}
	if ctx.Err() != nil {
		return Answer{}, ctx.Err()
	}
	waitErr := error(nil)
	if q.Provider != Pi {
		waitErr = cmd.Wait()
	}
	if !done || native == "" || answer.Len() == 0 || scanner.Err() != nil || waitErr != nil {
		if detail := classifyFailureDetail(string(stderrBuf)); detail != "" {
			return Answer{}, newChatErr("cli_error", detail)
		}
		if waitErr != nil {
			return Answer{}, newChatErr("cli_error", "本机 CLI 非正常退出，请检查登录状态和工作目录")
		}
		return Answer{}, newChatErr("cli_error", "本机 CLI 未返回有效回复")
	}
	d, _ := Lookup(q.Provider)
	r := reader{HistoryQuery: HistoryQuery{Device: q.Device, Provider: q.Provider}}
	return Answer{ID: r.key(d.History, native, q.Root), Text: Clean(answer.String(), 128<<10)}, nil
}
