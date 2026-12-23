package guard

import (
	"encoding/json"
	"testing"

	"github.com/ethanfly/remote-agent/proto"
)

func TestV14ScreenAndInputPolicies(t *testing.T) {
	p := proto.DefaultDevicePolicy()
	p.FullControl = true

	// Default: full control bypasses screen capture approval.
	need, _ := NeedsApproval(proto.ToolScreenCapture, proto.RiskMedium, p)
	if need {
		t.Fatal("full_control should allow screen.capture without approval by default")
	}

	// screen_capture_approval overrides full_control.
	p.ScreenCaptureApproval = true
	need, _ = NeedsApproval(proto.ToolScreenCapture, proto.RiskMedium, p)
	if !need {
		t.Fatal("screen_capture_approval must override full_control")
	}
	p.ScreenCaptureApproval = false

	// block_screen_capture hard-disables via CanScreenCapture.
	p.BlockScreenCapture = true
	if CanScreenCapture(p) {
		t.Fatal("block_screen_capture must return false from CanScreenCapture")
	}
	p.BlockScreenCapture = false
	if !CanScreenCapture(p) {
		t.Fatal("expected CanScreenCapture true when not blocked")
	}

	// fs.remove risk levels.
	r1, _ := ClassifyRisk(proto.ToolFSRemove, json.RawMessage(`{"path":"a.txt","recursive":false}`))
	if r1 != proto.RiskHigh {
		t.Fatalf("non-recursive fs.remove should be high, got %s", r1)
	}
	r2, _ := ClassifyRisk(proto.ToolFSRemove, json.RawMessage(`{"path":"dir","recursive":true}`))
	if r2 != proto.RiskCritical {
		t.Fatalf("recursive fs.remove should be critical, got %s", r2)
	}

	// input.control risk high and requires approval unless full_control (server also checks grant).
	r3, _ := ClassifyRisk(proto.ToolInputControl, json.RawMessage(`{"action":"click","x":10,"y":20}`))
	if r3 != proto.RiskHigh {
		t.Fatalf("input.control must be high risk, got %s", r3)
	}
	// Sensitive file read escalates to high.
	r4, _ := ClassifyRisk(proto.ToolFSReadBase64, json.RawMessage(`{"path":".env"}`))
	if r4 != proto.RiskHigh {
		t.Fatalf("reading .env via fs.read_base64 should be high risk, got %s", r4)
	}
}
