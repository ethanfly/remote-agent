package proto

import (
	"encoding/json"
	"testing"
)

func TestComputeArgsHashCanonical(t *testing.T) {
	h1, err := ComputeArgsHash("c1", "d1", ToolShellExec, json.RawMessage(`{"b":2, "a": 1}`))
	if err != nil {
		t.Fatalf("h1 err: %v", err)
	}
	h2, err := ComputeArgsHash("c1", "d1", ToolShellExec, json.RawMessage(`{"a":1,"b":2}`))
	if err != nil {
		t.Fatalf("h2 err: %v", err)
	}
	if h1 != h2 {
		t.Fatalf("expected canonical hashes equal, got %s vs %s", h1, h2)
	}
	h3, err := ComputeArgsHash("c1", "d1", ToolShellExec, json.RawMessage(`{"a":1,"b":3}`))
	if err != nil {
		t.Fatalf("h3 err: %v", err)
	}
	if h1 == h3 {
		t.Fatalf("expected different args to produce different hash")
	}
	h4, err := ComputeArgsHash("c2", "d1", ToolShellExec, json.RawMessage(`{"a":1,"b":2}`))
	if err != nil {
		t.Fatalf("h4 err: %v", err)
	}
	if h1 == h4 {
		t.Fatalf("expected different callID to produce different hash")
	}
}

func TestDeviceRolePermissions(t *testing.T) {
	if !RoleViewer.CanRead() || RoleViewer.CanOperate() || RoleViewer.CanManage() {
		t.Fatalf("viewer permissions mismatch")
	}
	if !RoleOperator.CanRead() || !RoleOperator.CanOperate() || RoleOperator.CanManage() {
		t.Fatalf("operator permissions mismatch")
	}
	if !RoleOwner.CanRead() || !RoleOwner.CanOperate() || !RoleOwner.CanManage() {
		t.Fatalf("owner permissions mismatch")
	}
}

func TestNewFrame(t *testing.T) {
	f, err := NewFrame(FrameHeartbeat, "id1", "", 0, HeartbeatPayload{Paused: true, UptimeSec: 42})
	if err != nil {
		t.Fatalf("NewFrame err: %v", err)
	}
	if f.Type != FrameHeartbeat || f.ID != "id1" || f.TS <= 0 {
		t.Fatalf("unexpected frame: %+v", f)
	}
}
