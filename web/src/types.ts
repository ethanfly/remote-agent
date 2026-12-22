export type RiskLevel = 'low' | 'medium' | 'high' | 'critical'
export type ApprovalState = 'pending' | 'approved' | 'denied' | 'expired'
export type DeviceRole = 'viewer' | 'operator' | 'owner'

export interface Meta {
  version: string
  protocol_version: string
  llm_configured: boolean
  llm_model: string
  allow_registration: boolean
  needs_bootstrap: boolean
  db_dialect: string
  installer_available?: boolean
}

export interface User {
  id: string
  username: string
  display_name: string
  role: 'admin' | 'user'
  totp_enabled: boolean
  created_at: number
}

export interface ModelProfile {
  id: string
  name: string
  provider: 'vllm' | 'openai' | 'deepseek' | 'ollama' | 'custom' | string
  base_url: string
  api_key_masked?: string
  has_api_key: boolean
  model: string
  temperature: number
  max_tokens: number
  system_prompt?: string
  is_default: boolean
  created_by?: string
  created_at: number
  updated_at: number
}

export interface DevicePolicy {
  auto_approve_read: boolean
  auto_approve_write: boolean
  auto_approve_shell: boolean
  require_local_high_risk: boolean
  approval_ttl_sec: number
  max_command_timeout_sec: number
}

export interface Device {
  id: string
  owner_id: string
  name: string
  hostname: string
  os: string
  arch: string
  version: string
  shell: string
  allowed_roots: string[]
  policy: DevicePolicy
  status: 'online' | 'offline' | 'revoked'
  paused: boolean
  last_seen_at: number
  created_at: number
  my_role?: DeviceRole
}

export interface DeviceGrant {
  device_id: string
  user_id: string
  username?: string
  display_name?: string
  role: DeviceRole
  granted_by: string
  created_at: number
}

export interface ChatSession {
  id: string
  user_id: string
  device_id: string
  title: string
  created_at: number
  updated_at: number
}

export interface Message {
  id: string
  session_id: string
  role: 'user' | 'assistant' | 'tool' | 'system'
  content: string
  tool_calls?: unknown
  tool_call_id?: string
  created_at: number
}

export interface ToolCallRecord {
  id: string
  session_id: string
  device_id: string
  device_name?: string
  user_id: string
  username?: string
  tool: string
  args: Record<string, unknown>
  args_hash: string
  risk_level: RiskLevel
  status: string
  approval_id?: string
  output_text: string
  exit_code?: number | null
  error_text?: string
  started_at: number
  finished_at: number
  created_at: number
}

export interface Approval {
  id: string
  call_id: string
  session_id: string
  device_id: string
  device_name?: string
  requested_by: string
  requester_name?: string
  tool: string
  args: Record<string, unknown>
  risk_level: RiskLevel
  reason: string
  require_local: boolean
  state: ApprovalState
  decided_by?: string
  decided_channel?: string
  decided_at?: number
  expires_at: number
  created_at: number
}

export interface PairCodeResponse {
  code: string
  expires_at: number
  server_url: string
  pair_command: string
  device_name: string
  allowed_roots: string[]
  download_url: string
  download_ps1_url: string
  installer_available: boolean
}
