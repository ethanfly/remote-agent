"""Bridge adapter that embeds Microsoft's FreeHand Agent and delegates bash execution to Go.

The bridge customizes these methods of the upstream Agent:
  1. credentials(): returns the per-turn API key held in memory (never written to disk).
  2. load_prompt(): keeps upstream prompt.md but makes the execution environment and
     transcript location accurate for the selected bash target (remote device vs sandbox).
  3. tool_bash(): forwards bash commands to the Go control plane, which enforces device
     policy, risk classification, the approval center and audit logging, and runs the
      command on the target device or inside the Docker sandbox container.
  4. compact_context(): respects the administrator's opt-out even on overflow.
  5. When enabled for a turn, registers openviking_find / openviking_read tools that
     call back to the Go control plane (bridge-key authenticated), so OpenViking
     credentials never enter the sandbox container or the remote device.

The FreeHand loop, transcript.json context self-management, status meter and
multi-turn submit()/start() state handling are all unmodified upstream code.
"""
from __future__ import annotations

import copy
import hashlib
import json
import sys
import threading
import time
import urllib.request
import uuid
from pathlib import Path
from typing import Any

FH_ROOT = Path(__file__).resolve().parent.parent
if str(FH_ROOT) not in sys.path:
    sys.path.insert(0, str(FH_ROOT))

from runtime import agent as _fh  # noqa: E402
from runtime import imagefiles  # noqa: E402


def _reject_host_image(*args: Any, **kwargs: Any) -> bytes:
    # The upstream CLI also searches the host temp directory. Bridge attachments
    # arrive inline and are frozen by FreeHand in the session's image store.
    raise ValueError("Local image paths are unavailable. Use an uploaded image attachment.")


imagefiles.local_data = _reject_host_image

OV_TOOL_SPECS: list[dict[str, Any]] = [
    {
        "type": "function",
        "name": "openviking_find",
        "description": (
            "Semantic search in OpenViking without session context. For prior operational Experience, "
            'pass target_uri="viking://~/memories/experiences". Returns hit URIs, scores and abstracts; '
            "call openviking_read on a chosen URI to read its full body."
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "query": {
                    "type": "string",
                    "description": "Concise search query: task goal, domain object, intended operation and key constraints (include error signature after a failure).",
                },
                "target_uri": {
                    "type": "string",
                    "description": 'Optional viking:// scope URI such as viking://~/memories/experiences. Leave empty to search across your space.',
                },
                "limit": {
                    "type": "integer",
                    "description": "Max results to return (default 5, max 20).",
                },
                "context_type": {
                    "type": "string",
                    "description": "Optional context type filter such as memory (usually omit for Experience).",
                },
            },
            "required": ["query"],
            "additionalProperties": False,
        },
    },
    {
        "type": "function",
        "name": "openviking_read",
        "description": (
            "Read the exact text content of one OpenViking viking:// file URI (typically an Experience file URI "
            "from openviking_find). Directories and non-viking paths are rejected."
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "uri": {
                    "type": "string",
                    "description": "Exact canonical viking:// file URI without query or fragment (skip .abstract.md and .overview.md sidecars).",
                }
            },
            "required": ["uri"],
            "additionalProperties": False,
        },
    },
]

