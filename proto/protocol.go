// Package proto defines the shared wire protocol between the Go control-plane
// server and Windows/Linux execution daemons (agentd).
package proto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

const ProtocolVersion = "1.0"

// Frame types sent over the /ws/agent WebSocket connection.
const (
	// Agent -> Server
	FrameRegister         = "register"
	FrameHeartbeat        = "heartbeat"
	FrameToolChunk        = "tool_chunk"
	FrameToolResult       = "tool_result"
	FrameToolError        = "tool_error"
	FrameApprovalDecision = "approval_decision"
	FramePolicyAck        = "policy_ack"

	// Server -> Agent
	FrameRegistered       = "registered"
	FrameToolCall         = "tool_call"
	FrameToolCancel       = "tool_cancel"
	FrameApprovalNotify   = "approval_notify"
	FrameApprovalResolved = "approval_resolved"
	FramePolicyUpdate     = "policy_update"
	FrameUpdateNotify     = "update_notify"
	FrameUpdateProgress   = "update_progress"
	FrameInputControl     = "input_control"
	FrameRevoke           = "revoke"
	FrameReplayReq        = "replay_req"
	FrameError            = "error"
)

// Risk levels assigned independently by both server policy and local daemon guard.
type RiskLevel string

const (
	RiskLow      RiskLevel = "low"
	RiskMedium   RiskLevel = "medium"
	RiskHigh     RiskLevel = "high"
	RiskCritical RiskLevel = "critical"
)

func (r RiskLevel) Rank() int {
	switch r {
	case RiskLow:
		return 1
	case RiskMedium:
		return 2
	case RiskHigh:
		return 3
	case RiskCritical:
		return 4
	default:
		return 4
	}
}

// Approval states for high-risk or policy-gated tool calls.
type ApprovalState string

const (
	ApprovalPending  ApprovalState = "pending"
	ApprovalApproved ApprovalState = "approved"
	ApprovalDenied   ApprovalState = "denied"
	ApprovalExpired  ApprovalState = "expired"
)

// Device RBAC roles.
type DeviceRole string

const (
	RoleViewer   DeviceRole = "viewer"
	RoleOperator DeviceRole = "operator"
	RoleOwner    DeviceRole = "owner"
)

func (r DeviceRole) CanRead() bool {
	return r == RoleViewer || r == RoleOperator || r == RoleOwner
}

func (r DeviceRole) CanOperate() bool {
	return r == RoleOperator || r == RoleOwner
}

func (r DeviceRole) CanManage() bool {
	return r == RoleOwner
}

func ParseDeviceRole(s string) (DeviceRole, bool) {
	switch DeviceRole(s) {
	case RoleViewer, RoleOperator, RoleOwner:
		return DeviceRole(s), true
	default:
		return "", false
	}
}

// Tool call lifecycle states.
const (
	CallStatusPendingApproval = "pending_approval"
	CallStatusQueued          = "queued"
	CallStatusRunning         = "running"
	CallStatusSucceeded       = "succeeded"
	CallStatusFailed          = "failed"
	CallStatusCancelled       = "cancelled"
	CallStatusDenied          = "denied"
	CallStatusTimeout         = "timeout"
)

