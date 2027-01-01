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
  skills_count?: number
  mcp_count?: number
  memory_enabled?: boolean
  freehand?: {
    enabled: boolean
    default_engine?: string
    engines?: string[]
    bash_targets?: string[]
    running?: boolean
    available?: boolean
    runtime_mode?: string
    reason?: string
  }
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
  endpoint_id?: string
  endpoint_name?: string
  reasoning_effort?: string
  reasoning_hint?: string
  auto_effort?: string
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
  full_control: boolean
  auto_approve_read: boolean
  auto_approve_write: boolean
  auto_approve_shell: boolean
  require_local_high_risk: boolean
  approval_ttl_sec: number
  max_command_timeout_sec: number
  block_screen_capture?: boolean
  screen_capture_approval?: boolean
  screen_capture_owner_only?: boolean
  agent_center_owner?: string
  terminal_owner?: string
  allow_remote_input?: boolean
  unattended_input_owner?: string
}

export interface DeviceUpdateState {
  phase: 'queued' | 'pushed' | 'downloading' | 'verifying' | 'restarting' | 'done' | 'failed' | string
  version?: string
  from?: string
  message?: string
  progress?: number
  updated_at?: number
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
  /** Tools advertised by the connected daemon (empty while offline). */
  capabilities?: string[]
  group_name?: string
  tags?: string[]
  pending_update_version?: string
  update_state?: DeviceUpdateState | null
}

export interface ScreenPreview {
  frame_id?: string
  device_id: string
  device_name: string
  width: number
  height: number
  out_width: number
  out_height: number
  monitors: number
  bytes: number
  captured_at: number
  captured_by: string
  duration_ms?: number
  call_id?: string
  url: string
  thumb_url?: string
  monitor_index?: number
  origin_x?: number
  origin_y?: number
  unchanged?: boolean
}

export interface AgentRelease {
  version: string
  os: string
  arch: string
  filename: string
  sha256: string
  download_url: string
  notes?: string
  published_at?: string
  size?: number
  published_by?: string
  available: boolean
  current?: boolean
}

export interface AgentReleases {
  server_version: string
  signing_key_configured: boolean
  public_key: string
  releases: AgentRelease[]
  auto_build_ready?: boolean
  auto_build_error?: string
}

export interface SSHInstallResult {
  ok: boolean
  device_id?: string
  device_name: string
  host: string
  arch: string
  version?: string
  autostart: boolean
  online?: boolean
  reused_device?: boolean
  service_state?: string
  message?: string
  warning?: string
}

export interface AutoBuildResult {
  ok: boolean
  version: string
  releases: AgentRelease[]
  pushed: boolean
  canary?: boolean
  reached: string[]
  queued: string[]
  already_current: string[]
  push_error?: string
}

export interface PushUpdateResult {
  ok: boolean
  from?: string
  to?: string
  already_current?: boolean | string[]
  reached?: string[]
  queued?: boolean | string[]
}

export interface InputGrant {
  device_id: string
  user_id: string
  by: string
  granted_at: number
  expires_at: number
  active: boolean
  message?: string
}

export interface InputControlStatus {
  requires_local?: boolean
  grant: InputGrant | null
  allow_remote_input: boolean
  paused: boolean
  can_operate: boolean
  my_user_id: string
  is_admin: boolean
}

export interface InputControlArgsPayload {
  action: 'move' | 'click' | 'down' | 'up' | 'wheel' | 'key' | 'type' | 'hotkey'
  x?: number
  y?: number
  button?: 'left' | 'right' | 'middle' | string
  delta?: number
  wheel_at_point?: boolean
  key?: string
  text?: string
  keys?: string[]
}

export interface DeviceToolRunResult {
  id?: string
  call_id?: string
  tool?: string
  device_id?: string
  status: string
  args?: Record<string, unknown>
  output?: Record<string, unknown> | null
  output_text?: string
  error_text?: string
  approval_id?: string
  exit_code?: number | null
  started_at?: number
  finished_at?: number
  created_at?: number
}

