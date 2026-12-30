import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ApiError, req } from './api'
import { IconArrowUp, IconCheck, IconCopy, IconCpu, IconFolder, IconRefresh, IconShield, IconStop } from './Icons'
import { Markdown } from './Markdown'
import { VirtualList } from './VirtualList'
import { nativeControl, nativeSlot, resumeID, type Scope, type Reply } from './nativeSession'

type Message = { Role: string; Text: string }
type Props = Scope & {
  label: string
  deviceName?: string
  deviceOnline?: boolean
  readOnly: string
  requireLocal?: boolean
  disabled: boolean
  workDir?: string
  workDirDisabled?: boolean
  onWorkDirChange?: (value: string) => void
  history: Message[]
  start: number
  header: ReactNode
  onRunning: (value: boolean) => void
  onComplete: () => void
  onSession: (id: string) => void
}

function BrandAvatar() {
  return (
    <div className="avatar avatar-ai">
      <img src="/icon.svg" width={18} height={18} alt="" aria-hidden="true" />
    </div>
  )
}

export function NativeChat({
  device, deviceName, deviceOnline = true, provider, root, id, label,
  readOnly, requireLocal, disabled, workDir, workDirDisabled, onWorkDirChange,
  history, start, header, onRunning, onComplete, onSession,
}: Props) {
  const slot = nativeSlot({ device, provider, root, id })
  const [key, setKey] = useState(() => sessionStorage.getItem(slot) || '')
  const [session, setSession] = useState(id)
  const [reply, setReply] = useState<Reply>()
  const [turns, setTurns] = useState<Message[]>([])
  const [model, setModel] = useState('')
  const [prompt, setPrompt] = useState('')
  const [error, setError] = useState('')
  const [sending, setSending] = useState(false)
  const [copiedId, setCopiedId] = useState('')
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const url = '/api/v1/devices/' + encodeURIComponent(device) + '/agents/chat'
  const running = !!key && !reply?.Done
  const callbacks = useRef({ onComplete, onSession })
  callbacks.current = { onComplete, onSession }

  useEffect(() => {
    const el = textareaRef.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = Math.min(el.scrollHeight, 200) + 'px'
  }, [prompt])

  useEffect(() => {
    onRunning(running || sending)
    return () => onRunning(false)
  }, [running, sending, onRunning])

  useEffect(() => {
    if (!key || !reply?.Done) return
    if (sessionStorage.getItem(slot) === key) sessionStorage.removeItem(slot)
    const next = resumeID(id, reply)
    setSession(next)
    if (next) callbacks.current.onSession(next)
    if (reply.ID) callbacks.current.onComplete()
  }, [key, reply, slot, id])

  useEffect(() => {
    if (!running) return
    const controller = new AbortController()
    let timer: number
    async function poll() {
      try {
        const state = await req<Reply>(url, {
          method: 'POST',
          signal: controller.signal,
          body: JSON.stringify(nativeControl('status', key, root, provider)),
        })
        if (controller.signal.aborted) return
        setReply(state)
        setError('')
        if (state.Done) return
      } catch (e) {
        if (controller.signal.aborted) return
        if (e instanceof ApiError && [400, 401, 403, 404].includes(e.status)) {
          setKey('')
          sessionStorage.removeItem(slot)
          setError(e.message)
          return
        }
        setError(String(e) + ' · 正在重连')
      }
      timer = window.setTimeout(poll, 700)
    }
    void poll()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [key, running, url, root, provider, slot])

  const canSend = !disabled && !sending && !running && !readOnly && !!root && !!prompt.trim()
  async function send(stop: boolean) {
    if (stop ? !running || sending : !canSend) return
    const next = stop ? key : Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('')
    setSending(true)
    setError('')
    if (!stop) sessionStorage.setItem(slot, next)
    try {
      const result = await req<Reply>(url, {
        method: 'POST',
        body: JSON.stringify(stop ? nativeControl('stop', key, root, provider) : {
          Action: 'start', Key: next, Root: root, Provider: provider, ID: session, Model: model.trim(), Prompt: prompt,
        }),
      })
      if (!stop) {
        setTurns(prev => [...prev, ...(reply?.Text ? [{ Role: 'assistant', Text: reply.Text }] : []), { Role: 'user', Text: prompt }])
        setPrompt('')
        setKey(next)
        setReply(result)
      }
    } catch (e) {
      if (!stop && e instanceof ApiError && e.status < 500) sessionStorage.removeItem(slot)
      else if (!stop) {
        setReply(undefined)
        setKey(next)
      }
      setError(String(e))
    } finally { setSending(false) }
  }

  function copyText(rowId: string, text: string) {
    navigator.clipboard?.writeText(text).then(() => {
      setCopiedId(rowId)
      window.setTimeout(() => setCopiedId(cur => cur === rowId ? '' : cur), 1400)
    }).catch(() => {})
  }

  const rows = [
    ...history.map((msg, i) => ({ data: { ...msg, id: `history-${start + i}` } })),
    ...[...turns, ...(reply?.Text ? [{ Role: 'assistant', Text: reply.Text }] : [])].map((msg, i) => ({ data: { ...msg, id: `live-${i}` } })),
  ]

  const statusText = running
    ? (reply?.Status || '执行中…')
    : reply?.Done
      ? reply.Status
      : session
        ? '续聊'
        : '新会话'

  return (
    <>
      <VirtualList
        rows={rows}
        session={slot}
        header={header}
        empty={!rows.length && (
          <div className="hero-empty">
            <div className="hero-status">
              <span className={`dot ${deviceOnline ? 'dot-online' : 'dot-offline'}`} />
              <span>{deviceName ? `${deviceName} · ` : ''}{label} · {readOnly ? 'READ ONLY' : deviceOnline ? 'ONLINE · READY' : 'OFFLINE'}</span>
            </div>
            <div className="hero-title">{id ? '暂无可展示的正文' : `与 ${label} 开始对话`}</div>
            <div className="hero-desc">
              {readOnly || (
                requireLocal
                  ? '直接用自然语言下达任务；当前设备开启了本机高危确认，每轮需在设备上点击确认。'
                  : '直接用自然语言下达任务，或从左侧选择历史会话继续对话；已按设备策略免除本机弹窗确认。'
              )}
            </div>
            <div className="hero-meta-chips">
              <span className="meta-chip mono"><IconCpu size={11} /> {label}</span>
              {root && <span className="meta-chip mono" title={root}><IconFolder size={11} /> {root}</span>}
              {!readOnly && requireLocal && (
                <span className="meta-chip" style={{ color: 'var(--warn-text)', borderColor: 'var(--warn-border)' }}>
                  <IconShield size={11} /> 需本机确认
                </span>
              )}
              {!readOnly && !id && provider === 'codex' && (
                <span className="meta-chip">建议使用 Git 仓库或受信任目录</span>
              )}
            </div>
          </div>
        )}
        renderRow={({ data }) => data.Role === 'user' ? (
          <div className="chat-row chat-row-user">
            <div className="msg-user-bubble-col">
              <div className="msg-bubble msg-user">{data.Text}</div>
              <div className="msg-hover-actions">
                <button
                  type="button"
                  className="icon-btn"
                  style={{ width: 26, height: 26 }}
                  title="复制消息"
                  aria-label="复制消息"
                  onClick={() => copyText(data.id, data.Text)}
                >
                  {copiedId === data.id ? <IconCheck size={12} /> : <IconCopy size={12} />}
                </button>
              </div>
            </div>
          </div>
        ) : (
          <div className="chat-row">
            <BrandAvatar />
            <div className="msg-assistant-wrap">
              <div className="msg-meta-bar">
                <span className="msg-author">{label}</span>
              </div>
              <div className="msg-bubble msg-assistant">
                <Markdown text={data.Text} />
              </div>
              <div className="msg-hover-actions">
                <button
                  type="button"
                  className="icon-btn"
                  style={{ width: 28, height: 28 }}
                  title="复制 Markdown 原文"
                  aria-label="复制 Markdown 原文"
                  onClick={() => copyText(data.id, data.Text)}
                >
                  {copiedId === data.id ? <IconCheck size={13} /> : <IconCopy size={13} />}
                </button>
              </div>
            </div>
          </div>
        )}
      >
        {running && (
          <div className="thinking-row" role="status">
            <BrandAvatar />
            <div className="thinking">
              <span className="dots"><i /><i /><i /></span>
              <span>{reply?.Status || `正在与 ${label} 交互…`}</span>
            </div>
          </div>
        )}
      </VirtualList>

      <div className="composer-dock">
        {error && (
          <div className="native-composer-alert">
            <div className="alert alert-err" role="alert">{error}</div>
          </div>
        )}
        {readOnly && !running ? (
          <div className="composer-box native-readonly-box">
            <span className="muted">{readOnly}</span>
          </div>
        ) : (
          <form
            className="composer-box"
            onSubmit={e => {
              e.preventDefault()
              void send(false)
            }}
          >
            {onWorkDirChange && (
              <div className="native-workdir-strip">
                <IconFolder size={13} />
                <span className="native-workdir-label">工作目录</span>
                <input
                  className="native-workdir-input mono"
                  disabled={workDirDisabled}
                  value={workDir ?? root}
                  placeholder="输入设备上的绝对路径"
                  aria-label="工作目录"
                  onChange={e => onWorkDirChange(e.target.value)}
                />
              </div>
            )}

            <textarea
              ref={textareaRef}
              className="composer-input"
              rows={1}
              aria-label="原生消息"
              placeholder={
                requireLocal
                  ? `给 ${label} 发消息 · 需在设备上确认`
                  : `给 ${label} 发消息，Enter 发送，Shift+Enter 换行`
              }
              value={prompt}
              disabled={sending}
              onChange={e => setPrompt(e.target.value)}
              onKeyDown={e => {
                if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
                  e.preventDefault()
                  void send(false)
                }
              }}
            />

            <div className="composer-toolbar">
              <div className="composer-tools-left">
                <label className="native-model-pill" title="可选：覆盖本机 CLI 默认模型">
                  <IconCpu size={13} />
                  <input
                    aria-label="原生模型"
                    placeholder="本机默认模型"
                    value={model}
                    onChange={e => setModel(e.target.value)}
                  />
                </label>
                <span className="composer-summary" role="status">{statusText}</span>
              </div>

              <div className="composer-actions">
                {running && (
                  <button
                    type="button"
                    className="btn btn-danger composer-stop-btn"
                    disabled={sending}
                    title="停止当前轮"
                    onClick={() => void send(true)}
                  >
                    <IconStop size={13} />
                    <span>停止</span>
                  </button>
                )}
                <button
                  type="submit"
                  className={`send-btn ${canSend ? 'ready' : ''}`}
                  disabled={!canSend}
                  title="发送 (Enter)"
                  aria-label="发送"
                >
                  {sending ? <IconRefresh size={17} className="spin" /> : <IconArrowUp size={19} />}
                </button>
              </div>
            </div>
          </form>
        )}
      </div>
    </>
  )
}
