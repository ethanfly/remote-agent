package agent

import (
	"testing"

	"github.com/ethanfly/remote-agent/proto"
)

func TestInputControlNeverExposedToLLM(t *testing.T) {
	for _, tool := range openAIToolsSchema() {
		fn, _ := tool["function"].(map[string]any)
		if fn != nil && fn["name"] == proto.ToolInputControl {
			t.Fatalf("input.control must NEVER be exposed in LLM tool schema: %v", tool)
		}
		if tool["name"] == proto.ToolInputControl {
			t.Fatalf("input.control must NEVER be exposed in LLM tool schema: %v", tool)
		}
	}
	for k, v := range builtinToolMap {
		if k == proto.ToolInputControl || v == proto.ToolInputControl {
			t.Fatalf("input.control must NEVER be mapped in builtinToolMap (%s -> %s)", k, v)
		}
	}
	// Screen capture policy arguments are also excluded from direct LLM tool whitelist
	// (LLM uses screen capture via explicit tool if offered, never input.control).
}
