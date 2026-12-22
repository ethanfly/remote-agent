import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { api, ApiError } from './api'
import {
  IconAlert,
  IconBrain,
  IconCheck,
  IconChevron,
  IconCopy,
  IconCpu,
  IconDownload,
  IconList,
  IconMonitor,
  IconPlug,
  IconPlus,
  IconSend,
  IconSettings,
  IconShield,
  IconSparkles,
  IconStop,
  IconTerminal,
  IconX,
} from './Icons'
import { AgentExtensionsView } from './AgentExtensionsView'
import { Markdown } from './Markdown'
import { ModelsView } from './ModelsView'
import type {
  Approval,
  ChatSession,
  Device,
  DeviceGrant,
  DevicePolicy,
  DeviceRole,
  Message,
  Meta,
  ModelProfile,
  PairCodeResponse,
  ToolCallRecord,
  User,
} from './types'

type Tab = 'console' | 'devices' | 'models' | 'agent' | 'approvals' | 'audit' | 'settings'

const formatTime = (ms: number) => (ms ? new Date(ms).toLocaleString('zh-CN', { hour12: false }) : '—')

const riskLabel: Record<string, string> = {
  low: '低风险',
  medium: '中风险',
  high: '高风险',
  critical: '致命风险',
}

const statusLabel: Record<string, string> = {
  pending_approval: '待审批',
  queued: '排队中',
  running: '执行中',
  succeeded: '成功',
  failed: '失败',
  cancelled: '已终止',
  denied: '已拒绝',
  timeout: '超时',
}

function formatRoots(roots?: string[]) {
  if (!roots || roots.length === 0 || (roots.length === 1 && roots[0] === '*')) {
    return '全部文件夹 / 盘符 (*)'
  }
  return roots.join(', ')
}

function formatToolSummary(tool: string, args: Record<string, unknown> | undefined): string {
  if (!args || typeof args !== 'object') return ''
  if (tool === 'shell.exec') {
    const cmd = typeof args.command === 'string' ? args.command.replace(/\s+/g, ' ').trim() : ''
    const cwd = typeof args.cwd === 'string' && args.cwd ? `  @ ${args.cwd}` : ''
    return cmd ? `$ ${cmd}${cwd}` : ''
  }
  if (tool === 'fs.read' || tool === 'fs.write' || tool === 'fs.edit' || tool === 'fs.list') {
    const p = typeof args.path === 'string' ? args.path : ''
    const extra =
      tool === 'fs.read' && (args.offset || args.limit)
        ? `  (line ${args.offset || 1}, +${args.limit || '…'})`
        : ''
    return `${p}${extra}`
  }
  if (tool === 'search.glob' || tool === 'search.grep') {
    const pat = typeof args.pattern === 'string' ? args.pattern : ''
    const p = typeof args.path === 'string' && args.path ? `  in ${args.path}` : ''
    return `${pat}${p}`
  }
  const entries = Object.entries(args)
  if (entries.length === 0) return '(无参数)'
  return entries
    .map(([k, v]) => `${k}=${typeof v === 'string' ? v : JSON.stringify(v)}`)
    .join(', ')
    .slice(0, 180)
}

function formatToolArgsDetail(tool: string, args: Record<string, unknown> | undefined): string {
  if (!args || typeof args !== 'object') return ''
  if (tool === 'shell.exec' && typeof args.command === 'string') {
    const header = typeof args.cwd === 'string' && args.cwd ? `# cwd: ${args.cwd}\n` : ''
    return `${header}${args.command}`
  }
  return JSON.stringify(args, null, 2)
}

function renderOutputPretty(tool: string, text: string) {
  if (!text) return null
  if (tool === 'fs.write' || tool === 'fs.edit') {
    try {
      const obj = JSON.parse(text) as { diff?: string }
      if (obj.diff) {
        return (
          <pre className="code-block">
            {obj.diff.split('\n').map((line, i) => {
              const cls = line.startsWith('+')
                ? 'diff-add'
                : line.startsWith('-')
                  ? 'diff-del'
                  : line.startsWith('@@')
                    ? 'diff-hunk'
                    : ''
              return (
                <span key={i} className={cls}>
                  {line}
                </span>
              )
            })}
          </pre>
        )
      }
    } catch {
      // fallback
    }
  }
  if (tool === 'shell.exec') {
    try {
      const obj = JSON.parse(text) as { stdout?: string; stderr?: string }
      if (obj.stdout !== undefined || obj.stderr !== undefined) {
        return (
          <pre className="code-block">
            {obj.stdout}
            {obj.stderr ? `\n[stderr]\n${obj.stderr}` : ''}
          </pre>
        )
      }
    } catch {
      // live raw chunk stream
    }
  }
  return <pre className="code-block">{text}</pre>
}

