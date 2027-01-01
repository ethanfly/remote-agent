import type {
  AgentSkill,
  AgentReleases,
  AgentRelease,
  AlertConfigView,
  AlertEvent,
  Approval,
  ChatSession,
  Device,
  DeviceGrant,
  DevicePolicy,
  DeviceRole,
  DeviceToolRunResult,
  InputControlArgsPayload,
  InputControlStatus,
  InputGrant,
  LiveInputMode,
  PendingInput,
  MaintenanceOverview,
  MCPServer,
  MCPToolInfo,
  MemoryConfig,
  MemorySearchHit,
  MemoryStatusResult,
  Message,
  Meta,
  ModelProfile,
  PairCodeResponse,
  PushUpdateResult,
  ScreenPreview,
  SSHInstallResult,
  AutoBuildResult,
  ToolCallRecord,
  User,
} from './types'

export type DesktopPlan = {
  id?: string
  expires_at?: number
  step: { action: 'move' | 'click' | 'key' | 'wheel' | 'type' | 'stop'; reason: string; x?: number; y?: number; key?: string; text?: string; delta?: number }
}

export class ApiError extends Error {
  status: number
  mfaRequired?: boolean
  code?: string
  constructor(message: string, status: number, mfaRequired?: boolean, code?: string) {
    super(message)
    this.status = status
    this.mfaRequired = mfaRequired
    this.code = code
  }
}

export async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'include',
    ...init,
    headers: {
      ...(init?.body ? { 'Content-Type': 'application/json' } : {}),
      ...(init?.headers || {}),
    },
  })
  const text = await res.text()
  let data: Record<string, unknown> = {}
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      // non-json error
    }
  }
  if (!res.ok) {
    throw new ApiError(
      String(data.error || text || `HTTP ${res.status}`),
      res.status,
      Boolean(data.mfa_required),
      typeof data.code === 'string' ? data.code : undefined
    )
  }
  return data as unknown as T
}