SERVER_TOOL_SPECS: list[dict[str, Any]] = [
    {
        "type": "function",
        "name": "server_config",
        "description": (
            "Read or modify Remote Agent server configuration (skill, mcp, model). "
            "Secrets are always masked. Write actions (create, update, delete, activate) require admin role."
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "resource": {
                    "type": "string",
                    "enum": ["skill", "mcp", "model"],
                    "description": "Configuration resource type.",
                },
                "action": {
                    "type": "string",
                    "enum": ["list", "get", "create", "update", "delete", "activate"],
                    "description": "Operation to perform. 'activate' only applies to model.",
                },
                "id": {
                    "type": "string",
                    "description": "Target resource ID (or skill name for skill get/update/delete).",
                },
                "data": {
                    "type": "object",
                    "description": "Fields for create/update.",
                },
            },
            "required": ["resource", "action"],
            "additionalProperties": False,
        },
    },
    {
        "type": "function",
        "name": "device_list",
        "description": (
            "List devices the current user is authorized to access, including OS, online status, version, "
            "role, and full-control state."
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "online_only": {
                    "type": "boolean",
                    "description": "If true, only return online devices.",
                },
                "query": {
                    "type": "string",
                    "description": "Optional case-insensitive filter matching name, id, os, or hostname.",
                },
            },
            "additionalProperties": False,
        },
    },
    {
        "type": "function",
        "name": "device_exec",
        "description": (
            "Execute an authorized tool (default shell.exec) on another device the current user can operate. "
            "Goes through the target device's policy, approval center, and audit log."
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "device": {
                    "type": "string",
                    "description": "Target device ID or exact device name.",
                },
                "tool": {
                    "type": "string",
                    "enum": [
                        "shell.exec",
                        "fs.read",
                        "fs.list",
                        "fs.write",
                        "fs.edit",
                        "search.glob",
                        "search.grep",
                        "screen.capture",
                    ],
                    "description": "Tool to execute on the target device (default shell.exec).",
                },
                "args": {
                    "type": "object",
                    "description": 'Tool arguments (e.g. {"command": "uname -a"} for shell.exec).',
                },
            },
            "required": ["device", "args"],
            "additionalProperties": False,
        },
    },
    {
        "type": "function",
        "name": "device_agent",
        "description": (
            "Probe installed native local coding agents or delegate a prompt to one "
            "(codex, claude, opencode, antigravity, valimart, pi) on an authorized device "
            "owned by the current user with Agent Center enabled."
        ),
        "parameters": {
            "type": "object",
            "properties": {
                "device": {
                    "type": "string",
                    "description": "Target device ID or exact device name.",
                },
                "action": {
                    "type": "string",
                    "enum": ["probe", "chat"],
                    "description": "'probe' lists installed native agents; 'chat' delegates a prompt.",
                },
                "provider": {
                    "type": "string",
                    "enum": ["codex", "claude", "opencode", "antigravity", "valimart", "pi"],
                    "description": "Required for action='chat': native agent provider.",
                },
                "root": {
                    "type": "string",
                    "description": "Required for action='chat': authorized absolute working directory on target device.",
                },
                "prompt": {
                    "type": "string",
                    "description": "Required for action='chat': task instruction for the native agent.",
                },
                "session_id": {
                    "type": "string",
                    "description": "Optional 64-hex native session ID to resume.",
                },
                "model": {
                    "type": "string",
                    "description": "Optional model override.",
                },
            },
            "required": ["device", "action"],
            "additionalProperties": False,
        },
    },
]