export default function App() {
  const [meta, setMeta] = useState<Meta | null>(null)
  const [user, setUser] = useState<User | null>(null)
  const [booting, setBooting] = useState(true)
  const [tab, setTab] = useState<Tab>('console')

  const [devices, setDevices] = useState<Device[]>([])
  const [models, setModels] = useState<ModelProfile[]>([])
  const [selectedModelId, setSelectedModelId] = useState('')
  const [sessions, setSessions] = useState<ChatSession[]>([])
  const [activeDeviceId, setActiveDeviceId] = useState('')
  const [activeSessionId, setActiveSessionId] = useState('')
  const [messages, setMessages] = useState<Message[]>([])
  const [calls, setCalls] = useState<ToolCallRecord[]>([])
  const [agentBusy, setAgentBusy] = useState<{ active: boolean; label: string }>({ active: false, label: '' })
  const [memoryHint, setMemoryHint] = useState<string>('')
  const [approvals, setApprovals] = useState<Approval[]>([])
  const [audit, setAudit] = useState<ToolCallRecord[]>([])
  const [toast, setToast] = useState<{ kind: 'ok' | 'err' | 'info'; text: string } | null>(null)

  const flash = useCallback((text: string, kind: 'ok' | 'err' | 'info' = 'ok') => {
    setToast({ text, kind })
    window.setTimeout(() => setToast((cur) => (cur?.text === text ? null : cur)), 3200)
  }, [])

  const refreshDevices = useCallback(async () => {
    const list = await api.listDevices()
    setDevices(list)
    setActiveDeviceId((cur) => (cur && list.some((d) => d.id === cur) ? cur : list[0]?.id || ''))
  }, [])

  const refreshMeta = useCallback(() => {
    api.meta().then(setMeta).catch(() => {})
  }, [])

  const refreshModels = useCallback(async () => {
    const res = await api.listModels()
    setModels(res.models)
    setSelectedModelId((cur) => {
      if (cur && res.models.some((m) => m.id === cur)) return cur
      return res.models.find((m) => m.is_default)?.id || res.models[0]?.id || ''
    })
  }, [])

  const refreshApprovals = useCallback(async () => {
    const list = await api.listApprovals()
    setApprovals(list)
  }, [])

  const refreshSessions = useCallback(async (devId?: string) => {
    const list = await api.listSessions(devId)
    setSessions(list)
    setActiveSessionId((cur) => (cur && list.some((s) => s.id === cur) ? cur : list[0]?.id || ''))
  }, [])

  const loadSessionDetail = useCallback(async (sid: string) => {
    if (!sid) {
      setMessages([])
      setCalls([])
      return
    }
    const detail = await api.getSession(sid)
    setMessages(detail.messages)
    setCalls(detail.tool_calls)
  }, [])

  useEffect(() => {
    ;(async () => {
      try {
        const m = await api.meta()
        setMeta(m)
        const u = await api.me()
        setUser(u)
      } catch {
        setUser(null)
      } finally {
        setBooting(false)
      }
    })()
  }, [])

  useEffect(() => {
    if (!user) return
    refreshDevices().catch(() => {})
    refreshModels().catch(() => {})
    refreshApprovals().catch(() => {})
    const es = new EventSource('/api/v1/events', { withCredentials: true })
    es.addEventListener('device_status', (e) => {
      const payload = JSON.parse((e as MessageEvent).data) as {
        device_id: string
        status: Device['status']
        paused?: boolean
        last_seen_at?: number
      }
      setDevices((prev) =>
        payload.status === 'revoked'
          ? prev.filter((d) => d.id !== payload.device_id)
          : prev.map((d) =>
              d.id === payload.device_id
                ? { ...d, status: payload.status, paused: payload.paused ?? d.paused, last_seen_at: payload.last_seen_at ?? d.last_seen_at }
                : d
            )
      )
    })
    es.addEventListener('approval_created', () => refreshApprovals().catch(() => {}))
    es.addEventListener('approval_resolved', () => refreshApprovals().catch(() => {}))
    return () => es.close()
  }, [user, refreshDevices, refreshModels, refreshApprovals])

  useEffect(() => {
    if (!user || !activeDeviceId) return
    refreshSessions(activeDeviceId).catch(() => {})
  }, [user, activeDeviceId, refreshSessions])

  useEffect(() => {
    if (!user || !activeSessionId) return
    setAgentBusy({ active: false, label: '' })
    setMemoryHint('')
    loadSessionDetail(activeSessionId).catch(() => {})
    const es = new EventSource(`/api/v1/sessions/${activeSessionId}/events`, { withCredentials: true })
    es.addEventListener('agent_start', (e) => {
      const d = JSON.parse((e as MessageEvent).data) as { model_name?: string; model?: string }
      setAgentBusy({ active: true, label: d.model_name || d.model || 'Agent' })
      setMemoryHint('')
    })
    es.addEventListener('memory_recalled', (e) => {
      const d = JSON.parse((e as MessageEvent).data) as { count?: number }
      if (d.count) setMemoryHint(`已召回 ${d.count} 条 OpenViking 记忆`)
    })
    es.addEventListener('agent_done', () => {
      setAgentBusy({ active: false, label: '' })
    })
    es.addEventListener('message', (e) => {
      const msg = JSON.parse((e as MessageEvent).data) as Message
      setMessages((prev) => (prev.some((m) => m.id === msg.id) ? prev : [...prev, msg]))
    })
    es.addEventListener('tool_created', (e) => {
      const tc = JSON.parse((e as MessageEvent).data) as ToolCallRecord
      setCalls((prev) => (prev.some((c) => c.id === tc.id) ? prev : [...prev, tc]))
    })
    es.addEventListener('tool_start', (e) => {
      const tc = JSON.parse((e as MessageEvent).data) as ToolCallRecord
      setCalls((prev) => prev.map((c) => (c.id === tc.id ? { ...c, ...tc, output_text: '' } : c)))
    })
    es.addEventListener('tool_chunk', (e) => {
      const ch = JSON.parse((e as MessageEvent).data) as { call_id: string; data: string }
      setCalls((prev) =>
        prev.map((c) => (c.id === ch.call_id ? { ...c, output_text: (c.output_text || '') + ch.data } : c))
      )
    })
    es.addEventListener('tool_done', (e) => {
      const tc = JSON.parse((e as MessageEvent).data) as ToolCallRecord
      setCalls((prev) => prev.map((c) => (c.id === tc.id ? tc : c)))
    })
    return () => es.close()
  }, [user, activeSessionId, loadSessionDetail])

  const pendingApprovals = useMemo(() => approvals.filter((a) => a.state === 'pending'), [approvals])
  const activeDevice = useMemo(() => devices.find((d) => d.id === activeDeviceId) || null, [devices, activeDeviceId])

  const handleDecide = async (id: string, decision: 'approved' | 'denied') => {
    try {
      await api.decideApproval(id, decision)
      flash(decision === 'approved' ? '已批准执行' : '已拒绝执行')
      await refreshApprovals()
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }

  if (booting) {
    return (
      <div className="auth-wrap">
        <div className="muted">加载中...</div>
      </div>
    )
  }

  if (!user) {
    return (
      <AuthView
        meta={meta}
        onAuthed={(u) => {
          setUser(u)
          api.meta().then(setMeta).catch(() => {})
        }}
      />
    )
  }

  const navItems: Array<{ key: Tab; label: string; icon: React.ReactNode; badge?: number }> = [
    { key: 'console', label: '对话', icon: <IconTerminal size={18} /> },
    { key: 'devices', label: '设备', icon: <IconMonitor size={18} /> },
    { key: 'models', label: '模型', icon: <IconCpu size={18} /> },
    { key: 'agent', label: '扩展', icon: <IconPlug size={18} /> },
    { key: 'approvals', label: '审批', icon: <IconShield size={18} />, badge: pendingApprovals.length },
    { key: 'audit', label: '审计', icon: <IconList size={18} /> },
    { key: 'settings', label: '设置', icon: <IconSettings size={18} /> },
  ]

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <div className="brand" style={{ marginBottom: 16, padding: '2px 6px' }}>
          <img src="/icon.svg" alt="" width={28} height={28} />
          <span>Remote Agent</span>
        </div>
        {navItems.map((n) => (
          <button key={n.key} className={`side-item ${tab === n.key ? 'active' : ''}`} onClick={() => setTab(n.key)}>
            <span className="side-item-l">{n.icon}{n.label}</span>
            {n.badge ? <span className="side-pill">{n.badge}</span> : null}
          </button>
        ))}
        <div style={{ flex: 1 }} />
        <div className="card" style={{ marginBottom: 0, padding: 11 }}>
          <div style={{ fontSize: 13, fontWeight: 600 }}>{user.display_name}</div>
          <div className="muted">@{user.username} · {user.role === 'admin' ? '管理员' : '成员'}</div>
          {meta && <div className="muted" style={{ marginTop: 4 }}>v{meta.version} · {meta.db_dialect}</div>}
        </div>
      </aside>

      <div className="main-area">
        <header className="topbar">
          <div className="row" style={{ flexWrap: 'nowrap', minWidth: 0 }}>
            <span className="mobile-only brand" style={{ fontSize: 15 }}>
              <img src="/icon.svg" alt="" width={22} height={22} />
            </span>
            <select
              className="select"
              style={{ width: 'auto', minWidth: 140, maxWidth: 230, padding: '6px 10px', fontSize: 13 }}
              value={activeDeviceId}
              onChange={(e) => setActiveDeviceId(e.target.value)}
            >
              {devices.length === 0 && <option value="">暂无设备</option>}
              {devices.map((d) => (
                <option key={d.id} value={d.id}>
                  {d.status === 'online' ? '● ' : '○ '}{d.name}
                </option>
              ))}
            </select>
            {activeDevice && (
              <span className="muted row" style={{ gap: 6, whiteSpace: 'nowrap' }}>
                <span className={`dot ${activeDevice.paused ? 'dot-paused' : activeDevice.status === 'online' ? 'dot-online' : 'dot-offline'}`} />
                {activeDevice.paused ? '已急停' : activeDevice.status === 'online' ? '在线' : '离线'}
                {activeDevice.policy?.full_control && (
                  <span className="pill pill-critical" style={{ padding: '1px 7px', fontSize: 10.5 }}>完全控制</span>
                )}
              </span>
            )}
          </div>
          <div className="row" style={{ flexWrap: 'nowrap' }}>
            {toast && <span className={`pill ${toast.kind === 'err' ? 'pill-critical' : 'pill-ok'}`}>{toast.text}</span>}
          </div>
        </header>

        {tab === 'console' ? (
          <ConsoleView
            meta={meta}
            device={activeDevice}
            models={models}
            selectedModelId={selectedModelId}
            setSelectedModelId={setSelectedModelId}
            sessions={sessions}
            activeSessionId={activeSessionId}
            setActiveSessionId={setActiveSessionId}
            messages={messages}
            calls={calls}
            agentBusy={agentBusy}
            memoryHint={memoryHint}
            refreshSessions={() => refreshSessions(activeDeviceId)}
            onJumpDevices={() => setTab('devices')}
            onJumpModels={() => setTab('models')}
            flash={flash}
          />
        ) : (
          <main className="scroll-body">
            {tab === 'devices' && (
              <DevicesView
                devices={devices}
                refreshDevices={refreshDevices}
                onSelectDevice={(id) => { setActiveDeviceId(id); setTab('console') }}
                flash={flash}
              />
            )}
            {tab === 'models' && (
              <ModelsView
                user={user}
                onModelsUpdated={(list) => {
                  setModels(list)
                  setSelectedModelId((cur) => {
                    if (cur && list.some((m) => m.id === cur)) return cur
                    return list.find((m) => m.is_default)?.id || list[0]?.id || ''
                  })
                  api.meta().then(setMeta).catch(() => {})
                }}
                flash={flash}
              />
            )}
            {tab === 'agent' && (
              <AgentExtensionsView
                user={user}
                flash={flash}
                onMetaChanged={refreshMeta}
              />
            )}
            {tab === 'approvals' && <ApprovalsView approvals={approvals} onDecide={handleDecide} />}
            {tab === 'audit' && <AuditView devices={devices} audit={audit} setAudit={setAudit} />}
            {tab === 'settings' && (
              <SettingsView
                user={user}
                onUserChange={setUser}
                onLogout={async () => { await api.logout(); setUser(null) }}
                flash={flash}
              />
            )}
          </main>
        )}
      </div>

      {pendingApprovals.length > 0 && tab !== 'approvals' && (
        <ApprovalBanner
          approval={pendingApprovals[0]}
          count={pendingApprovals.length}
          onDecide={handleDecide}
          onViewAll={() => setTab('approvals')}
        />
      )}

      <nav className="bottom-nav">
        {navItems.map((n) => (
          <button key={n.key} className={`nav-item ${tab === n.key ? 'active' : ''}`} onClick={() => setTab(n.key)}>
            {n.icon}
            <span>{n.label}</span>
            {n.badge ? <span className="nav-badge">{n.badge}</span> : null}
          </button>
        ))}
      </nav>
    </div>
  )
}

