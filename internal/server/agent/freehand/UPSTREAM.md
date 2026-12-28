# FreeHand upstream snapshot

- Upstream: https://github.com/microsoft/FreeHand
- Commit: `13e420b8318f815d78f3e4255990063f1e96eb4e` (`freehand-ai` runtime v0.2.0)
- License: MIT (see `LICENSE`, copyright Microsoft Corporation)

## Layout

- `runtime/`: unmodified upstream `src/freehand/runtime/*.py` (stdlib-only ReAct loop:
  single `bash` tool, model-managed `transcript.json`, per-turn context/cost meter).
- `prompt.md`: unmodified upstream `src/freehand/prompt.md` system prompt.
- `bridge/bridge_agent.py` & `bridge/bridge_server.py` (this project, MIT-compatible):
  thin embedding bridge used by the Go server. Subclasses `runtime.agent.Agent`,
  overrides `credentials()` (per-turn API key held in memory only, never written to
  disk) and `tool_bash()` (forwards bash commands to Go for policy enforcement,
  approval, audit and execution on either the target device or a Docker sandbox).

The Go server embeds these files into its binary and materializes them into
`FREEHAND_DIR` (default `<data>/freehand`) at startup.
