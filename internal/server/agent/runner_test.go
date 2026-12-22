package agent

import (
	"testing"
)

func TestMakeMCPToolLLMName(t *testing.T) {
	used := map[string]bool{}
	for k := range builtinToolMap {
		used[k] = true
	}

	n1 := makeMCPToolLLMName("my-server", "fetch.url", used)
	if n1 != "mcp__my-server__fetch_url" {
		t.Fatalf("unexpected name: %s", n1)
	}
	// Collision with identical sanitized name must produce a distinct <=64 char name.
	n2 := makeMCPToolLLMName("my-server", "fetch/url", used)
	if n2 == n1 || len(n2) > 64 {
		t.Fatalf("expected distinct <=64 name on collision, got %q (len=%d)", n2, len(n2))
	}
	// Very long names must be capped at 64 chars.
	longSrv := "very-long-server-name-that-exceeds-normal-limits-1234567890"
	longTool := "extremely-long-tool-name-exceeding-sixty-four-characters-abcdef"
	n3 := makeMCPToolLLMName(longSrv, longTool, used)
	if len(n3) > 64 {
		t.Fatalf("expected length <= 64, got %d (%s)", len(n3), n3)
	}
}