// Frame is the JSON envelope exchanged over WSS between server and daemon.
type Frame struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	CallID  string          `json:"call_id,omitempty"`
	Seq     int64           `json:"seq,omitempty"`
	TS      int64           `json:"ts"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

func NewFrame(frameType, id, callID string, seq int64, payload any) (Frame, error) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return Frame{}, err
		}
		raw = b
	}
	return Frame{
		Type:    frameType,
		ID:      id,
		CallID:  callID,
		Seq:     seq,
		TS:      time.Now().UnixMilli(),
		Payload: raw,
	}, nil
}

// DevicePolicy governs automatic approval and local confirmation rules.
type DevicePolicy struct {
	FullControl          bool `json:"full_control"`
	AutoApproveRead      bool `json:"auto_approve_read"`
	AutoApproveWrite     bool `json:"auto_approve_write"`
	AutoApproveShell     bool `json:"auto_approve_shell"`
	RequireLocalHighRisk bool `json:"require_local_high_risk"`
	ApprovalTTLSec       int  `json:"approval_ttl_sec"`
	MaxCommandTimeoutSec int  `json:"max_command_timeout_sec"`
	// BlockScreenCapture hard-disables screen.capture on this device, even under
	// full_control or with a server approval token. Enforced on the daemon itself.
	BlockScreenCapture bool `json:"block_screen_capture"`
	// ScreenCaptureApproval forces per-call approval for screen.capture,
	// bypassing auto_approve_read (privacy override).
	ScreenCaptureApproval bool `json:"screen_capture_approval"`
	// ScreenCaptureOwnerOnly restricts screen.capture to the device owner (server-side).
	ScreenCaptureOwnerOnly bool `json:"screen_capture_owner_only"`
	// AgentCenterOwner binds opt-in to the current device owner. Empty disables probing.
	AgentCenterOwner string `json:"agent_center_owner,omitempty"`
	// TerminalOwner binds interactive terminal access to this device owner.
	// Whether opening a session also needs an on-screen local confirmation
	// follows RequireLocalHighRisk (consistent with high-risk shell commands).
	TerminalOwner string `json:"terminal_owner,omitempty"`

	// AllowRemoteInput allows time-boxed remote mouse/keyboard sessions on this
	// device. Even when true, every input.control call requires an active local
	// input-control grant on the daemon (revoked by emergency stop or TTL expiry).
	AllowRemoteInput bool `json:"allow_remote_input"`
	// UnattendedInputOwner exempts just the device owner's time-boxed desktop
	// grant from RequireLocalHighRisk. Other tools keep their confirmation rules.
	UnattendedInputOwner string `json:"unattended_input_owner,omitempty"`
}

const UnattendedInputCapability = "input.unattended"

func (p DevicePolicy) InputNeedsLocalConfirmation(userID string) bool {
	return p.RequireLocalHighRisk && (userID == "" || p.UnattendedInputOwner != userID)
}

// TerminalNeedsLocalConfirmation reports whether opening an interactive
// terminal session also requires clicking confirm on the client machine.
// TerminalOwner already restricts terminals to the device owner, so when
// RequireLocalHighRisk is off ("危险操作免授权") no local popup is needed.
func (p DevicePolicy) TerminalNeedsLocalConfirmation() bool {
	return p.RequireLocalHighRisk
}

// AgentChatNeedsLocalConfirmation reports whether starting a native agent chat
// turn requires an on-device confirmation dialog. AgentCenterOwner already
// restricts agents.chat to the device owner and allowed_roots, so this follows
// RequireLocalHighRisk consistently with interactive terminals and shell calls.
func (p DevicePolicy) AgentChatNeedsLocalConfirmation() bool {
	return p.RequireLocalHighRisk
}

func DefaultDevicePolicy() DevicePolicy {
	return DevicePolicy{
		FullControl:          false,
		AutoApproveRead:      true,
		AutoApproveWrite:     false,
		AutoApproveShell:     false,
		RequireLocalHighRisk: false,
		ApprovalTTLSec:       300,
		MaxCommandTimeoutSec: 300,
	}
}

func (p DevicePolicy) Normalize() DevicePolicy {
	if p.ApprovalTTLSec <= 0 {
		p.ApprovalTTLSec = 300
	}
	if p.ApprovalTTLSec > 3600 {
		p.ApprovalTTLSec = 3600
	}
	if p.MaxCommandTimeoutSec <= 0 {
		p.MaxCommandTimeoutSec = 300
	}
	if p.MaxCommandTimeoutSec > 3600 {
		p.MaxCommandTimeoutSec = 3600
	}
	return p
}

// RegisterPayload is sent by agentd immediately after WSS handshake.
type RegisterPayload struct {
	ProtocolVersion string   `json:"protocol_version"`
	AgentVersion    string   `json:"agent_version"`
	Hostname        string   `json:"hostname"`
	OS              string   `json:"os"`
	Arch            string   `json:"arch"`
	Shell           string   `json:"shell"`
	AllowedRoots    []string `json:"allowed_roots"`
	Capabilities    []string `json:"capabilities"`
	Paused          bool     `json:"paused"`
}

// RegisteredPayload is sent back by the server after verifying device token.
type RegisteredPayload struct {
	DeviceID        string       `json:"device_id"`
	DeviceName      string       `json:"device_name"`
	ServerVersion   string       `json:"server_version"`
	ProtocolVersion string       `json:"protocol_version"`
	AllowedRoots    []string     `json:"allowed_roots"`
	Policy          DevicePolicy `json:"policy"`
	UpdatePubKey    string       `json:"update_pubkey,omitempty"` // Ed25519 key pinned at pairing time; adopted only when the daemon has none
}

// HeartbeatPayload carries runtime health telemetry from daemon to server.
type HeartbeatPayload struct {
	Paused      bool     `json:"paused"`
	ActiveCalls []string `json:"active_calls,omitempty"`
	UptimeSec   int64    `json:"uptime_sec"`
}

// ToolCallPayload instructs agentd to run one validated tool call.
type ProjectScope struct{ User, Device, Project, Root, Session, Task string }
type ToolCallPayload struct {
	InputGrantExpiresAt int64           `json:"input_grant_expires_at,omitempty"`
	Workspace           *ProjectScope   `json:"workspace,omitempty"`
	RequesterID         string          `json:"requester_id,omitempty"`
	CallID              string          `json:"call_id"`
	Tool                string          `json:"tool"`
	Args                json.RawMessage `json:"args"`
	ArgsHash            string          `json:"args_hash"`
	TimeoutMS           int             `json:"timeout_ms"`
	RiskLevel           RiskLevel       `json:"risk_level"`
	ApprovalID          string          `json:"approval_id,omitempty"`
	ApprovalToken       string          `json:"approval_token,omitempty"`
	RequestedBy         string          `json:"requested_by,omitempty"`
}

// ToolChunkPayload carries streamed stdout/stderr from shell.exec.
type ToolChunkPayload struct {
	CallID string `json:"call_id"`
	Stream string `json:"stream"` // "stdout" | "stderr"
	Data   string `json:"data"`
	Seq    int64  `json:"seq"`
}

// ToolResultPayload reports successful completion of a tool call.
type ToolResultPayload struct {
	CallID     string          `json:"call_id"`
	Output     json.RawMessage `json:"output"`
	ExitCode   *int            `json:"exit_code,omitempty"`
	DurationMS int64           `json:"duration_ms"`
	Truncated  bool            `json:"truncated,omitempty"`
}

// ToolErrorPayload reports failure, cancellation, denial, or timeout.
type ToolErrorPayload struct {
	CallID     string `json:"call_id"`
	Code       string `json:"code"` // "denied" | "cancelled" | "timeout" | "invalid_args" | "path_denied" | "exec_error" | "paused"
	Message    string `json:"message"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// ToolCancelPayload requests immediate termination of an in-flight tool call.