export const api = {
  meta: () => req<Meta>('/api/v1/meta'),
  me: () => req<User>('/api/v1/auth/me'),
  register: (username: string, display_name: string, password: string) =>
    req<{ user: User; token: string }>('/api/v1/auth/register', {
      method: 'POST',
      body: JSON.stringify({ username, display_name, password }),
    }),
  login: (username: string, password: string, totp_code?: string) =>
    req<{ user: User; token: string }>('/api/v1/auth/login', {
      method: 'POST',
      body: JSON.stringify({ username, password, totp_code }),
    }),
  logout: () => req<{ ok: boolean }>('/api/v1/auth/logout', { method: 'POST' }),
  mfaSetup: () => req<{ secret: string; uri: string }>('/api/v1/auth/mfa/setup', { method: 'POST' }),
  mfaEnable: (code: string) =>
    req<{ totp_enabled: boolean }>('/api/v1/auth/mfa/enable', { method: 'POST', body: JSON.stringify({ code }) }),
  mfaDisable: (code: string) =>
    req<{ totp_enabled: boolean }>('/api/v1/auth/mfa/disable', { method: 'POST', body: JSON.stringify({ code }) }),
  listUsers: () => req<User[]>('/api/v1/users'),
  createUser: (username: string, display_name: string, password: string, role: 'user' | 'admin') =>
    req<User>('/api/v1/users', { method: 'POST', body: JSON.stringify({ username, display_name, password, role }) }),

  listModels: () =>
    req<{ models: ModelProfile[]; active_source: string; active_model: string }>('/api/v1/models'),
  saveEndpoint: (body: {
    endpoint_id?: string; endpoint_name: string; provider: string; base_url: string; api_key?: string; clear_api_key: boolean
    previous: Record<string,number>; remove: string[]; models: Partial<ModelProfile>[]
  }) => req<{endpoint_id:string;count:number}>('/api/v1/models/endpoint',{method:'POST',body:JSON.stringify(body)}),
  createModel: (body: {
    name: string
    provider: string
    base_url: string
    api_key?: string
    model: string
    temperature?: number
    max_tokens?: number
    system_prompt?: string
    is_default?: boolean
  }) => req<ModelProfile>('/api/v1/models', { method: 'POST', body: JSON.stringify(body) }),
  updateModel: (
    id: string,
    body: {
      name?: string
      provider?: string
      base_url?: string
      api_key?: string
      clear_api_key?: boolean
      model?: string
      temperature?: number
      max_tokens?: number
      system_prompt?: string
      is_default?: boolean
    }
  ) => req<ModelProfile>(`/api/v1/models/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  activateModel: (id: string) => req<{ ok: boolean }>(`/api/v1/models/${id}/activate`, { method: 'POST' }),
  deleteModel: (id: string) => req<{ ok: boolean }>(`/api/v1/models/${id}`, { method: 'DELETE' }),
  discoverModels: (body: { model_id?: string; base_url?: string; api_key?: string }) =>
    req<{ models: Array<{ id: string; owned_by?: string; reasoning_hint?:string; auto_effort?:string }> }>('/api/v1/models/discover', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  testModel: (body: { model_id?: string; base_url?: string; api_key?: string; model?: string }) =>
    req<{ ok: boolean; latency_ms: number; model?: string; reply?: string; error?: string }>('/api/v1/models/test', {
      method: 'POST',
      body: JSON.stringify(body),
    }),

  listDevices: () => req<Device[]>('/api/v1/devices'),
  createPairCode: (device_name: string, allowed_roots: string[]) =>
    req<PairCodeResponse>('/api/v1/devices/pair-code', {
      method: 'POST',
      body: JSON.stringify({ device_name, allowed_roots }),
    }),
  sshInstallDevice: (body: {
    device_name: string
    host: string
    port?: number
    username: string
    password?: string
    private_key?: string
    passphrase?: string
    allowed_roots?: string[]
  }) =>
    req<SSHInstallResult>('/api/v1/devices/ssh-install', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  updateDevice: (
    id: string,
    body: {
      name?: string
      allowed_roots?: string[]
      policy?: DevicePolicy
      group_name?: string
      tags?: string[]
    }
  ) => req<Device>(`/api/v1/devices/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  revokeDevice: (id: string) => req<{ ok: boolean }>(`/api/v1/devices/${id}`, { method: 'DELETE' }),
  listGrants: (deviceId: string) => req<DeviceGrant[]>(`/api/v1/devices/${deviceId}/grants`),
  upsertGrant: (deviceId: string, username: string, role: DeviceRole) =>
    req<DeviceGrant>(`/api/v1/devices/${deviceId}/grants`, {
      method: 'POST',
      body: JSON.stringify({ username, role }),
    }),
  deleteGrant: (deviceId: string, userId: string) =>
    req<{ ok: boolean }>(`/api/v1/devices/${deviceId}/grants/${userId}`, { method: 'DELETE' }),
  getDevice: (id: string) => req<Device>(`/api/v1/devices/${id}`),

  // Screen preview (device management)
  captureScreen: (
    id: string,
    opts?: {
      max_width?: number
      quality?: number
      all_monitors?: boolean
      monitor_index?: number
      skip_unchanged?: boolean
    }, signal?: AbortSignal
  ) =>
    req<ScreenPreview>(`/api/v1/devices/${id}/screen-capture`, {
      signal,
      method: 'POST',
      body: JSON.stringify(opts || {}),
    }),
  getScreenPreview: (id: string) => req<ScreenPreview>(`/api/v1/devices/${id}/screen-preview`),

  // Signed agent releases & fleet push
  listReleases: () => req<AgentReleases>('/api/v1/agent/releases'),
  createSigningKey: () =>
    req<{ public_key: string; configured: boolean }>('/api/v1/agent/signing-key', { method: 'POST' }),
  publishAgent: (
    file: File,
    version: string,
    notes: string,
    osName: string,
    arch: string,
    onProgress?: (pct: number) => void
  ) =>
    new Promise<AgentRelease>((resolve, reject) => {
      const xhr = new XMLHttpRequest()
      const fd = new FormData()
      fd.append('file', file, file.name)
      fd.append('version', version)
      fd.append('notes', notes)
      fd.append('os', osName)
      fd.append('arch', arch)
      xhr.open('POST', '/api/v1/agent/publish')
      xhr.withCredentials = true
      xhr.upload.onprogress = (e) => {
        if (e.lengthComputable && onProgress) onProgress(Math.round((e.loaded / e.total) * 100))
      }
      xhr.onload = () => {
        let data: Record<string, unknown> = {}
        try {
          data = JSON.parse(xhr.responseText)
        } catch {
          // ignore
        }
        if (xhr.status >= 200 && xhr.status < 300) {
          onProgress?.(100)
          resolve(data as unknown as AgentRelease)
        } else {
          reject(new ApiError(String(data.error || xhr.responseText || `HTTP ${xhr.status}`), xhr.status))
        }
      }
      xhr.onerror = () => reject(new ApiError('网络错误，上传失败', 0))
      xhr.send(fd)
    }),
  pushDeviceUpdate: (id: string, version?: string) =>
    req<PushUpdateResult>(`/api/v1/devices/${id}/push-update`, {
      method: 'POST',
      body: JSON.stringify(version ? { version } : {}),
    }),
  pushUpdateAll: (body?: { device_ids?: string[]; version?: string }) =>
    req<PushUpdateResult>('/api/v1/agent/push-update', {
      method: 'POST',
      body: JSON.stringify(body || {}),
    }),
  autoBuildAgent: (body: { version?: string; notes?: string; push?: boolean; device_ids?: string[] }) =>
    req<AutoBuildResult>('/api/v1/agent/auto-build', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  activateRelease: (body: { os: string; arch: string; version: string }) =>
    req<AgentRelease>('/api/v1/agent/releases/activate', { method: 'POST', body: JSON.stringify(body) }),

  // Direct device tools (file manager / batch exec) & tool call polling
  runDeviceTool: (
    id: string,
    body: { tool: string; args: Record<string, unknown>; call_id?: string; wait?: boolean }
  ) =>
    req<DeviceToolRunResult>(`/api/v1/devices/${id}/tools/run`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  getToolCall: (callId: string) => req<DeviceToolRunResult>(`/api/v1/tool-calls/${encodeURIComponent(callId)}`),
  cancelToolCall: (callId: string) =>
    req<{ ok: boolean; local_cancelled: boolean; agent_cancel_sent: boolean }>(
      `/api/v1/tool-calls/${encodeURIComponent(callId)}/cancel`,
      { method: 'POST' }
    ),

  // Remote mouse / keyboard control (time-boxed operator grant; never LLM-exposed)
  planDesktop: (id: string, body: { goal: string; model_id: string; model: string; base_url?: string; call_id: string; frame_id: string; granted_at: number }, signal: AbortSignal) =>
    req<DesktopPlan>(`/api/v1/devices/${id}/computer-use/plan`, { method: 'POST', body: JSON.stringify(body), signal }),
  confirmDesktop: (id: string, stepId: string, signal: AbortSignal) =>
    req<{ ok: boolean; call_id: string }>(`/api/v1/devices/${id}/computer-use/confirm`, { method: 'POST', body: JSON.stringify({ id: stepId }), signal }),
  getInputControl: (id: string) => req<InputControlStatus>(`/api/v1/devices/${id}/input-control`),
  grantInputControl: (id: string, body?: { ttl_sec?: number; force?: boolean }) =>
    req<{ ok: boolean; grant: InputGrant }>(`/api/v1/devices/${id}/input-control/grant`, {
      method: 'POST',
      body: JSON.stringify(body || {}),
    }),
  revokeInputControl: (id: string, reason?: string) =>
    req<{ ok: boolean }>(`/api/v1/devices/${id}/input-control/revoke`, {
      method: 'POST',
      body: JSON.stringify(reason ? { reason } : {}),
    }),
  runInputControl: (id: string, args: InputControlArgsPayload, signal?: AbortSignal) =>
    req<{ ok: boolean; status: string; error?: string; result?: { ok: boolean; detail?: string } }>(
      `/api/v1/devices/${id}/input-control/run`,
      { method: 'POST', body: JSON.stringify(args), signal }
    ),

  // Alerts & system maintenance (admin only)
  getAlertConfig: () => req<{ config: AlertConfigView }>('/api/v1/alerts/config'),
  saveAlertConfig: (body: Record<string, unknown>) =>
    req<{ config: AlertConfigView; ok: boolean }>('/api/v1/alerts/config', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  testAlert: (channel: 'all' | 'webhook' | 'email' | string) =>
    req<{ ok: boolean; results: Record<string, string> }>('/api/v1/alerts/test', {
      method: 'POST',
      body: JSON.stringify({ channel }),
    }),
  listAlertEvents: () => req<AlertEvent[]>('/api/v1/alerts/events'),
  getMaintenance: () => req<MaintenanceOverview>('/api/v1/system/maintenance'),
  saveMaintenance: (body: { audit_retention_days?: number }) =>
    req<MaintenanceOverview>('/api/v1/system/maintenance', {
      method: 'PUT',
      body: JSON.stringify(body),
    }),
  runBackupNow: () =>
    req<{ ok: boolean; file: string; overview: MaintenanceOverview }>('/api/v1/system/backup', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  cleanupAuditNow: (retentionDays?: number) =>
    req<{
      ok: boolean
      tool_calls_deleted: number
      approvals_deleted: number
      attachments_deleted: number
      overview: MaintenanceOverview
    }>('/api/v1/system/cleanup-audit', {
      method: 'POST',
      body: JSON.stringify(retentionDays ? { retention_days: retentionDays } : {}),
    }),

  listSessions: (deviceId?: string) =>
    req<ChatSession[]>(`/api/v1/sessions${deviceId ? `?device_id=${encodeURIComponent(deviceId)}` : ''}`),
  createSession: (
    device_id: string,
    title?: string,
    clone?: string,
    project?: Partial<ChatSession['project']>,
    agentConfig?: { agent_engine?: string; bash_target?: string },
  ) =>
    req<ChatSession>('/api/v1/sessions', {
      method: 'POST',
      body: JSON.stringify({
        device_id,
        title,
        clone,
        project,
        ...(agentConfig?.agent_engine ? { agent_engine: agentConfig.agent_engine } : {}),
        ...(agentConfig?.bash_target ? { bash_target: agentConfig.bash_target } : {}),
      }),
    }),
  updateSessionAgentConfig: (sessionId: string, body: { agent_engine?: string; bash_target?: string }) =>
    req<ChatSession>(`/api/v1/sessions/${sessionId}/agent-config`, {
      method: 'PATCH',
      body: JSON.stringify(body),
    }),
  toolOutput: (id: string, call: string, signal: AbortSignal) =>
    req<{ output_text: string }>(`/api/v1/sessions/${id}?output=${encodeURIComponent(call)}`, { signal }),
  getSession: (id: string, before = '', signal?: AbortSignal) =>
    req<{ session: ChatSession; device: Device; next_cursor: string; turn_active?: boolean; messages: Message[]; tool_calls: ToolCallRecord[]; pending_inputs?: PendingInput[] }>(
      `/api/v1/sessions/${id}?limit=50&before=${encodeURIComponent(before)}`, { signal }
    ),
  deleteSession: (id: string) => req<{ ok: boolean }>(`/api/v1/sessions/${id}`, { method: 'DELETE' }),
  postMessage: (
    sessionId: string,
    content: string,
    model_id?: string,
    attachment_ids?: string[],
    backup?: ModelProfile,
    resume_from?: string,
    agentConfig?: { agent_engine?: string; bash_target?: string; mode?: LiveInputMode },
  ) =>
    req<{ accepted: boolean; queued?: boolean; mode?: LiveInputMode; input_id?: string }>(`/api/v1/sessions/${sessionId}/messages`, {
      method: 'POST',
      body: JSON.stringify({
        content,
        ...(model_id ? { model_id } : {}),
        resume_from,
        authorized_backup: backup && { ID: backup.id, URL: backup.base_url, Model: backup.model },
        ...(attachment_ids && attachment_ids.length ? { attachment_ids } : {}),
        ...(agentConfig?.agent_engine ? { agent_engine: agentConfig.agent_engine } : {}),
        ...(agentConfig?.bash_target ? { bash_target: agentConfig.bash_target } : {}),
        ...(agentConfig?.mode ? { mode: agentConfig.mode } : {}),
      }),
    }),
  getChatInputPrefs: () =>
    req<{ input_mode: LiveInputMode }>('/api/v1/chat/input-prefs'),
  updateChatInputPrefs: (input_mode: LiveInputMode) =>
    req<{ input_mode: LiveInputMode }>('/api/v1/chat/input-prefs', {
      method: 'PUT',
      body: JSON.stringify({ input_mode }),
    }),
  cancelPendingInput: (sessionId: string, inputId: string) =>
    req<{ removed: boolean; delivered: boolean }>(
      `/api/v1/sessions/${encodeURIComponent(sessionId)}/pending-inputs/${encodeURIComponent(inputId)}`,
      { method: 'DELETE' }
    ),
  clearPendingInputs: (sessionId: string) =>
    req<{ cleared: number }>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/pending-inputs`, { method: 'DELETE' }),
  uploadAttachment: (file: File, sessionId?: string, onProgress?: (pct: number) => void) =>
    new Promise<import('./types').Attachment>((resolve, reject) => {
      const xhr = new XMLHttpRequest()
      const fd = new FormData()
      fd.append('file', file, file.name || 'pasted-image.png')
      if (sessionId) fd.append('session_id', sessionId)
      xhr.open('POST', '/api/v1/attachments')
      xhr.withCredentials = true
      xhr.upload.onprogress = (e) => {
        if (e.lengthComputable && onProgress) onProgress(Math.round((e.loaded / e.total) * 100))
      }
      xhr.onload = () => {
        let data: Record<string, unknown> = {}
        try {
          data = JSON.parse(xhr.responseText)
        } catch {
          // ignore
        }
        if (xhr.status >= 200 && xhr.status < 300) {
          onProgress?.(100)
          resolve(data as unknown as import('./types').Attachment)
        } else {
          reject(new ApiError(String(data.error || xhr.responseText || `HTTP ${xhr.status}`), xhr.status))
        }
      }
      xhr.onerror = () => reject(new ApiError('网络错误，上传失败', 0))
      xhr.send(fd)
    }),
  runTool: (sessionId: string, tool: string, args: Record<string, unknown>) =>
    req<{ accepted: boolean }>(`/api/v1/sessions/${sessionId}/tool-run`, {
      method: 'POST',
      body: JSON.stringify({ tool, args }),
    }),
  stopTurn: (sessionId: string) =>
    req<{ cancelled: boolean }>(`/api/v1/sessions/${encodeURIComponent(sessionId)}/stop`, { method: 'POST' }),

  cancelCall: (sessionId: string, callId: string) =>
    req<{ ok: boolean }>(`/api/v1/sessions/${sessionId}/calls/${callId}/cancel`, { method: 'POST' }),

  listApprovals: (state = '', target = '') =>
    req<Approval[]>('/api/v1/approvals?' + new URLSearchParams({ state, target })),
  decideApproval: (id: string, decision: 'approved' | 'denied') =>
    req<Approval>(`/api/v1/approvals/${id}/decide`, {
      method: 'POST',
      body: JSON.stringify({ decision }),
    }),

  listAudit: (params: { device_id?: string; status?: string; tool?: string; limit?: number }) => {
    const q = new URLSearchParams()
    if (params.device_id) q.set('device_id', params.device_id)
    if (params.status) q.set('status', params.status)
    if (params.tool) q.set('tool', params.tool)
    if (params.limit) q.set('limit', String(params.limit))
    return req<ToolCallRecord[]>(`/api/v1/audit?${q.toString()}`)
  },

  // Server Agent Skills
  listSkills: () => req<{ skills: AgentSkill[] }>('/api/v1/skills'),
  createSkill: (body: { name: string; description: string; content: string; enabled?: boolean }) =>
    req<AgentSkill>('/api/v1/skills', { method: 'POST', body: JSON.stringify(body) }),
  updateSkill: (
    id: string,
    body: { name?: string; description?: string; content?: string; enabled?: boolean }
  ) => req<AgentSkill>(`/api/v1/skills/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteSkill: (id: string) => req<{ ok: boolean }>(`/api/v1/skills/${id}`, { method: 'DELETE' }),

  // Server MCP Servers
  listMCPServers: () => req<{ servers: MCPServer[] }>('/api/v1/mcp'),
  createMCPServer: (body: {
    name: string
    transport: string
    url?: string
    headers?: Record<string, string>
    command?: string
    args?: string[]
    env?: Record<string, string>
    enabled?: boolean
  }) => req<MCPServer>('/api/v1/mcp', { method: 'POST', body: JSON.stringify(body) }),
  updateMCPServer: (
    id: string,
    body: {
      name?: string
      transport?: string
      url?: string
      headers?: Record<string, string>
      clear_headers?: boolean
      command?: string
      args?: string[]
      env?: Record<string, string>
      clear_env?: boolean
      enabled?: boolean
    }
  ) => req<MCPServer>(`/api/v1/mcp/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteMCPServer: (id: string) => req<{ ok: boolean }>(`/api/v1/mcp/${id}`, { method: 'DELETE' }),
  testMCPServer: (id: string) =>
    req<{ ok: boolean; latency_ms: number; tool_count?: number; tools?: MCPToolInfo[]; error?: string }>(
      `/api/v1/mcp/${id}/test`,
      { method: 'POST' }
    ),

  // Server OpenViking Memory
  getMemoryConfig: () => req<MemoryConfig>('/api/v1/memory'),
  saveMemoryConfig: (body: {
    provider?: string
    enabled?: boolean
    base_url?: string
    account?: string
    api_key?: string
    clear_api_key?: boolean
    auto_recall?: boolean
    auto_save?: boolean
    recall_limit?: number
    recall_max_tokens?: number
    sync_skills?: boolean
  }) => req<MemoryConfig>('/api/v1/memory', { method: 'PUT', body: JSON.stringify(body) }),
  testMemory: (body?: { base_url?: string; account?: string; api_key?: string }) =>
    req<MemoryStatusResult>('/api/v1/memory/test', {
      method: 'POST',
      body: JSON.stringify(body || {}),
    }),
  searchMemory: (query: string, context_type?: string, limit?: number) =>
    req<{ hits: MemorySearchHit[] }>('/api/v1/memory/search', {
      method: 'POST',
      body: JSON.stringify({ query, ...(context_type ? { context_type } : {}), ...(limit ? { limit } : {}) }),
    }),
  syncMemorySkills: () =>
    req<{ ok: boolean; synced: number; skills: AgentSkill[]; errors?: string[] }>('/api/v1/memory/sync-skills', {
      method: 'POST',
    }),
  installExperienceSkill: () =>
    req<{ ok: boolean; openviking_installed: boolean; skill: AgentSkill; warning?: string }>(
      '/api/v1/memory/install-experience-skill',
      { method: 'POST' }
    ),
}
