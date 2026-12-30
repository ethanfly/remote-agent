#!/usr/bin/env python3
"""Minimal stdlib-only HTTP bridge running Microsoft's FreeHand runtime.

Endpoints:
  GET  /health  -> {"ok": true, "freehand_version": ...} (loopback only)
  POST /turn    -> streams NDJSON events (HTTP/1.0 close-delimited); requires X-FreeHand-Bridge-Key
  POST /cancel  -> cancels an active turn in-place; requires X-FreeHand-Bridge-Key

Session directories live under <root>/sessions/<session_id> and hold FreeHand's
native transcript.json, config.json (no secrets), prompt.md, .state/ and log/.
API keys arrive per request and are only kept in process memory.
"""
from __future__ import annotations

import base64
import json
import ipaddress
import os
import re
import select
import shutil
import socket
import sys
import threading
import traceback
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path.insert(0, str(HERE))

from bridge_agent import BridgeAgent, _fh  # noqa: E402

PORT = int(os.environ.get("FREEHAND_BRIDGE_PORT", "18097"))
KEY_FILE = Path(os.environ.get("FREEHAND_BRIDGE_KEY_FILE") or str(HERE / ".key"))


def load_key() -> str:
    key = (os.environ.get("FREEHAND_BRIDGE_KEY") or "").strip()
    if key:
        return key
    try:
        return KEY_FILE.read_text(encoding="utf-8").strip()
    except OSError:
        return ""


BRIDGE_KEY = load_key()


def check_address(event, args):
    # Apply the Go model client's address restrictions after DNS resolution.
    if event == "socket.connect" and isinstance(args[1], tuple):
        addr = ipaddress.ip_address(args[1][0])
        addr = getattr(addr, "ipv4_mapped", None) or addr
        if addr.is_link_local or addr.is_multicast or addr.is_unspecified:
            raise PermissionError("model address is not allowed")


sys.addaudithook(check_address)
SESSIONS_DIR = ROOT / "sessions"
WORKSPACE_DIR = ROOT / "workspace"

_LOCK = threading.Lock()
_ACTIVE: dict[str, BridgeAgent] = {}
_SAFE_ID = re.compile(r"^[A-Za-z0-9_-]{1,96}$")


def _exec_urls(payload: dict[str, Any]) -> tuple[str, str]:
    base = str(payload.get("callback_base") or "http://127.0.0.1:8080").rstrip("/")
    return base + "/api/v1/internal/freehand/exec", base + "/api/v1/internal/freehand/cancel-exec"


def _ov_tool_url(payload: dict[str, Any]) -> str:
    base = str(payload.get("callback_base") or "http://127.0.0.1:8080").rstrip("/")
    return base + "/api/v1/internal/freehand/ov-tool"


def _server_tool_url(payload: dict[str, Any]) -> str:
    base = str(payload.get("callback_base") or "http://127.0.0.1:8080").rstrip("/")
    return base + "/api/v1/internal/freehand/server-tool"


