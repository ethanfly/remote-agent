package executor

import (
	"strings"
	"unicode/utf8"

	"github.com/ethanfly/remote-agent/proto"
)

func (e *Executor) inputControl(a proto.InputControlArgs) (*proto.InputControlResult, error) {
	if !e.guard.Policy().AllowRemoteInput {
		return nil, &ToolError{Code: "denied", Message: "remote mouse/keyboard control is disabled by device policy (allow_remote_input)"}
	}
	action := strings.ToLower(strings.TrimSpace(a.Action))
	a.Action = action
	switch action {
	case "move", "click":
		if a.Button == "" {
			a.Button = "left"
		}
		switch a.Button {
		case "left", "right", "middle":
		default:
			return nil, &ToolError{Code: "invalid_args", Message: "unsupported mouse button: " + a.Button}
		}
	case "down", "up":
		if a.Button == "" {
			a.Button = "left"
		}
		switch a.Button {
		case "left", "right", "middle":
		default:
			return nil, &ToolError{Code: "invalid_args", Message: "unsupported mouse button: " + a.Button}
		}
	case "wheel":
		if a.Delta == 0 {
			a.Delta = -3
		}
	case "key":
		if strings.TrimSpace(a.Key) == "" {
			return nil, &ToolError{Code: "invalid_args", Message: "key is required for key action"}
		}
	case "type":
		if a.Text == "" {
			return &proto.InputControlResult{Action: action, OK: true, Detail: "empty text skipped"}, nil
		}
		if utf8.RuneCountInString(a.Text) > 2000 {
			return nil, &ToolError{Code: "invalid_args", Message: "text exceeds 2000 runes limit"}
		}
	case "hotkey":
		if len(a.Keys) == 0 || len(a.Keys) > 8 {
			return nil, &ToolError{Code: "invalid_args", Message: "hotkey requires 1..8 keys"}
		}
	default:
		return nil, &ToolError{Code: "invalid_args", Message: "unsupported input action: " + action}
	}

	detail, err := sendPlatformInput(a)
	if err != nil {
		return nil, err
	}
	return &proto.InputControlResult{Action: action, OK: true, Detail: detail}, nil
}