export interface AlertConfigView {
  enabled: boolean
  offline_after_sec: number
  notify_on_offline: boolean
  notify_on_recovery: boolean
  notify_on_update_failed: boolean
  notify_on_estop: boolean
  webhook_url: string
  webhook_type: 'generic' | 'wecom' | 'dingtalk' | 'feishu' | string
  has_webhook_secret: boolean
  smtp: {
    enabled: boolean
    host: string
    port: number
    username: string
    from: string
    to: string[]
    use_tls: boolean
    has_password: boolean
  }
}

export interface AlertEvent {
  id: string
  kind: string
  device_id: string
  device_name: string
  severity: string
  title: string
  message: string
  channel_results?: Record<string, string>
  created_at: number
}

export interface BackupInfo {
  name: string
  size: number
  created_at: number
  kind: 'db' | 'key' | string
}

export interface MaintenanceOverview {
  dialect: string
  db_size_bytes: number
  backups: BackupInfo[]
  audit_retention_days: number
  state: {
    last_backup_at?: number
    last_backup_file?: string
    last_backup_size?: number
    last_backup_error?: string
    last_key_backup_file?: string
    last_cleanup_at?: number
    last_cleanup_tool_calls?: number
    last_cleanup_approvals?: number
    last_cleanup_attachments?: number
  }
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

export type Project = Record<'ID'|'Name'|'Root'|'Branch'|'Stack'|'Build'|'Test'|'Commands'|'Model'|'Rules'|'Skills'|'Memory'|'Env', string>
export interface ChatSession {
  project?: Project
  id: string
  user_id: string
  device_id: string
  title: string
  agent_engine?: string
  bash_target?: string
  running?: boolean
  created_at: number
  updated_at: number
}

export interface Attachment {
  id: string
  kind: 'image' | 'file'
  name: string
  mime: string
  size: number
  text_preview?: string
  width?: number
  height?: number
  created_at: number
  url: string
  thumb_url?: string
}

export type LiveInputMode = 'steer' | 'queue'

export interface PendingInput {
  id: string
  session_id: string
  mode: LiveInputMode
  status: string
  content: string
  model_id?: string
  user_id: string
  username?: string
  attachment_ids?: string[]
  attachments?: Attachment[]
  enqueued_at: number
}

export interface ModelUsage {
  prompt_tokens?: number
  completion_tokens?: number
  total_tokens?: number
  prompt_cache_hit_tokens?: number
  prompt_tokens_details?: { cached_tokens?: number }
}

export interface Message {
  trace?: {
    Context?: string
    Command?: string
    Resume: boolean
    PrepareMS: number
    FirstMS: number | null
    TotalMS: number
    Attempts: { ID: string; Model: string; State: string; MS: number; Usage?: ModelUsage }[]
  }
  id: string
  session_id: string
  role: 'user' | 'assistant' | 'tool' | 'system'
  content: string
  attachments?: Attachment[]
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
  output_pending?: boolean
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

export interface AgentSkill {
  id: string
  name: string
  description: string
  content: string
  source: 'manual' | 'openviking' | string
  source_uri?: string
  enabled: boolean
  created_by?: string
  created_at: number
  updated_at: number
}

export interface MCPToolInfo {
  name: string
  description?: string
  inputSchema?: Record<string, unknown>
}

export interface MCPServer {
  id: string
  name: string
  transport: 'http' | 'sse' | 'stdio' | string
  url: string
  has_headers: boolean
  header_keys?: string[]
  command: string
  args: string[]
  has_env: boolean
  env_keys?: string[]
  enabled: boolean
  tool_count: number
  last_status: string
  last_error?: string
  last_sync_at: number
  created_by?: string
  created_at: number
  updated_at: number
}

export interface MemoryConfig {
  id: string
  provider: string
  enabled: boolean
  base_url: string
  account: string
  api_key_masked?: string
  has_api_key: boolean
  auto_recall: boolean
  auto_save: boolean
  recall_limit: number
  recall_max_tokens: number
  sync_skills: boolean
  updated_by?: string
  updated_at: number
}

export interface MemoryStatusResult {
  ok: boolean
  initialized: boolean
  user: string
  total_memories: number
  by_category?: Record<string, number>
  latency_ms: number
  error?: string
}

export interface MemorySearchHit {
  context_type: string
  uri: string
  level: number
  score: number
  abstract: string
}
