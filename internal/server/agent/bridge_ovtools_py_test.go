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

// TestPythonBridgeOpenVikingToolsEndToEnd runs the real Python BridgeServer +
// BridgeAgent + upstream run_turn loop with openviking_tools enabled and verifies
// that openviking_find and openviking_read are exposed in the model tool schema,
// dispatched through the bridge extension hook, and executed via the Go control
// plane callback URL (with bridge key and run_id), never via bash.
func TestPythonBridgeOpenVikingToolsEndToEnd(t *testing.T) {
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
	cmd := exec.CommandContext(ctx, py, "-B", "-c", bridgeOVPyScript, bridgeDir)
	cmd.Dir = t.TempDir()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("python bridge ov tools e2e failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "BRIDGE_OV_TOOLS_OK") {
		t.Fatalf("missing success marker: %s", out.String())
	}
}

const bridgeOVPyScript = `
import json
import sys
import tempfile
import threading
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

bridge_dir = Path(sys.argv[1]).resolve()
sys.path.insert(0, str(bridge_dir))

import bridge_server as bs

tmp_root = Path(tempfile.mkdtemp(prefix="fh-ov-test-"))
bs.SESSIONS_DIR = tmp_root / "sessions"
bs.WORKSPACE_DIR = tmp_root / "workspace"
bs.SESSIONS_DIR.mkdir(parents=True, exist_ok=True)
bs.WORKSPACE_DIR.mkdir(parents=True, exist_ok=True)
bs.BRIDGE_KEY = "test-ov-bridge-key"
bs.KEY_FILE = tmp_root / "nonexistent-key-file"

ov_calls = []
model_bodies = []
bash_executed = []

def sse_chunk(obj):
    return ("data: " + json.dumps(obj) + "\n\n").encode("utf-8")

def send_sse(handler, chunks):
    handler.send_response(200)
    handler.send_header("Content-Type", "text/event-stream")
    handler.send_header("Connection", "close")
    handler.end_headers()
    for c in chunks:
        handler.wfile.write(c)
        handler.wfile.flush()
    handler.wfile.write(b"data: [DONE]\n\n")
    handler.wfile.flush()

def tool_call_chunks(call_id, name, args):
    return [
        sse_chunk({"choices": [{"index": 0, "delta": {"tool_calls": [
            {"index": 0, "id": call_id, "type": "function",
             "function": {"name": name, "arguments": json.dumps(args)}}
        ]}}]}),
        sse_chunk({"choices": [{"index": 0, "delta": {}, "finish_reason": "tool_calls"}]}),
    ]

class ModelHandler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass
    def do_POST(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(length).decode("utf-8"))
        model_bodies.append(body)
        msgs = body.get("messages") or []
        tool_msgs = [m for m in msgs if m.get("role") == "tool"]
        first_user = ""
        for m in msgs:
            if m.get("role") == "user":
                c = m.get("content")
                first_user = c if isinstance(c, str) else json.dumps(c, ensure_ascii=False)
                break
        if "无工具场景" in first_user:
            assert not any("openviking_" in (t.get("function") or {}).get("name", "") for t in body.get("tools", [])), "ov tools leaked when disabled"
            send_sse(self, [
                sse_chunk({"choices": [{"index": 0, "delta": {"role": "assistant", "content": "无工具场景完成"}}]}),
                sse_chunk({"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]}),
            ])
            return

        assert any("openviking_find" == (t.get("function") or {}).get("name", "") for t in body.get("tools", [])), "openviking_find missing from tools"
        assert any("openviking_read" == (t.get("function") or {}).get("name", "") for t in body.get("tools", [])), "openviking_read missing from tools"

        if len(tool_msgs) == 0:
            send_sse(self, tool_call_chunks("call_ov_find", "openviking_find", {"query": "部署失败 private registry", "target_uri": "viking://~/memories/experiences", "limit": 5}))
        elif len(tool_msgs) == 1:
            assert tool_msgs[0].get("tool_call_id") == "call_ov_find"
            assert "exp-1.md" in str(tool_msgs[0].get("content")), tool_msgs[0]
            send_sse(self, tool_call_chunks("call_ov_read", "openviking_read", {"uri": "viking://user/ethan/memories/experiences/exp-1.md"}))
        else:
            assert tool_msgs[1].get("tool_call_id") == "call_ov_read"
            assert "部署前先备份" in str(tool_msgs[1].get("content")), tool_msgs[1]
            send_sse(self, [
                sse_chunk({"choices": [{"index": 0, "delta": {"role": "assistant", "content": "已参考经验完成部署"}}]}),
                sse_chunk({"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]}),
            ])

class OVCallbackHandler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass
    def do_POST(self):
        assert self.path == "/api/v1/internal/freehand/ov-tool", self.path
        assert self.headers.get("X-FreeHand-Bridge-Key") == bs.BRIDGE_KEY, "bad bridge key"
        length = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(length).decode("utf-8"))
        ov_calls.append(body)
        name = body.get("name")
        if name == "openviking_find":
            out = json.dumps({"count": 1, "results": [{"uri": "viking://user/ethan/memories/experiences/exp-1.md", "score": 0.9, "abstract": "部署经验"}]}, ensure_ascii=False)
        elif name == "openviking_read":
            out = "# 经验正文\n部署前先备份数据库。"
        else:
            out = "unexpected tool"
        raw = json.dumps({"ok": True, "exit_code": 0, "output": out}, ensure_ascii=False).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

class BashHandler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass
    def do_POST(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(length).decode("utf-8") or "{}")
        bash_executed.append(body.get("command"))
        raw = json.dumps({"ok": True, "exit_code": 0, "output": "bash ran"}).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

model_srv = ThreadingHTTPServer(("127.0.0.1", 0), ModelHandler)
cb_srv = ThreadingHTTPServer(("127.0.0.1", 0), OVCallbackHandler)
threading.Thread(target=model_srv.serve_forever, daemon=True).start()
threading.Thread(target=cb_srv.serve_forever, daemon=True).start()

bridge_srv = bs.BridgeServer(("127.0.0.1", 0), bs.Handler)
threading.Thread(target=bridge_srv.serve_forever, daemon=True).start()
bridge_base = "http://127.0.0.1:%d" % bridge_srv.server_address[1]

def run_turn_ndjson(sid, prompt, ov_tools):
    payload = {
        "session_id": sid,
        "run_id": "run-" + sid,
        "text": prompt,
        "exec_target": "sandbox",
        "callback_base": "http://127.0.0.1:%d" % cb_srv.server_address[1],
        "openviking_tools": ov_tools,
        "model": {
            "model": "fixture",
            "base_url": "http://127.0.0.1:%d/v1" % model_srv.server_address[1],
            "api_key": "dummy",
        },
        "max_turns": 0,
        "auto_compact": False,
        "repeat_guard": True,
    }
    req = urllib.request.Request(
        bridge_base + "/turn",
        data=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json", "X-FreeHand-Bridge-Key": bs.BRIDGE_KEY},
        method="POST",
    )
    events = []
    with urllib.request.urlopen(req, timeout=40) as resp:
        assert resp.status == 200, resp.status
        buf = b""
        while True:
            chunk = resp.read(4096)
            if not chunk:
                break
            buf += chunk
            while b"\n" in buf:
                line, buf = buf.split(b"\n", 1)
                if line.strip():
                    events.append(json.loads(line.decode("utf-8")))
    return events

ev1 = run_turn_ndjson("chat-ov-1", "帮我修复 Kubernetes 部署失败", True)
done1 = [e for e in ev1 if e.get("type") == "done"]
assert len(done1) == 1 and done1[0].get("ok") is True, ev1
assert "已参考经验完成部署" in (done1[0].get("reply") or ""), done1
assert len(ov_calls) == 2, ov_calls
assert ov_calls[0]["name"] == "openviking_find" and ov_calls[0]["args"]["target_uri"] == "viking://~/memories/experiences", ov_calls[0]
assert ov_calls[0]["run_id"] == "run-chat-ov-1" and ov_calls[0]["session_id"] == "chat-ov-1", ov_calls[0]
assert ov_calls[1]["name"] == "openviking_read" and ov_calls[1]["args"]["uri"] == "viking://user/ethan/memories/experiences/exp-1.md", ov_calls[1]
assert bash_executed == [], bash_executed

ev2 = run_turn_ndjson("chat-ov-2", "无工具场景：随便聊聊", False)
done2 = [e for e in ev2 if e.get("type") == "done"]
assert len(done2) == 1 and done2[0].get("ok") is True, ev2

model_srv.shutdown()
cb_srv.shutdown()
bridge_srv.shutdown()
print("BRIDGE_OV_TOOLS_OK")
`
