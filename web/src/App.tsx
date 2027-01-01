import { chooseRestoredId, chooseRestoredModel, readUiPrefs, writeUiPrefs } from './uiState'
import { applySessionRunning, mergeSessionList, readSessionRunning, recordSessionRunning, type SessionRunningOverride } from './sessionStatus'
import { analysisDraft } from './terminalSelection'
import { inventoryState } from './inventoryState'
import { RemoteFileContext, RemoteExtraFiles } from './RemoteFileCards'
import { extractRemoteFileRefs } from './deviceFiles'
import { Projects } from './Projects'
import { SourceLink } from './SourceLink'
import { Choice, choiceItems } from './Choice'
import { TaskCenter } from './TaskCenter'
import { connectEvents } from './events'
import { useHistory } from './useHistory'
import { VirtualList, ToolOutput } from './VirtualList'
import { usageText } from './stream'
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { api, ApiError } from './api'
import {
  IconAlert,
  IconArrowUp,
  IconBrain,
  IconCamera,
  IconChat,
  IconCheck,
  IconChevron,
  IconCopy,
  IconCpu,
  IconDownload,
  IconExternal,
  IconEye,
  IconFile,
  IconFolder,
  IconGrid,
  IconImage,
  IconKey,
  IconList,
  IconLogout,
  IconMenu,
  IconMonitor,
  IconMouse,
  IconMoon,
  IconPaperclip,
  IconPlug,
  IconPlus,
  IconRefresh,
  IconSearch,
  IconSend,
  IconSettings,
  IconShield,
  IconSidebar,
  IconStop,
  IconSun,
  IconTerminal,
  IconTrash,
  IconUpload,
  IconX,
} from './Icons'
import { AgentExtensionsView } from './AgentExtensionsView'
import {
  AttachmentGallery,
  AttachmentTray,
  ImageLightbox,
  formatBytes,
  type PendingAttachment,
} from './Attachments'
import { Markdown } from './Markdown'
import { ModelsView } from './ModelsView'
import { ExecutionSettings } from './ExecutionSettings'
import { ProjectFiles } from './ProjectFiles'
import { ProjectGit } from './ProjectGit'
import { FilesView } from './FilesView'
import { BatchExecModal, ReleaseHistoryModal } from './DeviceOps'
import { ScreenControlModal } from './ScreenControlModal'
import { WeixinSettings } from './WeixinSettings'
import { AlertsSettings } from './AlertsSettings'
import { saveBlobDownload } from './toolRunner'
import { describeToolCall, extractToolDiff, formatToolDuration } from './toolDisplay'
import { ToolIcon } from './ToolIcon'
import { nextClientVersion } from './releaseVersion'
import {
  attachmentCountOf,
  isSlashCommandPrompt,
  normalizeLiveInputMode,
  pendingInputModeLabel,
  pendingInputStatusLabel,
} from './liveInput'
import type {
  AgentRelease,
  AgentReleases,
  Approval,
  Attachment,
  AutoBuildResult,
  ChatSession,
  Device,
  DeviceGrant,
  DevicePolicy,
  DeviceRole,
  InputGrant,
  LiveInputMode,
  Message,
  Meta,
  ModelProfile,
  PairCodeResponse,
  ScreenPreview,
  SSHInstallResult,
  ToolCallRecord,
  User,
} from './types'

type Tab = 'console' | 'native' | 'files' | 'devices' | 'models' | 'agent' | 'approvals' | 'audit' | 'settings'
type Theme = 'dark' | 'light'

const formatTime = (ms: number) => (ms ? new Date(ms).toLocaleString('zh-CN', { hour12: false }) : '—')
const formatClock = (ms: number) =>
  ms ? new Date(ms).toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit' }) : ''

function SessionStatusIcon({ running }: { running?: boolean }) {
  return running
    ? <span className="session-spinner" role="status" aria-label="进行中" title="进行中" />
    : <IconChat size={14} />
}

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

const B64_RUN_RE = /[A-Za-z0-9+/]{400,}={0,2}/g

function redactLongBase64(s: string): string {
  return s.replace(B64_RUN_RE, (m) => `<base64 数据已折叠，共 ${m.length} 字符>`)
}

function formatRoots(roots?: string[]) {
  if (!roots || roots.length === 0 || (roots.length === 1 && roots[0] === '*')) {
    return '全部盘符与目录 (*)'
  }
  return roots.join(', ')
}

function formatToolSummary(tool: string, args: Record<string, unknown> | undefined): string {
  if (!args || typeof args !== 'object') return ''
  if (tool === 'shell.exec') {
    const raw = typeof args.command === 'string' ? args.command : ''
    const cmd = redactLongBase64(raw).replace(/\s+/g, ' ').trim()
    const cwd = typeof args.cwd === 'string' && args.cwd ? `  @ ${args.cwd}` : ''
    return cmd ? `$ ${cmd}${cwd}` : ''
  }
  if (tool === 'fs.read' || tool === 'fs.write' || tool === 'fs.write_base64' || tool === 'fs.edit' || tool === 'fs.list') {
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
  const cleanArgs: Record<string, unknown> = { ...args }
  if (typeof cleanArgs.content_base64 === 'string') {
    cleanArgs.content_base64 = `<base64 · ${cleanArgs.content_base64.length} 字符>`
  }
  const entries = Object.entries(cleanArgs)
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
    return redactLongBase64(`${header}${args.command}`)
  }
  const cleanArgs: Record<string, unknown> = { ...args }
  if (typeof cleanArgs.content_base64 === 'string') {
    cleanArgs.content_base64 = `<base64 已省略，共 ${cleanArgs.content_base64.length} 字符>`
  }
  return redactLongBase64(JSON.stringify(cleanArgs, null, 2))
}

function renderOutputPretty(tool: string, text: string) {
  if (!text) return null
  const diff = extractToolDiff(tool, text)
  if (diff) {
    return (
      <pre className="code-block tool-diff-pre">
        {diff.lines.map((line, i) => (
          <span key={i} className={`diff-line diff-${line.kind}`}>
            {line.text || ' '}
          </span>
        ))}
      </pre>
    )
  }
  if (tool === 'shell.exec') {
    try {
      const obj = JSON.parse(text) as { stdout?: unknown; stderr?: unknown }
      const stdout = typeof obj?.stdout === 'string' ? obj.stdout : ''
      const stderr = typeof obj?.stderr === 'string' ? obj.stderr : ''
      if (typeof obj?.stdout === 'string' || typeof obj?.stderr === 'string') {
        return (
          <pre className="code-block">
            {stdout}
            {stderr ? `${stdout ? '\n' : ''}[stderr]\n${stderr}` : ''}
          </pre>
        )
      }
    } catch {
      // live raw chunk stream
    }
  }
  if (tool === 'screen.capture') {
    try {
      const obj = JSON.parse(text) as ScreenPreview
      if (obj.width) {
        return (
          <div className="tool-screen-summary">
            <a href={obj.url} target="_blank" rel="noreferrer" className="tool-screen-thumb">
              <img src={obj.thumb_url || obj.url} alt={`${obj.device_name} 屏幕截图`} />
            </a>
            <div className="mono muted">
              {obj.width}×{obj.height} · {formatBytes(obj.bytes)} · {formatTime(obj.captured_at)}
            </div>
          </div>
        )
      }
    } catch {
      // fall through
    }
  }
  return <pre className="code-block">{redactLongBase64(text)}</pre>
}

function BrandMark({ size }: { size?: number }) {
  return <img src="/icon.svg" width={size} height={size} alt="" aria-hidden="true" />
}

function readInitialTheme(): Theme {
  try {
    const saved = localStorage.getItem('ra_theme_v2')
    if (saved === 'light' || saved === 'dark') return saved
  } catch {
    // ignore
  }
  return 'light'
}