function AuthView({ meta, onAuthed }: { meta: Meta | null; onAuthed: (u: User) => void }) {
  const [mode, setMode] = useState<'login' | 'register'>(meta?.needs_bootstrap ? 'register' : 'login')
  const [username, setUsername] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [password, setPassword] = useState('')
  const [totp, setTotp] = useState('')
  const [needMFA, setNeedMFA] = useState(false)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    if (meta?.needs_bootstrap) setMode('register')
  }, [meta?.needs_bootstrap])

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setErr('')
    setBusy(true)
    try {
      const res =
        mode === 'register'
          ? await api.register(username, displayName, password)
          : await api.login(username, password, needMFA ? totp : undefined)
      onAuthed(res.user)
    } catch (ex) {
      if (ex instanceof ApiError && ex.mfaRequired) {
        setNeedMFA(true)
        setErr('请输入 6 位双因素验证码 (TOTP)')
      } else {
        setErr((ex as Error).message)
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="auth-wrap">
      <form className="auth-card" onSubmit={submit}>
        <div className="brand">
          <img src="/icon.svg" alt="" width={34} height={34} />
          <span>Remote Agent</span>
        </div>
        <div className="brand-sub">
          {meta?.needs_bootstrap ? '首次启动：注册第一个管理员账号' : '云端控制面 · Windows 本地执行端'}
        </div>
        {err && <div className="alert alert-err">{err}</div>}
        <div className="field">
          <label>用户名</label>
          <input className="input" value={username} onChange={(e) => setUsername(e.target.value)} required autoFocus />
        </div>
        {mode === 'register' && (
          <div className="field">
            <label>显示名称</label>
            <input className="input" value={displayName} onChange={(e) => setDisplayName(e.target.value)} placeholder="可选" />
          </div>
        )}
        <div className="field">
          <label>密码</label>
          <input className="input" type="password" value={password} onChange={(e) => setPassword(e.target.value)} required />
        </div>
        {needMFA && (
          <div className="field">
            <label>双因素验证码 (6位)</label>
            <input className="input mono" value={totp} onChange={(e) => setTotp(e.target.value)} placeholder="123456" />
          </div>
        )}
        <button className="btn btn-primary btn-block" disabled={busy}>
          {busy ? '处理中...' : mode === 'register' ? '创建账号并进入' : '登录控制台'}
        </button>
        {(meta?.allow_registration || mode === 'register') && (
          <button
            type="button"
            className="btn btn-block"
            style={{ marginTop: 10 }}
            onClick={() => { setMode(mode === 'login' ? 'register' : 'login'); setErr(''); setNeedMFA(false) }}
          >
            {mode === 'login' ? '注册新账号' : '已有账号？返回登录'}
          </button>
        )}
      </form>
    </div>
  )
}

type TimelineItem =
  | { kind: 'msg'; ts: number; data: Message }
  | { kind: 'call'; ts: number; data: ToolCallRecord }

