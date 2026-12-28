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
	storedRoots  string
	storedPolicy string             // Original JSON for conditional policy updates, including legacy rows.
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
	// Capabilities is transient: tools advertised by the currently connected
	// daemon (not persisted). Empty when the device is offline.
	Capabilities []string `json:"capabilities,omitempty"`

	GroupName            string                       `json:"group_name"`
	Tags                 []string                     `json:"tags"`
	PendingUpdateVersion string                       `json:"pending_update_version,omitempty"`
	UpdateState          *proto.UpdateProgressPayload `json:"update_state,omitempty"`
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
	Project     *Project `json:"project,omitempty"`
	ID          string   `json:"id"`
	UserID      string   `json:"user_id"`
	DeviceID    string   `json:"device_id"`
	Title       string   `json:"title"`
	AgentEngine string   `json:"agent_engine,omitempty"` // "" | "freehand" (default) | "classic"
	BashTarget  string   `json:"bash_target,omitempty"`  // "" | "device" (default) | "sandbox"
	CreatedAt   int64    `json:"created_at"`
	UpdatedAt   int64    `json:"updated_at"`
}

type Message struct {
	Trace       json.RawMessage `json:"trace,omitempty"`
	ID          string          `json:"id"`
	SessionID   string          `json:"session_id"`
	Role        string          `json:"role"` // "user" | "assistant" | "tool" | "system"
	Content     string          `json:"content"`
	ToolCalls   json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID  string          `json:"tool_call_id,omitempty"`
	Attachments []Attachment    `json:"attachments,omitempty"`
	CreatedAt   int64           `json:"created_at"`
}

// Attachment is an uploaded image or file referenced by chat messages.
type Attachment struct {
	ID          string `json:"id"`
	UserID      string `json:"-"`
	SessionID   string `json:"-"`
	Kind        string `json:"kind"` // "image" | "file"
	Name        string `json:"name"`
	MIME        string `json:"mime"`
	Size        int64  `json:"size"`
	SHA256      string `json:"-"`
	StoragePath string `json:"-"`
	ThumbPath   string `json:"-"`
	TextPreview string `json:"text_preview,omitempty"`
	Width       int    `json:"width,omitempty"`
	Height      int    `json:"height,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	URL         string `json:"url"`
	ThumbURL    string `json:"thumb_url,omitempty"`
}

type ToolCallRecord struct {
	ID            string          `json:"id"`
	SessionID     string          `json:"session_id"`
	DeviceID      string          `json:"device_id"`
	DeviceName    string          `json:"device_name,omitempty"`
	UserID        string          `json:"user_id"`
	Username      string          `json:"username,omitempty"`
	Tool          string          `json:"tool"`
	Args          json.RawMessage `json:"args"`
	ArgsHash      string          `json:"args_hash"`
	RiskLevel     proto.RiskLevel `json:"risk_level"`
	Status        string          `json:"status"`
	ApprovalID    string          `json:"approval_id,omitempty"`
	OutputPending bool            `json:"output_pending,omitempty"`
	OutputText    string          `json:"output_text"`
	// RawOutput is transient (never persisted to DB): full tool output before
	// OutputSink compaction, returned to synchronous/polling tool-run callers.
	RawOutput  json.RawMessage `json:"-"`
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
	EndpointID      string  `json:"endpoint_id,omitempty"`
	EndpointName    string  `json:"endpoint_name,omitempty"`
	ReasoningEffort string  `json:"reasoning_effort"`
	ReasoningHint   string  `json:"reasoning_hint,omitempty"`
	AutoEffort      string  `json:"auto_effort,omitempty"`
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Provider        string  `json:"provider"` // "vllm" | "openai" | "deepseek" | "ollama" | "custom"
	BaseURL         string  `json:"base_url"`
	APIKeyEnc       string  `json:"-"`
	APIKeyMasked    string  `json:"api_key_masked,omitempty"`
	HasAPIKey       bool    `json:"has_api_key"`
	Model           string  `json:"model"`
	Temperature     float64 `json:"temperature"`
	MaxTokens       int     `json:"max_tokens"`
	SystemPrompt    string  `json:"system_prompt,omitempty"`
	IsDefault       bool    `json:"is_default"`
	CreatedBy       string  `json:"created_by,omitempty"`
	CreatedAt       int64   `json:"created_at"`
	UpdatedAt       int64   `json:"updated_at"`
}

type AgentSkill struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Content     string `json:"content"`
	Source      string `json:"source"` // "manual" | "openviking"
	SourceURI   string `json:"source_uri,omitempty"`
	Enabled     bool   `json:"enabled"`
	CreatedBy   string `json:"created_by,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

type MCPServer struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Transport  string   `json:"transport"` // "http" | "sse" | "stdio"
	URL        string   `json:"url"`
	HeadersEnc string   `json:"-"`
	HasHeaders bool     `json:"has_headers"`
	HeaderKeys []string `json:"header_keys,omitempty"`
	Command    string   `json:"command"`
	Args       []string `json:"args"`
	EnvEnc     string   `json:"-"`
	HasEnv     bool     `json:"has_env"`
	EnvKeys    []string `json:"env_keys,omitempty"`
	Enabled    bool     `json:"enabled"`
	ToolCount  int      `json:"tool_count"`
	LastStatus string   `json:"last_status"`
	LastError  string   `json:"last_error,omitempty"`
	LastSyncAt int64    `json:"last_sync_at"`
	CreatedBy  string   `json:"created_by,omitempty"`
	CreatedAt  int64    `json:"created_at"`
	UpdatedAt  int64    `json:"updated_at"`
}

type MemoryConfig struct {
	ID              string `json:"id"`
	Provider        string `json:"provider"` // "openviking"
	Enabled         bool   `json:"enabled"`
	BaseURL         string `json:"base_url"`
	Account         string `json:"account"`
	APIKeyEnc       string `json:"-"`
	APIKeyMasked    string `json:"api_key_masked,omitempty"`
	HasAPIKey       bool   `json:"has_api_key"`
	AutoRecall      bool   `json:"auto_recall"`
	AutoSave        bool   `json:"auto_save"`
	RecallLimit     int    `json:"recall_limit"`
	RecallMaxTokens int    `json:"recall_max_tokens"`
	SyncSkills      bool   `json:"sync_skills"`
	UpdatedBy       string `json:"updated_by,omitempty"`
	UpdatedAt       int64  `json:"updated_at"`
}
