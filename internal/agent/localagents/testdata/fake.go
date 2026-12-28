package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const id = "12345678-abcd-4abc-8abc-123456789012"

func main() {
	args := strings.Join(os.Args[1:], " ")
	if args == "--version" {
		fmt.Println("codex-cli 9.8.7 private")
		return
	}
	cwd, _ := os.Getwd()
	dir := ".codex/sessions"
	var header, message any
	checkResume := func() {
		if !strings.Contains(args, "--model demo") && !strings.HasPrefix(args, "--mode rpc") && !strings.HasPrefix(args, "-p ") {
			return
		}
		_, err := os.Stat(filepath.Join(dir, "session.jsonl"))
		if (err == nil) != (strings.Contains(args, "resume ") || strings.Contains(args, "--session ")) {
			os.Exit(2)
		}
	}
	switch {
	case strings.HasPrefix(args, "--mode rpc"):
		dir = ".pi/agent/sessions"
		checkResume()
		decoder := json.NewDecoder(os.Stdin)
		var req map[string]string
		if decoder.Decode(&req) != nil || req["type"] != "prompt" || (req["message"] != "test $(literal)" && req["message"] != "wait") {
			os.Exit(1)
		}
		if !strings.Contains(args, "--model") && os.Getenv("WX_TEST_DEFAULT_MODEL") == "1" {
			args += " --model demo"
		}
		if args != "--mode rpc --no-tools --no-extensions --no-skills --no-prompt-templates --model demo" && args != "--mode rpc --no-tools --no-extensions --no-skills --no-prompt-templates --session "+filepath.Join(cwd, dir, "session.jsonl")+" --model demo" {
			os.Exit(1)
		}
		fmt.Println(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"hello"}}`)
		if req["message"] == "wait" {
			time.Sleep(30 * time.Second)
		}
		fmt.Println(`{"type":"agent_end"}`)
		if decoder.Decode(&req) != nil || req["type"] != "get_state" {
			os.Exit(1)
		}
		header = map[string]string{"type": "session", "cwd": cwd, "id": id}
		message = json.RawMessage(`{"type":"message","message":{"role":"user","content":"hello"}}`)
	default:
		data, _ := io.ReadAll(os.Stdin)
		if string(data) != "test $(literal)" && string(data) != "wait" {
			os.Exit(1)
		}
		if strings.HasPrefix(args, "-p ") {
			dir = ".claude/projects"
			checkResume()
			base := "-p --verbose --output-format stream-json --include-partial-messages"
			if !strings.Contains(args, "--model") && os.Getenv("WX_TEST_DEFAULT_MODEL") == "1" {
				args += " --model demo"
			}
			if args != base+" --model demo" && args != base+" --resume "+id+" --model demo" {
				os.Exit(1)
			}
			header = map[string]any{"type": "user", "cwd": cwd, "sessionId": id, "message": map[string]string{"role": "user", "content": "hello"}}
			fmt.Println(`{"type":"stream_event","event":{"delta":{"type":"text_delta","text":"hello"}}}`)
			if string(data) == "wait" {
				time.Sleep(30 * time.Second)
			}
			fmt.Printf(`{"type":"result","subtype":"success","session_id":%q}`, id)
		} else {
			checkResume()
			if args != "exec --json --model demo -" && args != "exec resume --json --model demo "+id+" -" && args != "exec --json -" && args != "exec resume --json "+id+" -" {
				os.Exit(1)
			}
			header = map[string]any{"type": "session_meta", "payload": map[string]string{"cwd": cwd, "id": id}}
			message = json.RawMessage(`{"type":"response_item","payload":{"role":"user","type":"message","content":"hello"}}`)
			fmt.Printf(`{"type":"thread.started","thread_id":%q}`+"\n", id)
			fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"hello"}}`)
			if string(data) == "wait" {
				time.Sleep(30 * time.Second)
			}
			fmt.Println(`{"type":"turn.completed"}`)
		}
	}
	os.MkdirAll(dir, 0700)
	file, err := os.Create(filepath.Join(dir, "session.jsonl"))
	if err != nil {
		panic(err)
	}
	enc := json.NewEncoder(file)
	enc.Encode(header)
	if message != nil {
		enc.Encode(message)
	}
	file.Close()
	if strings.HasPrefix(args, "--mode rpc") {
		fmt.Printf(`{"type":"response","command":"get_state","data":{"sessionId":%q}}`+"\n", id)
		time.Sleep(30 * time.Second)
	}
}
