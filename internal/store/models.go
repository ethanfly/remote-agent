package store

import (
	"encoding/json"

	"github.com/ethanfly/remote-agent/proto"
)

type User struct {
	ID           string `json:"id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	PasswordHash string `json:"-"`
	Role         string `json:"role"` // "admin" | "user"
	TOTPSecret   string `json:"-"`
	TOTPEnabled  bool   `json:"totp_enabled"`
	CreatedAt    int64  `json:"created_at"`
}

type UserSession struct {
	ID        string `json:"id"`
	UserID    string `json:"user_id"`
	TokenHash string `json:"-"`
	UserAgent string `json:"user_agent"`
	ExpiresAt int64  `json:"expires_at"`
	CreatedAt int64  `json:"created_at"`
}

type Device struct {
	ID           string             `json:"id"`
	OwnerID      string             `json:"owner_id"`
	Name         string             `json:"name"`
	Hostname     string             `json:"hostname"`
	OS           string             `json:"os"`
	Arch         string             `json:"arch"`
	Version      string             `json:"version"`
	Shell        string             `json:"shell"`
	TokenHash    string             `json:"-"`
	AllowedRoots []string           `json:"allowed_roots"`
	Policy       proto.DevicePolicy `json:"policy"`
	Status       string             `json:"status"` // "online" | "offline" | "revoked"
	Paused       bool               `json:"paused"`
	LastSeenAt   int64              `json:"last_seen_at"`
	CreatedAt    int64              `json:"created_at"`
	RevokedAt    int64              `json:"revoked_at"`
	MyRole       proto.DeviceRole   `json:"my_role,omitempty"`
}

type PairingCode struct {
	CodeHash     string   `json:"-"`
	OwnerID      string   `json:"owner_id"`
	DeviceName   string   `json:"device_name"`
	AllowedRoots []string `json:"allowed_roots"`
	ExpiresAt    int64    `json:"expires_at"`
	UsedAt       int64    `json:"used_at"`
	DeviceID     string   `json:"device_id"`
	CreatedAt    int64    `json:"created_at"`
}

type DeviceGrant struct {
	DeviceID    string           `json:"device_id"`
	UserID      string           `json:"user_id"`
	Username    string           `json:"username,omitempty"`
	DisplayName string           `json:"display_name,omitempty"`
	Role        proto.DeviceRole `json:"role"`
	GrantedBy   string           `json:"granted_by"`
	CreatedAt   int64            `json:"created_at"`
}

type ChatSession struct {
	ID        string `json:"id"`
	UserID    string `json:"user_id"`
	DeviceID  string `json:"device_id"`
	Title     string `json:"title"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

type Message struct {
	ID         string          `json:"id"`
	SessionID  string          `json:"session_id"`
	Role       string          `json:"role"` // "user" | "assistant" | "tool" | "system"
	Content    string          `json:"content"`
	ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	CreatedAt  int64           `json:"created_at"`
}

type ToolCallRecord struct {
	ID         string          `json:"id"`
	SessionID  string          `json:"session_id"`
	DeviceID   string          `json:"device_id"`
	DeviceName string          `json:"device_name,omitempty"`
	UserID     string          `json:"user_id"`
	Username   string          `json:"username,omitempty"`
	Tool       string          `json:"tool"`
	Args       json.RawMessage `json:"args"`
	ArgsHash   string          `json:"args_hash"`
	RiskLevel  proto.RiskLevel `json:"risk_level"`
	Status     string          `json:"status"`
	ApprovalID string          `json:"approval_id,omitempty"`
	OutputText string          `json:"output_text"`
	ExitCode   *int            `json:"exit_code,omitempty"`
	ErrorText  string          `json:"error_text,omitempty"`
	StartedAt  int64           `json:"started_at"`
	FinishedAt int64           `json:"finished_at"`
	CreatedAt  int64           `json:"created_at"`
}

type Approval struct {
	ID             string              `json:"id"`
	CallID         string              `json:"call_id"`
	SessionID      string              `json:"session_id"`
	DeviceID       string              `json:"device_id"`
	DeviceName     string              `json:"device_name,omitempty"`
	RequestedBy    string              `json:"requested_by"`
	RequesterName  string              `json:"requester_name,omitempty"`
	Tool           string              `json:"tool"`
	Args           json.RawMessage     `json:"args"`
	ArgsHash       string              `json:"args_hash"`
	RiskLevel      proto.RiskLevel     `json:"risk_level"`
	Reason         string              `json:"reason"`
	RequireLocal   bool                `json:"require_local"`
	State          proto.ApprovalState `json:"state"`
	DecidedBy      string              `json:"decided_by,omitempty"`
	DecidedChannel string              `json:"decided_channel,omitempty"`
	DecidedAt      int64               `json:"decided_at,omitempty"`
	ExpiresAt      int64               `json:"expires_at"`
	CreatedAt      int64               `json:"created_at"`
}

type AuditFilter struct {
	DeviceID string
	Status   string
	Tool     string
	Limit    int
	Offset   int
}

type ModelProfile struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Provider     string  `json:"provider"` // "vllm" | "openai" | "deepseek" | "ollama" | "custom"
	BaseURL      string  `json:"base_url"`
	APIKeyEnc    string  `json:"-"`
	APIKeyMasked string  `json:"api_key_masked,omitempty"`
	HasAPIKey    bool    `json:"has_api_key"`
	Model        string  `json:"model"`
	Temperature  float64 `json:"temperature"`
	MaxTokens    int     `json:"max_tokens"`
	SystemPrompt string  `json:"system_prompt,omitempty"`
	IsDefault    bool    `json:"is_default"`
	CreatedBy    string  `json:"created_by,omitempty"`
	CreatedAt    int64   `json:"created_at"`
	UpdatedAt    int64   `json:"updated_at"`
}
