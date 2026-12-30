package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type msg = map[string]any

func main() {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	switch os.Args[1] {
	case "--version":
		fmt.Println("1.2.3")
		return
	case "--help":
		fmt.Println(name, "acp")
		return
	case "acp":
	default:
		return
	}
	root, _ := os.Getwd()
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	opened := false
	listed := false
	for {
		var m struct {
			ID     int
			Method string
			Params msg
		}
		if dec.Decode(&m) != nil {
			return
		}
		p := m.Params
		result := msg{}
		switch m.Method {
		case "initialize":
			caps := msg{"list": msg{}}
			if name == "agy" {
				caps["resume"] = msg{}
			}
			if _, err := os.Stat("wrong-vendor"); err == nil {
				name = "opencode"
			}
			identity := name
			if name == "valimart" {
				identity = "Valimart Harness"
			}
			result = msg{"protocolVersion": 1, "agentInfo": msg{"name": identity}, "agentCapabilities": msg{"loadSession": true, "sessionCapabilities": caps}}
		case "session/list":
			if p["cwd"] != root {
				return
			}
			listed = true
			result["sessions"] = []msg{{"sessionId": "abc", "cwd": root}}
		case "session/new":
			db := map[string]string{"agy": ".gemini/antigravity-cli/conversation_summaries.db", "opencode": ".local/share/opencode/opencode.db", "valimart": ".local/share/valimart-harness/opencode.db"}[name]
			if p["cwd"] != root || listed || os.Rename(name+".fixture", db) != nil {
				return
			}
			result["sessionId"] = "abc"
			opened = true
		case "session/load", "session/resume":
			if !listed || p["cwd"] != root || p["sessionId"] != "abc" || (name == "agy") != (m.Method == "session/resume") {
				return
			}
			opened = true
		case "session/prompt":
			if !opened || p["sessionId"] != "abc" {
				return
			}
			prompt := p["prompt"].([]any)[0].(msg)["text"]
			if prompt == "tools-and-perm" {
				enc.Encode(msg{"jsonrpc": "2.0", "method": "session/update", "params": msg{"sessionId": "abc", "update": msg{
					"sessionUpdate": "plan",
					"entries":       []msg{{"content": "Inspect workspace", "status": "in_progress"}},
				}}})
				enc.Encode(msg{"jsonrpc": "2.0", "method": "session/update", "params": msg{"sessionId": "abc", "update": msg{
					"sessionUpdate": "tool_call",
					"toolCallId":    "tc-1",
					"title":         "Read README.md",
					"status":        "in_progress",
				}}})
				enc.Encode(msg{"jsonrpc": "2.0", "id": 99, "method": "session/request_permission", "params": msg{
					"sessionId": "abc",
					"toolCall":  msg{"toolCallId": "tc-1", "title": "Read README.md"},
					"options":   []msg{{"optionId": "allow-1", "kind": "allow_once"}, {"optionId": "deny-1", "kind": "reject_once"}},
				}})
				var permResp struct {
					ID     int
					Result msg
				}
				if dec.Decode(&permResp) != nil || permResp.ID != 99 {
					return
				}
				outcome, _ := permResp.Result["outcome"].(msg)
				if outcome["outcome"] == "selected" && outcome["optionId"] == "allow-1" {
					enc.Encode(msg{"jsonrpc": "2.0", "method": "session/update", "params": msg{"sessionId": "abc", "update": msg{
						"sessionUpdate": "tool_call_update",
						"toolCallId":    "tc-1",
						"title":         "Read README.md",
						"status":        "completed",
					}}})
					enc.Encode(msg{"jsonrpc": "2.0", "method": "session/update", "params": msg{"sessionId": "abc", "update": msg{
						"sessionUpdate": "agent_message_chunk",
						"content":       msg{"type": "text", "text": "approved-done"},
					}}})
					result["stopReason"] = "end_turn"
				} else {
					result["stopReason"] = "cancelled"
				}
				break
			}
			for _, piece := range []string{"he", "llo"} {
				enc.Encode(msg{"jsonrpc": "2.0", "method": "session/update", "params": msg{"sessionId": "abc", "update": msg{"sessionUpdate": "agent_message_chunk", "content": msg{"type": "text", "text": piece}}}})
			}
			if prompt == "wait" {
				continue
			}
			if prompt != "test $(literal)" {
				return
			}
			result["stopReason"] = "end_turn"
		case "session/cancel":
			if p["sessionId"] == "abc" {
				os.WriteFile(name+".cancel", nil, 0600)
			}
			return
		default:
			return
		}
		enc.Encode(msg{"jsonrpc": "2.0", "id": m.ID, "result": result})
	}
}
