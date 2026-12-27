// Package localagents describes device-local coding agent adapters.
package localagents

import (
	"errors"
	"strings"
)

type Provider string

const (
	Pi          Provider = "pi"
	Codex       Provider = "codex"
	Claude      Provider = "claude"
	OpenCode    Provider = "opencode"
	Antigravity Provider = "antigravity"
	Valimart    Provider = "valimart"
)

// Definition is device-owned. A browser cannot supply commands or storage paths.
// History is relative to the daemon user home, not the current project.
type Definition struct {
	ID         Provider
	Label      string
	CLI        string
	History    string
	WindowsCLI string // relative to LocalAppData, not a desktop launcher
}

func Catalog() []Definition {
	return []Definition{
		{Pi, "Pi", "pi", ".pi/agent/sessions", ""},
		{Codex, "Codex", "codex", ".codex/sessions", "Programs/OpenAI/Codex/bin/codex.exe"},
		{Claude, "Claude Code", "claude", ".claude/projects", ""},
		{OpenCode, "OpenCode", "opencode", ".local/share/opencode/opencode.db", ""},
		{Antigravity, "Antigravity CLI", "agy", ".gemini/antigravity-cli/conversation_summaries.db", ""},
		{Valimart, "Valimart Harness", "", ".local/share/valimart-harness/opencode.db", "Programs/Valimart Harness/opencode-cli.exe"},
	}
}

func Lookup(id Provider) (Definition, error) {
	for _, d := range Catalog() {
		if d.ID == id {
			return d, nil
		}
	}
	return Definition{}, errors.New("unsupported agent")
}

// VisibleText accepts only normal user/assistant text. Never fall back to
// serializing raw events, which may contain private tool inputs or credentials.
func VisibleText(role, kind string) bool {
	switch role {
	case "user":
		return kind == "text" || kind == "input_text"
	case "assistant":
		return kind == "text" || kind == "output_text"
	}
	return false
}

// ValidSessionID rejects paths, options and command syntax. Callers must also
// resolve the ID against the authorized device/project list, never concatenate it.
func ValidSessionID(id string) bool {
	if len(id) == 0 || len(id) > 128 || strings.HasPrefix(id, "-") {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}