class BridgeAgent(_fh.Agent):
    def __init__(
        self,
        root: Path,
        *,
        bridge_key: str,
        exec_url: str,
        cancel_exec_url: str,
        exec_target: str = "device",
        shell_desc: str = "bash",
        default_cwd: str = "",
        exec_workdir: str = "",
        env_note: str = "",
        context_url: str = "",
        device_os: str = "",
        containerized: bool = True,
        openviking_tools: bool = False,
        ov_tool_url: str = "",
        server_tools: bool = False,
        server_tool_url: str = "",
    ) -> None:
        super().__init__(root=root)
        self.log_to_stderr = False
        self._api_key = ""
        self._bridge_key = bridge_key
        self._exec_url = exec_url
        self._cancel_exec_url = cancel_exec_url
        self._exec_target = exec_target if exec_target in ("device", "sandbox") else "device"
        self._shell_desc = shell_desc or "bash"
        self._default_cwd = default_cwd
        self._exec_workdir = exec_workdir
        self._env_note = env_note
        self._context_url = context_url
        self._device_os = (device_os or "").lower()
        self._containerized = containerized
        self._ov_tools = bool(openviking_tools)
        self._ov_tool_url = ov_tool_url or (
            self._exec_url[: -len("/exec")] + "/ov-tool" if self._exec_url.endswith("/exec") else ""
        )
        self._server_tools = bool(server_tools)
        self._server_tool_url = server_tool_url or (
            self._exec_url[: -len("/exec")] + "/server-tool" if self._exec_url.endswith("/exec") else ""
        )
        self.tool_outcome: tuple[Any, ...] | None = None

        # Live steering ("guide current turn") support. Bridge mode never installs upstream's
        # live _steer transport, so _inbox only receives items through queue_steer() and
        # _steer_meta stays index-aligned with _inbox under _inbox_lock.
        self._steer_meta: list[str] = []
        self._seen_steer_ids: set[str] = set()
        self._cancelled_steer_ids: set[str] = set()
        self._accepting_steers = True
        self.steer_listener: Any = None

    def queue_steer(self, steer_id: str, text: str, images: list[dict[str, Any]] | None = None) -> tuple[bool, str]:
        """Queue a steering message. Idempotent by steer_id; honors cancellation tombstones."""
        with self._inbox_lock:
            if steer_id in self._cancelled_steer_ids:
                return False, "cancelled"
            if steer_id in self._seen_steer_ids:
                return True, "duplicate"
            if not self._accepting_steers:
                return False, "closed"
            self._seen_steer_ids.add(steer_id)
            self._inbox.append((text, list(images or [])))
            self._steer_meta.append(steer_id)
            return True, "queued"

    def take_pending(self, limit: int | None = None) -> list[tuple[str, list[dict[str, Any]]]]:
        """Upstream consumes _inbox here before each model call. Report IDs only after removal."""
        with self._inbox_lock:
            taken = self._inbox[:limit]
            del self._inbox[:limit]
            meta = self._steer_meta[:limit]
            del self._steer_meta[:limit]
        ids = [sid for sid in meta if sid]
        if ids and self.steer_listener is not None:
            try:
                self.steer_listener(ids)
            except Exception:
                pass
        return taken

    def remove_steer(self, steer_id: str) -> bool:
        """Withdraw a not-yet-consumed steer and tombstone its ID against in-flight enqueues."""
        with self._inbox_lock:
            self._cancelled_steer_ids.add(steer_id)
            for i, sid in enumerate(self._steer_meta):
                if sid == steer_id:
                    del self._inbox[i]
                    del self._steer_meta[i]
                    return True
            return False

    def clear_steers(self, steer_ids: list[str] | None = None) -> None:
        """Clear selected steer IDs (or all bridge steers when None), tombstoning them."""
        with self._inbox_lock:
            if steer_ids is None:
                self._cancelled_steer_ids.update(sid for sid in self._steer_meta if sid)
                self._inbox.clear()
                self._steer_meta.clear()
                return
            doomed = {sid for sid in steer_ids if sid}
            self._cancelled_steer_ids.update(doomed)
            kept: list[tuple[tuple[str, list[dict[str, Any]]], str]] = []
            for entry, sid in zip(self._inbox, self._steer_meta):
                if sid not in doomed:
                    kept.append((entry, sid))
            self._inbox = [entry for entry, _ in kept]
            self._steer_meta = [sid for _, sid in kept]

    def drain_unconsumed_steers(self) -> list[str]:
        """Atomically close the steer inbox and hand back unconsumed IDs for Go follow-up turns."""
        with self._inbox_lock:
            self._accepting_steers = False
            ids = [sid for sid in self._steer_meta if sid]
            self._inbox.clear()
            self._steer_meta.clear()
            return ids

    def credentials(self, force_refresh: bool = False) -> tuple[str | None, str]:
        if self._api_key:
            return self._api_key, "api_key"
        return None, "none"

    def compact_context(self, *, force: bool = False) -> bool:
        # Upstream may still request a paid summary at overflow even when disabled.
        if not self.cfg["compaction"]["enabled"]:
            return False
        return super().compact_context(force=force)

    def load_prompt(self) -> None:
        super().load_prompt()
        self.prompt = self.prompt.replace(
            f"To view an image, add it as {self.provider.image_part} to {self.h / 'transcript.json'}; you will see it on the next turn.",
            "Images are supplied as attachments. Do not add local image paths to the transcript.",
        )
        local_transcript = str(self.h / "transcript.json")
        if self._exec_target == "device":
            if self._context_url:
                replacement = self._context_url
                if self._device_os == "windows":
                    cmds = (
                        f"- Your editable context file is NOT on the target device's filesystem. Instead, the URL above "
                        f"({self._context_url}) is your transcript.json endpoint. The device is Windows: run "
                        f"`curl.exe` (not the PowerShell `curl` alias) via bash. Read: "
                        f"`curl.exe -s -o \"$env:TEMP\\fh-tr.json\" {self._context_url}`; replace: "
                        f"`curl.exe -s -X PUT -H \"Content-Type: application/json\" --data-binary \"@$env:TEMP\\fh-edited.json\" "
                        f"{self._context_url}` (write valid UTF-8 JSON without BOM to the edited file). "
                        f"Any change is picked up on the next model call automatically."
                    )
                else:
                    cmds = (
                        f"- Your editable context file is NOT on the target device's filesystem. Instead, the URL above "
                        f"({self._context_url}) is your transcript.json endpoint: `curl -s {self._context_url}` reads the "
                        f"current JSON ({{\"items\": [...]}}), and `curl -s -X PUT -H 'Content-Type: application/json' "
                        f"--data-binary @edited.json {self._context_url}` replaces it. Any change is picked up on the next "
                        f"model call automatically."
                    )
                extra = (
                    f"\n\nExecution environment:\n"
                    f"- Your bash commands run on a REMOTE target device via {self._shell_desc}, "
                    f"not on a local Linux sandbox and not on the control server."
                    + (f" Default working directory on that device: {self._default_cwd}." if self._default_cwd else "")
                    + "\n"
                    + cmds
                )
            else:
                replacement = "the server-managed transcript (not directly accessible from the target device)"
                extra = (
                    f"\n\nExecution environment:\n"
                    f"- Your bash commands run on a REMOTE target device via {self._shell_desc}, "
                    f"not on a local Linux sandbox."
                    + (f" Default working directory: {self._default_cwd}." if self._default_cwd else "")
                    + "\n- Context self-editing is unavailable in this mode; manage context through concise tool commands."
                )
            self.prompt = self.prompt.replace(local_transcript, replacement) + extra
        else:
            self.prompt = self.prompt.replace(local_transcript, f"/fhdata/sessions/{self.h.name}/transcript.json")
            note = self._env_note.strip()
            extra = (
                "\n\nExecution environment:\n"
                "- Your bash commands run inside an isolated server-side Docker sandbox container (Linux, bash), "
                "not on the user's remote device. Files you create on the remote device via other means are not visible here.\n"
                "- The transcript path above is a real file inside the sandbox container and can be read or edited directly.\n"
            )
            if note:
                extra += note + "\n"
            self.prompt = self.prompt + extra
        if self._exec_target == "device" and self._env_note.strip():
            self.prompt += "\n" + self._env_note.strip() + "\n"

    @property
    def tools(self) -> list[dict[str, Any]]:
        specs = _fh.tool_specs(self.user, interactive=self._interactive)
        if self._exec_target == "device":
            cwd_text = f" Default working directory on that device: {self._default_cwd}." if self._default_cwd else ""
            specs[0]["description"] = (
                f"Run a shell command on the connected remote target device. "
                f"The command is executed by {self._shell_desc}.{cwd_text} "
                f"Returns combined stdout and stderr with the exit code. The process is terminated after "
                f"timeout_s seconds (also capped by the device policy). Commands do NOT run on the server host. "
                f"For jobs that should keep running after the command returns, start them detached and redirect "
                f"output to a log file, then inspect the log in a later call."
            )
        else:
            specs[0]["description"] = (
                "Run a bash script in an isolated server-side Docker sandbox container. "
                "Returns combined stdout and stderr and the exit code. The process is killed after timeout_s "
                "seconds. The working directory persists across calls when you use cd. "
                "For jobs that should keep running, start them detached and redirect output to a log file."
            )
        if self._ov_tools:
            specs.extend(copy.deepcopy(OV_TOOL_SPECS))
        if self._server_tools:
            specs.extend(copy.deepcopy(SERVER_TOOL_SPECS))
        return specs

    def tool_openviking_find(self, args: dict[str, Any], k: int) -> str:
        query = str(args.get("query") or "").strip()
        if not query:
            return "openviking_find: query is required; nothing was searched"
        clean: dict[str, Any] = {"query": query}
        target_uri = str(args.get("target_uri") or "").strip()
        if target_uri:
            clean["target_uri"] = target_uri
        context_type = str(args.get("context_type") or "").strip()
        if context_type:
            clean["context_type"] = context_type
        try:
            limit = int(args.get("limit") or 5)
        except (TypeError, ValueError):
            limit = 5
        clean["limit"] = max(1, min(20, limit))
        return self._call_ov_tool("openviking_find", clean, k)

    def tool_openviking_read(self, args: dict[str, Any], k: int) -> str:
        uri = str(args.get("uri") or "").strip()
        if not uri.startswith("viking://") or "?" in uri or "#" in uri:
            return "openviking_read: uri must be an exact canonical viking:// file URI without query or fragment"
        return self._call_ov_tool("openviking_read", {"uri": uri}, k)

    def tool_server_config(self, args: dict[str, Any], k: int) -> str:
        resource = str(args.get("resource") or "").strip().lower()
        action = str(args.get("action") or "").strip().lower()
        if resource not in ("skill", "mcp", "model"):
            return "server_config: resource must be one of skill, mcp, model"
        if action not in ("list", "get", "create", "update", "delete", "activate"):
            return "server_config: action must be one of list, get, create, update, delete, activate"
        clean: dict[str, Any] = {"resource": resource, "action": action}
        if args.get("id") is not None and str(args.get("id")).strip():
            clean["id"] = str(args.get("id")).strip()
        if isinstance(args.get("data"), dict):
            clean["data"] = args["data"]
        return self._call_bridge_tool("server_config", clean, k, self._server_tool_url, "server", timeout=45)

    def tool_device_list(self, args: dict[str, Any], k: int) -> str:
        clean: dict[str, Any] = {}
        if args.get("online_only") is not None:
            clean["online_only"] = bool(args.get("online_only"))
        q = str(args.get("query") or "").strip()
        if q:
            clean["query"] = q
        return self._call_bridge_tool("device_list", clean, k, self._server_tool_url, "server", timeout=45)

    def tool_device_exec(self, args: dict[str, Any], k: int) -> str:
        device = str(args.get("device") or "").strip()
        if not device:
            return "device_exec: device (ID or exact name) is required"
        tool = str(args.get("tool") or "shell.exec").strip() or "shell.exec"
        targs = args.get("args")
        if not isinstance(targs, dict):
            return "device_exec: args must be a JSON object"
        clean: dict[str, Any] = {"device": device, "tool": tool, "args": targs}
        raw_timeout = targs.get("timeout_s")
        http_timeout = 900
        if raw_timeout is not None:
            try:
                http_timeout = max(int(float(raw_timeout)) + 120, 180)
            except (TypeError, ValueError):
                pass
        return self._call_bridge_tool("device_exec", clean, k, self._server_tool_url, "server", timeout=http_timeout)

    def tool_device_agent(self, args: dict[str, Any], k: int) -> str:
        device = str(args.get("device") or "").strip()
        if not device:
            return "device_agent: device (ID or exact name) is required"
        action = str(args.get("action") or "").strip().lower()
        if action not in ("probe", "chat"):
            return "device_agent: action must be 'probe' or 'chat'"
        clean: dict[str, Any] = {"device": device, "action": action}
        if action == "chat":
            for field in ("provider", "root", "prompt", "session_id", "model"):
                val = str(args.get(field) or "").strip() if field != "prompt" else str(args.get(field) or "")
                if val:
                    clean[field] = val
            if not clean.get("provider") or not clean.get("root") or not str(clean.get("prompt") or "").strip():
                return "device_agent: action='chat' requires provider, root, and prompt"
        timeout = 60 if action == "probe" else 900
        return self._call_bridge_tool("device_agent", clean, k, self._server_tool_url, "server", timeout=timeout)

    def _call_ov_tool(self, name: str, clean_args: dict[str, Any], k: int) -> str:
        return self._call_bridge_tool(name, clean_args, k, self._ov_tool_url, "ov", timeout=45)

    def _call_bridge_tool(
        self,
        name: str,
        clean_args: dict[str, Any],
        k: int,
        url: str,
        tag: str,
        *,
        timeout: int = 45,
    ) -> str:
        self._check_cancel()
        if not url:
            return f"{name}: control-plane callback URL is not configured"
        done = threading.Event()
        box: dict[str, Any] = {}

        def worker() -> None:
            try:
                payload = {
                    "run_id": self._bridge_run_id,
                    "session_id": self.h.name,
                    "name": name,
                    "args": clean_args,
                }
                req = urllib.request.Request(
                    url,
                    data=json.dumps(payload, ensure_ascii=False).encode("utf-8"),
                    headers={
                        "Content-Type": "application/json",
                        "X-FreeHand-Bridge-Key": self._bridge_key,
                    },
                    method="POST",
                )
                with urllib.request.urlopen(req, timeout=timeout) as resp:
                    box["data"] = json.loads(resp.read().decode("utf-8"))
            except Exception as exc:  # noqa: BLE001
                box["error"] = f"{type(exc).__name__}: {exc}"
            finally:
                done.set()

        t1 = time.monotonic()
        w = threading.Thread(target=worker, name=f"{tag}-tool-{k}", daemon=True)
        w.start()
        while not done.wait(0.2):
            if self._cancel.is_set():
                raise _fh.Cancelled()
        self._check_cancel()
        dur = time.monotonic() - t1

        out_file = self.out_path(k)
        if "error" in box:
            text = f"{name}: bridge callback failed ({box['error']})"
            self.tool_outcome = ("error", text)
            self.journal("tool_error", tool=name, error=text[:2000])
            try:
                out_file.write_text(text, encoding="utf-8")
            except Exception:
                pass
            return text

        data = box.get("data") or {}
        ok = bool(data.get("ok"))
        text = str(data.get("output") or data.get("error") or "")
        self.tool_outcome = (f"{tag}-ok" if ok else f"{tag}-err", hashlib.sha256(text.encode("utf-8")).digest())
        try:
            out_file.write_text(text, encoding="utf-8")
        except Exception:
            pass
        self.journal("tool_result", tool=name, ok=ok, duration_s=round(dur, 1), chars=len(text), output=str(out_file))
        max_chars = int(self.cfg.get("tool_output_max_chars") or 40000)
        shown = _fh.truncate_middle(text, max_chars, str(out_file))
        return shown.rstrip("\n") if shown.strip() else text

    def _cancel_remote_exec(self, req_id: str) -> None:
        try:
            req = urllib.request.Request(
                self._cancel_exec_url,
                data=json.dumps({"req_id": req_id}).encode("utf-8"),
                headers={"Content-Type": "application/json", "X-FreeHand-Bridge-Key": self._bridge_key},
                method="POST",
            )
            urllib.request.urlopen(req, timeout=5).close()
        except Exception:
            pass

    def tool_bash(self, args: dict[str, Any], k: int) -> str:
        cmd = str(args.get("command") or "")
        raw_timeout = args.get("timeout_s") if args.get("timeout_s") is not None else (
            self.cfg.get("bash_timeout_s") or 120
        )
        try:
            timeout = int(float(raw_timeout))
        except (TypeError, ValueError):
            return f"bash: timeout_s must be a number of seconds, got {json.dumps(raw_timeout)[:200]}; the command was not run"
        if timeout < 1 or timeout > 86400:
            return f"bash: timeout_s must be between 1 and 86400 seconds, got {timeout}; the command was not run"
        if not cmd.strip():
            return "bash: command is empty; the command was not run"

        self._check_cancel()
        req_id = uuid.uuid4().hex
        done = threading.Event()
        box: dict[str, Any] = {}
        description = str(args.get("description") or "").strip()

        def worker() -> None:
            try:
                payload = {
                    "req_id": req_id,
                    "run_id": self._bridge_run_id,
                    "session_id": self.h.name,
                    "command": cmd,
                    "workdir": self._exec_workdir,
                    "description": description,
                    "timeout_s": timeout,
                    "exec_target": self._exec_target,
                }
                req = urllib.request.Request(
                    self._exec_url,
                    data=json.dumps(payload, ensure_ascii=False).encode("utf-8"),
                    headers={
                        "Content-Type": "application/json",
                        "X-FreeHand-Bridge-Key": self._bridge_key,
                    },
                    method="POST",
                )
                http_timeout = max(timeout + 120, 900)
                with urllib.request.urlopen(req, timeout=http_timeout) as resp:
                    box["data"] = json.loads(resp.read().decode("utf-8"))
            except Exception as exc:  # noqa: BLE001
                box["error"] = f"{type(exc).__name__}: {exc}"
            finally:
                done.set()

        t1 = time.monotonic()
        w = threading.Thread(target=worker, name=f"fh-exec-{req_id[:8]}", daemon=True)
        w.start()
        while not done.wait(0.25):
            if self._cancel.is_set():
                self._cancel_remote_exec(req_id)
                raise _fh.Cancelled()
        self._check_cancel()
        dur = time.monotonic() - t1

        if "error" in box:
            self.tool_outcome = ("error", box["error"])
            self.meta["bash_calls"] += 1
            self.journal("tool_error", tool="bash", error=box["error"][:3000])
            return f"bridge error while executing command ({box['error']}).\n[exit 1, {dur:.1f}s]"

        data = box.get("data") or {}
        out_text = str(data.get("output") or "")
        try:
            rc = int(data.get("exit_code"))
        except (TypeError, ValueError):
            rc = 0 if data.get("ok", True) else 1
        timed_out = bool(data.get("timed_out"))
        note = str(data.get("note") or "").strip()

        out_file = self.out_path(k)
        full_ref: str | None = None
        try:
            out_file.write_text(out_text, encoding="utf-8")
        except Exception:
            pass

        self.meta["bash_calls"] += 1
        self.journal(
            "tool_result",
            tool="bash",
            exit_code=rc,
            killed=timed_out,
            duration_s=round(dur, 1),
            chars=len(out_text),
            output=str(out_file),
        )
        max_chars = int(self.cfg.get("tool_output_max_chars") or 40000)
        # Compare the full output before truncation and before adding elapsed time.
        self.tool_outcome = (rc, timed_out, note, hashlib.sha256(out_text.encode("utf-8")).digest())
        shown = _fh.truncate_middle(out_text, max_chars, full_ref)
        tail = f"[killed after {data.get('timeout_s') or timeout}s timeout]" if timed_out else f"[exit {rc}, {dur:.1f}s]"
        if note:
            tail += f" [{note}]"
        body = (shown.rstrip("\n") + "\n") if shown.strip() else ""
        return body + tail