def _compaction(enabled: bool, window: int) -> dict[str, Any]:
    # The runtime needs an explicit threshold when the provider window is unknown.
    threshold = max(1, (window or 32768) * 3 // 4)
    return {
        "enabled": enabled,
        "threshold_tokens": threshold,
        "reserve_tokens": min(16384, (window or 32768) // 4),
        "keep_recent_tokens": min(20000, threshold // 3),
    }


class RepeatGuard:
    """Per submission: compare tool inputs and results without timing or descriptions."""

    def __init__(self, agent: BridgeAgent, limit: int) -> None:
        self.agent = agent
        self.limit = limit
        self.last = None
        self.count = 0
        self.triggered = False

    def observe(self, kind: str, data: dict[str, Any]) -> None:
        if kind == "tool_start":
            self.agent.tool_outcome = None
        if kind != "tool_end":
            return
        args = data.get("args")
        if isinstance(args, dict):
            args = {k: v for k, v in args.items() if k != "description"}
        current = (data.get("name"), args, self.agent.tool_outcome or data.get("result"))
        self.count = self.count + 1 if current == self.last else 1
        self.last = current
        if self.count >= self.limit:
            self.triggered = True
            self.agent.cancel()

    def on_cancel(self) -> None:
        if not self.triggered:
            self.agent.interrupted()
            return
        # Called under the runtime's session lock, including mid-batch cancellation.
        for call_id in self.agent.provider.open_calls(self.agent.items):
            self.agent.items.append(self.agent.provider.tool_result(call_id, "[not run: repeated unchanged results]"))
        self.agent.append_note("Repeated tool calls returned identical results. Check progress before retrying.")
        self.agent.meta["status"] = "stopped_repetition"
        self.agent.save_transcript()
        self.agent.save_meta()


class BridgeServer(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True
    request_queue_size = 64


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.0"

    def log_message(self, fmt: str, *args: Any) -> None:
        sys.stderr.write("%s bridge: %s\n" % (time.strftime("%H:%M:%S"), fmt % args))
        sys.stderr.flush()

    def _send_json(self, code: int, obj: dict[str, Any]) -> None:
        body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        try:
            self.wfile.write(body)
        except Exception:
            pass

    def _read_json(self) -> dict[str, Any]:
        length = int(self.headers.get("Content-Length") or 0)
        if length <= 0 or length > 32 * 1024 * 1024:
            raise ValueError("invalid request body size")
        raw = self.rfile.read(length)
        data = json.loads(raw.decode("utf-8"))
        if not isinstance(data, dict):
            raise ValueError("JSON body must be an object")
        return data

    def _authorized(self) -> bool:
        key = self.headers.get("X-FreeHand-Bridge-Key") or ""
        if not BRIDGE_KEY or key != BRIDGE_KEY:
            self._send_json(401, {"error": "unauthorized bridge request"})
            return False
        return True

    def do_GET(self) -> None:  # noqa: N802
        if self.path == "/health":
            self._send_json(200, {"ok": True, "freehand_version": _fh.VERSION})
            return
        self._send_json(404, {"error": "not found"})

    def do_POST(self) -> None:  # noqa: N802
        if not self._authorized():
            return
        try:
            if self.path == "/cancel":
                body = self._read_json()
                sid = str(body.get("session_id") or "")
                run_id = str(body.get("run_id") or "")
                ag = None
                with _LOCK:
                    cand = _ACTIVE.get(sid)
                    if cand is not None and getattr(cand, "_bridge_run_id", "") == run_id:
                        ag = cand
                if ag is not None:
                    ag.clear_steers()
                    ag.cancel()
                self._send_json(200, {"ok": True, "cancelled": ag is not None})
                return
            if self.path == "/steer":
                body = self._read_json()
                sid = str(body.get("session_id") or "")
                run_id = str(body.get("run_id") or "")
                action = str(body.get("action") or "enqueue")
                steer_id = str(body.get("steer_id") or "")
                if not _SAFE_ID.match(sid) or not run_id or len(run_id) > 96:
                    self._send_json(400, {"error": "invalid session_id or run_id"})
                    return
                if action == "clear":
                    raw_ids = body.get("steer_ids")
                    ids = [str(x)[:128] for x in raw_ids] if isinstance(raw_ids, list) else None
                    with _LOCK:
                        ag = _ACTIVE.get(sid)
                        active = ag is not None and getattr(ag, "_bridge_run_id", "") == run_id
                        if active:
                            ag.clear_steers(ids)
                    self._send_json(200, {"ok": True, "cleared": active})
                    return
                if not steer_id or len(steer_id) > 128:
                    self._send_json(400, {"error": "steer_id required"})
                    return
                if action == "enqueue":
                    text = str(body.get("text") or "")
                    if not text.strip() or len(text.encode("utf-8")) > 256 * 1024:
                        self._send_json(400, {"error": "steer text required or too long"})
                        return
                    images: list[dict[str, Any]] = []
                    for item in (body.get("images") or [])[:12]:
                        if not isinstance(item, dict):
                            continue
                        try:
                            raw = base64.b64decode(str(item.get("b64") or ""), validate=True)
                        except Exception:
                            continue
                        part = _fh.image_part(raw)
                        if part:
                            images.append(part)
                    with _LOCK:
                        ag = _ACTIVE.get(sid)
                        if ag is None or getattr(ag, "_bridge_run_id", "") != run_id or not getattr(ag, "_accepting_steers", True):
                            self._send_json(409, {"error": "turn not active", "code": "turn_closed"})
                            return
                        queued, status = ag.queue_steer(steer_id, text, images)
                    if status == "closed":
                        self._send_json(409, {"error": "turn closed", "code": "turn_closed"})
                    else:
                        self._send_json(200, {"ok": True, "queued": queued, "status": status})
                    return
                if action == "remove":
                    with _LOCK:
                        ag = _ACTIVE.get(sid)
                        if ag is None or getattr(ag, "_bridge_run_id", "") != run_id:
                            self._send_json(200, {"ok": True, "removed": False, "inactive": True})
                            return
                        removed = ag.remove_steer(steer_id)
                    self._send_json(200, {"ok": True, "removed": removed})
                    return
                self._send_json(400, {"error": "unsupported steer action"})
                return
            if self.path == "/reset":
                body = self._read_json()
                sid = str(body.get("session_id") or "")
                if not _SAFE_ID.match(sid):
                    self._send_json(400, {"error": "invalid session_id"})
                    return
                with _LOCK:
                    if sid in _ACTIVE:
                        self._send_json(409, {"error": "session already has a running FreeHand turn"})
                        return
                session_dir = SESSIONS_DIR / sid
                if session_dir.exists():
                    ts = time.strftime("%Y%m%d-%H%M%S") + "-" + uuid.uuid4().hex[:6]
                    backup = session_dir / f".cleared-{ts}"
                    backup.mkdir(parents=True, exist_ok=True)
                    for name in ("transcript.json", "config.json", ".state", "log"):
                        src = session_dir / name
                        if src.exists():
                            shutil.move(str(src), str(backup / name))
                self._send_json(200, {"ok": True})
                return
            if self.path == "/stats":
                self._handle_stats(self._read_json())
                return
            if self.path == "/compact":
                self._handle_compact(self._read_json())
                return
            if self.path == "/turn":
                self._handle_turn(self._read_json())
                return
            self._send_json(404, {"error": "not found"})
        except Exception as exc:  # noqa: BLE001
            self.log_message("unhandled request error: %r\n%s", exc, traceback.format_exc())
            try:
                self._send_json(500, {"error": str(exc)})
            except Exception:
                pass

    def _handle_stats(self, body: dict[str, Any]) -> None:
        sid = str(body.get("session_id") or "")
        if not _SAFE_ID.match(sid):
            self._send_json(400, {"error": "invalid session_id"})
            return
        session_dir = SESSIONS_DIR / sid
        transcript_path = session_dir / "transcript.json"
        if not transcript_path.exists():
            self._send_json(200, {"ok": True, "exists": False, "items": 0, "estimated_tokens": 0})
            return
        try:
            data = json.loads(transcript_path.read_text(encoding="utf-8"))
            items = data.get("items") if isinstance(data, dict) else []
            if not isinstance(items, list):
                items = []
        except Exception as exc:  # noqa: BLE001
            self._send_json(200, {"ok": False, "exists": True, "error": str(exc)})
            return
        meta: dict[str, Any] = {}
        meta_path = session_dir / ".state" / "meta.json"
        if meta_path.exists():
            try:
                loaded = json.loads(meta_path.read_text(encoding="utf-8"))
                if isinstance(loaded, dict):
                    meta = loaded
            except Exception:
                pass
        cfg: dict[str, Any] = {}
        cfg_path = session_dir / "config.json"
        if cfg_path.exists():
            try:
                loaded = json.loads(cfg_path.read_text(encoding="utf-8"))
                if isinstance(loaded, dict):
                    cfg = loaded
            except Exception:
                pass
        comp = cfg.get("compaction") if isinstance(cfg.get("compaction"), dict) else {}
        est = _fh._compaction.estimate(items)
        self._send_json(200, {
            "ok": True,
            "exists": True,
            "items": len(items),
            "estimated_tokens": est,
            "last_context_tokens": int(meta.get("last_context_tokens") or 0),
            "turn": int(meta.get("turn") or 0),
            "context_window": int(cfg.get("context_window") or 0),
            "auto_compact": bool(comp.get("enabled", True)),
            "compaction_threshold": int(comp.get("threshold_tokens") or 0),
        })

    def _handle_compact(self, body: dict[str, Any]) -> None:
        sid = str(body.get("session_id") or "")
        if not _SAFE_ID.match(sid):
            self._send_json(400, {"error": "invalid session_id"})
            return
        session_dir = SESSIONS_DIR / sid
        if not (session_dir / "transcript.json").exists():
            self._send_json(200, {"ok": True, "compacted": False, "reason": "no_history"})
            return
        model_cfg = body.get("model") or {}
        if not model_cfg.get("model") or not model_cfg.get("base_url"):
            self._send_json(400, {"error": "model configuration required for compaction"})
            return
        window = int(model_cfg.get("context_window") or 0)
        options = model_cfg.get("reasoning_options") or {}
        request_extra: dict[str, Any] = {
            key: options[key] for key in ("reasoning_effort", "reasoning", "thinking", "enable_thinking") if key in options
        }
        cfg: dict[str, Any] = {
            "provider": "openai-chat",
            "model": str(model_cfg.get("model") or ""),
            "api_base": str(model_cfg.get("base_url") or "").rstrip("/"),
            "api_key_env": None,
            "auth": "api_key",
            "stream": True,
            "reasoning_effort": model_cfg.get("reasoning_effort") or None,
            "max_output_tokens": int(model_cfg["max_tokens"]) if model_cfg.get("max_tokens") else None,
            "request_extra": request_extra or None,
            "workdir": str(session_dir / "images"),
            "bash_timeout_s": 120,
            "tool_output_max_chars": 40000,
            "status_line": True,
            "progress_updates": True,
            "max_turns": None,
            "compaction": _compaction(True, window),
            "unbounded_connection_retries": False,
            "request_max_retries": 2,
            "stream_max_retries": 2,
            "stream_idle_timeout_ms": int(body.get("stream_idle_timeout_ms") or 300000),
            "context_window": window or None,
        }
        session_dir.mkdir(parents=True, exist_ok=True)
        (session_dir / "config.json").write_text(json.dumps(cfg, ensure_ascii=False, indent=2), encoding="utf-8")
        if not (session_dir / "prompt.md").exists():
            (session_dir / "prompt.md").write_text((ROOT / "prompt.md").read_text(encoding="utf-8"), encoding="utf-8")
        ag = BridgeAgent(
            root=session_dir,
            bridge_key=BRIDGE_KEY,
            exec_url="",
            cancel_exec_url="",
            exec_target="device",
            containerized=os.environ.get("FREEHAND_CONTAINERIZED") != "0",
        )
        ag._api_key = str(model_cfg.get("api_key") or "")  # noqa: SLF001
        ag._bridge_run_id = "compact-" + uuid.uuid4().hex[:8]  # noqa: SLF001
        comp_events: list[tuple[str, dict[str, Any]]] = []
        ag.observer = lambda kind, data: comp_events.append((kind, data))
        with _LOCK:
            if sid in _ACTIVE:
                self._send_json(409, {"error": "session already has a running FreeHand turn"})
                return
            _ACTIVE[sid] = ag
        try:
            ag.start()
            old_items = len(ag.items)
            before = _fh._compaction.context_tokens(ag)
            compacted = ag.compact_context(force=True)
            after = _fh._compaction.context_tokens(ag)
            new_items = len(ag.items)
            err_msg = ""
            for kind, data in reversed(comp_events):
                if kind == "compaction_failed":
                    err_msg = str(data.get("error") or "")
                    break
            resp: dict[str, Any] = {
                "ok": True,
                "compacted": bool(compacted),
                "tokens_before": before,
                "tokens_after": after,
                "old_items": old_items,
                "new_items": new_items,
            }
            if not compacted:
                resp["reason"] = "failed" if err_msg else "nothing_to_compact"
                if err_msg:
                    resp["error"] = err_msg
            self._send_json(200, resp)
        except Exception as exc:  # noqa: BLE001
            self._send_json(200, {"ok": False, "compacted": False, "error": str(exc)})
        finally:
            try:
                if hasattr(ag.provider, "close"):
                    ag.provider.close()
            except Exception:
                pass
            with _LOCK:
                if _ACTIVE.get(sid) is ag:
                    del _ACTIVE[sid]

    def _handle_turn(self, body: dict[str, Any]) -> None:
        sid = str(body.get("session_id") or "")
        run_id = str(body.get("run_id") or "")
        if not _SAFE_ID.match(sid) or not run_id or len(run_id) > 96:
            self._send_json(400, {"error": "invalid session_id or run_id"})
            return

        text = str(body.get("text") or "")
        exec_target = str(body.get("exec_target") or "device")
        if exec_target not in ("device", "sandbox"):
            exec_target = "device"
        containerized = os.environ.get("FREEHAND_CONTAINERIZED") != "0"

        with _LOCK:
            if sid in _ACTIVE:
                self._send_json(409, {"error": "session already has a running FreeHand turn"})
                return

        session_dir = SESSIONS_DIR / sid
        session_dir.mkdir(parents=True, exist_ok=True)

        if body.get("reset"):
            ts = time.strftime("%Y%m%d-%H%M%S") + "-" + run_id[:6]
            backup = session_dir / f".cleared-{ts}"
            backup.mkdir(parents=True, exist_ok=True)
            for name in ("transcript.json", "config.json", ".state", "log"):
                src = session_dir / name
                if src.exists():
                    shutil.move(str(src), str(backup / name))

        exec_workdir = ""
        default_cwd = ""
        if exec_target == "sandbox":
            workdir = "/fhdata/workspace/" + sid
            exec_workdir = workdir
            default_cwd = workdir
        else:
            dcwd = str(body.get("device_cwd") or "").strip()
            workdir = dcwd or ("/" if str(body.get("device_os") or "linux") != "windows" else "C:\\")
            exec_workdir = dcwd
            default_cwd = dcwd

        model_cfg = body.get("model") or {}
        options = model_cfg.get("reasoning_options") or {}
        request_extra: dict[str, Any] = {
            key: options[key] for key in ("reasoning_effort", "reasoning", "thinking", "enable_thinking") if key in options
        }
        temp = model_cfg.get("temperature")
        if isinstance(temp, (int, float)) and temp > 0:
            request_extra["temperature"] = float(temp)

        window = int(model_cfg.get("context_window") or 0)
        turns = int(body.get("max_turns") or 0)
        cfg: dict[str, Any] = {
            "provider": "openai-chat",
            "model": str(model_cfg.get("model") or ""),
            "api_base": str(model_cfg.get("base_url") or "").rstrip("/"),
            "api_key_env": None,
            "auth": "api_key",
            "stream": True,
            "reasoning_effort": model_cfg.get("reasoning_effort") or None,
            "max_output_tokens": int(model_cfg["max_tokens"]) if model_cfg.get("max_tokens") else None,
            "request_extra": request_extra or None,
            # The bridge never resolves a device or sandbox path on its own filesystem.
            "workdir": str(session_dir / "images"),
            "bash_timeout_s": int(body.get("default_timeout_s") or 120),
            "tool_output_max_chars": 40000,
            "status_line": True,
            "progress_updates": True,
            "max_turns": turns or None,  # FreeHand's native unlimited value is JSON null.
            "compaction": _compaction(body.get("auto_compact", True), window),
            "unbounded_connection_retries": False,
            "request_max_retries": 2,
            "stream_max_retries": 2,
            "stream_idle_timeout_ms": int(body.get("stream_idle_timeout_ms") or 300000),
            "context_window": window or None,
        }
        (session_dir / "config.json").write_text(json.dumps(cfg, ensure_ascii=False, indent=2), encoding="utf-8")

        # Keep session prompt.md pristine; load_prompt() applies environment-specific notes in memory.
        template = (ROOT / "prompt.md").read_text(encoding="utf-8")
        (session_dir / "prompt.md").write_text(template, encoding="utf-8")

        exec_url, cancel_exec_url = _exec_urls(body)
        ag = BridgeAgent(
            root=session_dir,
            bridge_key=BRIDGE_KEY,
            exec_url=exec_url,
            cancel_exec_url=cancel_exec_url,
            exec_target=exec_target,
            shell_desc=str(body.get("shell_desc") or "bash"),
            default_cwd=default_cwd,
            exec_workdir=exec_workdir,
            env_note=str(body.get("env_note") or ""),
            context_url=str(body.get("context_url") or ""),
            device_os=str(body.get("device_os") or ""),
            containerized=containerized,
            openviking_tools=bool(body.get("openviking_tools")),
            ov_tool_url=_ov_tool_url(body),
            server_tools=bool(body.get("server_tools")),
            server_tool_url=_server_tool_url(body),
        )
        ag._api_key = str(model_cfg.get("api_key") or "")  # noqa: SLF001
        ag._bridge_run_id = run_id  # noqa: SLF001

        wlock = threading.Lock()
        write_failed = threading.Event()
        finished = threading.Event()

        def emit(obj: dict[str, Any]) -> None:
            if finished.is_set():
                return
            line = (json.dumps(obj, ensure_ascii=False) + "\n").encode("utf-8")
            with wlock:
                try:
                    self.wfile.write(line)
                    self.wfile.flush()
                except Exception:
                    write_failed.set()
                    try:
                        ag.cancel()
                    except Exception:
                        pass

        seg_buf: list[str] = []

        def on_stream(kind: str, data: dict[str, Any]) -> None:
            if kind == "response.output_text.delta":
                piece = str(data.get("delta") or "")
                if piece:
                    seg_buf.append(piece)
                    emit({"type": "delta", "text": piece})
            elif kind in ("response.completed", "response.incomplete"):
                # End of one model response (text before any tool calls in this step).
                text = "".join(seg_buf)
                seg_buf.clear()
                if text.strip():
                    emit({"type": "segment_end", "text": text})

        ag.stream_listener = on_stream

        def on_steers_taken(ids: list[str]) -> None:
            emit({"type": "steer_consumed", "ids": ids})

        ag.steer_listener = on_steers_taken
        guard = RepeatGuard(ag, int(body.get("repeat_limit", 5))) if body.get("repeat_guard", True) else None

        def on_event(kind: str, data: dict[str, Any]) -> None:
            if guard is not None:
                guard.observe(kind, data)
            if kind == "compaction_start":
                emit({
                    "type": "progress",
                    "kind": "compaction_start",
                    "tokens_before": int(data.get("tokens_before") or 0),
                    "reason": str(data.get("reason") or ""),
                })
            elif kind == "compaction":
                emit({
                    "type": "progress",
                    "kind": "compaction",
                    "tokens_before": int(data.get("tokens_before") or 0),
                    "tokens_after": int(data.get("estimated_tokens_after") or 0),
                    "reason": str(data.get("reason") or ""),
                })
            elif kind == "compaction_failed":
                emit({
                    "type": "progress",
                    "kind": "compaction_failed",
                    "error": str(data.get("error") or "")[:300],
                })
            elif kind == "retry":
                emit({
                    "type": "progress",
                    "kind": "retry",
                    "reason": str(data.get("reason") or "")[:200],
                    "attempt": int(data.get("attempt") or 0),
                    "wait_s": float(data.get("wait_s") or 0.0),
                })
            elif kind == "transport_fallback":
                emit({
                    "type": "progress",
                    "kind": "transport_fallback",
                    "message": str(data.get("message") or "")[:200],
                })
            elif kind == "model_call":
                emit({
                    "type": "progress",
                    "kind": "model_call",
                    "turn": int(data.get("turn") or 0),
                })

        ag.observer = on_event

        images: list[dict[str, Any]] = []
        for item in body.get("images") or []:
            try:
                raw = base64.b64decode(str(item.get("b64") or ""), validate=True)
            except Exception:
                continue
            part = _fh.image_part(raw)
            if part:
                images.append(part)

        def watch_disconnect() -> None:
            conn = self.connection
            while not finished.wait(1.0):
                try:
                    r, _, _ = select.select([conn], [], [], 0)
                    if r:
                        peek = conn.recv(1, socket.MSG_PEEK)
                        if peek == b"":
                            ag.cancel()
                            return
                except Exception:
                    return

        status, reply = "error", ""
        meta: dict[str, Any] = {}
        with _LOCK:
            if sid in _ACTIVE:
                self._send_json(409, {"error": "session already has a running FreeHand turn"})
                return
            _ACTIVE[sid] = ag
        try:
            self.send_response(200)
            self.send_header("Content-Type", "application/x-ndjson; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            self.send_header("Connection", "close")
            self.end_headers()
            self.close_connection = True
            threading.Thread(target=watch_disconnect, name=f"fh-disc-{sid[:8]}", daemon=True).start()
            resumed = ag.start()
            if not resumed and body.get("seed_history"):
                for m in body["seed_history"]:
                    if not isinstance(m, dict):
                        continue
                    role, content = str(m.get("role") or ""), str(m.get("content") or "")
                    if not content.strip():
                        continue
                    if role == "user":
                        ag.items.append(ag.provider.user([{"type": "input_text", "text": content}]))
                    elif role == "assistant":
                        ag.items.append({"role": "assistant", "content": content})
            # Snapshot cumulative counters so Go gets per-turn usage deltas.
            before = dict(ag.meta)
            try:
                submission = _fh.Resume(ag.meta["turn"]) if body.get("retry") else text
                status, reply = ag.submit(submission, images or None, clear_cancel=False, interactive=True,
                                          on_cancel=guard.on_cancel if guard else None)
            except (_fh.Cancelled, KeyboardInterrupt):
                # submit() already closed outstanding tool calls under the session lock.
                status, reply = "cancelled", ""
            except BaseException as base_exc:  # noqa: BLE001
                self.log_message("turn base exception: %s", traceback.format_exc())
                status, reply = "error", f"FreeHand turn aborted ({type(base_exc).__name__}: {base_exc})"
            if guard and guard.triggered:
                status, reply = "stopped_repetition", "Repeated tool calls returned identical results."
            m = ag.meta
            after_in = int(m.get("input_tokens") or 0) - int(before.get("input_tokens") or 0)
            after_out = int(m.get("output_tokens") or 0) - int(before.get("output_tokens") or 0)
            after_cached = int(m.get("cached_tokens") or 0) - int(before.get("cached_tokens") or 0)
            after_calls = int(m.get("model_calls") or 0) - int(before.get("model_calls") or 0)
            after_bash = int(m.get("bash_calls") or 0) - int(before.get("bash_calls") or 0)
            cost_delta = float(m.get("cost_usd") or 0.0) - float(before.get("cost_usd") or 0.0)
            meta = {
                "turn": m.get("turn"),
                "model_calls": max(after_calls, 0),
                "bash_calls": max(after_bash, 0),
                "input_tokens": max(after_in, 0),
                "output_tokens": max(after_out, 0),
                "cached_tokens": max(after_cached, 0),
                "cost_usd": round(cost_delta, 6) if m.get("cost_known", True) else None,
                "last_context_tokens": m.get("last_context_tokens"),
                "transcript_edits": m.get("transcript_edits"),
                "version": _fh.VERSION,
            }
        except BaseException as exc:  # noqa: BLE001
            self.log_message("turn setup error: %s", traceback.format_exc())
            status, reply = "error", f"FreeHand runtime error ({type(exc).__name__}: {exc})"
        try:
            if hasattr(ag.provider, "close"):
                ag.provider.close()
        except Exception:
            pass
        with _LOCK:
            unconsumed_steers = ag.drain_unconsumed_steers()
            if _ACTIVE.get(sid) is ag:
                del _ACTIVE[sid]
        emit({
            "type": "done",
            "status": status,
            "ok": status in ("replied", "done"),
            "reply": reply,
            "meta": meta,
            "unconsumed_steers": unconsumed_steers,
        })
        finished.set()


def main() -> int:
    if not BRIDGE_KEY:
        sys.stderr.write("FREEHAND bridge key missing; set FREEHAND_BRIDGE_KEY or bridge/.key\n")
        return 2
    SESSIONS_DIR.mkdir(parents=True, exist_ok=True)
    WORKSPACE_DIR.mkdir(parents=True, exist_ok=True)
    srv = BridgeServer(("127.0.0.1", PORT), Handler)
    sys.stderr.write(f"freehand bridge listening on 127.0.0.1:{PORT}\n")
    sys.stderr.flush()
    try:
        srv.serve_forever(poll_interval=0.5)
    except KeyboardInterrupt:
        pass
    finally:
        srv.server_close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
