//go:build !windows

package tray

import (
	"log/slog"

	"github.com/ethanfly/remote-agent/proto"
)

type Callbacks struct {
	OnTogglePause func()
	IsPaused      func() bool
	OnDecision    func(approvalID, callID string, approved bool)
	OnQuit        func()
	OnStopInput   func()
}

type Tray struct {
	cb Callbacks
}

func New(cb Callbacks) *Tray { return &Tray{cb: cb} }

func (t *Tray) SetStatus(status string, paused bool) {
	slog.Info("agent status", "status", status, "paused", paused)
}

func (t *Tray) NotifyApproval(a proto.ApprovalNotifyPayload) {
	slog.Warn("approval pending (no tray on this OS)", "approval_id", a.ApprovalID, "tool", a.Tool, "risk", a.RiskLevel)
}

func (t *Tray) ResolveApproval(approvalID string) {}

func (t *Tray) SetInputControlActive(active bool) {}

// Notify is a no-op without a tray; it logs so headless deployments keep an audit trail.
func (t *Tray) Notify(title, body string, warning bool) {
	slog.Info("tray notice", "title", title, "body", body, "warning", warning)
}

func (t *Tray) PromptSync(title, body string) bool {
	return false
}

func (t *Tray) Stop() {}

func (t *Tray) Run() error { return nil }
