package wsclient

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/ethanfly/remote-agent/proto"
)

// handleInputControlFrame handles FrameInputControl from the server.
func (c *Client) handleInputControlFrame(raw json.RawMessage) {
	var p proto.InputControlPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	switch p.State {
	case proto.InputControlGranted:
		c.grantInputControl(p)
	case proto.InputControlRevoked:
		c.RevokeInputGrant(p.Message)
	}
}

func (c *Client) grantInputControl(p proto.InputControlPayload) {
	now := time.Now().UnixMilli()
	by := p.By
	if by == "" {
		by = "remote operator"
	}
	if p.ExpiresAt <= now+time.Second.Milliseconds() {
		c.sendInputState(proto.InputControlRevoked, by, p.UserID, 0, "authorization already expired")
		return
	}
	if c.paused.Load() {
		c.sendInputState(proto.InputControlRevoked, by, p.UserID, 0, "device is paused (emergency stop)")
		return
	}
	if !c.guard.Policy().AllowRemoteInput {
		c.sendInputState(proto.InputControlRevoked, by, p.UserID, 0, "remote input disabled by device policy (allow_remote_input)")
		return
	}
	// If local high-risk confirmation is required by policy, ask the on-device user
	// once per grant window before any remote mouse/keyboard event is accepted.
	if c.guard.Policy().RequireLocalHighRisk {
		args, _ := json.Marshal(map[string]string{"action": "grant_remote_control", "by": by, "expires_in": fmt.Sprint((p.ExpiresAt-now)/1000) + "s"})
		call := proto.ToolCallPayload{
			CallID: "input-grant-" + fmt.Sprint(now),
			Tool:   proto.ToolInputControl,
			Args:   args,
		}
		if c.hooks.ConfirmLocal == nil || !c.hooks.ConfirmLocal(call, proto.RiskHigh, "远程鼠标键盘控制授权请求（来自 "+by+"），是否允许本次限时控制？") {
			c.logger.Warn("local user declined remote input grant", "by", by)
			c.RevokeInputGrant("declined by local user")
			return
		}
	}

	c.inputMu.Lock()
	c.inputBy = by
	c.inputUserID = p.UserID
	c.inputExpiresAt = p.ExpiresAt
	if c.inputTimer != nil {
		c.inputTimer.Stop()
	}
	ttl := time.Until(time.UnixMilli(p.ExpiresAt))
	c.inputTimer = time.AfterFunc(ttl, func() {
		c.RevokeInputGrant("remote control authorization expired")
	})
	c.inputMu.Unlock()

	c.logger.Info("remote input control granted", "by", by, "expires_at", p.ExpiresAt)
	if c.hooks.OnInputControlState != nil {
		c.hooks.OnInputControlState(true, by, p.ExpiresAt, "granted")
	}
	c.sendInputState(proto.InputControlActive, by, p.UserID, p.ExpiresAt, "")
}

// RevokeInputGrant clears any active remote input authorization on this daemon.
func (c *Client) RevokeInputGrant(reason string) {
	c.inputMu.Lock()
	had := c.inputExpiresAt > 0
	by := c.inputBy
	c.inputBy = ""
	c.inputUserID = ""
	c.inputExpiresAt = 0
	if c.inputTimer != nil {
		c.inputTimer.Stop()
		c.inputTimer = nil
	}
	c.inputMu.Unlock()

	if had {
		c.logger.Info("remote input control revoked", "by", by, "reason", reason)
		if c.hooks.OnInputControlState != nil {
			c.hooks.OnInputControlState(false, by, 0, reason)
		}
	}
	c.sendInputState(proto.InputControlRevoked, by, "", 0, reason)
}

// HasActiveInputGrant reports whether a live, non-expired local grant exists.
func (c *Client) HasActiveInputGrant() bool {
	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	return c.inputExpiresAt > time.Now().UnixMilli() && !c.paused.Load() && c.guard.Policy().AllowRemoteInput
}

// SyncInputStateAfterConnect reports local grant state to the server right after
// registration so UI state matches the daemon (or clears stale grants).
func (c *Client) SyncInputStateAfterConnect() {
	c.inputMu.Lock()
	by, uid, exp := c.inputBy, c.inputUserID, c.inputExpiresAt
	c.inputMu.Unlock()
	if exp > time.Now().UnixMilli() && !c.paused.Load() {
		c.sendInputState(proto.InputControlActive, by, uid, exp, "")
	} else {
		c.RevokeInputGrant("synced on connect (no active local grant)")
	}
}

func (c *Client) sendInputState(state, by, userID string, expiresAt int64, msg string) {
	f, err := proto.NewFrame(proto.FrameInputControl, "", "", 0, proto.InputControlPayload{
		State:     state,
		By:        by,
		UserID:    userID,
		ExpiresAt: expiresAt,
		Message:   msg,
	})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.writeFrame(ctx, f); err != nil {
		// Server will reconcile on next successful connection's SyncInputStateAfterConnect.
		c.logger.Debug("could not send input control state", "err", err)
	}
}