function ConsoleView({
  meta,
  device,
  models,
  selectedModelId,
  setSelectedModelId,
  sessions,
  activeSessionId,
  setActiveSessionId,
  messages,
  calls,
  agentBusy,
  memoryHint,
  refreshSessions,
  onJumpDevices,
  onJumpModels,
  flash,
}: {
  meta: Meta | null
  device: Device | null
  models: ModelProfile[]
  selectedModelId: string
  setSelectedModelId: (id: string) => void
  sessions: ChatSession[]
  activeSessionId: string
  setActiveSessionId: (id: string) => void
  messages: Message[]
  calls: ToolCallRecord[]
  agentBusy: { active: boolean; label: string }
  memoryHint: string
  refreshSessions: () => Promise<void>
  onJumpDevices: () => void
  onJumpModels: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const hasLLM = models.length > 0 || Boolean(meta?.llm_configured)
  const [mode, setMode] = useState<'chat' | 'tool'>(hasLLM ? 'chat' : 'tool')
  const [prompt, setPrompt] = useState('')
  const [tool, setTool] = useState('shell.exec')
  const [cmd, setCmd] = useState('git status')
  const [pathArg, setPathArg] = useState('')
  const [contentArg, setContentArg] = useState('')
  const [oldStr, setOldStr] = useState('')
  const [newStr, setNewStr] = useState('')
  const [pattern, setPattern] = useState('')
  const [openCalls, setOpenCalls] = useState<Record<string, boolean>>({})
  const endRef = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (hasLLM) setMode((m) => m)
  }, [hasLLM])

  const timeline = useMemo<TimelineItem[]>(() => {
    const items: TimelineItem[] = []
    for (const m of messages) {
      if (m.role === 'user' || (m.role === 'assistant' && m.content)) {
        items.push({ kind: 'msg', ts: m.created_at, data: m })
      }
    }
    for (const c of calls) {
      items.push({ kind: 'call', ts: c.created_at, data: c })
    }
    items.sort((a, b) => a.ts - b.ts)
    return items
  }, [messages, calls])

  useEffect(() => {
    endRef.current?.scrollIntoView({ behavior: 'smooth' })
  }, [timeline.length, agentBusy.active])

  if (!device) {
    return (
      <div className="scroll-body">
        <div className="hero-empty card">
          <div className="hero-badge"><IconMonitor size={24} /></div>
          <div className="hero-title">还没有已配对的 Windows 设备</div>
          <div className="muted">前往「设备」页一键生成配对码或下载已内置配对信息的安装版 .exe，双击即可自动完成部署并开机静默启动。</div>
          <div style={{ marginTop: 18 }}>
            <button className="btn btn-primary" onClick={onJumpDevices}>
              <IconPlus size={16} /> 去添加设备
            </button>
          </div>
        </div>
      </div>
    )
  }

  const ensureSession = async (): Promise<string> => {
    if (activeSessionId) return activeSessionId
    const cs = await api.createSession(device.id, `会话 · ${device.name}`)
    await refreshSessions()
    setActiveSessionId(cs.id)
    return cs.id
  }

  const submitChatText = async (text: string) => {
    const clean = text.trim()
    if (!clean) return
    try {
      const sid = await ensureSession()
      await api.postMessage(sid, clean, selectedModelId || undefined)
      setPrompt('')
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }

  const runDirectTool = async (e: React.FormEvent) => {
    e.preventDefault()
    let args: Record<string, unknown> = {}
    switch (tool) {
      case 'shell.exec':
        args = { command: cmd, ...(pathArg.trim() ? { cwd: pathArg.trim() } : {}) }
        break
      case 'fs.read':
        args = { path: pathArg.trim() }
        break
      case 'fs.list':
        args = { path: pathArg.trim(), max_depth: 2 }
        break
      case 'fs.write':
        args = { path: pathArg.trim(), content: contentArg }
        break
      case 'fs.edit':
        args = { path: pathArg.trim(), old_string: oldStr, new_string: newStr }
        break
      case 'search.glob':
      case 'search.grep':
        args = { pattern: pattern.trim(), ...(pathArg.trim() ? { path: pathArg.trim() } : {}) }
        break
    }
    try {
      const sid = await ensureSession()
      await api.runTool(sid, tool, args)
      flash(`已下发 ${tool}`)
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }

  const quickChips = [
    '帮我看看当前桌面有哪些文件和文件夹',
    '检查这台电脑的磁盘空间和内存占用',
    '查看 D:\\work 下的项目并总结 git 状态',
    '搜索当前目录里所有 TODO 注释',
  ]

  return (
    <div className="console-wrap">
      <div className="console-scroll">
        <div className="timeline">
          {/* Session & mode bar */}
          <div className="row-between">
            <div className="row">
              <select
                className="select"
                style={{ width: 'auto', minWidth: 150, padding: '5px 10px', fontSize: 12.5 }}
                value={activeSessionId}
                onChange={(e) => setActiveSessionId(e.target.value)}
              >
                {sessions.length === 0 && <option value="">新会话</option>}
                {sessions.map((s) => (
                  <option key={s.id} value={s.id}>{s.title}</option>
                ))}
              </select>
              <button
                className="btn btn-sm"
                onClick={async () => {
                  const cs = await api.createSession(device.id)
                  await refreshSessions()
                  setActiveSessionId(cs.id)
                }}
              >
                <IconPlus size={13} /> 新对话
              </button>
            </div>
            <div className="seg">
              <button className={mode === 'chat' ? 'active' : ''} onClick={() => setMode('chat')}>
                <IconSparkles size={12} /> AI 对话
              </button>
              <button className={mode === 'tool' ? 'active' : ''} onClick={() => setMode('tool')}>
                <IconTerminal size={12} /> 直连工具
              </button>
            </div>
          </div>

          {timeline.length === 0 && (
            <div className="hero-empty">
              <div className="hero-badge"><IconSparkles size={24} /></div>
              <div className="hero-title">随时远程指挥 {device.name}</div>
              <div className="muted mono">
                {device.os}/{device.arch} · {device.shell || 'powershell'} · 权限: {formatRoots(device.allowed_roots)}
              </div>
              {hasLLM ? (
                <div className="chip-grid">
                  {quickChips.map((q) => (
                    <button key={q} className="prompt-chip" onClick={() => { setMode('chat'); submitChatText(q) }}>
                      {q}
                    </button>
                  ))}
                </div>
              ) : (
                <div style={{ marginTop: 18 }}>
                  <button className="btn btn-primary btn-sm" onClick={onJumpModels}>
                    <IconCpu size={14} /> 配置 vLLM 模型开启 AI 对话
                  </button>
                </div>
              )}
            </div>
          )}

          {/* Chronological interleaved timeline */}
          {timeline.map((item) => {
            if (item.kind === 'msg') {
              const m = item.data
              if (m.role === 'user') {
                return (
                  <div key={m.id} className="chat-row chat-row-user">
                    <div className="msg-bubble msg-user">{m.content}</div>
                  </div>
                )
              }
              return (
                <div key={m.id} className="chat-row">
                  <div className="avatar avatar-ai"><IconSparkles size={14} /></div>
                  <div className="msg-bubble msg-assistant">
                    <Markdown text={m.content} />
                  </div>
                </div>
              )
            }
            const c = item.data
            const isRunning = c.status === 'running' || c.status === 'pending_approval' || c.status === 'queued'
            const expanded = openCalls[c.id] ?? isRunning
            const dur = c.finished_at && c.started_at ? `${((c.finished_at - c.started_at) / 1000).toFixed(2)}s` : ''
            const summary = formatToolSummary(c.tool, c.args)
            const argsDetail = formatToolArgsDetail(c.tool, c.args)
            return (
              <div key={c.id} className={`tool-card st-${c.status}`}>
                <div
                  className="row-between"
                  style={{ cursor: 'pointer' }}
                  onClick={() => setOpenCalls((prev) => ({ ...prev, [c.id]: !expanded }))}
                >
                  <div className="row">
                    <span className="mono" style={{ fontWeight: 700, fontSize: 12.5 }}>{c.tool}</span>
                    {c.tool.startsWith('mcp.') && <span className="pill pill-low">MCP</span>}
                    <span className={`pill pill-${c.risk_level}`}>{riskLabel[c.risk_level] || c.risk_level}</span>
                    <span
                      className={`pill ${
                        c.status === 'succeeded' ? 'pill-ok' : c.status === 'failed' || c.status === 'denied' ? 'pill-critical' : 'pill-low'
                      }`}
                    >
                      {statusLabel[c.status] || c.status}
                    </span>
                    {c.exit_code !== undefined && c.exit_code !== null && <span className="muted mono">exit {c.exit_code}</span>}
                    {dur && <span className="muted">{dur}</span>}
                  </div>
                  <div className="row">
                    {isRunning && (
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        onClick={(e) => {
                          e.stopPropagation()
                          api.cancelCall(activeSessionId, c.id).then(() => flash('已发送终止信号')).catch(() => {})
                        }}
                      >
                        <IconStop size={12} /> 终止
                      </button>
                    )}
                    {c.output_text && (
                      <button
                        type="button"
                        className="btn btn-sm"
                        title="复制输出"
                        onClick={(e) => {
                          e.stopPropagation()
                          navigator.clipboard?.writeText(c.output_text)
                          flash('已复制输出')
                        }}
                      >
                        <IconCopy size={12} />
                      </button>
                    )}
                    <IconChevron size={15} open={expanded} />
                  </div>
                </div>
                {!expanded && summary && (
                  <div className="tool-summary" title={summary}>{summary}</div>
                )}
                {expanded && (
                  <>
                    {argsDetail && (
                      <>
                        <div className="tool-label-sm">
                          <span>{c.tool === 'shell.exec' ? '执行命令' : '调用参数'}</span>
                          <button
                            type="button"
                            className="md-copy-btn"
                            onClick={(e) => {
                              e.stopPropagation()
                              navigator.clipboard?.writeText(argsDetail)
                              flash('已复制参数')
                            }}
                          >
                            <IconCopy size={11} /> 复制
                          </button>
                        </div>
                        <pre className="tool-args-pre">{argsDetail}</pre>
                      </>
                    )}
                    {c.error_text && <div className="alert alert-err" style={{ marginTop: 8, marginBottom: 0 }}>{c.error_text}</div>}
                    {c.output_text && (
                      <>
                        <div className="tool-label-sm"><span>输出结果</span></div>
                        {renderOutputPretty(c.tool, c.output_text)}
                      </>
                    )}
                  </>
                )}
              </div>
            )
          })}

          {memoryHint && (
            <div className="mem-hint">
              <IconBrain size={13} /> {memoryHint}
            </div>
          )}

          {agentBusy.active && (
            <div className="thinking">
              <span className="dots"><i /><i /><i /></span>
              <span>{agentBusy.label} 正在思考与执行...</span>
            </div>
          )}
          <div ref={endRef} />
        </div>
      </div>

      {/* Bottom floating composer */}
      <div className="composer-dock">
        {mode === 'chat' ? (
          <form
            className="composer-box"
            onSubmit={(e) => { e.preventDefault(); submitChatText(prompt) }}
          >
            {!hasLLM && (
              <div className="alert alert-info" style={{ marginBottom: 8, padding: '7px 10px', fontSize: 12 }}>
                尚未配置模型，请先去{' '}
                <button type="button" className="btn btn-sm" style={{ padding: '2px 8px' }} onClick={onJumpModels}>
                  模型管理
                </button>{' '}
                添加 vLLM 接口，或切换到「直连工具」。
              </div>
            )}
            <textarea
              className="composer-input"
              placeholder={device.status !== 'online' ? '设备离线，请先启动电脑端 agentd...' : '描述你想在远程电脑上执行的任务（Enter 发送，Shift+Enter 换行）...'}
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !e.shiftKey) {
                  e.preventDefault()
                  submitChatText(prompt)
                }
              }}
            />
            <div className="row-between" style={{ marginTop: 4 }}>
              <div className="row">
                {models.length > 0 && (
                  <select
                    className="select mono"
                    style={{ width: 'auto', maxWidth: 220, padding: '4px 8px', fontSize: 11.5, borderRadius: 8 }}
                    value={selectedModelId}
                    onChange={(e) => setSelectedModelId(e.target.value)}
                  >
                    {models.map((m) => (
                      <option key={m.id} value={m.id}>{m.name}</option>
                    ))}
                  </select>
                )}
                {models.length === 0 && meta?.llm_configured && (
                  <span className="pill pill-low mono">{meta.llm_model}</span>
                )}
              </div>
              <button className="btn btn-primary btn-sm" disabled={!prompt.trim() || device.status !== 'online'}>
                <IconSend size={13} /> 发送
              </button>
            </div>
          </form>
        ) : (
          <form className="composer-box" onSubmit={runDirectTool}>
            <div className="row" style={{ marginBottom: 8 }}>
              <select className="select mono" style={{ width: 'auto', padding: '5px 9px', fontSize: 12.5 }} value={tool} onChange={(e) => setTool(e.target.value)}>
                <option value="shell.exec">shell.exec</option>
                <option value="fs.list">fs.list</option>
                <option value="fs.read">fs.read</option>
                <option value="fs.write">fs.write</option>
                <option value="fs.edit">fs.edit</option>
                <option value="search.glob">search.glob</option>
                <option value="search.grep">search.grep</option>
              </select>
              <span className="muted mono">范围: {formatRoots(device.allowed_roots)}</span>
            </div>
            {tool === 'shell.exec' && (
              <div className="grid-2">
                <input className="input mono" placeholder="命令，例如: git status" value={cmd} onChange={(e) => setCmd(e.target.value)} required />
                <input className="input mono" placeholder="工作目录（可选）" value={pathArg} onChange={(e) => setPathArg(e.target.value)} />
              </div>
            )}
            {(tool === 'fs.read' || tool === 'fs.list') && (
              <input className="input mono" placeholder={tool === 'fs.list' ? '目录路径（留空为默认目录）' : '文件路径'} value={pathArg} onChange={(e) => setPathArg(e.target.value)} />
            )}
            {tool === 'fs.write' && (
              <div className="stack">
                <input className="input mono" placeholder="文件路径" value={pathArg} onChange={(e) => setPathArg(e.target.value)} required />
                <textarea className="textarea" style={{ minHeight: 54 }} placeholder="文件内容" value={contentArg} onChange={(e) => setContentArg(e.target.value)} />
              </div>
            )}
            {tool === 'fs.edit' && (
              <div className="stack">
                <input className="input mono" placeholder="文件路径" value={pathArg} onChange={(e) => setPathArg(e.target.value)} required />
                <div className="grid-2">
                  <input className="input mono" placeholder="old_string" value={oldStr} onChange={(e) => setOldStr(e.target.value)} required />
                  <input className="input mono" placeholder="new_string" value={newStr} onChange={(e) => setNewStr(e.target.value)} required />
                </div>
              </div>
            )}
            {(tool === 'search.glob' || tool === 'search.grep') && (
              <div className="grid-2">
                <input className="input mono" placeholder={tool === 'search.glob' ? '**/*.go' : '搜索关键字或正则'} value={pattern} onChange={(e) => setPattern(e.target.value)} required />
                <input className="input mono" placeholder="目录（可选）" value={pathArg} onChange={(e) => setPathArg(e.target.value)} />
              </div>
            )}
            <div className="row-between" style={{ marginTop: 8 }}>
              <span className="muted">{device.status !== 'online' ? '⚠ 设备离线' : `Shell: ${device.shell || 'powershell'}`}</span>
              <button className="btn btn-primary btn-sm" disabled={device.status !== 'online'}>
                <IconSend size={13} /> 下发执行
              </button>
            </div>
          </form>
        )}
      </div>
    </div>
  )
}

