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

var modelName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._:/-]{0,119}$")
var uuid = regexp.MustCompile("(?i)^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")
var sessionKey = regexp.MustCompile("^[a-f0-9]{64}$")
var chatDenied = errors.New("native session unavailable")
var busy sync.Map

func (q Chat) Valid() bool {
	return (usesACP(q.Provider) || q.Provider == Claude || q.Provider == Codex || q.Provider == Pi) && q.Device != "" && q.Root != "" && (q.ID == "" || sessionKey.MatchString(q.ID)) && (q.Model == "" || modelName.MatchString(q.Model)) && len(q.Prompt) <= 8000 && strings.TrimSpace(q.Prompt) != "" && !strings.ContainsRune(q.Prompt, 0)
}
func RunChat(parent context.Context, q Chat, roots []string, allowed func() bool, emit func(string)) (Answer, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if !q.Valid() || !allowed() {
		return Answer{}, chatDenied
	}
	authorized := false
	for _, root := range roots {
		if root == "*" && plainDir(q.Root) || filepath.IsAbs(root) && within(root, q.Root) {
			authorized = true
		}
	}
	if !authorized {
		return Answer{}, chatDenied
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
			return Answer{}, chatDenied
		}
		previous = page.Items[0]
		if previous.Project != q.Root || previous.Partial || previous.Archived || !ValidSessionID(previous.native) || !usesACP(q.Provider) && !uuid.MatchString(previous.native) {
			return Answer{}, chatDenied
		}
		lock := string(q.Provider) + previous.native
		if _, loaded := busy.LoadOrStore(lock, true); loaded {
			return Answer{}, chatDenied
		}
		defer busy.Delete(lock)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Answer{}, chatDenied
	}
	// Use the same verified CLI as inventory when a desktop launcher and
	// a working CLI are both present. Avoid launching unrelated providers.
	cards, err := scanProvider(ctx, runtime.GOOS, home, trustedPath(home, os.Getenv("PATH")), version, q.Provider)
	if err != nil {
		return Answer{}, err
	}
	for _, card := range cards {
		if card.ID == q.Provider && card.program != "" && card.Version != "" && allowed() {
			answer, err := q.execute(ctx, card.program, previous, emit)
			if err != nil {
				return Answer{}, err
			}
			// Require a readable native record before advertising a resumable session.
			page, err := ReadHistory(ctx, HistoryQuery{Device: q.Device, Root: q.Root, Provider: q.Provider, ID: answer.ID}, roots)
			if err != nil || len(page.Items) != 1 || page.Items[0].Project != q.Root || page.Items[0].Partial {
				return Answer{}, chatDenied
			}
			return answer, nil
		}
	}
	return Answer{}, chatDenied
}
func (q Chat) execute(parent context.Context, program string, prev Summary, emit func(string)) (Answer, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if usesACP(q.Provider) {
		return q.acp(ctx, program, prev, emit)
	}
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
			return Answer{}, chatDenied
		}
	}
	cmd := exec.CommandContext(ctx, program, args...)
	hideWindow(cmd)
	cmd.Dir = q.Root
	out, err := cmd.StdoutPipe()
	if err != nil {
		return Answer{}, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return Answer{}, err
	}
	if err = cmd.Start(); err != nil {
		return Answer{}, err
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
	done := false
	for scanner.Scan() {
		event := decode(scanner.Bytes())
		kind := str(event, "type")
		if kind == "" || kind == "error" || kind == "turn.failed" || event["success"] == false || event["is_error"] == true {
			return Answer{}, chatDenied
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
					return Answer{}, chatDenied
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
				return Answer{}, chatDenied
			}
			native = id
		}
		if piece != "" {
			answer.WriteString(piece)
			if answer.Len() > 128<<10 {
				return Answer{}, chatDenied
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
	if !done || native == "" || answer.Len() == 0 || scanner.Err() != nil || ctx.Err() != nil || q.Provider != Pi && cmd.Wait() != nil {
		return Answer{}, chatDenied
	}
	d, _ := Lookup(q.Provider)
	r := reader{HistoryQuery: HistoryQuery{Device: q.Device, Provider: q.Provider}}
	return Answer{ID: r.key(d.History, native, q.Root), Text: Clean(answer.String(), 128<<10)}, nil
}