type ToolCancelPayload struct {
	CallID string `json:"call_id"`
	Reason string `json:"reason,omitempty"`
}

// ReplayReqPayload asks agentd to resend buffered chunks after seq > LastSeq.
type ReplayReqPayload struct {
	CallID  string `json:"call_id"`
	LastSeq int64  `json:"last_seq"`
}

// ApprovalNotifyPayload pushes a pending approval to the Windows tray UI.
type ApprovalNotifyPayload struct {
	ApprovalID   string          `json:"approval_id"`
	CallID       string          `json:"call_id"`
	DeviceID     string          `json:"device_id"`
	DeviceName   string          `json:"device_name"`
	RequestedBy  string          `json:"requested_by"`
	Tool         string          `json:"tool"`
	Args         json.RawMessage `json:"args"`
	ArgsHash     string          `json:"args_hash"`
	RiskLevel    RiskLevel       `json:"risk_level"`
	Reason       string          `json:"reason"`
	RequireLocal bool            `json:"require_local"`
	ExpiresAt    int64           `json:"expires_at"`
}

// ApprovalDecisionPayload is sent by agentd when the local user decides in the tray.
type ApprovalDecisionPayload struct {
	ApprovalID string        `json:"approval_id"`
	CallID     string        `json:"call_id"`
	State      ApprovalState `json:"state"` // "approved" | "denied"
	Note       string        `json:"note,omitempty"`
}

// ApprovalResolvedPayload informs agentd that an approval is closed (mobile or local).
type ApprovalResolvedPayload struct {
	ApprovalID string        `json:"approval_id"`
	CallID     string        `json:"call_id"`
	State      ApprovalState `json:"state"`
	Channel    string        `json:"channel"` // "web" | "local_tray" | "system"
}

// PolicyUpdatePayload updates device policy and/or allowed roots at runtime.
type PolicyUpdatePayload struct {
	AllowedRoots []string     `json:"allowed_roots,omitempty"`
	Policy       DevicePolicy `json:"policy"`
}