function DevicesView({
  devices,
  refreshDevices,
  onSelectDevice,
  flash,
}: {
  devices: Device[]
  refreshDevices: () => Promise<void>
  onSelectDevice: (id: string) => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [showPair, setShowPair] = useState(false)
  const [pairName, setPairName] = useState('我的 Windows 电脑')
  const [allowAll, setAllowAll] = useState(true)
  const [pairRoot, setPairRoot] = useState('D:\\work')
  const [pairRes, setPairRes] = useState<PairCodeResponse | null>(null)
  const [editing, setEditing] = useState<Device | null>(null)

  const createPair = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      const roots = allowAll
        ? ['*']
        : pairRoot.split('\n').map((s) => s.trim()).filter(Boolean)
      const res = await api.createPairCode(pairName, roots)
      setPairRes(res)
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }

  return (
    <div style={{ maxWidth: 960, margin: '0 auto' }}>
      <div className="row-between" style={{ marginBottom: 14 }}>
        <div>
          <h2 style={{ margin: 0, fontSize: 19 }}>设备管理</h2>
          <div className="muted">添加设备默认允许全部文件夹（*），并支持直接下载内置配对码的一键安装版 .exe</div>
        </div>
        <button
          className="btn btn-primary"
          onClick={() => { setPairRes(null); setAllowAll(true); setShowPair(true) }}
        >
          <IconPlus size={15} /> 添加设备
        </button>
      </div>

      <div className="grid-2">
        {devices.map((d) => (
          <div key={d.id} className="card">
            <div className="row-between">
              <div className="row">
                <span className={`dot ${d.paused ? 'dot-paused' : d.status === 'online' ? 'dot-online' : 'dot-offline'}`} />
                <strong style={{ fontSize: 15 }}>{d.name}</strong>
                {d.my_role && <span className="pill">{d.my_role}</span>}
              </div>
              <span className="muted">{d.paused ? '已急停' : d.status === 'online' ? '在线' : '离线'}</span>
            </div>
            <div className="muted mono" style={{ marginTop: 8 }}>
              {d.hostname || '—'} · {d.os}/{d.arch} · {d.shell || '—'} · v{d.version || '—'}
            </div>
            <div className="muted mono" style={{ marginTop: 4, wordBreak: 'break-all' }}>
              目录: {formatRoots(d.allowed_roots)}
            </div>
            <div className="muted" style={{ marginTop: 4 }}>最近心跳: {formatTime(d.last_seen_at)}</div>
            <div className="row" style={{ marginTop: 12 }}>
              <button className="btn btn-primary btn-sm" onClick={() => onSelectDevice(d.id)}>进入对话</button>
              {d.my_role === 'owner' && (
                <button className="btn btn-sm" onClick={() => setEditing(d)}>策略与共享</button>
              )}
              {d.my_role === 'owner' && (
                <button
                  className="btn btn-danger btn-sm"
                  onClick={async () => {
                    if (!confirm(`确定永久吊销设备 "${d.name}"？吊销后本机 Token 立即失效。`)) return
                    await api.revokeDevice(d.id)
                    flash('设备已吊销')
                    await refreshDevices()
                  }}
                >
                  吊销
                </button>
              )}
            </div>
          </div>
        ))}
      </div>

      {showPair && (
        <div className="modal-mask" onClick={() => setShowPair(false)}>
          <div className="modal" onClick={(e) => e.stopPropagation()}>
            <div className="row-between" style={{ marginBottom: 14 }}>
              <strong style={{ fontSize: 16 }}>添加新设备（一键安装 / 配对码）</strong>
              <button className="btn btn-sm" onClick={() => setShowPair(false)}><IconX size={14} /></button>
            </div>
            {!pairRes ? (
              <form onSubmit={createPair}>
                <div className="field">
                  <label>设备备注名称</label>
                  <input className="input" value={pairName} onChange={(e) => setPairName(e.target.value)} required />
                </div>
                <label className="toggle" style={{ marginBottom: 10 }}>
                  <span>允许访问所有文件夹和盘符（推荐，默认 <code>*</code>）</span>
                  <input type="checkbox" checked={allowAll} onChange={(e) => setAllowAll(e.target.checked)} />
                </label>
                {!allowAll && (
                  <div className="field">
                    <label>指定允许访问的目录（每行一个）</label>
                    <textarea className="textarea" value={pairRoot} onChange={(e) => setPairRoot(e.target.value)} />
                  </div>
                )}
                <button className="btn btn-primary btn-block">生成配对码与一键安装包</button>
              </form>
            ) : (
              <div className="stack">
                <div className="dl-card">
                  <div style={{ fontWeight: 700, fontSize: 14, marginBottom: 6 }}>一键部署客户端（已内置配对码与服务端地址）</div>
                  <div className="muted" style={{ marginBottom: 12 }}>
                    下载后在目标 Windows 电脑<strong>直接双击运行</strong>，自动安装至 <code>%LOCALAPPDATA%\Programs\remote-agent</code>、写入用户 <strong>PATH</strong>、完成配对并配置<strong>开机后台静默自启</strong>。
                  </div>
                  <div className="row">
                    {pairRes.installer_available && (
                      <a className="btn btn-primary" href={pairRes.download_url} download>
                        <IconDownload size={15} /> 下载一键安装版 (.exe)
                      </a>
                    )}
                    <a className="btn" href={pairRes.download_ps1_url} download>
                      <IconDownload size={14} /> 下载脚本版 (.ps1)
                    </a>
                  </div>
                  {pairRes.installer_available && (
                    <div className="muted" style={{ marginTop: 8 }}>
                      提示：未签名自建程序首次双击若出现 SmartScreen 提示，点「更多信息 → 仍要运行」即可。
                    </div>
                  )}
                </div>

                <div className="pair-code mono">{pairRes.code}</div>
                <div className="muted" style={{ textAlign: 'center' }}>
                  有效期至 {formatTime(pairRes.expires_at)} · 目录权限：{formatRoots(pairRes.allowed_roots)}
                </div>
                <div className="muted">或手动在 Windows PowerShell 执行：</div>
                <pre className="code-block">{pairRes.pair_command}</pre>
                <div className="row">
                  <button
                    className="btn btn-sm"
                    onClick={() => { navigator.clipboard?.writeText(pairRes.pair_command); flash('已复制配对命令') }}
                  >
                    <IconCopy size={13} /> 复制命令
                  </button>
                  <button className="btn btn-primary btn-sm" onClick={() => { setShowPair(false); refreshDevices() }}>
                    完成并刷新列表
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      )}

      {editing && (
        <DeviceSettingsModal
          device={editing}
          onClose={() => setEditing(null)}
          onSaved={async () => { setEditing(null); await refreshDevices(); flash('设备配置已下发') }}
          flash={flash}
        />
      )}
    </div>
  )
}

function DeviceSettingsModal({
  device,
  onClose,
  onSaved,
  flash,
}: {
  device: Device
  onClose: () => void
  onSaved: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [name, setName] = useState(device.name)
  const [rootsText, setRootsText] = useState((device.allowed_roots || ['*']).join('\n'))
  const [policy, setPolicy] = useState<DevicePolicy>({
    ...device.policy,
    full_control: Boolean(device.policy?.full_control),
  })
  const [grants, setGrants] = useState<DeviceGrant[]>([])
  const [grantUser, setGrantUser] = useState('')
  const [grantRole, setGrantRole] = useState<DeviceRole>('operator')

  useEffect(() => {
    api.listGrants(device.id).then(setGrants).catch(() => {})
  }, [device.id])

  const save = async () => {
    try {
      const roots = rootsText.split('\n').map((s) => s.trim()).filter(Boolean)
      await api.updateDevice(device.id, { name, allowed_roots: roots.length ? roots : ['*'], policy })
      onSaved()
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }

  const addGrant = async () => {
    if (!grantUser.trim()) return
    try {
      await api.upsertGrant(device.id, grantUser.trim(), grantRole)
      setGrantUser('')
      setGrants(await api.listGrants(device.id))
      flash('已更新协作权限')
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }

  return (
    <div className="modal-mask" onClick={onClose}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <div className="row-between" style={{ marginBottom: 12 }}>
          <strong style={{ fontSize: 16 }}>设备策略与多人共享</strong>
          <button className="btn btn-sm" onClick={onClose}><IconX size={14} /></button>
        </div>

        <div className="field">
          <label>设备名称</label>
          <input className="input" value={name} onChange={(e) => setName(e.target.value)} />
        </div>
        <div className="field">
          <label>允许工作目录（每行一个，填 <code>*</code> 表示允许全部文件夹/盘符）</label>
          <textarea className="textarea" value={rootsText} onChange={(e) => setRootsText(e.target.value)} />
        </div>

        <div className="danger-box">
          <label className="toggle" style={{ padding: '4px 0', borderBottom: 'none' }}>
            <div>
              <div style={{ fontWeight: 700, color: '#fecdd3', display: 'flex', alignItems: 'center', gap: 6 }}>
                <IconAlert size={15} /> 完全控制模式（危险任务无需授权）
              </div>
              <div className="muted" style={{ color: '#fda4af', marginTop: 3 }}>
                开启后，包括删除、安装、强推、敏感文件等所有高危/致命操作都会直接执行，不再弹出远程或本机审批（暂停急停与目录白名单仍然生效）
              </div>
            </div>
            <input
              type="checkbox"
              style={{ accentColor: '#fb7185', width: 20, height: 20, flexShrink: 0 }}
              checked={Boolean(policy.full_control)}
              onChange={(e) => setPolicy({ ...policy, full_control: e.target.checked })}
            />
          </label>
        </div>

        <div className={`card ${policy.full_control ? 'dimmed' : ''}`} style={{ padding: '6px 12px' }}>
          <label className="toggle">
            <span>自动放行只读操作（read / list / grep / glob）</span>
            <input type="checkbox" checked={policy.auto_approve_read} onChange={(e) => setPolicy({ ...policy, auto_approve_read: e.target.checked })} />
          </label>
          <label className="toggle">
            <span>自动放行工作区写/改文件</span>
            <input type="checkbox" checked={policy.auto_approve_write} onChange={(e) => setPolicy({ ...policy, auto_approve_write: e.target.checked })} />
          </label>
          <label className="toggle">
            <span>自动放行普通 Shell 命令（高危仍需审批）</span>
            <input type="checkbox" checked={policy.auto_approve_shell} onChange={(e) => setPolicy({ ...policy, auto_approve_shell: e.target.checked })} />
          </label>
          <label className="toggle">
            <span>高危操作仅限 Windows 本机托盘确认</span>
            <input type="checkbox" checked={policy.require_local_high_risk} onChange={(e) => setPolicy({ ...policy, require_local_high_risk: e.target.checked })} />
          </label>
        </div>
        {policy.full_control && (
          <div className="muted" style={{ marginTop: -6, marginBottom: 10 }}>
            完全控制已开启，上述分级审批策略将被跳过。
          </div>
        )}

        <button className="btn btn-primary btn-block" onClick={save}>保存并实时推送到设备</button>

        <div style={{ marginTop: 18 }}>
          <div style={{ fontSize: 13, fontWeight: 600, marginBottom: 8 }}>多人共享授权（device_grants）</div>
          <div className="row" style={{ marginBottom: 10 }}>
            <input className="input" style={{ flex: 1, minWidth: 120 }} placeholder="同事用户名" value={grantUser} onChange={(e) => setGrantUser(e.target.value)} />
            <select className="select" style={{ width: 110 }} value={grantRole} onChange={(e) => setGrantRole(e.target.value as DeviceRole)}>
              <option value="viewer">viewer</option>
              <option value="operator">operator</option>
              <option value="owner">owner</option>
            </select>
            <button className="btn btn-sm" onClick={addGrant}>授权</button>
          </div>
          {grants.map((g) => (
            <div key={g.user_id} className="row-between" style={{ padding: '6px 0', borderBottom: '1px solid var(--border)' }}>
              <span className="muted"><strong style={{ color: 'var(--text)' }}>{g.username}</strong> · {g.role}</span>
              <button className="btn btn-danger btn-sm" onClick={async () => { await api.deleteGrant(device.id, g.user_id); setGrants(await api.listGrants(device.id)) }}>移除</button>
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}

function ApprovalBanner({
  approval,
  count,
  onDecide,
  onViewAll,
}: {
  approval: Approval
  count: number
  onDecide: (id: string, decision: 'approved' | 'denied') => void
  onViewAll: () => void
}) {
  return (
    <div className="approval-banner">
      <div className="row-between" style={{ marginBottom: 6 }}>
        <div className="row">
          <span className={`pill pill-${approval.risk_level}`}>{riskLabel[approval.risk_level]}</span>
          <strong style={{ fontSize: 13 }}>{approval.device_name || '设备'} · {approval.tool}</strong>
        </div>
        {count > 1 && <button className="btn btn-sm" onClick={onViewAll}>共 {count} 条</button>}
      </div>
      <div className="muted mono" style={{ maxHeight: 54, overflow: 'hidden', wordBreak: 'break-all' }}>
        {JSON.stringify(approval.args)}
      </div>
      <div className="row" style={{ marginTop: 10 }}>
        {approval.require_local ? (
          <span className="muted">⚠ 此设备已设为仅限 Windows 本机托盘批准</span>
        ) : (
          <button className="btn btn-ok btn-sm" onClick={() => onDecide(approval.id, 'approved')}>
            <IconCheck size={14} /> 同意执行
          </button>
        )}
        <button className="btn btn-danger btn-sm" onClick={() => onDecide(approval.id, 'denied')}>
          <IconX size={14} /> 拒绝
        </button>
      </div>
    </div>
  )
}

function ApprovalsView({ approvals, onDecide }: { approvals: Approval[]; onDecide: (id: string, decision: 'approved' | 'denied') => void }) {
  return (
    <div style={{ maxWidth: 880, margin: '0 auto' }}>
      <h2 style={{ margin: '0 0 14px', fontSize: 19 }}>审批中心</h2>
      {approvals.length === 0 && <div className="card muted">暂无审批记录。</div>}
      {approvals.map((a) => (
        <div key={a.id} className="card">
          <div className="row-between">
            <div className="row">
              <span className={`pill pill-${a.risk_level}`}>{riskLabel[a.risk_level]}</span>
              <strong className="mono">{a.tool}</strong>
              <span className="muted">{a.device_name}</span>
            </div>
            <span className={`pill ${a.state === 'approved' ? 'pill-ok' : a.state === 'pending' ? 'pill-medium' : 'pill-critical'}`}>{a.state}</span>
          </div>
          <div className="muted" style={{ marginTop: 6 }}>发起人: {a.requester_name || a.requested_by} · 原因: {a.reason} · 过期: {formatTime(a.expires_at)}</div>
          <pre className="code-block">{JSON.stringify(a.args, null, 2)}</pre>
          {a.state === 'pending' ? (
            <div className="row" style={{ marginTop: 10 }}>
              {a.require_local ? (
                <span className="muted">⚠ 仅限本机 Windows 托盘确认批准</span>
              ) : (
                <button className="btn btn-ok btn-sm" onClick={() => onDecide(a.id, 'approved')}><IconCheck size={14} /> 批准执行</button>
              )}
              <button className="btn btn-danger btn-sm" onClick={() => onDecide(a.id, 'denied')}><IconX size={14} /> 拒绝</button>
            </div>
          ) : (
            <div className="muted" style={{ marginTop: 8 }}>裁决: {a.decided_by || 'system'} ({a.decided_channel}) · {formatTime(a.decided_at || 0)}</div>
          )}
        </div>
      ))}
    </div>
  )
}

function AuditView({ devices, audit, setAudit }: { devices: Device[]; audit: ToolCallRecord[]; setAudit: (list: ToolCallRecord[]) => void }) {
  const [devId, setDevId] = useState('')
  const [status, setStatus] = useState('')

  const load = useCallback(() => {
    api.listAudit({ device_id: devId, status, limit: 80 }).then(setAudit).catch(() => {})
  }, [devId, status, setAudit])

  useEffect(() => { load() }, [load])

  return (
    <div style={{ maxWidth: 1080, margin: '0 auto' }}>
      <div className="row-between" style={{ marginBottom: 14 }}>
        <h2 style={{ margin: 0, fontSize: 19 }}>操作审计日志</h2>
        <div className="row">
          <select className="select" style={{ width: 'auto' }} value={devId} onChange={(e) => setDevId(e.target.value)}>
            <option value="">全部设备</option>
            {devices.map((d) => <option key={d.id} value={d.id}>{d.name}</option>)}
          </select>
          <select className="select" style={{ width: 'auto' }} value={status} onChange={(e) => setStatus(e.target.value)}>
            <option value="">全部状态</option>
            <option value="succeeded">成功</option>
            <option value="failed">失败</option>
            <option value="denied">已拒绝</option>
            <option value="cancelled">已终止</option>
          </select>
          <button className="btn btn-sm" onClick={load}>刷新</button>
        </div>
      </div>
      <div className="card table-wrap" style={{ padding: 0 }}>
        <table>
          <thead>
            <tr><th>时间</th><th>用户</th><th>设备</th><th>工具</th><th>风险</th><th>状态</th><th>参数摘要</th></tr>
          </thead>
          <tbody>
            {audit.length === 0 && <tr><td colSpan={7} className="muted" style={{ textAlign: 'center', padding: 20 }}>暂无记录</td></tr>}
            {audit.map((r) => (
              <tr key={r.id}>
                <td style={{ whiteSpace: 'nowrap' }}>{formatTime(r.created_at)}</td>
                <td>{r.username || r.user_id}</td>
                <td>{r.device_name || r.device_id}</td>
                <td className="mono">{r.tool}</td>
                <td><span className={`pill pill-${r.risk_level}`}>{riskLabel[r.risk_level] || r.risk_level}</span></td>
                <td>{statusLabel[r.status] || r.status}</td>
                <td className="mono" style={{ maxWidth: 320, wordBreak: 'break-all' }}>{JSON.stringify(r.args)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  )
}

function SettingsView({
  user,
  onUserChange,
  onLogout,
  flash,
}: {
  user: User
  onUserChange: (u: User) => void
  onLogout: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [secret, setSecret] = useState('')
  const [uri, setUri] = useState('')
  const [code, setCode] = useState('')
  const [users, setUsers] = useState<User[]>([])
  const [newUser, setNewUser] = useState({ username: '', display_name: '', password: '', role: 'user' as 'user' | 'admin' })

  useEffect(() => {
    if (user.role === 'admin') api.listUsers().then(setUsers).catch(() => {})
  }, [user.role])

  return (
    <div style={{ maxWidth: 720, margin: '0 auto' }}>
      <h2 style={{ margin: '0 0 14px', fontSize: 19 }}>账户与安全设置</h2>

      <div className="card">
        <div className="row-between">
          <div>
            <strong>{user.display_name}</strong>
            <div className="muted">@{user.username} · {user.role === 'admin' ? '管理员' : '普通成员'}</div>
          </div>
          <button className="btn btn-danger btn-sm" onClick={onLogout}>退出登录</button>
        </div>
      </div>

      <div className="card">
        <div className="row-between" style={{ marginBottom: 8 }}>
          <strong>双因素认证 (TOTP / 2FA)</strong>
          <span className={`pill ${user.totp_enabled ? 'pill-ok' : ''}`}>{user.totp_enabled ? '已启用' : '未启用'}</span>
        </div>
        {!user.totp_enabled ? (
          !secret ? (
            <button className="btn btn-primary btn-sm" onClick={async () => { const res = await api.mfaSetup(); setSecret(res.secret); setUri(res.uri) }}>
              初始化 2FA 密钥
            </button>
          ) : (
            <div className="stack">
              <div className="muted">在 Authenticator App 中添加密钥：</div>
              <pre className="code-block">{secret}{'\n'}{uri}</pre>
              <div className="row">
                <input className="input mono" style={{ maxWidth: 160 }} placeholder="6位验证码" value={code} onChange={(e) => setCode(e.target.value)} />
                <button
                  className="btn btn-primary btn-sm"
                  onClick={async () => {
                    try {
                      await api.mfaEnable(code)
                      onUserChange({ ...user, totp_enabled: true })
                      setSecret('')
                      setCode('')
                      flash('2FA 已启用')
                    } catch (err) {
                      flash((err as Error).message, 'err')
                    }
                  }}
                >
                  确认启用
                </button>
              </div>
            </div>
          )
        ) : (
          <div className="row">
            <input className="input mono" style={{ maxWidth: 160 }} placeholder="输入验证码关闭" value={code} onChange={(e) => setCode(e.target.value)} />
            <button
              className="btn btn-danger btn-sm"
              onClick={async () => {
                try {
                  await api.mfaDisable(code)
                  onUserChange({ ...user, totp_enabled: false })
                  setCode('')
                  flash('2FA 已关闭')
                } catch (err) {
                  flash((err as Error).message, 'err')
                }
              }}
            >
              关闭 2FA
            </button>
          </div>
        )}
      </div>

      {user.role === 'admin' && (
        <div className="card">
          <div style={{ fontWeight: 600, marginBottom: 10 }}>团队成员管理（管理员）</div>
          <div className="grid-2" style={{ marginBottom: 10 }}>
            <input className="input" placeholder="用户名" value={newUser.username} onChange={(e) => setNewUser({ ...newUser, username: e.target.value })} />
            <input className="input" placeholder="昵称" value={newUser.display_name} onChange={(e) => setNewUser({ ...newUser, display_name: e.target.value })} />
            <input className="input" type="password" placeholder="初始密码（至少6位）" value={newUser.password} onChange={(e) => setNewUser({ ...newUser, password: e.target.value })} />
            <select className="select" value={newUser.role} onChange={(e) => setNewUser({ ...newUser, role: e.target.value as 'user' | 'admin' })}>
              <option value="user">普通成员</option>
              <option value="admin">管理员</option>
            </select>
          </div>
          <button
            className="btn btn-primary btn-sm"
            onClick={async () => {
              try {
                await api.createUser(newUser.username, newUser.display_name, newUser.password, newUser.role)
                setNewUser({ username: '', display_name: '', password: '', role: 'user' })
                setUsers(await api.listUsers())
                flash('成员已创建')
              } catch (err) {
                flash((err as Error).message, 'err')
              }
            }}
          >
            创建成员账号
          </button>
          <div style={{ marginTop: 12 }}>
            {users.map((u) => (
              <div key={u.id} className="row-between" style={{ padding: '7px 0', borderBottom: '1px solid var(--border)' }}>
                <span style={{ fontSize: 13 }}><strong>{u.display_name}</strong> <span className="muted">@{u.username}</span></span>
                <span className="pill">{u.role}</span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}