export default function App() {
  const [meta, setMeta] = useState<Meta | null>(null)
  const [user, setUser] = useState<User | null>(null)
  const [booting, setBooting] = useState(true)
  const [approvalTarget, setApprovalTarget] = useState(() => new URLSearchParams(location.hash.slice(1)).get('approval'))
  const [tab, setTab] = useState<Tab>(approvalTarget ? 'approvals' : 'console')
  const [visitedAgent, setVisitedAgent] = useState('')
  const [expandAgentNav, setExpandAgentNav] = useState(false)
  const [terminalDevice, setTerminalDevice] = useState('')
  const [theme, setTheme] = useState<Theme>(readInitialTheme)
  const [drawerOpen, setDrawerOpen] = useState(false)
  const [mobileMoreOpen, setMobileMoreOpen] = useState(false)

  const [devices, setDevices] = useState<Device[]>([])
  const [models, setModels] = useState<ModelProfile[]>([])
  const [selectedModelId, setSelectedModelId] = useState('')
  const [sessions, setSessions] = useState<ChatSession[]>([])
  const runningSeqRef = useRef(0)
  const runningOverridesRef = useRef(new Map<string, SessionRunningOverride>())
  const refreshSeqRef = useRef(0)
  const [activeDeviceId, setActiveDeviceId] = useState('')
  const activeDeviceIdRef = useRef(activeDeviceId)
  activeDeviceIdRef.current = activeDeviceId
  const [activeSessionId, setActiveSessionId] = useState('')
  const [messages, setMessages] = useState<Message[]>([])
  const [calls, setCalls] = useState<ToolCallRecord[]>([])
  const [agentBusy, setAgentBusy] = useState<{ active: boolean; label: string; detail?: string }>({ active: false, label: '' })
  const [inputMode, setInputModeState] = useState<LiveInputMode>('steer')
  useEffect(() => {
    if (!user?.id) return
    const uid = user.id
    let cancelled = false
    const local = readUiPrefs(uid).inputMode
    if (local) setInputModeState(local)
    api.getChatInputPrefs().then((r) => {
      if (cancelled) return
      const m = normalizeLiveInputMode(r.input_mode)
      setInputModeState(m)
      writeUiPrefs(uid, { inputMode: m })
    }).catch(() => {})
    return () => { cancelled = true }
  }, [user?.id])
  const changeInputMode = useCallback(async (next: LiveInputMode): Promise<LiveInputMode> => {
    const m = normalizeLiveInputMode(next)
    setInputModeState(m)
    if (user?.id) writeUiPrefs(user.id, { inputMode: m })
    const r = await api.updateChatInputPrefs(m)
    const confirmed = normalizeLiveInputMode(r.input_mode)
    setInputModeState(confirmed)
    writeUiPrefs(user?.id || '', { inputMode: confirmed })
    return confirmed
  }, [user?.id])
  const [memoryHint, setMemoryHint] = useState<string>('')
  const [approvals, setApprovals] = useState<Approval[]>([])
  const [audit, setAudit] = useState<ToolCallRecord[]>([])
  const [toast, setToast] = useState<{ kind: 'ok' | 'err' | 'info'; text: string } | null>(null)
  const [inputGrants, setInputGrants] = useState<Record<string, InputGrant | null>>({})

  useEffect(() => {
    document.documentElement.dataset.theme = theme
    const metaEl = document.querySelector('meta[name="theme-color"]')
    if (metaEl) metaEl.setAttribute('content', theme === 'dark' ? '#0e0e0d' : '#f5f4f0')
    try {
      localStorage.setItem('ra_theme_v2', theme)
    } catch {
      // ignore
    }
  }, [theme])

  const toggleTheme = useCallback(() => setTheme((t) => (t === 'dark' ? 'light' : 'dark')), [])

  const flash = useCallback((text: string, kind: 'ok' | 'err' | 'info' = 'ok') => {
    setToast({ text, kind })
    window.setTimeout(() => setToast((cur) => (cur?.text === text ? null : cur)), 3400)
  }, [])

  const refreshDevices = useCallback(async () => {
    const list = await api.listDevices()
    setDevices(list)
    const saved = user ? readUiPrefs(user.id) : {}
    setActiveDeviceId((cur) => chooseRestoredId(cur, saved.deviceId, list.map((d) => d.id)))
  }, [user?.id])

  const refreshMeta = useCallback(() => {
    api.meta().then(setMeta).catch(() => {})
  }, [])

  const updateModels = useCallback((list: ModelProfile[]) => {
    setModels(list)
    const saved = user ? readUiPrefs(user.id) : {}
    setSelectedModelId((cur) => chooseRestoredModel(cur, saved.modelId, list))
  }, [user?.id])

  const refreshModels = useCallback(async () => {
    updateModels((await api.listModels()).models)
  }, [updateModels])

  const refreshApprovals = useCallback(async () => {
    const list = await api.listApprovals('', approvalTarget || '')
    setApprovals(list)
  }, [approvalTarget])

  const refreshSessions = useCallback(async (devId?: string) => {
    const seq = runningSeqRef.current
    const requestId = ++refreshSeqRef.current
    const list = await api.listSessions(devId)
    if (requestId !== refreshSeqRef.current) return
    const merged = mergeSessionList(list, runningOverridesRef.current, seq)
    setSessions(merged)
    const saved = user ? readUiPrefs(user.id) : {}
    setActiveSessionId((cur) => chooseRestoredId(cur, saved.sessionId, merged.map((s) => s.id)))
  }, [user?.id])

  const handleSwitchDevice = useCallback((id: string) => {
    refreshSeqRef.current += 1
    setAgentBusy({ active: false, label: '' })
    setMemoryHint('')
    setActiveDeviceId(id)
    setActiveSessionId('')
    setMessages([])
    setCalls([])
    setSessions([])
    if (user) writeUiPrefs(user.id, { deviceId: id, sessionId: '' })
  }, [user?.id])

  const handleDeleteSession = useCallback(
    async (sid: string) => {
      try {
        await api.deleteSession(sid)
        if (activeSessionId === sid) {
          setActiveSessionId('')
          setMessages([])
          setCalls([])
        }
        await refreshSessions(activeDeviceId)
        flash('会话已删除', 'info')
      } catch (err) {
        flash((err as Error).message, 'err')
      }
    },
    [activeSessionId, activeDeviceId, refreshSessions, flash]
  )

  const autoCreatedSessionRef = useRef<string>('')
  useEffect(() => {
    const handler = (e: Event) => {
      const id = (e as CustomEvent<string>).detail
      if (id) autoCreatedSessionRef.current = id
    }
    window.addEventListener('ra:auto-session', handler)
    return () => window.removeEventListener('ra:auto-session', handler)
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
    refreshSeqRef.current += 1
    runningSeqRef.current = 0
    runningOverridesRef.current.clear()
    const es = connectEvents('/api/v1/events')
    es.addEventListener('snapshot', () => {
      void Promise.allSettled([refreshDevices(), refreshApprovals(), refreshModels()])
      const devId = activeDeviceIdRef.current
      if (devId) void refreshSessions(devId).catch(() => {})
    })
    es.addEventListener('session_running', (e) => {
      let payload: unknown
      try {
        payload = JSON.parse((e as MessageEvent).data)
      } catch {
        return
      }
      const update = readSessionRunning(payload)
      if (!update) return
      runningSeqRef.current += 1
      recordSessionRunning(runningOverridesRef.current, update.session_id, update.running, runningSeqRef.current)
      setSessions((prev) => applySessionRunning(prev, update.session_id, update.running))
    })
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
    let refreshTimer = 0
    es.addEventListener('device_update_progress', (e) => {
      const d = JSON.parse((e as MessageEvent).data) as {
        device_id: string
        phase: string
        version?: string
        message?: string
        progress?: number
        updated_at?: number
      }
      if (!d.device_id) return
      setDevices((prev) =>
        prev.map((item) =>
          item.id === d.device_id
            ? {
                ...item,
                update_state: {
                  phase: d.phase,
                  version: d.version,
                  message: d.message,
                  progress: d.progress,
                  updated_at: d.updated_at || Date.now(),
                },
                pending_update_version:
                  d.phase === 'done' || d.phase === 'failed' ? '' : d.version || item.pending_update_version,
              }
            : item
        )
      )
      if (d.phase === 'done') {
        window.clearTimeout(refreshTimer)
        refreshTimer = window.setTimeout(() => refreshDevices().catch(() => {}), 1500)
      }
    })
    es.addEventListener('device_input_control', (e) => {
      const d = JSON.parse((e as MessageEvent).data) as { device_id: string; active?: boolean; grant?: InputGrant | null }
      if (!d.device_id) return
      setInputGrants((prev) => ({
        ...prev,
        [d.device_id]: d.active && d.grant ? d.grant : null,
      }))
    })
    es.addEventListener('agent_release_published', () => {
      window.dispatchEvent(new CustomEvent('ra:release-published'))
    })
    es.addEventListener('alert_event', (e) => {
      try {
        const ev = JSON.parse((e as MessageEvent).data) as { title?: string; device_name?: string; severity?: string }
        if (ev && ev.title) {
          flash(`告警：${ev.title}${ev.device_name ? '（' + ev.device_name + '）' : ''}`, ev.severity === 'critical' ? 'err' : 'info')
        }
      } catch {
        // ignore
      }
    })
    return () => {
      window.clearTimeout(refreshTimer)
      es.close()
    }
  }, [user, refreshDevices, refreshModels, refreshApprovals, refreshSessions, flash])

  useEffect(() => {
    if (!user || !activeDeviceId) return
    writeUiPrefs(user.id, { deviceId: activeDeviceId })
  }, [user?.id, activeDeviceId])

  useEffect(() => {
    if (!user || !activeSessionId) return
    writeUiPrefs(user.id, { sessionId: activeSessionId })
  }, [user?.id, activeSessionId])

  useEffect(() => {
    if (!user || !selectedModelId) return
    writeUiPrefs(user.id, { modelId: selectedModelId })
  }, [user?.id, selectedModelId])

  useEffect(() => {
    if (!user || !activeDeviceId) {
      refreshSeqRef.current += 1
      setSessions([])
      setActiveSessionId('')
      return
    }
    refreshSessions(activeDeviceId).catch(() => {})
  }, [user, activeDeviceId, refreshSessions])

  useEffect(() => {
    if (!user || !activeSessionId) return
    const isAutoCreated = autoCreatedSessionRef.current === activeSessionId
    if (isAutoCreated) {
      autoCreatedSessionRef.current = ''
    } else {
      setAgentBusy({ active: false, label: '', detail: '' })
      setMemoryHint('')
      setMessages([])
      setCalls([])
    }

  }, [user, activeSessionId, activeDeviceId, refreshSessions])

  const history = useHistory(user ? activeSessionId : '', activeDeviceId, setMessages, setCalls, setAgentBusy, setMemoryHint, refreshSessions)
  const pendingApprovals = useMemo(() => approvals.filter((a) => a.state === 'pending'), [approvals])
  const activeDevice = useMemo(() => devices.find((d) => d.id === activeDeviceId) || null, [devices, activeDeviceId])
  // Keep in-memory drafts and live runs while visiting approvals or the console.
  // Never probe a device until the owner has entered its Agent center.
  const nativeKey = user && activeDevice?.owner_id === user.id ? inventoryState(activeDevice).key : ''
  useEffect(() => {
    setVisitedAgent(old => tab === 'native' || old === nativeKey ? nativeKey : '')
  }, [nativeKey, tab])
  useEffect(() => setTerminalDevice(''), [user?.id, activeDeviceId])

  const handleDecide = async (id: string, decision: 'approved' | 'denied') => {
    try {
      await api.decideApproval(id, decision)
      flash(decision === 'approved' ? '已批准执行' : '已拒绝执行')
      await refreshApprovals()
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }

  const navigate = (nextTab: Tab) => {
    setTab(nextTab)
    setDrawerOpen(false)
    setMobileMoreOpen(false)
  }

  if (booting) {
    return (
      <div className="auth-wrap">
        <div className="thinking">
          <span className="dots"><i /><i /><i /></span>
          <span>正在加载 Remote Agent...</span>
        </div>
      </div>
    )
  }

  if (!user) {
    return (
      <AuthView
        meta={meta}
        theme={theme}
        onToggleTheme={toggleTheme}
        onAuthed={(u) => {
          setUser(u)
          api.meta().then(setMeta).catch(() => {})
        }}
      />
    )
  }

  const sideItems: Array<{ key: Tab; label: string; icon: React.ReactNode; badge?: number }> = [
    { key: 'console', label: 'AI 对话', icon: <IconChat size={17} /> },
    { key: 'native', label: 'Agent 中心', icon: <IconGrid size={17} /> },
    { key: 'devices', label: '设备管理', icon: <IconMonitor size={17} /> },
    { key: 'files', label: '文件管理', icon: <IconFolder size={17} /> },
    { key: 'models', label: '模型中心', icon: <IconCpu size={17} /> },
    { key: 'agent', label: 'Agent 扩展', icon: <IconPlug size={17} /> },
    { key: 'approvals', label: '审批中心', icon: <IconShield size={17} />, badge: pendingApprovals.length },
    { key: 'audit', label: '操作审计', icon: <IconList size={17} /> },
    { key: 'settings', label: '系统设置', icon: <IconSettings size={17} /> },
  ]

  const mobileNav: Array<{ key: Tab | 'more'; label: string; icon: React.ReactNode; badge?: number }> = [
    { key: 'console', label: '对话', icon: <IconChat size={20} /> },
    { key: 'devices', label: '设备', icon: <IconMonitor size={20} /> },
    { key: 'approvals', label: '审批', icon: <IconShield size={20} />, badge: pendingApprovals.length },
    { key: 'audit', label: '审计', icon: <IconList size={20} /> },
    { key: 'more', label: '更多', icon: <IconGrid size={20} /> },
  ]

  const isMoreTab = tab === 'models' || tab === 'agent' || tab === 'native' || tab === 'settings' || tab === 'files'
  const compactNav = tab === 'native' && !expandAgentNav

  const renderSidebarContent = () => (
    <>
      <div className="side-brand" title={compactNav ? 'Remote Agent' : undefined}>
        <div className="brand-mark side-logo"><BrandMark size={30} /></div>
        <div style={{ minWidth: 0, flex: 1 }}>
          <div className="side-title">Remote Agent</div>
          <div className="side-subtitle">Terminal Control</div>
        </div>
        <button type="button" className="icon-btn mobile-only" onClick={() => setDrawerOpen(false)} title="关闭">
          <IconX size={17} />
        </button>
      </div>

      <div className="side-section-label">Workspace</div>
      {sideItems.map((n) => (
        <button
          key={n.key}
          className={`side-item ${tab === n.key ? 'active' : ''} ${n.badge ? 'has-badge' : ''}`}
          title={compactNav ? n.label : undefined}
          aria-label={n.badge ? `${n.label} (${n.badge})` : n.label}
          aria-current={tab === n.key ? 'page' : undefined}
          onClick={() => navigate(n.key)}
        >
          <span className="side-item-l">{n.icon}<span>{n.label}</span></span>
          {n.badge ? <span className="side-pill">{n.badge}</span> : null}
        </button>
      ))}

      <div style={{ flex: 1 }} />

      {meta && (
        <div className="side-meta-ledger">
          <div className="side-meta-cell">
            <span className="side-meta-k">记忆</span>
            <span className="side-meta-v">
              <span className={`dot ${meta.memory_enabled ? 'dot-online' : 'dot-offline'}`} />
              {meta.memory_enabled ? 'ON' : 'OFF'}
            </span>
          </div>
          <div className="side-meta-cell">
            <span className="side-meta-k">技能</span>
            <span className="side-meta-v">{meta.skills_count ?? 0}</span>
          </div>
          <div className="side-meta-cell">
            <span className="side-meta-k">MCP</span>
            <span className="side-meta-v">{meta.mcp_count ?? 0}</span>
          </div>
        </div>
      )}

      <div className="side-user" title={compactNav ? user.display_name || user.username : undefined}>
        <div className="user-avatar">{(user.display_name || user.username).slice(0, 1).toUpperCase()}</div>
        <div style={{ flex: 1, minWidth: 0 }}>
          <div style={{ fontSize: 12.5, fontWeight: 600, color: 'var(--ink)', whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
            {user.display_name || user.username}
          </div>
          <div className="muted mono" style={{ fontSize: 10.5 }}>
            {user.role === 'admin' ? 'ADMIN' : 'MEMBER'} · v{meta?.version || '—'} · <SourceLink />
          </div>
        </div>
        <button type="button" className="icon-btn" onClick={toggleTheme} title={theme === 'dark' ? '切换浅色主题' : '切换深色主题'}>
          {theme === 'dark' ? <IconSun size={15} /> : <IconMoon size={15} />}
        </button>
      </div>
    </>
  )

  return (
    <div className="app-shell">
      <aside className={`sidebar ${drawerOpen ? 'drawer-open' : ''}`} data-compact={compactNav}>{renderSidebarContent()}</aside>
      {drawerOpen && <div className="drawer-mask" onClick={() => setDrawerOpen(false)} />}

      <div className="main-area">
        <header className="topbar">
          <div className="row" style={{ flexWrap: 'nowrap', minWidth: 0, gap: 8 }}>
            <button type="button" className="icon-btn mobile-only" onClick={() => setDrawerOpen(true)} title="菜单">
              <IconMenu size={20} />
            </button>
            {tab === 'native' && <button type="button" className="icon-btn hide-mobile" aria-expanded={expandAgentNav}
              title={compactNav ? '展开主导航' : '收起主导航'} aria-label={compactNav ? '展开主导航' : '收起主导航'}
              onClick={() => setExpandAgentNav(v => !v)}><IconSidebar size={17} /></button>}

            <Choice label="切换目标设备" className="device-choice" value={activeDeviceId} onChange={handleSwitchDevice}
              placeholder="未连接设备" items={devices.map(d => ({ value: d.id, label: d.name,
                hint: [d.paused ? '已急停' : d.status === 'online' ? '在线' : '离线', d.os, d.hostname].filter(Boolean).join(' · '),
                icon: <span className={`dot ${d.paused ? 'dot-paused' : d.status === 'online' ? 'dot-online' : 'dot-offline'}`} />
              }))} />

            {activeDevice && (
              <div className="topbar-meta hide-mobile">
                <span>
                  {activeDevice.paused ? '已急停' : activeDevice.status === 'online' ? '在线' : '离线'}
                </span>
                {activeDevice.version && (
                  <>
                    <span className="topbar-sep" />
                    <span className="mono" style={{ fontSize: 11.5 }}>v{activeDevice.version}</span>
                  </>
                )}
                {activeDevice.policy?.full_control && (
                  <>
                    <span className="topbar-sep" />
                    <span className="pill pill-critical" title="该设备已开启完全控制，危险操作无需授权">完全控制</span>
                  </>
                )}
              </div>
            )}
          </div>

          <div className="row" style={{ flexWrap: 'nowrap', gap: 6 }}>
            {activeDevice?.policy?.full_control && (
              <span className="pill pill-critical mobile-only" style={{ fontSize: 10 }}>完全控制</span>
            )}
            <button type="button" className="icon-btn" onClick={toggleTheme} title={theme === 'dark' ? '浅色模式' : '深色模式'}>
              {theme === 'dark' ? <IconSun size={17} /> : <IconMoon size={17} />}
            </button>
            <button
              type="button"
              className="icon-btn"
              title="刷新设备状态"
              onClick={() => {
                refreshDevices().then(() => flash('设备状态已刷新', 'info')).catch(() => {})
              }}
            >
              <IconRefresh size={16} />
            </button>
          </div>
        </header>

        {activeDevice && nativeKey && (tab === 'native' || visitedAgent === nativeKey) && (
          <React.Suspense fallback={tab === 'native' ? <div className="hero-empty">正在加载 Agent 中心…</div> : null}>
            <AgentCenter device={activeDevice} sessions={sessions} hidden={tab !== 'native'}
              refreshDevices={refreshDevices} back={() => navigate('console')} />
          </React.Suspense>
        )}
        {/* A mounted terminal revokes its PTY on disposal. Keep it while visiting approvals. */}
        {(tab === 'console' || tab === 'native' || !!terminalDevice) && (
          <ConsoleView
            hidden={tab !== 'console'}
            native={tab === 'native'}
            terminalDevice={terminalDevice}
            setTerminalDevice={setTerminalDevice}
            setNative={open => navigate(open ? 'native' : 'console')}
            userId={user.id}
            meta={meta}
            device={activeDevice}
            models={models}
            selectedModelId={selectedModelId}
            setSelectedModelId={setSelectedModelId}
            sessions={sessions}
            activeSessionId={activeSessionId}
            setActiveSessionId={setActiveSessionId}
            history={history}
            messages={messages}
            calls={calls}
            agentBusy={agentBusy}
            inputMode={inputMode}
            onInputModeChange={changeInputMode}
            setAgentBusy={setAgentBusy}
            setMessages={setMessages}
            memoryHint={memoryHint}
            refreshSessions={() => refreshSessions(activeDeviceId)}
            onAutoCreatedSession={(id) => { autoCreatedSessionRef.current = id }}
            onSessionUpdated={(updated) => setSessions((prev) => prev.map((s) => (s.id === updated.id ? { ...updated, running: s.running } : s)))}
            onDeleteSession={handleDeleteSession}
            onJumpDevices={() => navigate('devices')}
            onJumpModels={() => navigate('models')}
            flash={flash}
          />
        )}
        {tab !== 'console' && tab !== 'native' && (
          <main className="scroll-body">
            {tab === 'devices' && (
              <DevicesView
                userId={user.id}
                devices={devices}
                refreshDevices={refreshDevices}
                onSelectDevice={(id) => { handleSwitchDevice(id); setTab('console') }}
                flash={flash}
                userRole={user.role}
                serverVersion={meta?.version || ''}
                inputGrants={inputGrants}
              />
            )}
            {tab === 'files' && (
              <FilesView devices={devices} initialDeviceId={activeDeviceId} flash={flash} />
            )}
            {tab === 'models' && (
              <ModelsView
                user={user}
                onModelsUpdated={updateModels}
                refreshMeta={refreshMeta}
                flash={flash}
              />
            )}
            {tab === 'agent' && (
              <AgentExtensionsView user={user} flash={flash} onMetaChanged={refreshMeta} />
            )}
            {tab === 'approvals' && (
              <div className="page-container">
                <div className="page-head">
                  <div>
                    <h2 className="page-title"><IconShield size={21} /> 审批中心</h2>
                    <div className="page-desc">审查并批准需要授权的高风险远程操作</div>
                  </div>
                </div>
                {approvalTarget && <button className="btn btn-ghost" onClick={() => { setApprovalTarget(null); window.history.replaceState(null, '', location.pathname + location.search) }}>查看全部审批</button>}
                <ApprovalsView approvals={approvalTarget ? approvals.filter(a => a.id === approvalTarget) : approvals} onDecide={handleDecide} />
              </div>
            )}
            {tab === 'audit' && (
              <div className="page-container">
                <AuditView devices={devices} audit={audit} setAudit={setAudit} />
              </div>
            )}
            {tab === 'settings' && (
              <div className="page-container-narrow">
                <div className="page-head">
                  <div>
                    <h2 className="page-title"><IconSettings size={21} /> 账户与系统设置</h2>
                    <div className="page-desc">个人安全、外观偏好{user.role === 'admin' ? '、Agent 执行与团队成员管理' : '与微信绑定'}</div>
                  </div>
                </div>
                <SettingsView
                  user={user}
                  theme={theme}
                  inputMode={inputMode}
                  onInputModeChange={changeInputMode}
                  onToggleTheme={toggleTheme}
                  onUserChange={setUser}
                  onLogout={async () => { await api.logout(); setUser(null) }}
                  flash={flash}
                />
                <WeixinSettings key={user.id} devices={devices} owner={user.id} models={models}
                  onDevices={() => navigate('devices')} onCreated={s => { if (s.device_id === activeDeviceId) void refreshSessions(activeDeviceId).catch(() => {}) }} />
                {user.role === 'admin' && <AlertsSettings flash={flash} />}
              </div>
            )}
          </main>
        )}
      </div>

      {pendingApprovals.length > 0 && tab !== 'approvals' && (
        <ApprovalBanner
          approval={pendingApprovals[0]}
          count={pendingApprovals.length}
          onDecide={handleDecide}
          onViewAll={() => navigate('approvals')}
        />
      )}

      <nav className="bottom-nav">
        {mobileNav.map((n) => (
          <button
            key={n.key}
            className={`nav-item ${n.key === 'more' ? (isMoreTab || mobileMoreOpen ? 'active' : '') : tab === n.key ? 'active' : ''}`}
            onClick={() => {
              if (n.key === 'more') setMobileMoreOpen(true)
              else navigate(n.key as Tab)
            }}
          >
            {n.icon}
            <span>{n.label}</span>
            {n.badge ? <span className="nav-badge">{n.badge}</span> : null}
          </button>
        ))}
      </nav>

      {mobileMoreOpen && (
        <div className="modal-mask" style={{ alignItems: 'flex-end', padding: 0 }} onClick={() => setMobileMoreOpen(false)}>
          <div className="sheet-panel" onClick={(e) => e.stopPropagation()}>
            <div className="sheet-handle" />
            <div className="row" style={{ padding: '0 12px 10px', gap: 10 }}>
              <div className="user-avatar">{(user.display_name || user.username).slice(0, 1).toUpperCase()}</div>
              <div>
                <div style={{ fontWeight: 600 }}>{user.display_name || user.username}</div>
                <div className="muted">@{user.username} · v{meta?.version} · <SourceLink /></div>
              </div>
            </div>
            <button className={`sheet-item ${tab === 'native' ? 'active' : ''}`} onClick={() => navigate('native')}>
              <IconGrid size={18} /> Agent 中心
            </button>
            <button className={`sheet-item ${tab === 'files' ? 'active' : ''}`} onClick={() => navigate('files')}>
              <IconFolder size={18} /> 文件管理
            </button>
            <button className={`sheet-item ${tab === 'models' ? 'active' : ''}`} onClick={() => navigate('models')}>
              <IconCpu size={18} /> 模型中心
            </button>
            <button className={`sheet-item ${tab === 'agent' ? 'active' : ''}`} onClick={() => navigate('agent')}>
              <IconPlug size={18} /> Agent 扩展（Skills / MCP / 记忆）
            </button>
            <button className={`sheet-item ${tab === 'settings' ? 'active' : ''}`} onClick={() => navigate('settings')}>
              <IconSettings size={18} /> 系统设置
            </button>
            <button className="sheet-item" onClick={() => { toggleTheme(); setMobileMoreOpen(false) }}>
              {theme === 'dark' ? <IconSun size={18} /> : <IconMoon size={18} />} 切换{theme === 'dark' ? '浅色' : '深色'}外观
            </button>
            <button
              className="sheet-item"
              style={{ color: 'var(--danger-text)' }}
              onClick={async () => { setMobileMoreOpen(false); await api.logout(); setUser(null) }}
            >
              <IconLogout size={18} /> 退出登录
            </button>
          </div>
        </div>
      )}

      {toast && (
        <div className="toast-host" onClick={() => setToast(null)}>
          <div className={`toast-item toast-${toast.kind}`} title={toast.text}>
            <span className="toast-dot" />
            <span className="toast-text">{toast.text}</span>
          </div>
        </div>
      )}
    </div>
  )
}

function AuthView({
  meta,
  theme,
  onToggleTheme,
  onAuthed,
}: {
  meta: Meta | null
  theme: Theme
  onToggleTheme: () => void
  onAuthed: (u: User) => void
}) {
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
    <div className="auth-wrap auth-wrap-grid">
      <div className="auth-topbar">
        <div className="brand">
          <div className="brand-mark side-logo" style={{ width: 26, height: 26 }}><BrandMark size={26} /></div>
          <span style={{ fontSize: 13.5, fontWeight: 700 }}>Remote Agent</span>
        </div>
        <button
          type="button"
          className="icon-btn"
          style={{ background: 'var(--surface)', borderColor: 'var(--border)' }}
          onClick={onToggleTheme}
          title={theme === 'dark' ? '切换浅色主题' : '切换深色主题'}
        >
          {theme === 'dark' ? <IconSun size={16} /> : <IconMoon size={16} />}
        </button>
      </div>

      <div className="auth-grid">
        <div className="auth-hero">
          <div className="auth-eyebrow">
            <span className="auth-eyebrow-dot" />
            <span>Remote Execution Console · {meta?.version ? `v${meta.version}` : 'LIVE'}</span>
          </div>
          <h1>掌控每一台<br /><em>远程工作站。</em></h1>
          <p>
            连接云端智能体与本地 Windows 执行端。用自然语言、截图或文件直接下达指令，实时流式回传 PowerShell 与文件操作结果。
          </p>

          <div className="auth-specimen">
            <div className="auth-specimen-head">
              <span className="auth-specimen-dots"><i /><i /><i /></span>
              <span>WORKSTATION-01 · powershell</span>
              <span>CONNECTED</span>
            </div>
            <div className="auth-specimen-body">
              <div className="auth-specimen-line">
                <span className="auth-specimen-k">01</span>
                <span>$ shell.exec &quot;Get-PSDrive C,D -PSProvider FileSystem&quot;</span>
              </div>
              <div className="auth-specimen-line">
                <span className="auth-specimen-k">02</span>
                <span className="auth-specimen-ok">ok · 0.34s · exit 0</span>
              </div>
              <div className="auth-specimen-line">
                <span className="auth-specimen-k">03</span>
                <span className="auth-specimen-dim">C:\ 142.8 GB free · D:\ 418.2 GB free</span>
              </div>
              <div className="auth-specimen-line">
                <span className="auth-specimen-k">04</span>
                <span>$ fs.write_base64 -&gt; %USERPROFILE%\remote-agent-uploads\</span>
              </div>
            </div>
          </div>

          <div className="auth-specs-row">
            <div className="auth-spec-item">
              <span className="auth-spec-k">Multimodal</span>
              <span className="auth-spec-v">截图与文件直传</span>
            </div>
            <div className="auth-spec-item">
              <span className="auth-spec-k">Extensions</span>
              <span className="auth-spec-v">Skills · MCP · 记忆</span>
            </div>
            <div className="auth-spec-item">
              <span className="auth-spec-k">Governance</span>
              <span className="auth-spec-v">审批与全量审计</span>
            </div>
          </div>
        </div>

        <form className="auth-card" onSubmit={submit}>
          <div className="brand">
            <div className="brand-mark" style={{ width: 34, height: 34 }}><BrandMark size={34} /></div>
            <span style={{ fontSize: 18 }}>Remote Agent</span>
          </div>
          <div className="brand-sub">
            {meta?.needs_bootstrap ? '首次启动：创建管理员账号以初始化控制台。' : '登录以访问你的远程设备与会话记录。'}
          </div>

          {err && <div className="alert alert-err">{err}</div>}

          <div className="field">
            <label>用户名</label>
            <input
              className="input"
              placeholder="输入用户名"
              value={username}
              onChange={(e) => setUsername(e.target.value)}
              required
              autoFocus
            />
          </div>
          {mode === 'register' && (
            <div className="field">
              <label>显示名称</label>
              <input className="input" value={displayName} onChange={(e) => setDisplayName(e.target.value)} placeholder="可选，例如：小林" />
            </div>
          )}
          <div className="field">
            <label>密码</label>
            <input
              className="input"
              type="password"
              placeholder="输入密码"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              required
            />
          </div>
          {needMFA && (
            <div className="field">
              <label>双因素验证码 (6 位)</label>
              <input className="input mono" value={totp} onChange={(e) => setTotp(e.target.value)} placeholder="123456" />
            </div>
          )}

          <button className="btn btn-primary btn-block" disabled={busy} style={{ marginTop: 6, height: 40, fontSize: 13.5 }}>
            {busy ? '正在验证...' : mode === 'register' ? '创建账号并进入' : '登录控制台'}
          </button>

          {(meta?.allow_registration || mode === 'register') && (
            <button
              type="button"
              className="btn btn-ghost btn-block"
              style={{ marginTop: 8 }}
              onClick={() => { setMode(mode === 'login' ? 'register' : 'login'); setErr(''); setNeedMFA(false) }}
            >
              {mode === 'login' ? '还没有账号？注册新账号' : '已有账号？返回登录'}
            </button>
          )}

          <div className="auth-footer">
            <span>{meta ? `v${meta.version} · proto ${meta.protocol_version}` : 'connecting'}</span>
            <SourceLink />
            <span>{meta ? meta.db_dialect : '—'}</span>
          </div>
        </form>
      </div>
    </div>
  )
}

type TimelineItem =
  | { kind: 'msg'; ts: number; data: Message }
  | { kind: 'call'; ts: number; data: ToolCallRecord }

const TerminalPanel = React.lazy(() => import('./TerminalPanel'))
const AgentCenter = React.lazy(() => import('./AgentCenter').then(m => ({ default: m.AgentCenter })))

function ConsoleView({
  hidden,
  native,
  setNative,
  terminalDevice,
  setTerminalDevice,
  userId,
  meta,
  device,
  models,
  selectedModelId: defaultModel,
  setSelectedModelId,
  sessions: allSessions,
  activeSessionId,
  setActiveSessionId,
  history,
  messages,
  calls,
  agentBusy,
  inputMode,
  onInputModeChange,
  setAgentBusy,
  setMessages,
  memoryHint,
  refreshSessions,
  onAutoCreatedSession,
  onSessionUpdated,
  onDeleteSession,
  onJumpDevices,
  onJumpModels,
  flash,
}: {
  hidden: boolean
  native: boolean
  setNative: (open: boolean) => void
  terminalDevice: string
  setTerminalDevice: (id: string) => void
  userId: string
  meta: Meta | null
  device: Device | null
  models: ModelProfile[]
  selectedModelId: string
  setSelectedModelId: (id: string) => void
  sessions: ChatSession[]
  activeSessionId: string
  setActiveSessionId: (id: string) => void
  history: ReturnType<typeof useHistory>
  messages: Message[]
  calls: ToolCallRecord[]
  agentBusy: { active: boolean; label: string; detail?: string }
  inputMode: LiveInputMode
  onInputModeChange: (mode: LiveInputMode) => Promise<LiveInputMode>
  setAgentBusy: React.Dispatch<React.SetStateAction<{ active: boolean; label: string; detail?: string }>>
  setMessages: React.Dispatch<React.SetStateAction<Message[]>>
  memoryHint: string
  refreshSessions: () => Promise<void>
  onAutoCreatedSession: (id: string) => void
  onSessionUpdated: (cs: ChatSession) => void
  onDeleteSession: (sid: string) => Promise<void>
  onJumpDevices: () => void
  onJumpModels: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const hasLLM = models.length > 0 || Boolean(meta?.llm_configured)
  const activeSession = allSessions.find(s => s.id === activeSessionId)
  const project = activeSession?.project
  const sessions = allSessions.filter(s => s.project?.ID === project?.ID)
  const selectedModelId = project?.Model || defaultModel
  const fhStatus = meta?.freehand
  const freehandEnabled = !!fhStatus?.enabled
  const defaultEngine = freehandEnabled && fhStatus?.default_engine !== 'classic' ? 'freehand' : 'classic'
  const [mode, setMode] = useState<'chat' | 'tool'>(hasLLM ? 'chat' : 'tool')
  const [draftConfig, setDraftConfig] = useState<{engine: 'classic' | 'freehand'; target: 'device' | 'sandbox'}>()
  const [savingConfig, setSavingConfig] = useState(false)
  const storedEngine = activeSessionId ? activeSession?.agent_engine : draftConfig?.engine
  const engineChoice = !freehandEnabled ? 'classic' : storedEngine === 'freehand' || storedEngine === 'classic' ? storedEngine : project ? 'classic' : defaultEngine
  const targetChoice = (activeSessionId ? activeSession?.bash_target : draftConfig?.target) === 'sandbox' ? 'sandbox' : 'device'
  const configLocked = savingConfig || agentBusy.active || Boolean(activeSessionId && !activeSession) || device?.my_role === 'viewer'
  useEffect(() => setDraftConfig(undefined), [device?.id, activeSessionId])
  const [prompt, setPrompt] = useState('')
  function analyzeSelection(event: React.MouseEvent<HTMLButtonElement>) {
    const selection = window.getSelection()
    const pre = event.currentTarget.closest('.tool-output')?.querySelector('pre')
    if (!selection?.rangeCount || selection.isCollapsed || !pre || !pre.contains(selection.anchorNode) || !pre.contains(selection.focusNode)) {
      flash('请先选中本条命令的输出', 'info')
      return
    }
    const range = selection.getRangeAt(0)
    const prefix = range.cloneRange()
    prefix.selectNodeContents(pre)
    prefix.setEnd(range.startContainer, range.startOffset)
    const draft = analysisDraft(pre.textContent ?? '', range.toString(), prefix.toString().length)
    if (!draft) return flash('请选择 1 至 4096 字且不含私钥的输出', 'info')
    setPrompt(previous => previous ? previous + '\n' + draft : draft)
    setMode('chat')
    requestAnimationFrame(() => textareaRef.current?.focus())
    flash('已加入草稿，请检查敏感信息后发送', 'info')
  }
  async function copyOutput(text: string) {
    try {
      await navigator.clipboard.writeText(text)
      flash('已复制输出')
    } catch {
      flash('无法访问剪贴板，请手动复制输出', 'err')
    }
  }
  function renderAnalyzableOutput(toolName: string, text: string) {
    if (!text) return null
    return <div className="tool-output">
      <div className="tool-label-sm">
        <span>输出结果</span>
        <div className="tool-output-actions">
          {toolName === 'shell.exec' && hasLLM && (
            <button type="button" className="md-copy-btn tool-analyze" title="选中下方输出，加入 AI 分析草稿"
              onMouseDown={event => event.preventDefault()} onClick={analyzeSelection}>
              <IconBrain size={13} /> AI 分析选区
            </button>
          )}
          <button type="button" className="md-copy-btn" aria-label="复制输出" onClick={() => void copyOutput(text)}>
            <IconCopy size={12} /> 复制
          </button>
        </div>
      </div>
      {renderOutputPretty(toolName, text)}
    </div>
  }
  const [tool, setTool] = useState('shell.exec')
  const [cmd, setCmd] = useState('git status')
  const [pathArg, setPathArg] = useState('')
  const [contentArg, setContentArg] = useState('')
  const [oldStr, setOldStr] = useState('')
  const [newStr, setNewStr] = useState('')
  const [pattern, setPattern] = useState('')
  const [openCalls, setOpenCalls] = useState<Record<string, boolean>>({})
  const [backupId, setBackupId] = useState('')
  useEffect(() => setBackupId(''), [activeSessionId, selectedModelId])
  const [sending, setSending] = useState(false)
  const [pendingBusyIds, setPendingBusyIds] = useState<string[]>([])
  const [clearingPending, setClearingPending] = useState(false)
  const [stoppingTurn, setStoppingTurn] = useState(false)
  const [modeSaving, setModeSaving] = useState(false)
  const [optionsOpen, setOptionsOpen] = useState(false)
  const [optionsPos, setOptionsPos] = useState<{ left: number; bottom: number; width: number } | null>(null)
  const optionsTriggerRef = useRef<HTMLButtonElement>(null)
  const composerFormRef = useRef<HTMLFormElement>(null)
  useEffect(() => {
    setOptionsOpen(false)
  }, [activeSessionId, device?.id, hidden])
  useEffect(() => {
    if (!optionsOpen) return
    const position = () => {
      if (window.innerWidth <= 680) {
        setOptionsPos(null)
        return
      }
      const r = composerFormRef.current?.getBoundingClientRect()
      if (!r) {
        setOptionsPos(null)
        return
      }
      const maxW = Math.max(320, window.innerWidth - 24)
      const width = Math.min(Math.max(r.width, 500), 660, maxW)
      const left = Math.max(12, Math.min(r.left + (r.width - width) / 2, window.innerWidth - width - 12))
      const bottom = Math.max(8, window.innerHeight - r.top + 10)
      setOptionsPos({ left, bottom, width })
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOptionsOpen(false)
        optionsTriggerRef.current?.focus({ preventScroll: true })
      }
    }
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    position()
    window.addEventListener('resize', position)
    window.visualViewport?.addEventListener('resize', position)
    document.addEventListener('keydown', onKey)
    return () => {
      document.body.style.overflow = prevOverflow
      window.removeEventListener('resize', position)
      window.visualViewport?.removeEventListener('resize', position)
      document.removeEventListener('keydown', onKey)
    }
  }, [optionsOpen])
  const [dragging, setDragging] = useState(false)
  const [previewAtt, setPreviewAtt] = useState<Attachment | null>(null)
  const [showMobileSessions, setShowMobileSessions] = useState(false)

  const [pendingAtts, setPendingAtts] = useState<PendingAttachment[]>([])
  const rawFilesRef = useRef<Map<string, File>>(new Map())
  const fileInputRef = useRef<HTMLInputElement>(null)
  const imageInputRef = useRef<HTMLInputElement>(null)
  const textareaRef = useRef<HTMLTextAreaElement>(null)

  const dragDepthRef = useRef(0)

  useEffect(() => {
    if (hasLLM) setMode((m) => m)
  }, [hasLLM])

  useEffect(() => {
    setPrompt('')
    setCmd('git status')
    setPathArg('')
    setContentArg('')
    setOldStr('')
    setNewStr('')
    setPattern('')
    setPreviewAtt(null)
  }, [project?.ID])

  // Reset composer attachments on session switch.
  useEffect(() => {
    setPendingAtts((prev) => {
      prev.forEach((p) => { if (p.previewUrl) URL.revokeObjectURL(p.previewUrl) })
      return []
    })
    rawFilesRef.current.clear()
  }, [activeSessionId])

  const timeline = useMemo<TimelineItem[]>(() => {
    const items: TimelineItem[] = []
    for (const m of messages) {
      if (m.role === 'user' || (m.role === 'assistant' && (m.content || m.trace))) {
        items.push({ kind: 'msg', ts: m.created_at, data: m })
      }
    }
    for (const c of calls) {
      items.push({ kind: 'call', ts: c.created_at, data: c })
    }
    items.sort((a, b) => a.ts - b.ts || a.data.id.localeCompare(b.data.id))
    return items
  }, [messages, calls])

  // Include the placeholder when it wraps on a narrow screen.
  React.useLayoutEffect(() => {
    const el = textareaRef.current
    if (!el) return
    const resize = () => {
      el.style.height = 'auto'
      el.style.height = `${Math.min(el.scrollHeight, 200)}px`
    }
    resize()
    window.addEventListener('resize', resize)
    return () => window.removeEventListener('resize', resize)
  }, [prompt, mode, hidden, device?.name, device?.status, engineChoice, targetChoice])

  const doUpload = useCallback(async (localId: string, file: File) => {
    setPendingAtts((prev) =>
      prev.map((p) => (p.localId === localId ? { ...p, uploading: true, error: undefined, progress: 0 } : p))
    )
    try {
      const att = await api.uploadAttachment(file, activeSessionId || undefined, (pct) => {
        setPendingAtts((prev) => prev.map((p) => (p.localId === localId ? { ...p, progress: pct } : p)))
      })
      setPendingAtts((prev) =>
        prev.map((p) => (p.localId === localId ? { ...p, uploading: false, progress: 100, attachment: att } : p))
      )
    } catch (err) {
      setPendingAtts((prev) =>
        prev.map((p) => (p.localId === localId ? { ...p, uploading: false, error: (err as Error).message } : p))
      )
      flash(`上传 ${file.name || '文件'} 失败：${(err as Error).message}`, 'err')
    }
  }, [activeSessionId, flash])

  const addFiles = useCallback(
    (incoming: File[]) => {
      if (!incoming.length) return
      const curCount = pendingAtts.filter((p) => !p.error).length
      const room = Math.max(0, 8 - curCount)
      const list = incoming.slice(0, room)
      if (incoming.length > room) {
        flash('一次最多发送 8 个附件', 'info')
      }
      const newItems: PendingAttachment[] = []
      for (const rawFile of list) {
        if (rawFile.size > 20 * 1024 * 1024) {
          flash(`${rawFile.name || '文件'} 超过 20MB 上限`, 'err')
          continue
        }
        let file = rawFile
        if (!file.name || /^image\.(png|jpe?g|gif|webp)$/i.test(file.name)) {
          const ext = (file.type.split('/')[1] || 'png').replace('jpeg', 'png')
          file = new File([file], `粘贴图片-${new Date().toISOString().slice(11, 19).replace(/:/g, '')}.${ext}`, { type: file.type })
        }
        const localId = `local-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`
        rawFilesRef.current.set(localId, file)
        newItems.push({
          localId,
          name: file.name,
          size: file.size,
          mime: file.type || 'application/octet-stream',
          previewUrl: file.type.startsWith('image/') ? URL.createObjectURL(file) : undefined,
          progress: 0,
          uploading: true,
        })
      }
      if (newItems.length === 0) return
      setPendingAtts((prev) => [...prev, ...newItems])
      for (const it of newItems) {
        const f = rawFilesRef.current.get(it.localId)
        if (f) void doUpload(it.localId, f)
      }
    },
    [pendingAtts, doUpload, flash]
  )

  const removePending = useCallback((localId: string) => {
    setPendingAtts((prev) => {
      const target = prev.find((p) => p.localId === localId)
      if (target?.previewUrl) URL.revokeObjectURL(target.previewUrl)
      return prev.filter((p) => p.localId !== localId)
    })
    rawFilesRef.current.delete(localId)
  }, [])

  const retryPending = useCallback(
    (localId: string) => {
      const f = rawFilesRef.current.get(localId)
      if (f) void doUpload(localId, f)
    },
    [doUpload]
  )

  const handlePaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const items = e.clipboardData?.items
    if (!items) return
    const files: File[] = []
    for (let i = 0; i < items.length; i++) {
      const it = items[i]
      if (it.kind === 'file') {
        const f = it.getAsFile()
        if (f) files.push(f)
      }
    }
    if (files.length > 0) {
      e.preventDefault()
      addFiles(files)
    }
  }

  const createNewSession = useCallback(async () => {
    if (!device) return
    try {
      const cs = await api.createSession(device.id, '新对话', project ? activeSessionId : undefined, undefined,
        activeSessionId ? undefined : { agent_engine: engineChoice, bash_target: targetChoice })
      await refreshSessions()
      setActiveSessionId(cs.id)
      setPrompt('')
      setShowMobileSessions(false)
      flash('已创建新对话', 'info')
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }, [device, refreshSessions, setActiveSessionId, flash, project, activeSessionId, engineChoice, targetChoice])

  useEffect(() => {
    if (!device || hidden) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'n' && e.key !== 'N') return
      if (e.metaKey || e.ctrlKey || e.altKey || e.shiftKey) return
      const target = e.target as HTMLElement | null
      if (target && (target.closest('dialog, input, textarea, [role="combobox"]') || target.isContentEditable)) {
        return
      }
      e.preventDefault()
      void createNewSession()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [device, createNewSession, hidden])

  const lastAssistantId = useMemo(() => {
    for (let i = timeline.length - 1; i >= 0; i--) {
      const it = timeline[i]
      if (it.kind === 'msg' && it.data.role === 'assistant') {
        return it.data.id
      }
    }
    return ''
  }, [timeline])

  if (hidden && !native && !device) return null
  if (!device) {
    return (
      <div className="console-wrap">
        <div className="console-main" style={{ alignItems: 'center', justifyContent: 'center', padding: 20 }}>
          <div className="card" style={{ maxWidth: 460, width: '100%', textAlign: 'center', padding: '36px 28px' }}>
            <div className="hero-badge"><IconMonitor size={24} /></div>
            <div style={{ fontSize: 18, fontWeight: 700, marginBottom: 8 }}>还没有已配对的设备</div>
            <div className="muted" style={{ lineHeight: 1.7 }}>
              前往「设备管理」一键生成配对码或下载内置配对信息的一键安装包，双击即可自动完成部署并开机后台静默运行。
            </div>
            <div style={{ marginTop: 22 }}>
              <button className="btn btn-primary" onClick={onJumpDevices}>
                <IconPlus size={16} /> 添加第一台设备
              </button>
            </div>
          </div>
        </div>
      </div>
    )
  }

  const ensureSession = async (): Promise<string> => {
    if (activeSessionId) return activeSessionId
    const cs = await api.createSession(device.id, '新对话', project ? activeSessionId : undefined, undefined, {
      agent_engine: engineChoice,
      bash_target: targetChoice,
    })
    onAutoCreatedSession(cs.id)
    setActiveSessionId(cs.id)
    await refreshSessions()
    return cs.id
  }

  const persistAgentConfig = async (nextEngine: 'freehand' | 'classic', nextTarget: 'device' | 'sandbox') => {
    if (configLocked || sending) return
    if (!activeSessionId) return setDraftConfig({engine: nextEngine, target: nextTarget})
    setSavingConfig(true)
    try {
      const updated = await api.updateSessionAgentConfig(activeSessionId, { agent_engine: nextEngine, bash_target: nextTarget })
      onSessionUpdated(updated)
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setSavingConfig(false)
    }
  }

  const changeEngine = (value: string) => {
    const next: 'freehand' | 'classic' = value === 'classic' ? 'classic' : 'freehand'
    if (next === engineChoice) return
    void persistAgentConfig(next, targetChoice)
  }

  const changeTarget = (value: string) => {
    const next: 'device' | 'sandbox' = value === 'sandbox' ? 'sandbox' : 'device'
    if (next === targetChoice) return
    void persistAgentConfig(engineChoice, next)
  }

  const uploadingCount = pendingAtts.filter((p) => p.uploading).length
  const readyAtts = pendingAtts.filter((p) => !p.uploading && !p.error && p.attachment)
  const hasFailedAtts = pendingAtts.some((p) => p.error)

  const sendTurn = async (sid: string, text: string, ids: string[], resume?: string) => {
    const backup = models.find(m => m.id === backupId)
    if (backup && !window.confirm('仅本次允许主模型故障时将会话历史、附件、记忆及工具结果发送至 ' + backup.model + '（' + backup.base_url + '）？')) {
      throw new Error('已取消发送')
    }
    setBackupId('')
    await api.postMessage(sid, text, selectedModelId || undefined, ids, backup, resume, {
      agent_engine: engineChoice,
      bash_target: targetChoice,
    })
  }

  const pendingInputs = history.pendingInputs || []

  const changeLiveInputMode = async (next: LiveInputMode) => {
    const target = normalizeLiveInputMode(next)
    if (target === inputMode) return
    setModeSaving(true)
    try {
      await onInputModeChange(target)
    } catch (err) {
      flash('保存运行中发送方式失败：' + (err as Error).message, 'err')
    } finally {
      setModeSaving(false)
    }
  }

  const cancelOnePending = async (inputId: string) => {
    if (!activeSessionId || pendingBusyIds.includes(inputId)) return
    setPendingBusyIds(prev => [...prev, inputId])
    try {
      const r = await api.cancelPendingInput(activeSessionId, inputId)
      if (!r.removed && r.delivered) {
        flash('该条引导已被模型读取，无法撤回', 'info')
      }
    } catch (err) {
      flash('撤回失败：' + (err as Error).message, 'err')
    } finally {
      setPendingBusyIds(prev => prev.filter(id => id !== inputId))
    }
  }

  const clearAllPending = async () => {
    if (!activeSessionId || clearingPending || pendingInputs.length === 0) return
    setClearingPending(true)
    try {
      const r = await api.clearPendingInputs(activeSessionId)
      if (r.cleared > 0) flash(`已清空 ${r.cleared} 条待发消息`, 'ok')
    } catch (err) {
      flash('清空待发失败：' + (err as Error).message, 'err')
    } finally {
      setClearingPending(false)
    }
  }

  const handleStopTurn = async () => {
    if (!activeSessionId || stoppingTurn) return
    setStoppingTurn(true)
    try {
      const { cancelled } = await api.stopTurn(activeSessionId)
      if (!cancelled) setAgentBusy({ active: false, label: '' })
      else flash('已请求停止：当前轮结束并清空待发消息', 'info')
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setStoppingTurn(false)
    }
  }

  const submitChat = async (text: string) => {
    const clean = text.trim()
    const liveSend = agentBusy.active && Boolean(activeSessionId)
    // Config locks only block starting a new turn, never appending live steer/queue input.
    const blocked = liveSend
      ? (device?.my_role === 'viewer' || Boolean(activeSessionId && !activeSession))
      : configLocked
    if (sending || blocked || !targetReady) return
    if (uploadingCount > 0) {
      flash('附件仍在上传中，请稍候...', 'info')
      return
    }
    if (hasFailedAtts) {
      flash('有附件上传失败，请移除或点击重试后再发送', 'err')
      return
    }
    if (!clean && readyAtts.length === 0) return
    if (!hasLLM) {
      setMode('tool')
      flash('请先配置模型，或切换到「直连工具」执行命令', 'info')
      return
    }
    setSending(true)
    const attIds = readyAtts.map((p) => p.attachment!.id)
    const attMeta: Attachment[] = readyAtts.map((p) => p.attachment!)
    const optimisticId = `opt-${Date.now()}`
    const displayText = clean || (attMeta.some((a) => a.kind === 'image') ? '请查看我上传的图片。' : '请查看我上传的文件。')
    if (liveSend && activeSessionId) {
      const effectiveMode: LiveInputMode = isSlashCommandPrompt(displayText) ? 'queue' : inputMode
      try {
        const res = await api.postMessage(activeSessionId, displayText, selectedModelId || undefined, attIds, undefined, undefined, {
          agent_engine: engineChoice,
          bash_target: targetChoice,
          mode: effectiveMode,
        })
        pendingAtts.forEach((p) => { if (p.previewUrl) URL.revokeObjectURL(p.previewUrl) })
        setPendingAtts([])
        rawFilesRef.current.clear()
        setPrompt('')
        if (res.queued) {
          if (res.mode === 'queue') {
            flash(effectiveMode === 'queue' && effectiveMode !== inputMode ? '斜杠指令已自动转为排队，将在本轮结束后执行' : '已加入排队，本轮结束后自动执行', 'ok')
          } else {
            flash('已发送引导，将在当前步骤结束后注入对话', 'ok')
          }
        }
      } catch (err) {
        // Keep draft, attachments and running busy indicator intact on enqueue failure.
        flash((err as Error).message, 'err')
      } finally {
        setSending(false)
      }
      return
    }
    try {
      const sid = await ensureSession()
      const optMsg: Message = {
        id: optimisticId,
        session_id: sid,
        role: 'user',
        content: displayText,
        attachments: attMeta,
        created_at: Date.now(),
      }
      setMessages((prev) => [...prev, optMsg])
      setAgentBusy({ active: true, label: models.find((m) => m.id === selectedModelId)?.name || 'Agent' })
      await sendTurn(sid, displayText, attIds)

      pendingAtts.forEach((p) => { if (p.previewUrl) URL.revokeObjectURL(p.previewUrl) })
      setPendingAtts([])
      rawFilesRef.current.clear()
      setPrompt('')
      await refreshSessions().catch(() => {})
    } catch (err) {
      setMessages(prev => prev.filter(m => m.id !== optimisticId))
      setAgentBusy({ active: false, label: '', detail: '' })
      flash((err as Error).message, 'err')
    } finally {
      setSending(false)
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

  const sandboxSelected = engineChoice === 'freehand' && targetChoice === 'sandbox'
  const sandboxChat = sandboxSelected && mode === 'chat'
  const quickCards = sandboxSelected ? [
    { title: '查看工作区', sub: '列出当前沙箱中的目录和文件', icon: <IconFolder size={15} />, q: '查看当前沙箱工作目录，列出文件并简要说明目录结构' },
    { title: '检查运行环境', sub: '了解可用命令与运行时版本', icon: <IconTerminal size={15} />, q: '查看当前沙箱中可用的常用命令和语言运行时版本' },
    { title: '验证脚本', sub: '用临时示例测试数据处理逻辑', icon: <IconFile size={15} />, q: '在沙箱中创建一个临时 CSV 示例，演示如何按列汇总并核对结果' },
    { title: '分析代码', sub: '检查工作区中的源码与测试文件', icon: <IconSearch size={15} />, q: '看看当前沙箱工作区有哪些源码和测试文件，总结入口和测试方法' },
  ] : [
    { title: '清理与整理桌面', sub: '看看当前桌面有哪些文件并归类整理', icon: <IconFile size={15} />, q: '帮我看看当前桌面有哪些文件和文件夹，并按类型给出整理建议' },
    { title: '检查系统健康状况', sub: '磁盘空间、内存占用与高负载进程', icon: <IconMonitor size={15} />, q: '检查这台电脑的磁盘空间、内存占用和 CPU 占用最高的进程' },
    { title: '项目 Git 状态总结', sub: '查看项目目录变更并总结工作进展', icon: <IconTerminal size={15} />, q: '查看 D:\\work 下的项目并总结 git 状态与最近提交' },
    { title: '代码搜索与分析', sub: '全局查找 TODO 或指定关键字并汇总', icon: <IconSearch size={15} />, q: '搜索当前工作目录里所有 TODO 注释并整理成清单' },
  ]

  const terminalReason = project || !device.policy?.full_control || device.allowed_roots?.length !== 1 || device.allowed_roots[0] !== '*'
    ? '受限工作区已禁用交互终端' : device.paused ? '设备已暂停' : device.status !== 'online' ? '设备离线'
    : !device.capabilities?.includes('terminal.v1') ? '执行端未上报终端能力，请确认本机 allowed_roots 为 ["*"] 并更新、重启执行端' : ''
  const modelItems = models.map(m => ({ value: m.id, label: m.name, hint: [m.endpoint_name || m.provider, m.model].join(' · '), badge: m.is_default ? '默认' : undefined }))
  const selectedModelLabel = models.find(m => m.id === selectedModelId)?.name || meta?.llm_model || (models.length ? models[0].name : '默认模型')
  const composerSummaryText = [
    selectedModelLabel,
    freehandEnabled ? `${engineChoice === 'freehand' ? 'FreeHand' : '经典'} · ${engineChoice === 'freehand' && sandboxSelected ? '沙箱' : '设备'}` : '',
    backupId ? '含备用模型' : '',
  ].filter(Boolean).join(' ｜ ')
  const targetReady = device.status !== 'revoked' && (sandboxSelected || (device.status === 'online' && !device.paused))
  const canSend = !(agentBusy.active ? (device?.my_role === 'viewer' || Boolean(activeSessionId && !activeSession)) : configLocked)
    && !sending && uploadingCount === 0 && !hasFailedAtts && Boolean(prompt.trim() || readyAtts.length > 0) && targetReady

  if (native && device.owner_id !== userId) {
    return <div className="hero-empty">
      <h2 className="hero-title">Agent 中心仅向设备所有者开放</h2>
      <p className="hero-desc">请在顶部切换到自己的设备，或返回 AI 对话。</p>
      <button className="btn" onClick={() => setNative(false)}>返回 AI 对话</button>
    </div>
  }

  return (
    <div
      className="console-wrap"
      style={hidden ? { display: 'none' } : undefined}
      onDragEnter={(e) => {
        if (Array.from(e.dataTransfer?.types || []).includes('Files')) {
          e.preventDefault()
          dragDepthRef.current++
          setDragging(true)
        }
      }}
      onDragOver={(e) => {
        if (Array.from(e.dataTransfer?.types || []).includes('Files')) {
          e.preventDefault()
          e.dataTransfer.dropEffect = 'copy'
        }
      }}
      onDragLeave={(e) => {
        e.preventDefault()
        dragDepthRef.current = Math.max(0, dragDepthRef.current - 1)
        if (dragDepthRef.current === 0) setDragging(false)
      }}
      onDrop={(e) => {
        e.preventDefault()
        dragDepthRef.current = 0
        setDragging(false)
        const files = Array.from(e.dataTransfer?.files || [])
        if (files.length) addFiles(files)
      }}
    >
      {dragging && (
        <div className="drop-overlay">
          <IconImage size={36} />
          <div className="drop-title">松开鼠标，上传文件或图片</div>
          <div className="muted">支持图片、文档、代码与压缩包 · 单个文件最大 20MB</div>
        </div>
      )}

      {/* Desktop Session Rail */}
      <aside className="session-rail hide-mobile">
        <div className="session-rail-head">
          <button type="button" className="session-new-btn" onClick={createNewSession}>
            <span className="session-new-btn-l"><IconPlus size={14} /> 新建对话</span>
            <span className="session-new-kbd">N</span>
          </button>
        </div>
        <div className="side-section-label" style={{ padding: '4px 8px 6px' }}>历史会话 · {sessions.length}</div>
        <div className="session-list">
          {sessions.length === 0 && (
            <div className="muted" style={{ textAlign: 'center', padding: '28px 10px', fontSize: 12 }}>
              暂无历史会话<br />发送第一条消息开始对话
            </div>
          )}
          {sessions.map((s) => (
            <div
              key={s.id}
              className={`session-item ${activeSessionId === s.id ? 'active' : ''}`}
              data-session-id={s.id}
              data-running={s.running ? 'true' : 'false'}
            >
              <button
                type="button"
                className="session-item-btn"
                onClick={() => setActiveSessionId(s.id)}
                title={s.title}
                aria-busy={s.running || undefined}
              >
                <SessionStatusIcon running={s.running} />
                <span className="session-item-title">{s.title}</span>
              </button>
              <button
                type="button"
                className="session-del"
                title="删除会话"
                onClick={(e) => {
                  e.stopPropagation()
                  if (window.confirm(`删除会话「${s.title}」？此操作不可恢复。`)) void onDeleteSession(s.id)
                }}
              >
                <IconTrash size={12} />
              </button>
            </div>
          ))}
        </div>
      </aside>

      <div className="console-main">
        {/* Subbar */}
        <div className="console-subbar">
          <div className="session-controls">
            <button
              type="button"
              className="btn btn-sm mobile-only"
              onClick={() => setShowMobileSessions(true)}
              title="会话列表"
            >
              <IconChat size={14} /> 会话
            </button>
            <Choice label="当前会话" className="session-choice" icon={<IconChat size={14} />} value={activeSessionId}
              placeholder="新对话" onChange={setActiveSessionId} items={sessions.map(s => ({ value: s.id, label: s.title, running: !!s.running, icon: <SessionStatusIcon running={s.running} /> }))} />
            <button type="button" className="btn btn-ghost btn-sm" onClick={createNewSession} title="新建对话">
              <IconPlus size={14} /> <span className="hide-mobile">新对话</span>
            </button>
          </div>

          <div className="session-actions">
          {device.owner_id === userId && <button className="btn btn-sm" onClick={() => setNative(true)} title="选择设备已安装的 Agent、管理和续聊">
            <IconCpu size={14} /> 设备 Agent
          </button>}
          <Projects key={device.id} device={device} sessions={allSessions} active={project} models={models}
            select={setActiveSessionId} refresh={refreshSessions} fail={message => flash(message, 'err')}
            prepare={command => { setMode('tool'); setTool('shell.exec'); setCmd(command) }} />
          {project && activeSessionId && <ProjectFiles key={activeSessionId} session={activeSessionId} />}
          {project && activeSessionId && <ProjectGit key={'git-'+activeSessionId} session={activeSessionId} draft={text=>{
            setMode('chat')
            setPrompt(old=>old ? old+'\n'+text : text)
            flash('已加入草稿，请检查敏感信息后发送','info')
          }} />}
          <TaskCenter key={JSON.stringify([activeSessionId, selectedModelId])} session={activeSessionId || ''} model={selectedModelId || ''} />
          {device.owner_id === userId && device.policy?.terminal_owner === userId && (
            !terminalReason && terminalDevice === device.id ? <React.Suspense fallback="加载终端…">
              <TerminalPanel key={device.id} device={device.id} deviceName={device.name} deviceOS={device.os}
                requireLocal={Boolean(device.policy?.require_local_high_risk)} dismiss={() => setTerminalDevice('')} analyze={draft => {
                setMode('chat')
                setPrompt(previous => previous ? previous + '\n' + draft : draft)
                flash('已加入草稿，请检查敏感信息后发送', 'info')
              }} />
            </React.Suspense> :
            <button type="button" className="btn btn-sm terminal-entry" disabled={!!terminalReason}
              title={terminalReason || `打开 ${device.name} 的交互终端（设备本人直连）`} aria-label={terminalReason || '打开交互终端'}
              onClick={() => setTerminalDevice(device.id)}>
              <IconTerminal size={14} /><span><span className="terminal-long">交互</span>终端</span>
            </button>
          )}
          </div>
          <div className="seg">
            <button className={mode === 'chat' ? 'active' : ''} onClick={() => setMode('chat')}>
              <IconChat size={12} /> AI 对话
            </button>
            <button className={mode === 'tool' ? 'active' : ''} onClick={() => setMode('tool')}>
              <IconTerminal size={12} /> 直连工具
            </button>
          </div>
        </div>

        {/* Timeline */}
        <VirtualList key={activeSessionId} session={activeSessionId} rows={timeline} header={activeSessionId && (
          <div className="row-between muted" style={{ minHeight: 30 }}>
            <span>{history.status} {history.error}</span>
            {history.before && <button className="btn btn-sm" disabled={history.loading} onClick={history.older}>加载更早记录</button>}
          </div>
        )} empty={<>
            {timeline.length === 0 && (
              <div className="hero-empty">
                {sandboxChat ? <>
                  <div className="hero-status"><IconShield size={14} />服务端沙箱 · 当前会话</div>
                  <div className="hero-title">在隔离工作区中执行任务</div>
                  <div className="hero-desc">命令会在服务端容器中运行，默认无法访问外网。要操作 {device.name} 上的文件，请在输入框下方切换到「远程设备」。</div>
                </> : <>
                <div className="hero-status">
                  <span className={`dot ${device.status === 'online' ? 'dot-online' : 'dot-offline'}`} />
                  <span>{device.name} · {device.status === 'online' ? 'ONLINE · READY' : 'OFFLINE'}</span>
                </div>
                <div className="hero-title">让 {device.name} 替你完成任务</div>
                <div className="hero-desc">
                  直接用自然语言下指令，也可以直接粘贴截图或拖入文件 —— Agent 会自动识别图片内容、读取文件并操作你的电脑。
                </div>
                <div className="hero-meta-chips">
                  <span className="meta-chip mono">{device.os || 'windows'}/{device.arch || 'amd64'}{device.shell && ` · ${device.shell}`}</span>
                  {device.policy?.full_control ? (
                    <span className="meta-chip" style={{ color: 'var(--danger-text)', borderColor: 'var(--danger-border)' }}>
                      <IconShield size={11} /> 完全控制模式
                    </span>
                  ) : (
                    <span className="meta-chip mono">范围: {formatRoots(device.allowed_roots)}</span>
                  )}
                </div>
                </>}

                {hasLLM && mode === 'chat' ? (
                  <div className="prompt-grid">
                    {quickCards.map((c, idx) => (
                      <button
                        key={c.title}
                        type="button"
                        className="prompt-card"
                        onClick={() => { setMode('chat'); void submitChat(c.q) }}
                      >
                        <div className="prompt-card-top">
                          <span className="prompt-card-head-l">
                            <span className="prompt-card-index">{String(idx + 1).padStart(2, '0')}</span>
                            <span className="prompt-card-icon">{c.icon}</span>
                            <span>{c.title}</span>
                          </span>
                          <span className="prompt-card-arrow">↗</span>
                        </div>
                        <div className="prompt-card-sub">{c.sub}</div>
                      </button>
                    ))}
                  </div>
                ) : !hasLLM && (
                  <div style={{ marginTop: 18 }}>
                    <button className="btn btn-primary" onClick={onJumpModels}>
                      <IconCpu size={14} /> 配置模型开启 AI 对话
                    </button>
                  </div>
                )}
              </div>
            )}

        </>} renderRow={(item) => {
              if (item.kind === 'msg') {
                const m = item.data
                if (m.role === 'user') {
                  return (
                    <div key={m.id} className="chat-row chat-row-user">
                      <div className="msg-user-bubble-col">
                        {m.attachments && m.attachments.length > 0 && (
                          <AttachmentGallery attachments={m.attachments} onPreview={setPreviewAtt} />
                        )}
                        {m.content && m.content !== '请查看我上传的图片。' && m.content !== '请查看我上传的文件。' && (
                          <div className="msg-bubble msg-user">{m.content}</div>
                        )}
                        {!m.id.startsWith('opt-') && (
                          <div className="msg-hover-actions">
                            <button
                              type="button"
                              className="icon-btn"
                              style={{ width: 26, height: 26 }}
                              title="复制消息"
                              onClick={() => { navigator.clipboard?.writeText(m.content); flash('已复制') }}
                            >
                              <IconCopy size={12} />
                            </button>
                          </div>
                        )}
                      </div>
                    </div>
                  )
                }
                return (
                  <div key={m.id} className="chat-row">
                    <div className="avatar avatar-ai"><BrandMark size={18} /></div>
                    <div className="msg-assistant-wrap">
                      <div className="msg-meta-bar">
                        <span className="msg-author">Remote Agent</span>
                        <span className="msg-time">{formatClock(m.created_at)}</span>
                        {m.id === lastAssistantId && memoryHint && (
                          <span className="mem-hint"><IconBrain size={11} /> {memoryHint}</span>
                        )}
                      </div>
                      <div className="msg-bubble msg-assistant">
                        <RemoteFileContext.Provider value={{
                          deviceId: activeSession?.device_id || device?.id,
                          sessionId: m.session_id || activeSessionId,
                          target: targetChoice,
                          flash,
                        }}>
                          <Markdown text={m.content} />
                          <RemoteExtraFiles refs={extractRemoteFileRefs(m.content, { sessionTarget: targetChoice }).extra} />
                        </RemoteFileContext.Provider>
                        {m.trace?.Context && <small style={{ overflowWrap: 'anywhere' }}>{m.trace.Context}</small>}
                        {m.trace && !m.trace.Command && <details style={{ overflowWrap: 'anywhere', fontSize: 12 }}>
                          <summary>本步 {m.trace.TotalMS} ms · 首字 {m.trace.FirstMS == null ? '—' : m.trace.FirstMS + ' ms'} · 请求详情</summary>
                          准备（含上一步工具） {m.trace.PrepareMS} ms
                          {m.trace.Attempts?.map(a => <p key={a.ID}>
                            {a.Model} · {a.State} · {a.MS} ms<br />请求 ID {a.ID}<br />{usageText(a.Usage)}
                          </p>)}
                        </details>}
                        {engineChoice === 'classic' && m.trace?.Resume && m.id === messages[messages.length - 1]?.id && m.session_id === activeSessionId && (
                          <button className="btn btn-sm" disabled={sending || agentBusy.active} onClick={async () => {
                            setSending(true)
                            setAgentBusy({ active: true, label: '继续回答' })
                            try {
                              await sendTurn(activeSessionId, '', [], m.id)
                            } catch (error) {
                              setAgentBusy({ active: false, label: '', detail: '' })
                              flash((error as Error).message, 'err')
                            } finally { setSending(false) }
                          }}>用所选模型继续（仅文字）</button>
                        )}
                      </div>
                      <div className="msg-hover-actions">
                        <button
                          type="button"
                          className="icon-btn"
                          style={{ width: 28, height: 28 }}
                          title="复制 Markdown 原文"
                          onClick={() => { navigator.clipboard?.writeText(m.content); flash('已复制回复') }}
                        >
                          <IconCopy size={13} />
                        </button>
                      </div>
                    </div>
                  </div>
                )
              }

              const c = item.data
              const isRunning = c.status === 'running' || c.status === 'pending_approval' || c.status === 'queued'
              const expanded = openCalls[c.id] ?? isRunning
              const dur = formatToolDuration(c.started_at, c.finished_at)
              const desc = describeToolCall(c.tool, c.args)
              const argsDetail = formatToolArgsDetail(c.tool, c.args)
              const diff = c.output_text ? extractToolDiff(c.tool, c.output_text) : null
              const toggle = () => setOpenCalls((prev) => ({ ...prev, [c.id]: !expanded }))
              const statusPillCls =
                c.status === 'succeeded'
                  ? 'pill-ok'
                  : c.status === 'failed' || c.status === 'denied' || c.status === 'timeout'
                    ? 'pill-critical'
                    : c.status === 'pending_approval'
                      ? 'pill-medium'
                      : c.status === 'running'
                        ? 'pill-accent'
                        : 'pill-low'
              return (
                <div key={c.id} className={`tool-card st-${c.status}`} data-kind={desc.kind}>
                  <div className="tool-card-head">
                    <button type="button" className="tool-card-toggle" aria-expanded={expanded} onClick={toggle}>
                      <span className="tool-card-lead">
                        <span className="tool-status-dot" aria-hidden="true" />
                        <span className="tool-icon-box" aria-hidden="true"><ToolIcon name={desc.icon} size={14} /></span>
                        <span className="tool-name">{desc.action}</span>
                        {desc.target && <span className="tool-target" title={desc.target}>{desc.target}</span>}
                        {desc.meta && <span className="tool-meta" title={desc.meta}>{desc.meta}</span>}
                      </span>
                      <span className="tool-card-chips">
                        {c.risk_level !== 'low' && (
                          <span className={`pill pill-${c.risk_level} tool-risk`}>{riskLabel[c.risk_level] || c.risk_level}</span>
                        )}
                        {diff && (diff.added > 0 || diff.removed > 0) && (
                          <span className="tool-diffstat" title={`真实差异：新增 ${diff.added} 行，删除 ${diff.removed} 行`}>
                            <span className="plus">+{diff.added}</span>
                            <span className="minus">-{diff.removed}</span>
                          </span>
                        )}
                        {c.exit_code !== undefined && c.exit_code !== null && c.exit_code !== 0 && (
                          <span className="tool-exit" title={`退出码 ${c.exit_code}`}>exit {c.exit_code}</span>
                        )}
                        {dur && <span className="tool-duration" title="耗时">{dur}</span>}
                        <span className={`pill tool-status ${statusPillCls}`}>
                          {isRunning && c.status !== 'pending_approval' && <IconRefresh size={10} className="spin" />}
                          {statusLabel[c.status] || c.status}
                        </span>
                      </span>
                      <span className="tool-card-chevron" aria-hidden="true"><IconChevron size={14} open={expanded} /></span>
                    </button>
                    {(isRunning || (!expanded && !!c.output_text)) && (
                      <div className="tool-card-actions">
                        {isRunning && (
                          <button
                            type="button"
                            className="btn btn-danger btn-sm tool-stop"
                            title="终止执行"
                            aria-label="终止执行"
                            onClick={() => {
                              api.cancelCall(activeSessionId, c.id).then(() => flash('已发送终止信号')).catch(() => {})
                            }}
                          >
                            <IconStop size={11} /> <span>终止</span>
                          </button>
                        )}
                        {!expanded && c.output_text && (
                          <button
                            type="button"
                            className="icon-btn tool-copy"
                            title="复制输出"
                            aria-label="复制输出"
                            onClick={() => void copyOutput(c.output_text)}
                          >
                            <IconCopy size={12} />
                          </button>
                        )}
                      </div>
                    )}
                  </div>
                  {expanded && (
                    <div className="tool-detail">
                      <div className="tool-detail-head">
                        <span className="tool-detail-kicker">工具</span>
                        <code className="tool-realname">{c.tool}</code>
                      </div>
                      {argsDetail && (
                        <>
                          <div className="tool-label-sm">
                            <span>{c.tool === 'shell.exec' ? '执行命令' : '调用参数'}</span>
                            <button
                              type="button"
                              className="md-copy-btn"
                              onClick={() => {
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
                      {c.error_text && (
                        <div className="alert alert-err tool-error" role="alert">{c.error_text}</div>
                      )}
                      {c.output_pending ? <ToolOutput call={c} render={renderAnalyzableOutput} />
                        : c.output_text && renderAnalyzableOutput(c.tool, c.output_text)}
                    </div>
                  )}
                </div>
              )
            }}>
            {agentBusy.active && (
              <div className="thinking-row">
                <div className="avatar avatar-ai"><BrandMark size={18} /></div>
                <div className="thinking">
                  <span className="dots"><i /><i /><i /></span>
                  <span>{agentBusy.detail || `${agentBusy.label} 正在思考与执行...`}</span>
                </div>
              </div>
            )}
        </VirtualList>

        {/* Bottom composer */}
        <div className="composer-dock">
          <input
            ref={fileInputRef}
            type="file"
            multiple
            style={{ display: 'none' }}
            onChange={(e) => {
              addFiles(Array.from(e.target.files || []))
              e.target.value = ''
            }}
          />
          <input
            ref={imageInputRef}
            type="file"
            accept="image/*"
            multiple
            style={{ display: 'none' }}
            onChange={(e) => {
              addFiles(Array.from(e.target.files || []))
              e.target.value = ''
            }}
          />

          {pendingInputs.length > 0 && (
            <div className="pending-inputs" role="region" aria-label="待发与排队消息">
              <div className="pending-inputs-head">
                <span className="pending-inputs-title">
                  <IconList size={13} /> 待发消息 <b>{pendingInputs.length}</b>
                  <span className="pending-inputs-hint">（尚未写入历史，撤回后不再执行）</span>
                </span>
                <button
                  type="button"
                  className="pending-clear-btn"
                  disabled={clearingPending || !activeSessionId}
                  onClick={() => void clearAllPending()}
                >
                  {clearingPending ? '清空中…' : '清空待发'}
                </button>
              </div>
              <ul className="pending-inputs-list">
                {pendingInputs.map((it) => {
                  const attCount = attachmentCountOf(it)
                  const busy = pendingBusyIds.includes(it.id)
                  return (
                    <li key={it.id} className={`pending-input-item is-${it.mode}`}>
                      <span className={`pill ${it.mode === 'steer' ? 'pill-accent' : 'pill-low'}`}>{pendingInputModeLabel(it.mode)}</span>
                      <span className={`pending-status st-${it.status}`}>{pendingInputStatusLabel(it)}</span>
                      <span className="pending-text" title={it.content}>{it.content}</span>
                      {attCount > 0 && (
                        <span className="pending-att" title={`${attCount} 个附件`}>
                          <IconPaperclip size={11} />{attCount}
                        </span>
                      )}
                      <button
                        type="button"
                        className="pending-cancel-btn"
                        title={it.status === 'steering' ? '撤回（若模型已读取则无法撤回）' : '撤回此条待发消息'}
                        aria-label={`撤回待发消息：${it.content.slice(0, 30)}`}
                        disabled={busy || !activeSessionId}
                        onClick={() => void cancelOnePending(it.id)}
                      >
                        <IconX size={13} />
                      </button>
                    </li>
                  )
                })}
              </ul>
            </div>
          )}

          {mode === 'chat' ? (
            <form
              ref={composerFormRef}
              className="composer-box"
              onSubmit={(e) => { e.preventDefault(); void submitChat(prompt) }}
            >
              {!hasLLM && (
                <div className="alert alert-info" style={{ marginBottom: 8, padding: '7px 11px', fontSize: 12 }}>
                  尚未配置模型，请前往{' '}
                  <button type="button" className="btn btn-sm" style={{ padding: '1px 8px' }} onClick={onJumpModels}>
                    模型中心
                  </button>{' '}
                  添加接口，或切换到「直连工具」。
                </div>
              )}

              <AttachmentTray items={pendingAtts} onRemove={removePending} onRetry={retryPending} />

              <textarea
                ref={textareaRef}
                className="composer-input"
                rows={1}
                placeholder={
                  agentBusy.active
                    ? (inputMode === 'queue'
                      ? '当前任务执行中 · 继续输入将排队，本轮结束后自动执行…'
                      : '当前任务执行中 · 继续输入引导，当前步骤结束后注入对话…')
                    : sandboxSelected
                      ? `在服务端隔离沙箱中执行任务，或输入 /context、/compact、/clear`
                      : device.status !== 'online'
                        ? `${device.name} 当前离线，请先启动电脑端 agentd...`
                        : `给 ${device.name} 下达任务或输入 /context、/compact、/clear`
                }
                value={prompt}
                onChange={(e) => setPrompt(e.target.value)}
                onPaste={handlePaste}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                    e.preventDefault()
                    if (canSend) void submitChat(prompt)
                  }
                }}
              />

              <div className="composer-toolbar">
                <div className="composer-tools-left">
                  <button
                    type="button"
                    className="composer-tool-btn"
                    title="添加文件或图片（也可 Ctrl+V 粘贴截图、拖拽到窗口）"
                    aria-label="添加附件"
                    onClick={() => fileInputRef.current?.click()}
                  >
                    <IconPaperclip size={17} />
                  </button>
                  <button
                    type="button"
                    ref={optionsTriggerRef}
                    className={`composer-options-trigger ${optionsOpen ? 'is-open' : ''}`}
                    aria-haspopup="dialog"
                    aria-expanded={optionsOpen}
                    aria-label="对话功能选项"
                    title={`集中设置模型、引擎、执行位置与运行中发送方式 · 当前：${composerSummaryText}`}
                    onClick={() => setOptionsOpen((o) => !o)}
                  >
                    <IconSettings size={14} />
                    <span className="composer-options-word">选项</span>
                    <span className={`composer-mode-badge ${inputMode === 'queue' ? 'is-queue' : ''}`}>
                      {inputMode === 'queue' ? '排队' : '引导'}
                    </span>
                  </button>
                  <span className="composer-summary" title={composerSummaryText}>{composerSummaryText}</span>
                </div>

                <div className="composer-actions">
                  {agentBusy.active && (
                    <button
                      type="button"
                      className="btn btn-danger composer-stop-btn"
                      disabled={stoppingTurn || !activeSessionId}
                      title="停止当前轮并清空所有待发消息"
                      onClick={() => void handleStopTurn()}
                    >
                      <IconStop size={13} />
                      <span>{stoppingTurn ? '停止中' : '停止'}</span>
                    </button>
                  )}
                  <button
                    type="submit"
                    className={`send-btn ${canSend ? 'ready' : ''}`}
                    disabled={!canSend}
                    title={
                      uploadingCount > 0
                        ? '附件上传中...'
                        : agentBusy.active
                          ? `发送（${isSlashCommandPrompt(prompt) ? '斜杠指令自动排队' : inputMode === 'steer' ? '引导当前对话' : '排队执行'}，Enter）`
                          : '发送 (Enter)'
                    }
                  >
                    {uploadingCount > 0 || sending ? <IconRefresh size={17} className="spin" /> : <IconArrowUp size={19} />}
                  </button>
                </div>
              </div>
            </form>
          ) : (
            <form className="composer-box" onSubmit={runDirectTool}>
              <div className="direct-tool-bar">
                <Choice label="直连工具" above className="compact mono" value={tool} onChange={setTool} icon={<IconTerminal size={14} />}
                  items={choiceItems(['shell.exec','fs.list','fs.read','fs.write','fs.edit','search.glob','search.grep'])} />
                <span className="muted mono">范围: {formatRoots(device.allowed_roots)}</span>
              </div>
              {tool === 'shell.exec' && (
                <div className="grid-2" style={{ gap: 8 }}>
                  <input className="input mono" placeholder="命令，例如: git status" value={cmd} onChange={(e) => setCmd(e.target.value)} required />
                  <input className="input mono" placeholder="工作目录（可选）" value={pathArg} onChange={(e) => setPathArg(e.target.value)} />
                </div>
              )}
              {(tool === 'fs.read' || tool === 'fs.list') && (
                <input className="input mono" placeholder={tool === 'fs.list' ? '目录路径（留空为默认目录）' : '文件路径'} value={pathArg} onChange={(e) => setPathArg(e.target.value)} />
              )}
              {tool === 'fs.write' && (
                <div className="stack" style={{ gap: 8 }}>
                  <input className="input mono" placeholder="文件路径" value={pathArg} onChange={(e) => setPathArg(e.target.value)} required />
                  <textarea className="textarea" style={{ minHeight: 54 }} placeholder="文件内容" value={contentArg} onChange={(e) => setContentArg(e.target.value)} />
                </div>
              )}
              {tool === 'fs.edit' && (
                <div className="stack" style={{ gap: 8 }}>
                  <input className="input mono" placeholder="文件路径" value={pathArg} onChange={(e) => setPathArg(e.target.value)} required />
                  <div className="grid-2" style={{ gap: 8 }}>
                    <input className="input mono" placeholder="old_string" value={oldStr} onChange={(e) => setOldStr(e.target.value)} required />
                    <input className="input mono" placeholder="new_string" value={newStr} onChange={(e) => setNewStr(e.target.value)} required />
                  </div>
                </div>
              )}
              {(tool === 'search.glob' || tool === 'search.grep') && (
                <div className="grid-2" style={{ gap: 8 }}>
                  <input className="input mono" placeholder={tool === 'search.glob' ? '**/*.go' : '搜索关键字或正则'} value={pattern} onChange={(e) => setPattern(e.target.value)} required />
                  <input className="input mono" placeholder="目录（可选）" value={pathArg} onChange={(e) => setPathArg(e.target.value)} />
                </div>
              )}
              <div className="row-between" style={{ marginTop: 10 }}>
                <span className="muted">{device.status !== 'online' ? '设备离线' : `Shell: ${device.shell || 'powershell'} · 跳过 AI 直接执行`}</span>
                <button className="btn btn-primary btn-sm" disabled={device.status !== 'online'}>
                  <IconSend size={12} /> 下发执行
                </button>
              </div>
            </form>
          )}
          <div className="composer-footnote hide-mobile">
            {agentBusy.active
              ? `执行中可继续发送（当前：${isSlashCommandPrompt(prompt) ? '斜杠指令自动排队' : inputMode === 'steer' ? '引导当前对话' : '排队模式'}）· 「停止」会终止当前轮并清空待发 · Enter 发送`
              : 'Enter 发送 · Shift+Enter 换行 · 支持 Ctrl+V 粘贴截图、拖拽文件上传（单文件最大 20MB）'}
          </div>
        </div>

        {/* Mobile session drawer */}
        {showMobileSessions && (
          <div className="modal-mask" style={{ justifyContent: 'flex-start', padding: 0 }} onClick={() => setShowMobileSessions(false)}>
            <div
              style={{
                width: '82vw', maxWidth: 320, height: '100dvh', background: 'var(--elevated)',
                borderRight: '1px solid var(--border-strong)', padding: 16, display: 'flex', flexDirection: 'column', gap: 8,
              }}
              onClick={(e) => e.stopPropagation()}
            >
              <div className="row-between" style={{ marginBottom: 8 }}>
                <strong style={{ fontSize: 16 }}>会话列表</strong>
                <button type="button" className="icon-btn" onClick={() => setShowMobileSessions(false)}><IconX size={17} /></button>
              </div>
              <button type="button" className="session-new-btn" onClick={createNewSession} style={{ marginBottom: 8 }}>
                <IconPlus size={14} /> 新建对话
              </button>
              <div className="session-list">
                {sessions.map((s) => (
                  <div
                    key={s.id}
                    className={`session-item ${activeSessionId === s.id ? 'active' : ''}`}
                    data-session-id={s.id}
                    data-running={s.running ? 'true' : 'false'}
                  >
                    <button
                      type="button"
                      className="session-item-btn"
                      onClick={() => { setActiveSessionId(s.id); setShowMobileSessions(false) }}
                      style={{ padding: '10px 8px' }}
                      aria-busy={s.running || undefined}
                    >
                      <SessionStatusIcon running={s.running} />
                      <span className="session-item-title">{s.title}</span>
                    </button>
                    <button
                      type="button"
                      className="session-del"
                      style={{ display: 'inline-flex', padding: '6px 8px', color: 'var(--danger-text)' }}
                      title="删除会话"
                      onClick={() => {
                        if (window.confirm(`删除会话「${s.title}」？`)) void onDeleteSession(s.id)
                      }}
                    >
                      <IconTrash size={14} />
                    </button>
                  </div>
                ))}
              </div>
            </div>
          </div>
        )}
      </div>

      {optionsOpen && createPortal(
        <div
          className="composer-options-backdrop"
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) {
              setOptionsOpen(false)
              optionsTriggerRef.current?.focus({ preventScroll: true })
            }
          }}
        >
          <div
            className={`composer-options-panel ${optionsPos ? 'is-floating' : ''}`}
            role="dialog"
            aria-modal="true"
            aria-label="对话功能选项"
            style={optionsPos ? { left: optionsPos.left, bottom: optionsPos.bottom, width: optionsPos.width } : undefined}
          >
            <div className="composer-options-head">
              <div className="composer-options-title">
                <IconSettings size={15} />
                <strong>对话功能选项</strong>
              </div>
              <button
                type="button"
                className="icon-btn"
                aria-label="关闭选项面板"
                onClick={() => {
                  setOptionsOpen(false)
                  optionsTriggerRef.current?.focus({ preventScroll: true })
                }}
              >
                <IconX size={16} />
              </button>
            </div>

            <div className="composer-options-body">
              <div className="composer-options-grid">
                <div className="composer-option-card">
                  <div className="composer-option-label">
                    <span>主模型</span>
                    <small>{project ? '项目固定模型' : '本轮对话使用'}</small>
                  </div>
                  {models.length > 0 ? (
                    <Choice label="主模型" icon={<IconCpu size={14} />} items={modelItems} value={selectedModelId}
                      disabled={!!project || configLocked || sending} onChange={setSelectedModelId} />
                  ) : (
                    <div className="composer-option-fallback">
                      {meta?.llm_configured ? <span className="mono">{meta.llm_model}</span> : <span>未配置模型，请前往模型中心</span>}
                    </div>
                  )}
                </div>

                <div className="composer-option-card">
                  <div className="composer-option-label">
                    <span>运行中发送方式</span>
                    <small>自动保存到账号</small>
                  </div>
                  <Choice
                    label="运行中发送方式"
                    className={inputMode === 'steer' ? 'live-steer' : 'live-queue'}
                    icon={<IconSend size={13} />}
                    value={inputMode}
                    disabled={modeSaving || device?.my_role === 'viewer'}
                    onChange={(v) => void changeLiveInputMode(v as LiveInputMode)}
                    items={[
                      { value: 'steer', label: '引导对话', hint: '当前步骤结束后注入正在进行的对话', badge: inputMode === 'steer' ? '当前' : undefined },
                      { value: 'queue', label: '排队执行', hint: '本轮结束后按顺序作为下一轮执行', badge: inputMode === 'queue' ? '当前' : undefined },
                    ]}
                  />
                </div>

                {freehandEnabled && (
                  <div className="composer-option-card">
                    <div className="composer-option-label">
                      <span>Agent 引擎</span>
                      <small>{project ? '项目会话' : activeSessionId ? '当前会话' : '下次新建会话'}</small>
                    </div>
                    <Choice label="Agent 引擎" icon={<IconBrain size={14} />} value={engineChoice}
                      disabled={configLocked || sending} onChange={changeEngine} items={[
                        { value: 'freehand', label: 'FreeHand', hint: '通过 bash 在设备或沙箱执行', badge: !project && defaultEngine === 'freehand' ? '默认' : undefined },
                        { value: 'classic', label: '经典多工具', hint: '使用设备上的命令、文件与搜索工具', badge: project || defaultEngine === 'classic' ? '默认' : undefined },
                      ]} />
                  </div>
                )}

                {freehandEnabled && (
                  <div className="composer-option-card">
                    <div className="composer-option-label">
                      <span>bash 执行位置</span>
                      <small>{engineChoice !== 'freehand' ? '经典引擎固定远程设备' : sandboxSelected ? '隔离容器执行' : `直接在 ${device.name} 执行`}</small>
                    </div>
                    <Choice label="bash 执行位置" className={sandboxSelected ? 'sandbox-choice' : 'target-choice'}
                      disabled={engineChoice !== 'freehand' || configLocked || sending} value={sandboxSelected ? 'sandbox' : 'device'}
                      title={engineChoice !== 'freehand' ? '经典多工具始终在当前远程设备执行' : undefined}
                      onChange={changeTarget} items={[
                        { value: 'device', label: '远程设备', icon: <IconMonitor size={15} />, hint: `直接在 ${device.name} 上执行`, badge: device.paused ? '已暂停' : device.status === 'online' ? '在线' : '离线' },
                        { value: 'sandbox', label: '服务端沙箱', icon: <IconShield size={15} />, hint: '在隔离容器执行，设备离线也可用' },
                      ]} />
                  </div>
                )}

                {models.length > 1 && (
                  <div className="composer-option-card composer-option-card-wide">
                    <div className="composer-option-label">
                      <span>本次备用模型</span>
                      <small>主模型失败时使用备用模型重试，发送时确认</small>
                    </div>
                    <Choice label="本次备用模型" prefix="备用" className="backup-choice" icon={<IconRefresh size={13} />} value={backupId}
                      disabled={configLocked || sending} onChange={setBackupId}
                      items={[{ value: '', label: '不启用备用模型', hint: '本次只使用主模型' }, ...modelItems.filter(m => m.value !== selectedModelId)]} />
                  </div>
                )}
              </div>

              <div className="composer-options-attach">
                <span className="composer-options-attach-label">附件上传</span>
                <div className="composer-options-attach-btns">
                  <button type="button" className="btn btn-sm" onClick={() => { setOptionsOpen(false); fileInputRef.current?.click() }}>
                    <IconPaperclip size={14} /> 文件
                  </button>
                  <button type="button" className="btn btn-sm" onClick={() => { setOptionsOpen(false); imageInputRef.current?.click() }}>
                    <IconImage size={14} /> 图片
                  </button>
                </div>
              </div>
            </div>

            <div className="composer-options-foot">
              <span className="composer-options-status">
                {savingConfig || modeSaving ? '正在保存选项…' : inputMode === 'queue' ? '执行中发送将排队到下一轮' : '执行中发送将在当前步骤后注入'}
              </span>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => {
                  setOptionsOpen(false)
                  optionsTriggerRef.current?.focus({ preventScroll: true })
                  textareaRef.current?.focus({ preventScroll: true })
                }}
              >
                完成
              </button>
            </div>
          </div>
        </div>,
        document.body,
      )}

      <ImageLightbox att={previewAtt} onClose={() => setPreviewAtt(null)} />
    </div>
  )
}

function DevicesView({
  userId,
  devices,
  refreshDevices,
  onSelectDevice,
  flash,
  userRole,
  serverVersion,
  inputGrants,
}: {
  devices: Device[]
  refreshDevices: () => Promise<void>
  onSelectDevice: (id: string) => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
  userRole: string
  serverVersion: string
  userId: string
  inputGrants?: Record<string, InputGrant | null>
}) {
  const [showPair, setShowPair] = useState(false)
  const [pairName, setPairName] = useState('我的 Windows 电脑')
  const [allowAll, setAllowAll] = useState(true)
  const [pairRoot, setPairRoot] = useState('D:\\work')
  const [pairRes, setPairRes] = useState<PairCodeResponse | null>(null)
  const [pairMode, setPairMode] = useState<'windows' | 'linux'>('windows')
  const [linuxHost, setLinuxHost] = useState('')
  const [linuxPort, setLinuxPort] = useState('22')
  const [linuxUser, setLinuxUser] = useState('root')
  const [linuxAuth, setLinuxAuth] = useState<'password' | 'key'>('password')
  const [linuxPassword, setLinuxPassword] = useState('')
  const [linuxKey, setLinuxKey] = useState('')
  const [linuxPassphrase, setLinuxPassphrase] = useState('')
  const [sshInstalling, setSshInstalling] = useState(false)
  const [sshError, setSshError] = useState('')
  const [sshResult, setSshResult] = useState<SSHInstallResult | null>(null)
  const [showAutoBuild, setShowAutoBuild] = useState(false)
  const [editing, setEditing] = useState<Device | null>(null)
  const [togglingFC, setTogglingFC] = useState<string>('')
  const [previewId, setPreviewId] = useState('')
  const preview = devices.find(d => d.id === previewId && d.status === 'online' && !d.paused && d.my_role !== 'viewer')
  useEffect(() => {
    if (previewId && !preview) setPreviewId('')
  }, [previewId, preview])
  const [releases, setReleases] = useState<AgentReleases | null>(null)
  const [showPublish, setShowPublish] = useState(false)
  const [showBatch, setShowBatch] = useState(false)
  const [showReleasesModal, setShowReleasesModal] = useState(false)
  const [releaseTargetIds, setReleaseTargetIds] = useState<string[]>([])
  const [pushing, setPushing] = useState<string>('')
  const [pushingAll, setPushingAll] = useState(false)
  const [generatingKey, setGeneratingKey] = useState(false)

  const [search, setSearch] = useState('')
  const [groupFilter, setGroupFilter] = useState('')
  const [checkedIds, setCheckedIds] = useState<string[]>([])
  const [tracking, setTracking] = useState<Record<string, string>>({})

  const isAdmin = userRole === 'admin'

  const loadReleases = useCallback(async () => {
    try {
      setReleases(await api.listReleases())
    } catch {
      // non-fatal
    }
  }, [])

  useEffect(() => {
    loadReleases()
  }, [loadReleases, devices.length])

  useEffect(() => {
    const handler = () => { loadReleases().catch(() => {}) }
    window.addEventListener('ra:release-published', handler)
    return () => window.removeEventListener('ra:release-published', handler)
  }, [loadReleases])

  const releaseFor = (osName: string, arch: string) =>
    releases?.releases.find((r) => r.os === osName && r.arch === arch && r.available && r.current) ||
    releases?.releases.find((r) => r.os === osName && r.arch === arch && r.available)

  const latestWin = releaseFor('windows', 'amd64')
  const outdated = devices.filter((d) => {
    const rel = releaseFor(d.os || 'windows', d.arch || 'amd64')
    return rel && rel.version !== d.version
  })

  const allGroups = useMemo(() => {
    const set = new Set<string>()
    for (const d of devices) if (d.group_name) set.add(d.group_name)
    return Array.from(set).sort()
  }, [devices])

  const filteredDevices = useMemo(() => {
    const q = search.trim().toLowerCase()
    return devices.filter((d) => {
      if (groupFilter === '__ungrouped__' && d.group_name) return false
      if (groupFilter && groupFilter !== '__ungrouped__' && d.group_name !== groupFilter) return false
      if (!q) return true
      const hay = [d.name, d.hostname, d.group_name || '', (d.tags || []).join(' '), d.os + '/' + d.arch, d.version].join(' ').toLowerCase()
      return hay.includes(q)
    })
  }, [devices, search, groupFilter])

  const canCapture = (d: Device) =>
    d.status === 'online' && !d.paused && Boolean(d.capabilities?.includes('screen.capture'))

  const onlineCount = devices.filter((d) => d.status === 'online').length
  const fullControlCount = devices.filter((d) => d.policy?.full_control).length

  const pairRoots = () =>
    allowAll
      ? ['*']
      : pairRoot.split('\n').map((s) => s.trim()).filter(Boolean)

  const createPair = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      const res = await api.createPairCode(pairName, pairRoots())
      setPairRes(res)
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }

  const installLinux = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!linuxHost.trim() || !linuxUser.trim()) {
      setSshError('请填写目标主机地址和 SSH 用户名')
      return
    }
    if (linuxAuth === 'password' && !linuxPassword) {
      setSshError('请填写 SSH 密码')
      return
    }
    if (linuxAuth === 'key' && !linuxKey.trim()) {
      setSshError('请粘贴 SSH 私钥')
      return
    }
    setSshError('')
    setSshInstalling(true)
    try {
      const res = await api.sshInstallDevice({
        device_name: pairName.trim() || 'Linux Server',
        host: linuxHost.trim(),
        port: Number(linuxPort) || 22,
        username: linuxUser.trim(),
        ...(linuxAuth === 'password'
          ? { password: linuxPassword }
          : { private_key: linuxKey, passphrase: linuxPassphrase }),
        allowed_roots: pairRoots(),
      })
      setSshResult(res)
      await refreshDevices().catch(() => {})
      if (res.online) {
        flash(`Linux 设备 ${res.device_name} 已安装并上线`, 'ok')
      } else {
        flash(`设备 ${res.device_name} 已安装，但暂未连上服务端（仍离线），请查看安装结果详情`, 'info')
      }
    } catch (err) {
      setSshError((err as Error).message)
      flash((err as Error).message, 'err')
    } finally {
      setSshInstalling(false)
    }
  }

  const toggleFullControl = async (d: Device) => {
    setTogglingFC(d.id)
    try {
      const nextFC = !d.policy?.full_control
      await api.updateDevice(d.id, { policy: { ...d.policy, full_control: nextFC } })
      await refreshDevices()
      flash(nextFC ? `已为 ${d.name} 开启完全控制` : `已关闭 ${d.name} 的完全控制`, nextFC ? 'ok' : 'info')
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setTogglingFC('')
    }
  }

  const trackUpdate = (id: string, name: string, target: string) => {
    setTracking((prev) => ({ ...prev, [id]: target }))
    const deadline = Date.now() + 100_000
    const timer = window.setInterval(async () => {
      if (Date.now() > deadline) {
        window.clearInterval(timer)
        setTracking((prev) => {
          const next = { ...prev }
          delete next[id]
          return next
        })
        flash(`${name} 仍在更新中，可稍后在卡片进度或列表中查看`, 'info')
        await refreshDevices().catch(() => {})
        return
      }
      try {
        const now = await api.getDevice(id)
        if (now.version === target) {
          window.clearInterval(timer)
          setTracking((prev) => {
            const next = { ...prev }
            delete next[id]
            return next
          })
          flash(`${name} 已成功更新到 v${target}`, 'ok')
          await refreshDevices()
        }
      } catch {
        // mid-restart connection errors are expected
      }
    }, 3500)
  }

  const pushUpdate = async (d: Device, version?: string) => {
    setPushing(d.id)
    try {
      const res = await api.pushDeviceUpdate(d.id, version)
      const target = String(res.to || version || '')
      if (res.already_current) {
        flash(`${d.name} 已经是目标版本 v${target}`, 'info')
        await refreshDevices()
      } else if (res.queued) {
        flash(`${d.name} 当前离线，已加入上线自动更新队列（目标 v${target}）`, 'info')
        await refreshDevices()
      } else {
        flash(`已向 ${d.name} 下发 v${target}，执行端将下载、校验签名并自动重启…`, 'info')
        trackUpdate(d.id, d.name, target)
      }
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setPushing('')
    }
  }

  const pushAll = async () => {
    setPushingAll(true)
    try {
      const ids = outdated.filter((d) => d.my_role === 'owner').map((d) => d.id)
      const res = await api.pushUpdateAll(ids.length ? { device_ids: ids } : {})
      const reached = res.reached || []
      const queued = Array.isArray(res.queued) ? res.queued : []
      const already = Array.isArray(res.already_current) ? res.already_current : []
      if (reached.length || queued.length) {
        flash(`更新已下发：在线下发 ${reached.length} 台，离线排队 ${queued.length} 台${already.length ? `，已是最新 ${already.length} 台` : ''}`, 'info')
        for (const d of devices) {
          if (reached.includes(d.name) && res.to) trackUpdate(d.id, d.name, String(res.to))
        }
        await refreshDevices()
      } else {
        flash('没有需要推送的可管理设备（请确认你有设备 owner 权限）', 'info')
      }
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setPushingAll(false)
    }
  }

  const generateKey = async () => {
    setGeneratingKey(true)
    try {
      await api.createSigningKey()
      flash('已生成执行端签名密钥，现在可以发布新版客户端', 'ok')
      await loadReleases()
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setGeneratingKey(false)
    }
  }

  const toggleCheck = (id: string) => {
    setCheckedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  const operableFilteredIds = filteredDevices.filter((d) => d.my_role !== 'viewer').map((d) => d.id)
  const allChecked = operableFilteredIds.length > 0 && operableFilteredIds.every((id) => checkedIds.includes(id))

  const exportDevicesCsv = () => {
    const list = checkedIds.length ? devices.filter((d) => checkedIds.includes(d.id)) : filteredDevices
    if (!list.length) {
      flash('当前没有可导出的设备', 'info')
      return
    }
    const esc = (v: unknown) => `"${String(v ?? '').replace(/"/g, '""')}"`
    const header = ['名称', '主机名', '分组', '标签', '系统', '架构', '客户端版本', '状态', '急停中', '我的角色', '完全控制', '禁止截屏', '允许远程键鼠', '允许工作目录', '最后心跳']
    const lines = [header.map(esc).join(',')]
    for (const d of list) {
      lines.push(
        [
          d.name, d.hostname, d.group_name || '', (d.tags || []).join(' '), d.os, d.arch, d.version,
          d.status, d.paused ? '是' : '否', d.my_role || '', d.policy?.full_control ? '是' : '否',
          d.policy?.block_screen_capture ? '是' : '否', d.policy?.allow_remote_input ? '是' : '否',
          formatRoots(d.allowed_roots),
          d.last_seen_at ? new Date(d.last_seen_at).toLocaleString('zh-CN', { hour12: false }) : '',
        ].map(esc).join(',')
      )
    }
    const stamp = new Date().toISOString().replace(/[:T]/g, '-').slice(0, 19)
    saveBlobDownload(new Blob(['\uFEFF' + lines.join('\r\n')], { type: 'text/csv;charset=utf-8' }), `devices-${stamp}.csv`)
    flash('设备列表 CSV 已导出')
  }

  const phaseLabel: Record<string, string> = {
    queued: '排队等待上线',
    pushed: '已下发指令',
    downloading: '下载更新包',
    verifying: '校验签名与替换',
    restarting: '重启切换中',
    done: '更新完成',
    failed: '更新失败',
  }

  return (
    <div className="page-container">
      <div className="page-head">
        <div>
          <h2 className="page-title"><IconMonitor size={21} /> 设备管理</h2>
          <div className="page-desc">管理已配对的执行端、分组标签、批量命令、版本更新与回滚、远程屏幕和多人共享</div>
        </div>
        <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
          <button className="btn" onClick={() => setShowBatch(true)}>
            <IconTerminal size={14} /> 批量命令
          </button>
          <button
            className="btn"
            onClick={() => { setReleaseTargetIds(checkedIds); setShowReleasesModal(true) }}
          >
            <IconList size={14} /> 版本历史与回滚
          </button>
          <button
            className="btn btn-primary"
            onClick={() => {
              setPairRes(null)
              setSshResult(null)
              setSshError('')
              setPairMode('windows')
              setPairName('我的 Windows 电脑')
              setAllowAll(true)
              setShowPair(true)
            }}
          >
            <IconPlus size={15} /> 添加设备
          </button>
        </div>
      </div>

      <div className="stat-grid stat-grid-4">
        <div className="stat-card">
          <div className="stat-label"><IconMonitor size={14} /> 设备总数</div>
          <div className="stat-value">{devices.length}</div>
        </div>
        <div className="stat-card">
          <div className="stat-label"><span className="dot dot-online" /> 当前在线</div>
          <div className="stat-value" style={{ color: onlineCount ? 'var(--ok-text)' : undefined }}>{onlineCount}</div>
        </div>
        <div className="stat-card">
          <div className="stat-label"><IconShield size={14} /> 完全控制</div>
          <div className="stat-value" style={{ color: fullControlCount ? 'var(--danger-text)' : undefined }}>{fullControlCount}</div>
        </div>
        <div className="stat-card">
          <div className="stat-label"><IconUpload size={14} /> 待更新客户端</div>
          <div className="stat-value" style={{ color: outdated.length ? 'var(--accent-text)' : undefined }}>{outdated.length}</div>
        </div>
      </div>

      <section className="release-bar">
        <div className="release-bar-main">
          <span className="release-k">Client Release</span>
          <span className="release-v mono">v{latestWin?.version || '—'}</span>
          <span className="muted">
            {latestWin
              ? `发布于 ${formatTime(Date.parse(latestWin.published_at || '') || 0)} · ${formatBytes(latestWin.size || 0)} · 服务端 v${serverVersion}`
              : '尚未发布执行端；上传后可推送到在线或离线排队设备'}
          </span>
          {outdated.length > 0 && <span className="pill pill-high">{outdated.length} 台待更新</span>}
        </div>
        <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
          {isAdmin && !releases?.signing_key_configured && releases && (
            <button className="btn btn-sm btn-ghost" onClick={generateKey} disabled={generatingKey} title="生成用于签署执行端更新包的 Ed25519 密钥">
              <IconKey size={14} /> {generatingKey ? '生成中…' : '生成签名密钥'}
            </button>
          )}
          {isAdmin && (
            <button
              className="btn btn-sm btn-primary"
              onClick={() => setShowAutoBuild(true)}
              disabled={!releases?.signing_key_configured}
              title={releases?.signing_key_configured ? '在服务端自动编译、签名发布新版客户端（可选立即同步更新到设备）' : '请先生成签名密钥'}
            >
              <IconRefresh size={14} /> 自动构建新版
            </button>
          )}
          {isAdmin && (
            <button className="btn btn-sm" onClick={() => setShowPublish(true)} disabled={!releases?.signing_key_configured}
              title={releases?.signing_key_configured ? '上传并签名发布新版执行端' : '请先生成签名密钥'}>
              <IconArrowUp size={14} /> 上传新版
            </button>
          )}
          {outdated.some((d) => d.my_role === 'owner') && (
            <button className="btn btn-sm btn-primary" onClick={() => void pushAll()} disabled={pushingAll} title="向所有可管理的待更新设备推送最新版本；离线设备自动排队，上线后补推">
              <IconUpload size={14} /> {pushingAll ? '下发中…' : `推送更新到 ${outdated.filter((d) => d.my_role === 'owner').length} 台待更新设备`}
            </button>
          )}
        </div>
      </section>

      <section className="batch-toolbar">
        <div className="row" style={{ gap: 10, flexWrap: 'wrap', flex: 1 }}>
          <label className="toggle-inline" title="勾选/取消当前筛选结果中的可操作设备">
            <input
              type="checkbox"
              checked={allChecked}
              onChange={() => {
                if (allChecked) setCheckedIds((prev) => prev.filter((id) => !operableFilteredIds.includes(id)))
                else setCheckedIds((prev) => Array.from(new Set([...prev, ...operableFilteredIds])))
              }}
            />
            <span style={{ fontSize: 12 }}>全选</span>
          </label>
          <div className="search-box-inline" style={{ minWidth: 220, flex: 1, maxWidth: 360 }}>
            <IconSearch size={13} />
            <input value={search} onChange={(e) => setSearch(e.target.value)} placeholder="搜索名称、主机名、分组、标签…" />
          </div>
          <Choice label="设备分组" className="compact" value={groupFilter} onChange={setGroupFilter}
            items={[{value:'',label:'全部分组'}, {value:'__ungrouped__',label:'未分组'}, ...choiceItems(allGroups)]} />
          {(search || groupFilter) && (
            <button className="btn btn-sm btn-ghost" onClick={() => { setSearch(''); setGroupFilter('') }}>清除筛选</button>
          )}
        </div>
        <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
          {checkedIds.length > 0 && (
            <span className="pill pill-accent mono">已选 {checkedIds.length}</span>
          )}
          <button className="btn btn-sm" onClick={() => setShowBatch(true)}>
            <IconTerminal size={13} /> 批量命令
          </button>
          <button
            className="btn btn-sm"
            onClick={() => { setReleaseTargetIds(checkedIds); setShowReleasesModal(true) }}
          >
            <IconUpload size={13} /> 推送指定版本
          </button>
          <button className="btn btn-sm" onClick={exportDevicesCsv}>
            <IconDownload size={13} /> 导出 CSV
          </button>
        </div>
      </section>

      {search || groupFilter ? (
        <div className="muted" style={{ marginBottom: 10, fontSize: 12 }}>筛选结果：{filteredDevices.length} / {devices.length} 台设备</div>
      ) : null}

      <div className="grid-2">
        {filteredDevices.map((d) => {
          const rel = releaseFor(d.os || 'windows', d.arch || 'amd64')
          const needsUpdate = Boolean(rel && rel.version !== d.version)
          const captureOk = canCapture(d)
          const grant = inputGrants?.[d.id]
          const grantLive = Boolean(grant && grant.expires_at > Date.now())
          const st = d.update_state
          const showUpdateTrack =
            Boolean(tracking[d.id]) ||
            Boolean(d.pending_update_version) ||
            Boolean(st && st.phase !== 'done' && st.updated_at && Date.now() - st.updated_at < 30 * 60 * 1000) ||
            Boolean(st && st.phase === 'done' && st.updated_at && Date.now() - st.updated_at < 60_000)
          return (
            <div key={d.id} className="card device-card">
              <div className="row-between" style={{ marginBottom: 12 }}>
                <div className="row" style={{ flexWrap: 'nowrap', gap: 10 }}>
                  {d.my_role !== 'viewer' ? (
                    <input
                      type="checkbox"
                      checked={checkedIds.includes(d.id)}
                      onChange={() => toggleCheck(d.id)}
                      title="加入批量操作"
                      style={{ width: 15, height: 15, accentColor: 'var(--ink)', flexShrink: 0 }}
                    />
                  ) : null}
                  <div className="device-card-head-icon"><IconMonitor size={20} /></div>
                  <div>
                    <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
                      <strong style={{ fontSize: 15.5 }}>{d.name}</strong>
                      {d.my_role && <span className="pill" style={{ fontSize: 10, padding: '1px 7px' }}>{d.my_role}</span>}
                      {needsUpdate && (
                        <button
                          type="button"
                          className="pill pill-high ver-pill"
                          title={`点击推送到最新 v${rel?.version}（离线自动排队），或在「策略与共享」外选择其他历史版本`}
                          onClick={() => pushUpdate(d)}
                        >
                          v{d.version} → v{rel?.version}
                        </button>
                      )}
                    </div>
                    <div className="muted mono" style={{ fontSize: 11.5 }}>{d.hostname || '—'} · {d.os}/{d.arch}</div>
                  </div>
                </div>
                <span className="row" style={{ gap: 6, flexWrap: 'nowrap' }}>
                  <span className={`dot ${d.paused ? 'dot-paused' : d.status === 'online' ? 'dot-online' : 'dot-offline'}`} />
                  <span style={{ fontSize: 12, color: 'var(--text-soft)' }}>{d.paused ? '已急停' : d.status === 'online' ? '在线' : '离线'}</span>
                </span>
              </div>

              {(d.group_name || (d.tags && d.tags.length > 0) || grantLive) && (
                <div className="row" style={{ gap: 6, flexWrap: 'wrap', marginBottom: 10 }}>
                  {d.group_name && <span className="pill pill-accent">{d.group_name}</span>}
                  {(d.tags || []).map((t) => <span key={t} className="pill">{t}</span>)}
                  {grantLive && grant && <span className="pill pill-high" title={`授权给 ${grant.by} 的远程键鼠控制正在进行`}>键鼠控制中：{grant.by}</span>}
                </div>
              )}

              <div className="device-meta-grid">
                <div className="device-meta-item">
                  <span className="device-meta-k">Version / Shell</span>
                  <span className="device-meta-v">
                    v{d.version || '—'} · {d.shell || 'powershell'}
                    {needsUpdate && d.status !== 'online' && !d.pending_update_version && (
                      <span className="ver-next"> → v{rel?.version}（上线后自动检查）</span>
                    )}
                  </span>
                </div>
                <div className="device-meta-item">
                  <span className="device-meta-k">Last Heartbeat</span>
                  <span className="device-meta-v">{formatTime(d.last_seen_at)}</span>
                </div>
                <div className="device-meta-item span-2">
                  <span className="device-meta-k">Allowed Roots</span>
                  <span className="device-meta-v wrap">{formatRoots(d.allowed_roots)}</span>
                </div>
              </div>

              {showUpdateTrack && st && (
                <div className={`upd-track-box ${st.phase === 'failed' ? 'failed' : ''}`}>
                  <div className="row-between" style={{ marginBottom: 5, fontSize: 11.5 }}>
                    <span className="mono" style={{ fontWeight: 600 }}>
                      {phaseLabel[st.phase] || st.phase}{st.version ? ` → v${st.version}` : ''}
                    </span>
                    {st.updated_at && <span className="mono muted">{new Date(st.updated_at).toLocaleTimeString('zh-CN', { hour12: false })}</span>}
                  </div>
                  {st.message && <div className="muted" style={{ fontSize: 11.5, marginBottom: 5, wordBreak: 'break-all' }}>{st.message}</div>}
                  {st.phase !== 'failed' && st.phase !== 'done' && (
                    <div className="progress" style={{ height: 4 }}><i style={{ width: `${Math.min(100, Math.max(4, (st.progress || (st.phase === 'pushed' ? 0.1 : 0)) * 100))}%` }} /></div>
                  )}
                </div>
              )}

              {d.policy?.full_control && (
                <div style={{ marginTop: 10 }}>
                  <span className="pill pill-critical">完全控制已开启 · 危险操作免授权</span>
                </div>
              )}

              <div className="row-between" style={{ marginTop: 14, paddingTop: 12, borderTop: '1px solid var(--border)' }}>
                <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
                  <button className="btn btn-primary btn-sm" onClick={() => onSelectDevice(d.id)}>
                    <IconChat size={13} /> 进入对话
                  </button>
                  {d.my_role !== 'viewer' && (
                    <button
                      className="btn btn-sm"
                      onClick={() => setPreviewId(d.id)}
                      disabled={!captureOk}
                      title={
                        d.status !== 'online'
                          ? '设备离线'
                          : d.paused
                            ? '设备已急停'
                            : !captureOk
                              ? `执行端 v${d.version || '—'} 不支持屏幕预览，请先更新到最新版本`
                              : '屏幕预览与远程键鼠控制'
                      }
                    >
                      <IconEye size={13} /> 屏幕预览
                    </button>
                  )}
                  {d.my_role === 'owner' && (
                    <button className="btn btn-sm" onClick={() => setEditing(d)}>策略与共享</button>
                  )}
                </div>
                <div className="row" style={{ gap: 6, flexWrap: 'wrap', justifyContent: 'flex-end' }}>
                  {d.my_role === 'owner' && (
                    <>
                      {(needsUpdate || d.pending_update_version) && (
                        <button
                          type="button"
                          className="btn btn-sm btn-accent"
                          disabled={pushing === d.id}
                          title={d.status !== 'online' ? '设备当前离线：点击后自动加入上线更新队列' : `推送 v${rel?.version} 到设备`}
                          onClick={() => pushUpdate(d)}
                        >
                          <IconUpload size={13} /> {pushing === d.id ? '下发中…' : d.status !== 'online' ? '排队更新' : '推送更新'}
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-sm btn-ghost"
                        title="选择指定历史版本推送（回滚）"
                        onClick={() => { setReleaseTargetIds([d.id]); setShowReleasesModal(true) }}
                      >
                        选版本
                      </button>
                      <button
                        type="button"
                        className={`btn btn-sm ${d.policy?.full_control ? 'btn-danger' : 'btn-ghost'}`}
                        disabled={togglingFC === d.id}
                        title="切换完全控制模式"
                        onClick={() => toggleFullControl(d)}
                      >
                        {d.policy?.full_control ? '关闭完全控制' : '完全控制'}
                      </button>
                      <button
                        className="icon-btn"
                        title="吊销设备"
                        style={{ color: 'var(--danger-text)' }}
                        onClick={async () => {
                          if (!confirm(`确定永久吊销设备 "${d.name}"？吊销后本机 Token 立即失效。`)) return
                          await api.revokeDevice(d.id)
                          flash('设备已吊销')
                          await refreshDevices()
                        }}
                      >
                        <IconTrash size={15} />
                      </button>
                    </>
                  )}
                </div>
              </div>
            </div>
          )
        })}
      </div>
      {!filteredDevices.length && (
        <div className="card muted" style={{ textAlign: 'center', padding: '32px 20px', marginTop: 12 }}>
          {devices.length ? '没有符合搜索或分组筛选条件的设备' : '尚未添加任何设备，点击右上角「添加设备」生成一键安装包或配对码'}
        </div>
      )}

      {showPair && (
        <div className="modal-mask" onClick={() => { if (!sshInstalling) setShowPair(false) }}>
          <div className="modal" onClick={(e) => e.stopPropagation()}>
            <div className="row-between" style={{ marginBottom: 16 }}>
              <strong style={{ fontSize: 17 }}>添加新设备（Windows 一键安装 / Linux SSH 安装）</strong>
              <button className="icon-btn" onClick={() => setShowPair(false)} disabled={sshInstalling}><IconX size={16} /></button>
            </div>
            {!pairRes && !sshResult ? (
              <>
                <div className="seg" style={{ marginBottom: 14 }}>
                  <button
                    type="button"
                    className={pairMode === 'windows' ? 'active' : ''}
                    onClick={() => {
                      setPairMode('windows')
                      setSshError('')
                      if (pairName === '我的 Linux 服务器') setPairName('我的 Windows 电脑')
                    }}
                    disabled={sshInstalling}
                  >
                    Windows 电脑
                  </button>
                  <button
                    type="button"
                    className={pairMode === 'linux' ? 'active' : ''}
                    onClick={() => {
                      setPairMode('linux')
                      setSshError('')
                      if (pairName === '我的 Windows 电脑' || !pairName.trim()) setPairName('我的 Linux 服务器')
                    }}
                    disabled={sshInstalling}
                  >
                    Linux 服务器（SSH 自动安装）
                  </button>
                </div>
                {pairMode === 'windows' ? (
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
                  <form onSubmit={installLinux}>
                    <div className="muted" style={{ fontSize: 12, lineHeight: 1.6, marginBottom: 12 }}>
                      服务端通过 SSH 连接目标 Linux 主机，自动上传执行端、完成配对并配置 systemd 开机自启。
                      SSH 密码或私钥仅用于本次安装，不会保存到服务端。
                    </div>
                    {sshError && <div className="alert alert-err" style={{ marginBottom: 12, whiteSpace: 'pre-wrap' }}>{sshError}</div>}
                    <div className="field">
                      <label>设备备注名称</label>
                      <input className="input" value={pairName} onChange={(e) => setPairName(e.target.value)} required disabled={sshInstalling} />
                    </div>
                    <div style={{ display: 'grid', gridTemplateColumns: 'minmax(0, 1fr) 110px', gap: 10 }}>
                      <div className="field">
                        <label>主机地址（IP 或域名）</label>
                        <input className="input mono" value={linuxHost} onChange={(e) => setLinuxHost(e.target.value)} placeholder="192.168.1.10 或 server.example.com" required disabled={sshInstalling} />
                      </div>
                      <div className="field">
                        <label>SSH 端口</label>
                        <input className="input mono" type="number" min={1} max={65535} value={linuxPort} onChange={(e) => setLinuxPort(e.target.value)} required disabled={sshInstalling} />
                      </div>
                    </div>
                    <div className="field">
                      <label>SSH 用户名</label>
                      <input className="input mono" value={linuxUser} onChange={(e) => setLinuxUser(e.target.value)} placeholder="root" required disabled={sshInstalling} />
                    </div>
                    <div className="seg" style={{ marginBottom: 12 }}>
                      <button type="button" className={linuxAuth === 'password' ? 'active' : ''} onClick={() => setLinuxAuth('password')} disabled={sshInstalling}>密码认证</button>
                      <button type="button" className={linuxAuth === 'key' ? 'active' : ''} onClick={() => setLinuxAuth('key')} disabled={sshInstalling}>私钥认证</button>
                    </div>
                    {linuxAuth === 'password' ? (
                      <div className="field">
                        <label>SSH 密码</label>
                        <input className="input" type="password" autoComplete="new-password" value={linuxPassword} onChange={(e) => setLinuxPassword(e.target.value)} required disabled={sshInstalling} />
                      </div>
                    ) : (
                      <>
                        <div className="field">
                          <label>SSH 私钥（PEM / OpenSSH 格式）</label>
                          <textarea className="textarea mono" rows={4} value={linuxKey} onChange={(e) => setLinuxKey(e.target.value)} placeholder="-----BEGIN OPENSSH PRIVATE KEY-----" required disabled={sshInstalling} style={{ fontSize: 11 }} />
                        </div>
                        <div className="field">
                          <label>私钥口令（可选）</label>
                          <input className="input" type="password" autoComplete="new-password" value={linuxPassphrase} onChange={(e) => setLinuxPassphrase(e.target.value)} disabled={sshInstalling} />
                        </div>
                      </>
                    )}
                    <label className="toggle" style={{ marginBottom: 10 }}>
                      <span>允许访问所有文件夹和盘符（推荐，默认 <code>*</code>）</span>
                      <input type="checkbox" checked={allowAll} onChange={(e) => setAllowAll(e.target.checked)} disabled={sshInstalling} />
                    </label>
                    {!allowAll && (
                      <div className="field">
                        <label>指定允许访问的目录（每行一个）</label>
                        <textarea className="textarea mono" value={pairRoot} onChange={(e) => setPairRoot(e.target.value)} placeholder="/home/user/work" disabled={sshInstalling} />
                      </div>
                    )}
                    <button className="btn btn-primary btn-block" type="submit" disabled={sshInstalling}>
                      {sshInstalling ? '正在通过 SSH 安装并配对客户端…' : 'SSH 连接并自动安装客户端'}
                    </button>
                  </form>
                )}
              </>
            ) : sshResult ? (
              <div className="stack">
                <div className="dl-card">
                  <div className="row-between" style={{ marginBottom: 8 }}>
                    <span style={{ fontWeight: 700, fontSize: 14 }}>
                      {sshResult.online ? 'Linux 客户端安装并上线成功' : '客户端已安装，但尚未上线'}
                    </span>
                    <span className="row" style={{ gap: 5, fontSize: 12, color: sshResult.online ? 'var(--ok)' : 'var(--muted-2)' }}>
                      <span className={`dot ${sshResult.online ? 'dot-online' : 'dot-offline'}`} />
                      {sshResult.online ? '在线' : '离线'}
                    </span>
                  </div>
                  <div className="muted" style={{ lineHeight: 1.7 }}>
                    设备：<strong>{sshResult.device_name}</strong>（{sshResult.host}，linux/{sshResult.arch}）
                    {sshResult.version && <> · 客户端版本 v{sshResult.version}</>}
                    <br />
                    开机自启：{sshResult.autostart ? '已配置并重启 systemd 服务' : '未配置（已尝试后台启动）'}
                    {sshResult.service_state && (
                      <>
                        <br />运行检查：<code>{sshResult.service_state.split('\n')[0]}</code>
                      </>
                    )}
                  </div>
                  {sshResult.reused_device && (
                    <div className="muted" style={{ marginTop: 8, fontSize: 12 }}>
                      已复用该主机原有的设备配对记录（原设备 ID 不变），并替换为最新二进制后重启服务。
                    </div>
                  )}
                  {sshResult.warning && (
                    <div className={`alert ${sshResult.online ? 'alert-info' : 'alert-err'}`} style={{ marginTop: 10, marginBottom: 0, whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>
                      {sshResult.warning}
                    </div>
                  )}
                </div>
                {!sshResult.online && (
                  <div className="muted" style={{ fontSize: 12, lineHeight: 1.6 }}>
                    排查建议：在目标 Linux 主机执行 <code>systemctl status remote-agent</code> 或{' '}
                    <code>journalctl -u remote-agent -n 50 --no-pager</code> 查看服务状态；也可重新使用本窗口的 SSH 安装（会自动复用原设备记录修复）。
                  </div>
                )}
                <div className="row">
                  <button className="btn btn-sm" onClick={() => { setSshResult(null); setSshError('') }} disabled={sshInstalling}>
                    继续安装其他主机
                  </button>
                  <button className="btn btn-primary btn-sm" onClick={() => { setShowPair(false); refreshDevices() }}>
                    完成并刷新列表
                  </button>
                </div>
              </div>
            ) : pairRes ? (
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
                      提示：自建未签名程序首次双击若出现 SmartScreen 提示，点「更多信息 → 仍要运行」即可。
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
            ) : null}
          </div>
        </div>
      )}

      {editing && (
        <DeviceSettingsModal
          isOwner={editing.owner_id === userId}
          device={editing}
          groups={allGroups}
          onClose={() => setEditing(null)}
          onSaved={async () => { setEditing(null); await refreshDevices(); flash('设备配置已下发') }}
          flash={flash}
        />
      )}

      {preview && (
        <ScreenControlModal
          device={preview}
          liveGrant={inputGrants?.[preview.id]}
          onClose={() => setPreviewId('')}
        />
      )}

      {showAutoBuild && (
        <AutoBuildAgentModal
          serverVersion={serverVersion}
          current={latestWin}
          devices={devices}
          autoBuildReady={releases?.auto_build_ready}
          autoBuildError={releases?.auto_build_error}
          onClose={() => setShowAutoBuild(false)}
          onBuilt={async (res: AutoBuildResult) => {
            setShowAutoBuild(false)
            const plats = res.releases.map((r) => `${r.os}/${r.arch}`).join('、')
            const pushLabel = res.canary ? '灰度更新' : '同步更新'
            const pushText = res.pushed
              ? `；${pushLabel}：在线下发 ${res.reached.length} 台，离线排队 ${res.queued.length} 台，已是最新 ${res.already_current.length} 台`
              : '（已跳过推送）'
            flash(`已自动构建并发布客户端 v${res.version}（${plats}）${pushText}${res.push_error ? `；推送异常：${res.push_error}` : ''}`, res.push_error ? 'info' : 'ok')
            await Promise.allSettled([loadReleases(), refreshDevices()])
          }}
        />
      )}

      {showPublish && (
        <PublishAgentModal
          serverVersion={serverVersion}
          current={latestWin}
          onClose={() => setShowPublish(false)}
          onPublished={async (rel) => {
            setShowPublish(false)
            flash(`已发布执行端 v${rel.version}（${rel.os}/${rel.arch}）并归档到版本历史`, 'ok')
            await loadReleases()
            await refreshDevices()
          }}
          flash={flash}
        />
      )}

      {showBatch && (
        <BatchExecModal
          devices={devices}
          initialDeviceIds={checkedIds}
          onClose={() => setShowBatch(false)}
          flash={flash}
        />
      )}

      {showReleasesModal && (
        <ReleaseHistoryModal
          releases={releases}
          devices={devices}
          selectedDeviceIds={releaseTargetIds}
          isAdmin={isAdmin}
          onClose={() => setShowReleasesModal(false)}
          onRefreshReleases={loadReleases}
          onDevicesRefresh={refreshDevices}
          flash={flash}
        />
      )}
    </div>
  )
}

function AutoBuildAgentModal({
  serverVersion,
  current,
  devices,
  autoBuildReady,
  autoBuildError,
  onClose,
  onBuilt,
}: {
  serverVersion: string
  current?: AgentRelease
  devices: Device[]
  autoBuildReady?: boolean
  autoBuildError?: string
  onClose: () => void
  onBuilt: (res: AutoBuildResult) => Promise<void> | void
}) {
  const [version, setVersion] = useState(() => nextClientVersion(serverVersion, current?.version))
  const [notes, setNotes] = useState('')
  const [pushMode, setPushMode] = useState<'all' | 'canary' | 'none'>('all')
  const [canaryIds, setCanaryIds] = useState<string[]>([])
  const [building, setBuilding] = useState(false)
  const [error, setError] = useState('')

  const activeDevices = devices.filter((d) => d.status !== 'revoked')
  const toggleCanary = (id: string) => {
    setCanaryIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!version.trim()) {
      setError('请填写版本号')
      return
    }
    if (pushMode === 'canary' && canaryIds.length === 0) {
      setError('灰度发布至少需要勾选一台目标设备')
      return
    }
    setError('')
    setBuilding(true)
    try {
      const res = await api.autoBuildAgent({
        version: version.trim(),
        notes: notes.trim(),
        push: pushMode !== 'none',
        device_ids: pushMode === 'canary' ? canaryIds : undefined,
      })
      await onBuilt(res)
    } catch (err) {
      setError((err as Error).message)
      setBuilding(false)
    }
  }

  return (
    <div className="modal-mask" onClick={() => { if (!building) onClose() }}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <div className="row-between" style={{ marginBottom: 16 }}>
          <strong style={{ fontSize: 17 }}>自动构建新版客户端并同步更新</strong>
          <button className="icon-btn" onClick={onClose} disabled={building}><IconX size={16} /></button>
        </div>
        <div className="dl-card" style={{ marginBottom: 14 }}>
          <div className="muted" style={{ lineHeight: 1.6 }}>
            直接读取服务端构建源码（<code>AGENT_BUILD_DIR</code>），按当前服务端代码交叉编译执行端，
            自动签名并写入发布清单与版本历史。支持全量推送、灰度指定设备验证，或仅发布不推送。
          </div>
        </div>
        {autoBuildReady === false && (
          <div className="alert alert-err" style={{ marginBottom: 12 }}>
            服务端自动构建环境尚未就绪：{autoBuildError || '请检查构建源码目录与 Go 工具链配置'}
          </div>
        )}
        {error && <div className="alert alert-err" style={{ marginBottom: 12, whiteSpace: 'pre-wrap', wordBreak: 'break-word' }}>{error}</div>}
        <form onSubmit={submit}>
          <div className="field">
            <label>新版客户端版本号</label>
            <input className="input mono" value={version} onChange={(e) => setVersion(e.target.value)} placeholder="例如 1.9.1" required disabled={building} />
            {current && <div className="muted" style={{ marginTop: 4, fontSize: 12 }}>当前最新已发布：v{current.version}（默认建议 {nextClientVersion(serverVersion, current.version)}）</div>}
          </div>
          <div className="field">
            <label>更新说明（可选，设备端可见）</label>
            <textarea className="textarea" value={notes} onChange={(e) => setNotes(e.target.value)} placeholder="本次更新内容摘要" rows={2} disabled={building} />
          </div>
          <div className="field" style={{ marginBottom: 12 }}>
            <label>推送策略</label>
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
              {([
                ['all', '全量推送（所有可管理设备）'],
                ['canary', '灰度推送（仅勾选设备）'],
                ['none', '仅发布不推送'],
              ] as const).map(([mode, text]) => (
                <button
                  key={mode}
                  type="button"
                  disabled={building}
                  className={`btn btn-sm ${pushMode === mode ? 'btn-primary' : 'btn-ghost'}`}
                  onClick={() => setPushMode(mode)}
                >
                  {text}
                </button>
              ))}
            </div>
          </div>
          {pushMode === 'canary' && (
            <div className="field" style={{ marginBottom: 12 }}>
              <div className="row-between" style={{ marginBottom: 6 }}>
                <label style={{ margin: 0 }}>选择灰度设备（已选 {canaryIds.length} 台）</label>
                <div style={{ display: 'flex', gap: 6 }}>
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={building}
                    onClick={() => setCanaryIds(activeDevices.filter((d) => d.status === 'online').map((d) => d.id))}
                  >
                    仅选在线
                  </button>
                  <button
                    type="button"
                    className="btn btn-ghost btn-sm"
                    disabled={building}
                    onClick={() => setCanaryIds([])}
                  >
                    清空
                  </button>
                </div>
              </div>
              <div style={{ maxHeight: 160, overflowY: 'auto', border: '1px solid var(--border)', borderRadius: 'var(--r-sm)', padding: 6, display: 'flex', flexDirection: 'column', gap: 4 }}>
                {activeDevices.length === 0 ? (
                  <div className="muted" style={{ fontSize: 12, padding: 6 }}>暂无可推送设备</div>
                ) : activeDevices.map((d) => (
                  <label key={d.id} style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12.5, padding: '4px 6px', cursor: 'pointer' }}>
                    <input
                      type="checkbox"
                      checked={canaryIds.includes(d.id)}
                      onChange={() => toggleCanary(d.id)}
                      disabled={building}
                    />
                    <span className={`dot ${d.status === 'online' ? 'dot-online' : 'dot-offline'}`} />
                    <span style={{ fontWeight: 500 }}>{d.name}</span>
                    <span className="muted mono" style={{ fontSize: 11 }}>{d.os}/{d.arch} · v{d.version || '?'}</span>
                  </label>
                ))}
              </div>
            </div>
          )}
          <div className="muted" style={{ marginBottom: 12, fontSize: 12 }}>
            默认构建平台：windows/amd64、linux/amd64（可通过 <code>AGENT_BUILD_PLATFORMS</code> 调整）。首次完整编译可能需要 30–90 秒，请耐心等待。
          </div>
          <button className="btn btn-primary btn-block" type="submit" disabled={building}>
            {building
              ? '正在服务端编译、签名与发布…请勿关闭'
              : pushMode === 'canary'
                ? `自动构建、签名发布并灰度推送（${canaryIds.length} 台）`
                : pushMode === 'none'
                  ? '仅自动构建并签名发布'
                  : '自动构建、签名发布并全量更新'}
          </button>
        </form>
      </div>
    </div>
  )
}

function PublishAgentModal({
  serverVersion,
  current,
  onClose,
  onPublished,
  flash,
}: {
  serverVersion: string
  current?: AgentRelease
  onClose: () => void
  onPublished: (rel: AgentRelease) => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [file, setFile] = useState<File | null>(null)
  const [version, setVersion] = useState(serverVersion.replace(/^v/, ''))
  const [notes, setNotes] = useState('')
  const [osName, setOs] = useState('windows')
  const [arch, setArch] = useState('amd64')
  const [progress, setProgress] = useState<number | null>(null)
  const [error, setError] = useState('')
  const [dragOver, setDragOver] = useState(false)
  const fileInput = useRef<HTMLInputElement>(null)

  const pick = (f: File | null | undefined) => {
    setError('')
    if (!f) return
    if (f.size > 96 * 1024 * 1024) {
      setError('文件超过 96MB 上限')
      return
    }
    setFile(f)
    const m = f.name.match(/agentd-(\w+)-(\w+)/)
    if (m) {
      if (['windows', 'linux', 'darwin'].includes(m[1])) setOs(m[1])
      if (['amd64', 'arm64', '386'].includes(m[2])) setArch(m[2])
    }
  }

  const submit = async () => {
    if (!file) {
      setError('请先选择 agentd 二进制文件')
      return
    }
    setError('')
    setProgress(0)
    try {
      const rel = await api.publishAgent(file, version.trim(), notes.trim(), osName, arch, setProgress)
      onPublished(rel)
    } catch (err) {
      setError((err as Error).message)
      setProgress(null)
      flash((err as Error).message, 'err')
    }
  }

  return (
    <div className="modal-mask" onClick={onClose}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <div className="row-between" style={{ marginBottom: 16 }}>
          <strong style={{ fontSize: 17 }}>上传并发布新版执行端</strong>
          <button className="icon-btn" onClick={onClose}><IconX size={16} /></button>
        </div>

        <div className="dl-card" style={{ marginBottom: 14 }}>
          <div className="muted" style={{ lineHeight: 1.6 }}>
            使用 <code>scripts/build.ps1 -Version 1.3.2</code> 构建后，上传 <code>bin/agentd.exe</code>（或 <code>bin/agentd-windows-amd64.exe</code>）。
            服务端会用 Ed25519 私钥签名并写入 manifest；发布后可一键推送到在线设备，新配对的一键安装包也会使用该版本。
            {current && <> 当前已发布：<strong>v{current.version}</strong>（{current.os}/{current.arch}，{formatTime(Date.parse(current.published_at || '') || 0)}）。</>}
          </div>
        </div>

        <div
          className={`dropzone ${dragOver ? 'over' : ''}`}
          onClick={() => fileInput.current?.click()}
          onDragOver={(e) => { e.preventDefault(); setDragOver(true) }}
          onDragLeave={() => setDragOver(false)}
          onDrop={(e) => { e.preventDefault(); setDragOver(false); pick(e.dataTransfer.files?.[0]) }}
        >
          <IconUpload size={22} style={{ color: 'var(--muted)' }} />
          <div style={{ marginTop: 8, fontWeight: 600, fontSize: 13.5 }}>
            {file ? file.name : '拖拽 agentd 二进制到此处，或点击选择文件'}
          </div>
          <div className="muted mono" style={{ marginTop: 4, fontSize: 11 }}>
            {file ? `${formatBytes(file.size)} · SHA-256 将由服务端计算并签名` : '支持 agentd-windows-amd64.exe / agentd-linux-amd64 · 最大 96MB'}
          </div>
          <input
            ref={fileInput}
            type="file"
            accept=".exe,.bin,.linux,.amd64,application/octet-stream,application/vnd.microsoft.portable-executable"
            style={{ display: 'none' }}
            onChange={(e) => pick(e.target.files?.[0])}
          />
        </div>

        <div className="row" style={{ gap: 10, marginTop: 14 }}>
          <div className="field" style={{ flex: 1, marginBottom: 0 }}>
            <label>版本号</label>
            <input className="input mono" value={version} onChange={(e) => setVersion(e.target.value)} placeholder={serverVersion ? serverVersion.replace(/^v/, '') : '1.9.1'} />
          </div>
          <div className="field" style={{ width: 120, marginBottom: 0 }}>
            <label>平台</label>
            <Choice label="平台" value={osName} onChange={setOs} items={choiceItems(['windows','linux','darwin'])} />
          </div>
          <div className="field" style={{ width: 110, marginBottom: 0 }}>
            <label>架构</label>
            <Choice label="架构" value={arch} onChange={setArch} items={choiceItems(['amd64','arm64','386'])} />
          </div>
        </div>
        <div className="field" style={{ marginTop: 12 }}>
          <label>更新说明（可选，设备端托盘与版本条可见）</label>
          <textarea className="textarea" rows={2} value={notes} onChange={(e) => setNotes(e.target.value)} placeholder="新增屏幕预览；修复……" />
        </div>

        {progress !== null && (
          <div className="progress" style={{ marginBottom: 12 }} title={`上传 ${progress}%`}>
            <i style={{ width: `${progress}%` }} />
          </div>
        )}
        {error && <div className="alert alert-err" style={{ marginBottom: 12 }}>{error}</div>}

        <button className="btn btn-primary btn-block" onClick={submit} disabled={!file || progress !== null}>
          <IconKey size={15} /> {progress !== null ? `签名发布中 ${progress}%` : '签名并发布'}
        </button>
      </div>
    </div>
  )
}

function DeviceSettingsModal({
  isOwner,
  device,
  groups = [],
  onClose,
  onSaved,
  flash,
}: {
  device: Device
  groups?: string[]
  isOwner: boolean
  onClose: () => void
  onSaved: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [name, setName] = useState(device.name)
  const [groupName, setGroupName] = useState(device.group_name || '')
  const [tagsText, setTagsText] = useState((device.tags || []).join(', '))
  const [rootsText, setRootsText] = useState((device.allowed_roots || ['*']).join('\n'))
  const [policy, setPolicy] = useState<DevicePolicy>({
    ...device.policy,
    full_control: Boolean(device.policy?.full_control),
  })
  const [saving, setSaving] = useState(false)
  const [grants, setGrants] = useState<DeviceGrant[]>([])
  const [grantUser, setGrantUser] = useState('')
  const [grantRole, setGrantRole] = useState<DeviceRole>('operator')

  useEffect(() => {
    api.listGrants(device.id).then(setGrants).catch(() => {})
  }, [device.id])

  const save = async () => {
    setSaving(true)
    try {
      const roots = rootsText.split('\n').map((s) => s.trim()).filter(Boolean)
      const tags = Array.from(new Set(tagsText.split(/[,，]/).map((s) => s.trim()).filter(Boolean)))
      await api.updateDevice(device.id, {
        name,
        allowed_roots: roots.length ? roots : ['*'],
        policy,
        group_name: groupName.trim(),
        tags,
      })
      onSaved()
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setSaving(false)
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
      <div className="modal" style={{ maxWidth: 640 }} onClick={(e) => e.stopPropagation()}>
        <div className="row-between" style={{ marginBottom: 16 }}>
          <strong style={{ fontSize: 17 }}>设备策略与多人共享</strong>
          <button className="icon-btn" onClick={onClose}><IconX size={16} /></button>
        </div>

        <div className="field">
          <label>设备名称</label>
          <input className="input" value={name} onChange={(e) => setName(e.target.value)} />
        </div>
        <div className="grid-2" style={{ gap: 12 }}>
          <div className="field">
            <label>设备分组（可选，用于设备管理页筛选）</label>
            <input className="input" list={`dev-groups-${device.id}`} value={groupName} onChange={(e) => setGroupName(e.target.value)} placeholder="例如：研发部 / 生产环境" />
            <datalist id={`dev-groups-${device.id}`}>
              {groups.map((g) => <option key={g} value={g} />)}
            </datalist>
          </div>
          <div className="field">
            <label>标签（逗号分隔，例如：核心, 财务, 笔记本）</label>
            <input className="input" value={tagsText} onChange={(e) => setTagsText(e.target.value)} placeholder="标签1, 标签2" />
          </div>
        </div>
        <div className="field">
          <label>允许工作目录（每行一个，填 <code>*</code> 表示允许全部文件夹/盘符）</label>
          <textarea className="textarea" value={rootsText} onChange={(e) => setRootsText(e.target.value)} />
        </div>

        <div className="danger-box">
          <label className="toggle" style={{ padding: '4px 0', borderBottom: 'none' }}>
            <div>
              <div style={{ fontWeight: 700, color: 'var(--danger-text)', display: 'flex', alignItems: 'center', gap: 6 }}>
                <IconAlert size={15} /> 完全控制模式（危险任务无需授权）
              </div>
              <div className="muted" style={{ color: 'var(--danger-text)', opacity: 0.85, marginTop: 4 }}>
                开启后，网页和已配对的微信机器人均可直接执行高危命令。急停、目录限制、截屏策略、键鼠授权与原生 Agent 本机确认仍生效。
              </div>
            </div>
            <input
              type="checkbox"
              style={{ accentColor: 'var(--danger)', width: 20, height: 20, flexShrink: 0 }}
              checked={Boolean(policy.full_control)}
              onChange={(e) => setPolicy({ ...policy, full_control: e.target.checked })}
            />
          </label>
        </div>

        {isOwner && <label className="toggle">
          <div>允许本人使用交互终端
            <div className="muted">仅限设备本人直连（需完全控制、目录范围为 *）。本机弹窗确认遵循下方「高危操作仅限本机弹窗确认」开关：关闭即免客户端点击授权，开启则每次打开需在客户端确认。会话最长保留 2 小时，本机急停立即断开。</div>
          </div>
          <input type="checkbox" checked={policy.terminal_owner === device.owner_id}
            disabled={!policy.terminal_owner && (!policy.full_control || rootsText.trim() !== '*')}
            onChange={e => setPolicy({ ...policy, terminal_owner: e.target.checked ? device.owner_id : '' })} />
        </label>}
        <div className={`card ${policy.full_control ? 'dimmed' : ''}`} style={{ padding: '6px 14px' }}>
          <label className="toggle">
            <span>自动放行只读操作（read / list / grep / glob / 截屏，可被下方截屏策略单独约束）</span>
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
            <span>高危操作仅限本机弹窗确认</span>
            <input type="checkbox" checked={policy.require_local_high_risk} onChange={(e) => setPolicy({ ...policy, require_local_high_risk: e.target.checked })} />
          </label>
        </div>

        <div className="sub-card-head" style={{ marginTop: 14 }}>屏幕截取与远程键鼠安全策略</div>
        <div className="card" style={{ padding: '6px 14px' }}>
          <label className="toggle">
            <div>
              <div>禁止屏幕截取（block_screen_capture）</div>
              <div className="muted" style={{ fontSize: 11.5 }}>强制策略硬门禁：即使开启完全控制，也会拒绝任何屏幕截图请求</div>
            </div>
            <input type="checkbox" checked={Boolean(policy.block_screen_capture)} onChange={(e) => setPolicy({ ...policy, block_screen_capture: e.target.checked })} />
          </label>
          <label className="toggle">
            <div>
              <div>每次截屏均需审批（screen_capture_approval）</div>
              <div className="muted" style={{ fontSize: 11.5 }}>即使开启完全控制或自动放行只读，截屏也必须逐次审批（预览弹窗会提示）</div>
            </div>
            <input type="checkbox" checked={Boolean(policy.screen_capture_approval)} onChange={(e) => setPolicy({ ...policy, screen_capture_approval: e.target.checked })} />
          </label>
          <label className="toggle">
            <div>
              <div>仅设备所有者可截屏（screen_capture_owner_only）</div>
              <div className="muted" style={{ fontSize: 11.5 }}>除设备所有者与系统管理员外，其他被授权成员不可发起截屏</div>
            </div>
            <input type="checkbox" checked={Boolean(policy.screen_capture_owner_only)} onChange={(e) => setPolicy({ ...policy, screen_capture_owner_only: e.target.checked })} />
          </label>
          <label className="toggle">
            <div>
              <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}><IconMouse size={14} /> 允许远程键鼠控制（allow_remote_input）</div>
              <div className="muted" style={{ fontSize: 11.5 }}>操作者可在屏幕预览中申请 5 分钟键鼠控制。桌面助手需手动发送画面并逐步确认，普通对话无法调用键鼠。</div>
            </div>
            <input type="checkbox" checked={Boolean(policy.allow_remote_input)} onChange={(e) => setPolicy({ ...policy, allow_remote_input: e.target.checked, unattended_input_owner: e.target.checked ? policy.unattended_input_owner : '' })} />
          </label>
          {isOwner && policy.allow_remote_input && <label className="toggle">
            <div>无人值守 · 本人免客户端确认
              <div className="muted" style={{ fontSize: 11.5 }}>
                {policy.require_local_high_risk
                  ? '仅免除设备所有者申请键鼠控制时的本机弹窗。其他高危操作与交互终端仍按原策略确认。'
                  : '当前策略已免本机弹窗。勾选后，即使开启高危操作本机确认，本人仍可远程申请键鼠控制。'}
                {policy.require_local_high_risk && device.status === 'online' && !device.capabilities?.includes('input.unattended') && ' 当前客户端需更新才能使用此例外。'}
              </div>
            </div>
            <input type="checkbox" checked={policy.unattended_input_owner === device.owner_id}
              onChange={e => setPolicy({ ...policy, unattended_input_owner: e.target.checked ? device.owner_id : '' })} />
          </label>}
        </div>

        <div style={{ marginTop: 16 }}>
          <button className="btn btn-primary btn-block" onClick={save} disabled={saving}>{saving ? '保存中…' : '保存并实时推送到设备'}</button>
        </div>

        <div style={{ marginTop: 20 }}>
          <div style={{ fontSize: 13.5, fontWeight: 600, marginBottom: 10 }}>多人共享授权（device_grants）</div>
          <div className="row" style={{ marginBottom: 10, flexWrap: 'nowrap' }}>
            <input className="input" style={{ flex: 1, minWidth: 100 }} placeholder="同事用户名" value={grantUser} onChange={(e) => setGrantUser(e.target.value)} />
            <Choice label="共享权限" className="compact" value={grantRole} onChange={v => setGrantRole(v as DeviceRole)}
              items={choiceItems(['viewer','operator','owner'])} />
            <button className="btn btn-sm" onClick={addGrant}>授权</button>
          </div>
          {grants.map((g) => (
            <div key={g.user_id} className="row-between" style={{ padding: '8px 0', borderBottom: '1px solid var(--border)' }}>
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
      <div className="row-between" style={{ marginBottom: 8 }}>
        <div className="row">
          <span className={`pill pill-${approval.risk_level}`}>{riskLabel[approval.risk_level]}</span>
          <strong style={{ fontSize: 13 }}>{approval.device_name || '设备'} · <span className="mono">{approval.tool}</span></strong>
        </div>
        {count > 1 && <button className="btn btn-sm" onClick={onViewAll}>共 {count} 条</button>}
      </div>
      <div className="muted mono" style={{ maxHeight: 54, overflow: 'hidden', wordBreak: 'break-all' }}>
        {redactLongBase64(JSON.stringify(approval.args))}
      </div>
      <div className="row" style={{ marginTop: 12 }}>
        {approval.require_local ? (
          <span className="muted">此设备已设为仅限 Windows 本机托盘批准</span>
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
  if (approvals.length === 0) {
    return (
      <div className="card" style={{ textAlign: 'center', padding: '40px 20px' }}>
        <div className="hero-badge" style={{ background: 'var(--ok-soft)', borderColor: 'var(--ok-border)', color: 'var(--ok-text)' }}><IconCheck size={22} /></div>
        <div style={{ fontWeight: 600 }}>暂无审批记录</div>
        <div className="muted" style={{ marginTop: 6 }}>所有操作均已按当前策略自动放行或执行完毕</div>
      </div>
    )
  }
  return (
    <div>
      {approvals.map((a) => (
        <div key={a.id} className="card">
          <div className="card-head">
            <div className="row">
              <span className={`pill pill-${a.risk_level}`}>{riskLabel[a.risk_level]}</span>
              <strong className="mono">{a.tool}</strong>
              <span className="muted">{a.device_name}</span>
            </div>
            <span className={`pill ${a.state === 'approved' ? 'pill-ok' : a.state === 'pending' ? 'pill-medium' : 'pill-critical'}`}>{a.state}</span>
          </div>
          <div className="muted" style={{ marginBottom: 8 }}>发起人: {a.requester_name || a.requested_by} · 原因: {a.reason} · 过期: {formatTime(a.expires_at)}</div>
          <pre className="code-block">{redactLongBase64(JSON.stringify(a.args, null, 2))}</pre>
          {a.state === 'pending' ? (
            <div className="row" style={{ marginTop: 12 }}>
              {a.require_local ? (
                <span className="muted">仅限本机 Windows 托盘确认批准</span>
              ) : (
                <button className="btn btn-ok btn-sm" onClick={() => onDecide(a.id, 'approved')}><IconCheck size={14} /> 批准执行</button>
              )}
              <button className="btn btn-danger btn-sm" onClick={() => onDecide(a.id, 'denied')}><IconX size={14} /> 拒绝</button>
            </div>
          ) : (
            <div className="muted" style={{ marginTop: 10 }}>裁决: {a.decided_by || 'system'} ({a.decided_channel}) · {formatTime(a.decided_at || 0)}</div>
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
    <div>
      <div className="page-head">
        <div>
          <h2 className="page-title"><IconList size={21} /> 操作审计日志</h2>
          <div className="page-desc">每一次工具调用的风险等级、审批状态与执行结果全量留痕</div>
        </div>
        <div className="row">
          <Choice label="审计设备" className="compact" value={devId} onChange={setDevId}
            items={[{value:'',label:'全部设备'}, ...devices.map(d => ({value:d.id,label:d.name}))]} />
          <Choice label="审计状态" className="compact" value={status} onChange={setStatus}
            items={choiceItems({'':'全部状态',succeeded:'成功',failed:'失败',denied:'已拒绝',cancelled:'已终止'})} />
          <button className="btn btn-sm" onClick={load}><IconRefresh size={13} /> 刷新</button>
        </div>
      </div>
      <div className="card table-wrap" style={{ padding: 0 }}>
        <table>
          <thead>
            <tr><th>时间</th><th>用户</th><th>设备</th><th>工具</th><th>风险</th><th>状态</th><th>参数摘要</th></tr>
          </thead>
          <tbody>
            {audit.length === 0 && <tr><td colSpan={7} className="muted" style={{ textAlign: 'center', padding: 26 }}>暂无记录</td></tr>}
            {audit.map((r) => (
              <tr key={r.id}>
                <td style={{ whiteSpace: 'nowrap' }}>{formatTime(r.created_at)}</td>
                <td>{r.username || r.user_id}</td>
                <td>{r.device_name || r.device_id}</td>
                <td className="mono">{r.tool}</td>
                <td><span className={`pill pill-${r.risk_level}`}>{riskLabel[r.risk_level] || r.risk_level}</span></td>
                <td>{statusLabel[r.status] || r.status}</td>
                <td className="mono" style={{ maxWidth: 320, wordBreak: 'break-all' }}>{formatToolSummary(r.tool, r.args)}</td>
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
  theme,
  inputMode,
  onInputModeChange,
  onToggleTheme,
  onUserChange,
  onLogout,
  flash,
}: {
  user: User
  theme: Theme
  inputMode: LiveInputMode
  onInputModeChange: (mode: LiveInputMode) => Promise<LiveInputMode>
  onToggleTheme: () => void
  onUserChange: (u: User) => void
  onLogout: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [secret, setSecret] = useState('')
  const [uri, setUri] = useState('')
  const [code, setCode] = useState('')
  const [inputModeSaving, setInputModeSaving] = useState(false)
  const [users, setUsers] = useState<User[]>([])
  const [newUser, setNewUser] = useState({ username: '', display_name: '', password: '', role: 'user' as 'user' | 'admin' })

  useEffect(() => {
    if (user.role === 'admin') api.listUsers().then(setUsers).catch(() => {})
  }, [user.role])

  return (
    <div>
      <div className="card">
        <div className="row-between">
          <div className="row" style={{ gap: 12, flexWrap: 'nowrap' }}>
            <div className="user-avatar" style={{ width: 40, height: 40, fontSize: 15 }}>{(user.display_name || user.username).slice(0, 1).toUpperCase()}</div>
            <div>
              <strong style={{ fontSize: 15 }}>{user.display_name || user.username}</strong>
              <div className="muted">@{user.username} · {user.role === 'admin' ? '管理员' : '普通成员'}</div>
            </div>
          </div>
          <button className="btn btn-danger btn-sm" onClick={onLogout}><IconLogout size={13} /> 退出登录</button>
        </div>
      </div>

      <div className="card">
        <div className="card-title" style={{ marginBottom: 6 }}>界面外观</div>
        <div className="muted">偏好会自动保存在本机浏览器中。</div>
        <label className="toggle" style={{ marginTop: 8 }}>
          <span>外观主题（当前：{theme === 'dark' ? '深色暗夜' : '浅色清爽'}）</span>
          <button type="button" className="btn btn-sm" onClick={onToggleTheme}>
            {theme === 'dark' ? <IconSun size={14} /> : <IconMoon size={14} />} 切换为{theme === 'dark' ? '浅色' : '深色'}
          </button>
        </label>
      </div>

      <div className="card settings-live-input-card">
        <div className="row-between" style={{ marginBottom: 6, flexWrap: 'wrap', gap: 8 }}>
          <div className="card-title">运行中发送方式</div>
          <span className={`pill ${inputMode === 'steer' ? 'pill-accent' : 'pill-low'}`}>
            当前：{inputMode === 'steer' ? '引导当前对话' : '排队模式'}
          </span>
        </div>
        <div className="muted">AI 正在执行任务时，允许继续发送消息补充要求或安排后续步骤。偏好按账号保存在服务器上，输入框工具栏也可直接切换。</div>
        <div className="settings-mode-row">
          <Choice
            label="运行中发送方式"
            value={inputMode}
            disabled={inputModeSaving}
            onChange={(v) => {
              const next = normalizeLiveInputMode(v)
              if (next === inputMode || inputModeSaving) return
              setInputModeSaving(true)
              onInputModeChange(next)
                .then(() => flash(next === 'steer' ? '已切换为「引导当前对话」' : '已切换为「排队模式」'))
                .catch((err) => flash('保存失败：' + (err as Error).message, 'err'))
                .finally(() => setInputModeSaving(false))
            }}
            items={[
              { value: 'steer', label: '引导当前对话（steer）', hint: '不打断正在执行的工具，当前步骤结束、下次模型调用前注入' },
              { value: 'queue', label: '排队模式（queue）', hint: '消息排队等待，当前轮次结束后自动作为下一轮依次执行' },
            ]}
          />
        </div>
        <div className="settings-mode-grid">
          <div className={`settings-mode-option ${inputMode === 'steer' ? 'active' : ''}`}>
            <div className="settings-mode-head"><IconSend size={14} /> 引导当前对话</div>
            <p>适合临时补充约束、纠正方向或追加小要求。不会打断正在运行的工具；引导消息在下一步模型调用前进入上下文，最多保留 20 条待发。</p>
          </div>
          <div className={`settings-mode-option ${inputMode === 'queue' ? 'active' : ''}`}>
            <div className="settings-mode-head"><IconList size={14} /> 排队模式</div>
            <p>适合安排连贯的多步任务。每轮完整回答结束后再自动执行下一条；`/compact`、`/context`、`/clear` 与大段文本会自动按排队处理。</p>
          </div>
        </div>
        <div className="muted" style={{ marginTop: 8, fontSize: 12 }}>
          提示：运行中点击「停止」会终止当前轮并清空全部待发消息；微信、定时任务等非网页入口仍保持单轮锁，不会进入网页排队。
        </div>
      </div>

      {user.role === 'admin' && <ExecutionSettings flash={flash} />}

      <div className="card">
        <div className="row-between" style={{ marginBottom: 8 }}>
          <strong className="card-title">双因素认证 (TOTP / 2FA)</strong>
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
          <div className="card-title" style={{ marginBottom: 12 }}>团队成员管理（管理员）</div>
          <div className="grid-2" style={{ marginBottom: 12, gap: 10 }}>
            <input className="input" placeholder="用户名" value={newUser.username} onChange={(e) => setNewUser({ ...newUser, username: e.target.value })} />
            <input className="input" placeholder="昵称" value={newUser.display_name} onChange={(e) => setNewUser({ ...newUser, display_name: e.target.value })} />
            <input className="input" type="password" placeholder="初始密码（至少6位）" value={newUser.password} onChange={(e) => setNewUser({ ...newUser, password: e.target.value })} />
            <Choice label="用户角色" value={newUser.role} onChange={v => setNewUser({ ...newUser, role: v as 'user' | 'admin' })}
              items={choiceItems({user:'普通成员',admin:'管理员'})} />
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
              <div key={u.id} className="row-between" style={{ padding: '9px 0', borderBottom: '1px solid var(--border)' }}>
                <span style={{ fontSize: 13 }}><strong>{u.display_name || u.username}</strong> <span className="muted">@{u.username}</span></span>
                <span className="pill">{u.role}</span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}
