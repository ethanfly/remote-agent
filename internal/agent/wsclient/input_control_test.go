package wsclient

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	agentcfg "github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/internal/agent/executor"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

func TestLocalInputControlGrantEnforcement(t *testing.T) {
	pol := proto.DefaultDevicePolicy()
	pol.FullControl = true       // FullControl must NOT bypass local input grant requirement
	pol.AllowRemoteInput = false // Policy switch initially off

	g := guard.New([]string{"*"}, pol)
	ex := executor.New(g)

	confirmAllow := true
	c := New(&agentcfg.Config{
		ServerURL: "ws://127.0.0.1:1", DeviceID: "dev_test_ic", DeviceName: "IC-Test",
	}, "tok", "1.4.0", g, ex, Hooks{
		ConfirmLocal: func(call proto.ToolCallPayload, risk proto.RiskLevel, reason string) bool {
			return confirmAllow
		},
	}, nil)

	// 1. Policy disabled: grant frame from server must be rejected locally.
	c.grantInputControl(proto.InputControlPayload{
		State: proto.InputControlGranted, UserID: "u1", By: "op",
		ExpiresAt: time.Now().Add(5 * time.Minute).UnixMilli(),
	})
	if c.HasActiveInputGrant() {
		t.Fatal("grant must be refused when allow_remote_input policy is false")
	}

	// 2. Enable policy + local ConfirmLocal denies -> grant refused.
	pol.AllowRemoteInput = true
	pol.RequireLocalHighRisk = true
	g.SetPolicy(pol)
	confirmAllow = false
	c.grantInputControl(proto.InputControlPayload{
		State: proto.InputControlGranted, UserID: "u1", By: "op",
		ExpiresAt: time.Now().Add(5 * time.Minute).UnixMilli(),
	})
	if c.HasActiveInputGrant() {
		t.Fatal("grant must be refused when local user declines ConfirmLocal")
	}
	// Unattended mode affects only the actual owner, even with local high-risk
	// confirmation enabled and no one available to acknowledge a prompt.
	pol.UnattendedInputOwner = "u1"
	g.SetPolicy(pol)
	c.hooks.ConfirmLocal = nil
	request := proto.InputControlPayload{State: proto.InputControlGranted, UserID: "u2", ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	c.grantInputControl(request)
	if c.HasActiveInputGrant() {
		t.Fatal("shared operator acquired unattended control")
	}
	request.UserID = "u1"
	c.grantInputControl(request)
	if !c.HasActiveInputGrant() || !c.guard.Policy().RequireLocalHighRisk {
		t.Fatal("expected owner control without changing high-risk confirmation")
	}
	pol.UnattendedInputOwner = ""
	c.applyDevicePolicy(pol)
	if c.HasActiveInputGrant() {
		t.Fatal("removing unattended exception must invalidate the existing grant")
	}

	// 3. Enable policy + local ConfirmLocal allows -> local grant active.
	pol.RequireLocalHighRisk = false
	g.SetPolicy(pol)
	c.grantInputControl(proto.InputControlPayload{
		State: proto.InputControlGranted, UserID: "u1", By: "op",
		ExpiresAt: time.Now().Add(5 * time.Minute).UnixMilli(),
	})
	if !c.HasActiveInputGrant() {
		t.Fatal("expected active local input grant after policy + local approval")
	}
	if !c.matchesInputGrant("u1", c.inputExpiresAt) || c.matchesInputGrant("u2", c.inputExpiresAt) || c.matchesInputGrant("u1", c.inputExpiresAt-1) {
		t.Fatal("remote input must match the local operator and grant window")
	}

	// 4. Local revoke clears grant immediately.
	c.RevokeInputGrant("test revoke")
	if c.HasActiveInputGrant() {
		t.Fatal("grant must be inactive after RevokeInputGrant")
	}

	// 5. input.control with ApprovalToken but NO local grant must be denied locally.
	rawArgs, _ := json.Marshal(proto.InputControlArgs{Action: "move", X: 5, Y: 5})
	argsHash, _ := proto.ComputeArgsHash("call_ic_denied", c.cfg.DeviceID, proto.ToolInputControl, rawArgs)
	c.executeToolCall(context.Background(), proto.ToolCallPayload{
		CallID: "call_ic_denied", Tool: proto.ToolInputControl, Args: rawArgs, ArgsHash: argsHash,
		ApprovalToken: "forged-server-token-should-not-matter",
	})
	f, ok := c.pendingResults["call_ic_denied"]
	if !ok || f.Type != proto.FrameToolError {
		t.Fatalf("expected FrameToolError in pendingResults, got %+v", f)
	}
	var ep proto.ToolErrorPayload
	_ = json.Unmarshal(f.Payload, &ep)
	if ep.Code != "denied" || !strings.Contains(ep.Message, "no active local control grant") {
		t.Fatalf("expected local grant denial, got %+v", ep)
	}

	// 6. Paused emergency stop also denies input.control.
	c.paused.Store(true)
	argsHash2, _ := proto.ComputeArgsHash("call_ic_paused", c.cfg.DeviceID, proto.ToolInputControl, rawArgs)
	c.executeToolCall(context.Background(), proto.ToolCallPayload{
		CallID: "call_ic_paused", Tool: proto.ToolInputControl, Args: rawArgs, ArgsHash: argsHash2,
	})
	if f2, ok := c.pendingResults["call_ic_paused"]; !ok {
		t.Fatal("paused input.control must emit error frame")
	} else {
		_ = json.Unmarshal(f2.Payload, &ep)
		if ep.Code != "paused" {
			t.Fatalf("expected paused code when emergency stop active, got %+v", ep)
		}
	}
}

func TestLocalScreenVideoGrantPolicy(t *testing.T) {
	p := proto.DefaultDevicePolicy()
	p.AllowRemoteInput = true
	g := guard.New(nil, p)
	c := New(&agentcfg.Config{DeviceID: "d"}, "token", "test", g, executor.New(g), Hooks{}, nil)
	r := proto.VideoRequest{DeviceID: "d", UserID: "owner", ExpiresAt: time.Now().Add(time.Minute).UnixMilli(), MaxWidth: 1920, Monitor: 1}
	if c.videoAllowed(r) {
		t.Fatal("no local grant")
	}
	c.grantInputControl(proto.InputControlPayload{UserID: r.UserID, ExpiresAt: r.ExpiresAt})
	defer c.RevokeInputGrant("cleanup")
	if !c.videoAllowed(r) {
		t.Fatal("valid grant rejected")
	}
	for _, change := range []func(*proto.VideoRequest){
		func(q *proto.VideoRequest) { q.DeviceID = "other" },
		func(q *proto.VideoRequest) { q.UserID = "other" },
		func(q *proto.VideoRequest) { q.ExpiresAt-- },
		func(q *proto.VideoRequest) { q.MaxWidth = 3840 },
		func(q *proto.VideoRequest) { q.Monitor = 0 },
	} {
		q := r
		change(&q)
		if c.videoAllowed(q) {
			t.Fatalf("accepted wrong request %+v", q)
		}
	}
	for _, policy := range []proto.DevicePolicy{
		{AllowRemoteInput: true, FullControl: true, ScreenCaptureApproval: true},
		{AllowRemoteInput: true, FullControl: true, BlockScreenCapture: true},
		{AllowRemoteInput: true, AutoApproveRead: false},
		{AllowRemoteInput: false, FullControl: true},
	} {
		g.SetPolicy(policy)
		if c.videoAllowed(r) {
			t.Fatalf("screen policy bypassed: %+v", policy)
		}
	}
	g.SetPolicy(p)
	c.SetPaused(true)
	if c.videoAllowed(r) {
		t.Fatal("pause did not stop video")
	}
	c.SetPaused(false)
	if c.videoAllowed(r) {
		t.Fatal("resume silently reactivated video")
	}
}
