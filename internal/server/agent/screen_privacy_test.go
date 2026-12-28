package agent

import (
	"github.com/ethanfly/remote-agent/proto"
	"strings"
	"testing"
)

func TestScreenAuditPrivacy(t *testing.T) {
	for tool, raw := range map[string]string{proto.ToolInputControl: `{"action":"type","text":"private"}`, proto.ToolFSWriteBase64: `{"path":"example","content_base64":"private"}`} {
		out := string(compactAuditArgs(tool, []byte(raw)))
		if strings.Contains(out, "private") || (!strings.Contains(out, "type") && !strings.Contains(out, "example")) {
			t.Fatal(out)
		}
	}
}
