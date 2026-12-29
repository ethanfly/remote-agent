package proto

const TerminalCapability = "terminal.v1"
const FrameTerminal = "terminal.control"
const FrameTerminalEvent = "terminal.event"

// Browser messages never supply an owner, device or connection identity.
type TerminalAction struct {
	Op         string
	Session    string
	After      int64
	Cols, Rows int
	Data       string
}

func (a TerminalAction) Valid(first bool) bool {
	if len(a.Session) > 64 || a.After < 0 || a.After > 1<<53-1 {
		return false
	}
	if first {
		if a.Data != "" || a.Cols < 2 || a.Rows < 2 || a.Cols > 500 || a.Rows > 250 {
			return false
		}
		switch a.Op {
		case "open":
			return a.Session == "" && a.After == 0
		case "resume", "takeover":
			return a.Session != ""
		}
		return false
	}
	if a.Session != "" || a.After != 0 {
		return false
	}
	if a.Op == "resize" {
		return a.Data == "" && a.Cols >= 2 && a.Rows >= 2 && a.Cols <= 500 && a.Rows <= 250
	}
	if a.Cols != 0 || a.Rows != 0 {
		return false
	}
	return (a.Op == "input" && len(a.Data) > 0 && len(a.Data) <= 4096) || (a.Op == "revoke" && a.Data == "")
}

type TerminalRequest struct {
	Owner, Device, Session string
	Action                 TerminalAction
}

type TerminalEvent struct {
	State   string
	Reason  string `json:",omitempty"`
	Session string `json:",omitempty"`
	Seq     int64  `json:",omitempty"`
	Data    []byte `json:",omitempty"`
}