// RevokePayload notifies agentd that its token has been revoked permanently.
type RevokePayload struct {
	Reason string `json:"reason"`
}

// UpdateNotifyPayload tells an online daemon that a newer signed release is
// published and it should fetch /api/v1/agent/latest and self-update now.
type UpdateNotifyPayload struct {
	Version string `json:"version"` // target version; when non-empty daemon fetches this release (supports rollback)
	SHA256  string `json:"sha256,omitempty"`
	Notes   string `json:"notes,omitempty"`
	By      string `json:"by,omitempty"` // operator who triggered the push
}

// Update progress phases reported by daemon and/or server.
const (
	UpdatePhaseQueued      = "queued"
	UpdatePhasePushed      = "pushed"
	UpdatePhaseDownloading = "downloading"
	UpdatePhaseVerifying   = "verifying"
	UpdatePhaseApplying    = "applying"
	UpdatePhaseRestarting  = "restarting"
	UpdatePhaseDone        = "done"
	UpdatePhaseFailed      = "failed"
)

// UpdateProgressPayload reports a self-update stage transition (Agent -> Server).
type UpdateProgressPayload struct {
	Phase     string `json:"phase"`
	Version   string `json:"version,omitempty"` // target version
	From      string `json:"from,omitempty"`    // version before update
	Message   string `json:"message,omitempty"`
	Progress  int    `json:"progress,omitempty"` // 0-100
	UpdatedAt int64  `json:"updated_at"`
}

// InputControl states for FrameInputControl.
const (
	InputControlGranted = "granted" // Server -> Agent: activate time-boxed control grant
	InputControlRevoked = "revoked" // Both directions: revoke control immediately
	InputControlActive  = "active"  // Agent -> Server: current effective local grant state (sync after connect/change)
)

// InputControlPayload carries time-boxed remote input authorization state.
type InputControlPayload struct {
	State     string `json:"state"`
	By        string `json:"by,omitempty"`         // operator display/username
	UserID    string `json:"user_id,omitempty"`    // operator user id
	ExpiresAt int64  `json:"expires_at,omitempty"` // unix ms
	Message   string `json:"message,omitempty"`    // reason for revoke or notice
}

// ErrorPayload carries a protocol-level error frame.
type ErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// UpdateManifest describes a signed agentd release artifact for self-update.
type UpdateManifest struct {
	Version          string `json:"version"`
	OS               string `json:"os"`
	Arch             string `json:"arch"`
	Filename         string `json:"filename"`
	SHA256           string `json:"sha256"`
	SignatureEd25519 string `json:"signature_ed25519"` // hex-encoded Ed25519 signature over raw SHA-256 digest bytes
	DownloadURL      string `json:"download_url"`
	Notes            string `json:"notes,omitempty"`
	PublishedAt      string `json:"published_at,omitempty"`
	Size             int64  `json:"size,omitempty"`
	PublishedBy      string `json:"published_by,omitempty"`
}

// AgentBinaryName returns the canonical artifact filename for a platform,
// e.g. agentd-windows-amd64.exe. The one-click installer depends on this name.
func AgentBinaryName(osName, arch string) string {
	name := "agentd-" + osName + "-" + arch
	if osName == "windows" {
		name += ".exe"
	}
	return name
}

// AgentManifestName returns the canonical manifest filename for a platform.
func AgentManifestName(osName, arch string) string {
	return "manifest-" + osName + "-" + arch + ".json"
}

// ComputeArgsHash computes a deterministic SHA-256 hash binding callID, deviceID,
// tool name, and canonicalized JSON arguments so approvals cannot be replayed
// with tampered parameters.
func ComputeArgsHash(callID, deviceID, tool string, args json.RawMessage) (string, error) {
	canonical := "null"
	if len(args) > 0 {
		var v any
		if err := json.Unmarshal(args, &v); err != nil {
			return "", fmt.Errorf("invalid args json: %w", err)
		}
		b, err := json.Marshal(v)
		if err != nil {
			return "", fmt.Errorf("canonicalize args: %w", err)
		}
		canonical = string(b)
	}
	h := sha256.New()
	h.Write([]byte(callID))
	h.Write([]byte{0})
	h.Write([]byte(deviceID))
	h.Write([]byte{0})
	h.Write([]byte(tool))
	h.Write([]byte{0})
	h.Write([]byte(canonical))
	return hex.EncodeToString(h.Sum(nil)), nil
}
