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

// TestPythonBridgeSteerEndToEnd runs the real stdlib Python bridge (BridgeServer +
// BridgeAgent + upstream run_turn loop) against a scripted OpenAI-compatible SSE
// model and exec callback, exercising live steer injection, withdrawal tombstones,
// steer_consumed event ordering and final-answer unconsumed handoff.
func TestPythonBridgeSteerEndToEnd(t *testing.T) {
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
	cmd := exec.CommandContext(ctx, py, "-B", "-c", bridgeSteerPyScript, bridgeDir)
	cmd.Dir = t.TempDir()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("python bridge steer e2e failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "BRIDGE_STEER_OK") {
		t.Fatalf("missing success marker: %s", out.String())
	}
}

const bridgeSteerPyScript = `
import base64
import json
import queue
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

bridge_dir = Path(sys.argv[1]).resolve()
sys.path.insert(0, str(bridge_dir))

import bridge_server as bs

tmp_root = Path(tempfile.mkdtemp(prefix="fh-steer-test-"))
bs.SESSIONS_DIR = tmp_root / "sessions"
bs.WORKSPACE_DIR = tmp_root / "workspace"
bs.SESSIONS_DIR.mkdir(parents=True, exist_ok=True)
bs.WORKSPACE_DIR.mkdir(parents=True, exist_ok=True)
bs.BRIDGE_KEY = "test-bridge-secret-key"
bs.KEY_FILE = tmp_root / "nonexistent-key-file"

exec1_release = threading.Event()
exec1_started = threading.Event()
model_calls = {"s1": [], "s2": []}
model2_started = threading.Event()
model2_release = threading.Event()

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

class ModelHandler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass
    def do_POST(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = json.loads(self.rfile.read(length).decode("utf-8"))
        sid = str(body.get("session_id") or "")
        # Identify session by custom header or message content marker.
        msgs = body.get("messages") or []
        first_text = ""
        for m in msgs:
            if m.get("role") == "user":
                c = m.get("content")
                first_text = c if isinstance(c, str) else json.dumps(c, ensure_ascii=False)
                break
        if "场景二" in first_text:
            model_calls["s2"].append(msgs)
            model2_started.set()
            model2_release.wait(15)
            send_sse(self, [
                sse_chunk({"choices": [{"index": 0, "delta": {"role": "assistant", "content": "场景二最终回复"}}]}),
                sse_chunk({"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]}),
            ])
            return
        model_calls["s1"].append(msgs)
        if len(model_calls["s1"]) == 1:
            send_sse(self, [
                sse_chunk({"choices": [{"index": 0, "delta": {"tool_calls": [
                    {"index": 0, "id": "call_1", "type": "function",
                     "function": {"name": "bash", "arguments": json.dumps({"command": "wait-1"})}}
                ]}}]}),
                sse_chunk({"choices": [{"index": 0, "delta": {}, "finish_reason": "tool_calls"}]}),
            ])
        else:
            send_sse(self, [
                sse_chunk({"choices": [{"index": 0, "delta": {"role": "assistant", "content": "引导后的回答"}}]}),
                sse_chunk({"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]}),
            ])

class ExecHandler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass
    def do_POST(self):
        length = int(self.headers.get("Content-Length") or 0)
        _ = json.loads(self.rfile.read(length).decode("utf-8") or "{}")
        exec1_started.set()
        exec1_release.wait(15)
        raw = json.dumps({"ok": True, "exit_code": 0, "output": "round1 done"}).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

model_srv = ThreadingHTTPServer(("127.0.0.1", 0), ModelHandler)
exec_srv = ThreadingHTTPServer(("127.0.0.1", 0), ExecHandler)
threading.Thread(target=model_srv.serve_forever, daemon=True).start()
threading.Thread(target=exec_srv.serve_forever, daemon=True).start()

bridge_srv = bs.BridgeServer(("127.0.0.1", 0), bs.Handler)
threading.Thread(target=bridge_srv.serve_forever, daemon=True).start()
bridge_base = "http://127.0.0.1:%d" % bridge_srv.server_address[1]

def post_json(path, payload, auth=True):
    req = urllib.request.Request(
        bridge_base + path,
        data=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json", **({"X-FreeHand-Bridge-Key": bs.BRIDGE_KEY} if auth else {})},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            return resp.status, json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8")
        try:
            return e.code, json.loads(raw)
        except Exception:
            return e.code, {"raw": raw}

def run_turn_ndjson(sid, run_id, prompt, events_out):
    payload = {
        "session_id": sid,
        "run_id": run_id,
        "text": prompt,
        "exec_target": "sandbox",
        "callback_base": "http://127.0.0.1:%d" % exec_srv.server_address[1],
        "model": {
            "model": "fixture",
            "base_url": "http://127.0.0.1:%d/v1" % model_srv.server_address[1],
            "api_key": "dummy",
        },
        "max_turns": 0,
        "auto_compact": False,
        "repeat_guard": False,
    }
    req = urllib.request.Request(
        bridge_base + "/turn",
        data=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json", "X-FreeHand-Bridge-Key": bs.BRIDGE_KEY},
        method="POST",
    )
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
                    events_out.append(json.loads(line.decode("utf-8")))

# Unauthorized request rejected.
st, _ = post_json("/steer", {"session_id": "s1", "run_id": "r1", "steer_id": "x", "text": "hi"}, auth=False)
assert st == 401, st

# Scenario 1: steer while bash tool is executing; consume both on next model call; withdraw one; tombstone blocks late duplicate.
events1 = []
t1 = threading.Thread(target=run_turn_ndjson, args=("chat-s1", "run-1", "场景一初始任务", events1), daemon=True)
t1.start()
assert exec1_started.wait(15), "first tool call did not start"

with bs._LOCK:
    ag = bs._ACTIVE.get("chat-s1")
assert ag is not None, "active bridge agent missing"

for sid_, text_ in [("steer-a", "引导A：补充约束"), ("steer-b", "引导B：再看目录")]:
    st, body = post_json("/steer", {"session_id": "chat-s1", "run_id": "run-1", "steer_id": sid_, "text": text_})
    assert st == 200 and body.get("queued") is True, (st, body)

# Withdraw steer-c before model takes it.
st, _ = post_json("/steer", {"session_id": "chat-s1", "run_id": "run-1", "steer_id": "steer-c", "text": "不应出现的C"})
assert st == 200
st, body = post_json("/steer", {"action": "remove", "session_id": "chat-s1", "run_id": "run-1", "steer_id": "steer-c"})
assert st == 200 and body.get("removed") is True, body

# Tombstone must reject a late-arriving duplicate enqueue for steer-c.
st, body = post_json("/steer", {"session_id": "chat-s1", "run_id": "run-1", "steer_id": "steer-c", "text": "晚到的重复C"})
assert st == 200 and body.get("status") == "cancelled" and body.get("queued") is False, body

exec1_release.set()
t1.join(30)
assert not t1.is_alive(), "scenario 1 turn did not finish"

types1 = [e.get("type") for e in events1]
done1 = [e for e in events1 if e.get("type") == "done"]
assert len(done1) == 1 and done1[0].get("ok") is True, done1
assert done1[0].get("unconsumed_steers") == [], done1[0]

consumed_ids = []
first_consumed_idx = None
first_reply_delta_idx = None
for i, e in enumerate(events1):
    if e.get("type") == "steer_consumed":
        if first_consumed_idx is None:
            first_consumed_idx = i
        consumed_ids.extend(e.get("ids") or [])
    if e.get("type") == "delta" and "引导后的回答" in str(e.get("text")) and first_reply_delta_idx is None:
        first_reply_delta_idx = i
assert consumed_ids == ["steer-a", "steer-b"], consumed_ids
assert "steer-c" not in consumed_ids
assert first_consumed_idx is not None and (first_reply_delta_idx is None or first_consumed_idx < first_reply_delta_idx)

# Second model request must contain steered user messages A & B and NOT C.
msgs2 = model_calls["s1"][1]
raw2 = json.dumps(msgs2, ensure_ascii=False)
assert "引导A：补充约束" in raw2 and "引导B：再看目录" in raw2, raw2
assert "不应出现的C" not in raw2 and "晚到的重复C" not in raw2, raw2

# Scenario 2: steer arrives AFTER take_pending for the final model call; bridge must hand it back in done.unconsumed_steers.
events2 = []
t2 = threading.Thread(target=run_turn_ndjson, args=("chat-s2", "run-2", "场景二初始任务", events2), daemon=True)
t2.start()
assert model2_started.wait(15), "second scenario model request did not start"

st, body = post_json("/steer", {"session_id": "chat-s2", "run_id": "run-2", "steer_id": "late-steer", "text": "收尾前补充的最后一条"})
assert st == 200 and body.get("queued") is True, body

model2_release.set()
t2.join(30)
assert not t2.is_alive(), "scenario 2 turn did not finish"

done2 = [e for e in events2 if e.get("type") == "done"]
assert len(done2) == 1, events2
assert done2[0].get("unconsumed_steers") == ["late-steer"], done2[0]
assert not any(e.get("type") == "steer_consumed" for e in events2), events2

# Bridge _inbox must be empty so a subsequent turn cannot double-run the leftover steer.
with bs._LOCK:
    leftover_ag = bs._ACTIVE.get("chat-s2")
assert leftover_ag is None, "active turn not cleaned up"

model_srv.shutdown()
exec_srv.shutdown()
bridge_srv.shutdown()
print("BRIDGE_STEER_OK")
`
