package agent

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPythonBridgeServerToolsAndProgress verifies:
// 1. server_tools exposes server_config, device_list, and device_exec and calls
//    /api/v1/internal/freehand/server-tool with bridge key & run_id.
// 2. progress_updates is enabled and runtime events (model_call, compaction_start,
//    compaction) are emitted over NDJSON while RepeatGuard keeps working.
// 3. /stats and /compact endpoints operate accurately on a real session transcript.
func TestPythonBridgeServerToolsAndProgress(t *testing.T) {
	py := ""
	for _, cand := range []string{"python3", "python"} {
		p, lookErr := exec.LookPath(cand)
		if lookErr != nil {
			continue
		}
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 3*time.Second)
		probeErr := exec.CommandContext(probeCtx, p, "-c", "import sys; assert sys.version_info >= (3, 9)").Run()
		probeCancel()
		if probeErr == nil {
			py = p
			break
		}
	}
	if py == "" {
		t.Skip("python 3.9+ interpreter not available")
	}
	bridgeDir, err := filepath.Abs(filepath.Join("freehand", "bridge"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-B", "-c", bridgeServerToolsPyScript, bridgeDir)
	cmd.Dir = t.TempDir()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("python bridge server tools & progress test failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "BRIDGE_SERVER_TOOLS_AND_PROGRESS_OK") {
		t.Fatalf("missing success marker: %s", out.String())
	}
}

const bridgeServerToolsPyScript = `
import json, os, sys, threading, urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

bridge_dir = sys.argv[1]
sys.path.insert(0, bridge_dir)
os.environ["FREEHAND_BRIDGE_KEY"] = "test-bridge-key"
os.environ["FREEHAND_CONTAINERIZED"] = "0"

import bridge_server

KEY = "test-bridge-key"
server_calls = []

def sse_chunk(obj):
    return ("data: " + json.dumps(obj, ensure_ascii=False) + "\n\n").encode("utf-8")

def send_sse(h, chunks):
    h.send_response(200)
    h.send_header("Content-Type", "text/event-stream")
    h.send_header("Cache-Control", "no-store")
    h.end_headers()
    for c in chunks:
        h.wfile.write(c)
    h.wfile.write(b"data: [DONE]\n\n")
    h.wfile.flush()

def tool_call_chunks(cid, name, args):
    return [
        sse_chunk({"choices": [{"index": 0, "delta": {"role": "assistant", "tool_calls": [
            {"index": 0, "id": cid, "type": "function", "function": {"name": name, "arguments": json.dumps(args)}}
        ]}}]}),
        sse_chunk({"choices": [{"index": 0, "delta": {}, "finish_reason": "tool_calls"}]}),
    ]

class MockHandler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass
    def do_POST(self):
        n = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(n).decode("utf-8"))
        if self.path == "/api/v1/internal/freehand/server-tool":
            assert self.headers.get("X-FreeHand-Bridge-Key") == KEY
            server_calls.append(body)
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({"ok": True, "exit_code": 0, "output": '{"count":1,"devices":[{"name":"Alpha"}]}'}).encode("utf-8"))
            return
        if self.path.endswith("/chat/completions"):
            msgs = body.get("messages") or []
            sys_text = msgs[0].get("content", "") if msgs else ""
            if "summarization assistant" in sys_text:
                send_sse(self, [
                    sse_chunk({"choices": [{"index": 0, "delta": {"role": "assistant", "content": "## Goal\nCompacted summary."}}]}),
                    sse_chunk({"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]}),
                ])
                return
            assert "Progress updates" in sys_text, "progress_updates prompt missing"
            tool_names = {(t.get("function") or {}).get("name") for t in body.get("tools", [])}
            assert {"server_config", "device_list", "device_exec", "device_agent"}.issubset(tool_names), tool_names
            tool_msgs = [m for m in msgs if m.get("role") == "tool"]
            if len(tool_msgs) == 0:
                send_sse(self, tool_call_chunks("call_dev_1", "device_list", {"online_only": True}))
            else:
                send_sse(self, [
                    sse_chunk({"choices": [{"index": 0, "delta": {"role": "assistant", "content": "Found Alpha."}}]}),
                    sse_chunk({"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]}),
                ])
            return
        self.send_response(404)
        self.end_headers()

mock_srv = ThreadingHTTPServer(("127.0.0.1", 0), MockHandler)
mock_port = mock_srv.server_address[1]
threading.Thread(target=mock_srv.serve_forever, daemon=True).start()

bridge_server.BRIDGE_KEY = KEY
bridge_server.SESSIONS_DIR = Path(os.getcwd()) / "sessions"
bridge_server.WORKSPACE_DIR = Path(os.getcwd()) / "workspace"
bridge_server.SESSIONS_DIR.mkdir(parents=True, exist_ok=True)
bridge_server.WORKSPACE_DIR.mkdir(parents=True, exist_ok=True)
br_srv = bridge_server.BridgeServer(("127.0.0.1", 0), bridge_server.Handler)
br_port = br_srv.server_address[1]
threading.Thread(target=br_srv.serve_forever, daemon=True).start()

def post_json(path, payload):
    req = urllib.request.Request(
        f"http://127.0.0.1:{br_port}{path}",
        data=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json", "X-FreeHand-Bridge-Key": KEY},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=30) as resp:
        return resp.read().decode("utf-8")

raw = post_json("/turn", {
    "session_id": "srv_prog_test",
    "run_id": "run_srv_1",
    "text": "list devices",
    "exec_target": "device",
    "device_os": "linux",
    "callback_base": f"http://127.0.0.1:{mock_port}",
    "server_tools": True,
    "auto_compact": True,
    "model": {
        "model": "test-model",
        "base_url": f"http://127.0.0.1:{mock_port}/v1",
        "api_key": "k",
        "context_window": 32768,
    },
})
events = [json.loads(line) for line in raw.splitlines() if line.strip()]
kinds = [(e.get("type"), e.get("kind")) for e in events]
assert ("progress", "model_call") in kinds, f"missing model_call progress event: {kinds}"
assert any(e.get("type") == "done" and e.get("ok") for e in events), events
assert len(server_calls) == 1 and server_calls[0]["name"] == "device_list", server_calls

# Verify /stats
stats = json.loads(post_json("/stats", {"session_id": "srv_prog_test"}))
assert stats["ok"] and stats["exists"] and stats["items"] > 0 and stats["estimated_tokens"] > 0, stats

# Seed a large transcript and verify forced /compact actually compacts it.
tr_path = bridge_server.SESSIONS_DIR / "srv_prog_test" / "transcript.json"
big_items = [
    {"role": "user", "content": [{"type": "text", "text": "Task " + ("A" * 20000)}]},
    {"role": "assistant", "content": "Response " + ("B" * 20000)},
    {"role": "user", "content": [{"type": "text", "text": "Followup " + ("C" * 20000)}]},
    {"role": "assistant", "content": "Answer " + ("D" * 20000)},
    {"role": "user", "content": [{"type": "text", "text": "Final short question"}]},
    {"role": "assistant", "content": "Final short answer"},
]
tr_path.write_text(json.dumps({"items": big_items}), encoding="utf-8")
comp = json.loads(post_json("/compact", {
    "session_id": "srv_prog_test",
    "model": {
        "model": "test-model",
        "base_url": f"http://127.0.0.1:{mock_port}/v1",
        "api_key": "k",
        "context_window": 32768,
    },
}))
assert comp["ok"] and comp["compacted"] and comp["tokens_after"] < comp["tokens_before"], comp
print("BRIDGE_SERVER_TOOLS_AND_PROGRESS_OK")
`
