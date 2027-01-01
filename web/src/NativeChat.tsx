import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { ApiError, req } from './api'
import { subscribeNative } from './nativeEvents'
import { AgentMark } from './AgentMark'
import { appendDraft, maxPromptBytes, promptBytes, workingPath } from './agentWorkspace'
import { formatSelectionQuote } from './kettu/selection-quote'
import { IconArrowUp, IconCheck, IconCopy, IconCpu, IconFolder, IconRefresh, IconShield, IconSplit, IconStop } from './Icons'
import { Markdown } from './Markdown'
import { VirtualList } from './VirtualList'
import {
  canResumeNative,
  nativeActive,
  matchesNativeEvent,
  nativeControl,
  nativeSlot,
  providerModelPresets,
  resumeID,
  type ProgressStep,
  type Reply,
  type Scope,
} from './nativeSession'

type Message = { Role: string; Text: string }
type Props = Scope & {
  label: string
  deviceName?: string
  deviceOS: string
  deviceOnline?: boolean
  readOnly: string
  requireLocal?: boolean
  disabled: boolean
  prompt: string
  setPrompt: (text: string) => void
  visible: boolean
  handoff?: (body: string) => void
  workDirOptions?: string[]
  conflictingRoot?: string
  workDirDisabled?: boolean
  onWorkDirChange?: (value: string) => void
  history: Message[]
  start: number
  header: ReactNode
  onRunning: (value: boolean, status: string) => void
  onComplete: () => void
  onSession: (id: string, title: string) => void
}

function stepStatusLabel(status?: string) {
  switch ((status || '').toLowerCase()) {
    case 'completed':
    case 'done':
      return '完成'
    case 'failed':
    case 'error':
      return '失败'
    case 'denied':
    case 'cancelled':
      return '已拒绝'
    case 'pending':
      return '待执行'
    default:
      return '执行中'
  }
}

function stepKindLabel(kind: string) {
  switch (kind) {
    case 'tool':
      return '工具'
    case 'plan':
      return '规划'
    case 'permission':
      return '权限'
    default:
      return '步骤'
  }
}

function shortPathLabel(path: string) {
  const cleaned = path.replace(/[\\/]+$/, '')
  const parts = cleaned.split(/[\\/]/)
  const tail = parts[parts.length - 1]
  return tail && tail !== cleaned ? `${tail} (${cleaned})` : cleaned
}

function passage(button: HTMLElement, fallback: string) {
  const selection = window.getSelection()
  const body = button.closest('.msg-assistant-wrap')?.querySelector('.msg-assistant')
  if (selection?.rangeCount && body?.contains(selection.getRangeAt(0).commonAncestorContainer)) {
    return selection.toString().trim() || fallback
  }
  return fallback
}

const suggestions = [
  ['了解项目', '请只读查看项目，概述目录结构、主要入口和本地运行步骤。'],
  ['审查改动', '请只读检查当前 Git 变更，按严重程度列出可能的缺陷、文件位置和测试建议。'],
  ['规划任务', '请先提出实现计划、风险和验收步骤，等我确认后再做改动。任务是：'],
]

export function NativeChat({
  device, deviceName, deviceOS, deviceOnline = true, provider, root, id, label,
  readOnly, requireLocal, disabled, workDirOptions, workDirDisabled, onWorkDirChange, conflictingRoot,
  prompt, setPrompt, handoff, visible,
  history, start, header, onRunning, onComplete, onSession,
}: Props) {
  const slot = nativeSlot({ device, provider, root, id })
  const [key, setKey] = useState(() => sessionStorage.getItem(slot) || '')
  const [previousRoot, setPreviousRoot] = useState(root)
  const [reply, setReply] = useState<Reply>()
  const [turns, setTurns] = useState<Message[]>([])
  const [model, setModel] = useState('')
  const [customModel, setCustomModel] = useState(false)
  const [error, setError] = useState('')
  const [sending, setSending] = useState(false)
  const [copiedId, setCopiedId] = useState('')
  const textareaRef = useRef<HTMLTextAreaElement>(null)
  const url = '/api/v1/devices/' + encodeURIComponent(device) + '/agents/chat'
  const running = !!key && !reply?.Done
  const callbacks = useRef({ onComplete, onSession, onRunning })
  callbacks.current = { onComplete, onSession, onRunning }
  const completed = useRef('')
  const directoryList = useId()
  const validRoot = workingPath(root, deviceOS)
  const bytes = promptBytes(prompt)
  const modelPresets = providerModelPresets(provider)

  if (previousRoot !== root) {
    setPreviousRoot(root)
    setKey(sessionStorage.getItem(slot) || '')
    setReply(undefined)
    setTurns([])
    setError('')
  }

  useEffect(() => {
    const el = textareaRef.current
    if (!el || !visible) return
    el.style.height = 'auto'
    el.style.height = Math.min(el.scrollHeight, 200) + 'px'
  }, [prompt, visible, readOnly])

  useEffect(() => {
    callbacks.current.onRunning(running || sending, running ? reply?.Status || '运行中' : sending ? '正在发送' : '')
  }, [running, sending, reply?.Status])

  useEffect(() => {
    if (!key || !reply?.Done || completed.current === key) return
    completed.current = key
    if (sessionStorage.getItem(slot) === key) sessionStorage.removeItem(slot)
    const next = resumeID(id, reply)
    if (next && next !== id) {
      if (id || !/^[0-9a-f]{64}$/.test(next)) {
        setError('无法验证原生会话标识，请刷新历史记录。')
        return
      }
      callbacks.current.onSession(next, turns[0]?.Text.trim().slice(0, 64) || '')
    }
    if (reply.ID) callbacks.current.onComplete()
  }, [key, reply, slot, id, turns])

  // A completed local turn still has a key. On return, another browser may
  // already be continuing the session. Keep the prior answer and local draft.
  const previousAnswer = reply?.Done ? reply.Text : ''
  useEffect(() => {
    if (!visible || running || readOnly || !validRoot || sending) return
    const controller = new AbortController()
    const timer = window.setTimeout(() => req<Reply>(url, {
      method: 'POST',
      signal: controller.signal,
      body: JSON.stringify(nativeActive(root, provider, id)),
    }).then(state => {
      if (controller.signal.aborted) return
      if (canResumeNative(state, id, key)) {
        if (previousAnswer) setTurns(prev => [...prev, { Role: 'assistant', Text: previousAnswer }])
        sessionStorage.setItem(slot, state.Key)
        setKey(state.Key)
        setReply(state)
        setError('')
      }
    }).catch(() => {}), id ? 0 : 250)
    return () => { clearTimeout(timer); controller.abort() }
  }, [visible, running, key, previousAnswer, readOnly, root, validRoot, provider, id, url, slot, sending])

  // P0-3: Subscribe to user SSE stream for instant native_chat updates with adaptive polling fallback.
  useEffect(() => {
    if (!running) return
    const controller = new AbortController()
    let timer = 0
    let revision = 0
    const stream = subscribeNative(event => {
      if (!matchesNativeEvent({ device, provider, root, id }, key, event)) return
      revision++
      setReply(prev => prev?.Done ? prev : event.state)
      setError('')
    })

    async function poll() {
      const before = revision
      try {
        const state = await req<Reply>(url, {
          method: 'POST',
          signal: controller.signal,
          body: JSON.stringify(nativeControl('status', key, root, provider, id)),
        })
        if (controller.signal.aborted) return
        if (state.Done || before === revision) setReply(prev => prev?.Done ? prev : state)
        setError('')
        if (state.Done) return
      } catch (e) {
        if (controller.signal.aborted) return
        if (before === revision) {
          if (e instanceof ApiError && [400, 401, 403, 404].includes(e.status)) {
            setKey('')
            if (sessionStorage.getItem(slot) === key) sessionStorage.removeItem(slot)
            setError(e.message)
            return
          }
          setError(String(e) + ' · 正在重连')
        }
      }
      if (!controller.signal.aborted) {
        timer = window.setTimeout(poll, stream.connected ? 4500 : 900)
      }
    }
    void poll()
    return () => {
      controller.abort()
      clearTimeout(timer)
      stream.close()
    }
  }, [key, running, url, root, provider, slot, device, id])

  const canSend = !disabled && !sending && !running && !readOnly && validRoot && !!prompt.trim() && bytes <= maxPromptBytes
  async function send(stop: boolean) {
    if (stop ? !running || sending : !canSend) return
    const next = stop ? key : Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('')
    setSending(true)
    setError('')
    if (!stop) sessionStorage.setItem(slot, next)
    try {
      const result = await req<Reply>(url, {
        method: 'POST',
        body: JSON.stringify(stop ? nativeControl('stop', key, root, provider, id) : {
          Action: 'start', Key: next, Root: root, Provider: provider, ID: id, Model: model.trim(), Prompt: prompt,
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
      : id
        ? '续聊'
        : '新会话'

  return (
    <>
      <VirtualList
        rows={rows}
        session={slot}
        header={header}
        empty={!rows.length && (
          <div className="hero-empty agent-intro">
            <AgentMark provider={provider} />
            <div className="hero-status">
              <span className={`dot ${deviceOnline ? 'dot-online' : 'dot-offline'}`} />
              <span>{deviceName ? `${deviceName} · ` : ''}{label} · {readOnly ? 'READ ONLY' : deviceOnline ? 'ONLINE · READY' : 'OFFLINE'}</span>
            </div>
            <div className="hero-title">{id ? '暂无可展示的正文' : `和 ${label} 一起工作`}</div>
            <div className="hero-desc">
              {readOnly || (
                requireLocal
                  ? '选择工作目录后描述任务。每轮执行前需在设备上确认。'
                  : '描述任务，或从左侧继续上次对话。当前设备无需本机弹窗确认。'
              )}
            </div>
            {!id && !readOnly && <div className="agent-suggestions">
              {suggestions.map(([name, text]) => <button type="button" className="btn btn-sm" key={name} title={text} disabled={sending}
                onClick={() => { setPrompt(appendDraft(prompt, text)); textareaRef.current?.focus() }}>{name}</button>)}
            </div>}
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
            <AgentMark provider={provider} />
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
                {!readOnly && <button type="button" className="agent-text-action" disabled={sending} title="引用选中段落或整条回复"
                  onMouseDown={e => e.preventDefault()} onClick={e => {
                    setPrompt(appendDraft(prompt, formatSelectionQuote(passage(e.currentTarget, data.Text))))
                    textareaRef.current?.focus()
                  }}>引用</button>}
                {handoff && <button type="button" className="agent-text-action" title="将选中段落或整条回复交给其他 Agent"
                  onMouseDown={e => e.preventDefault()} onClick={e => handoff(passage(e.currentTarget, data.Text))}>
                  <IconSplit size={13} /> 交接</button>}
              </div>
            </div>
          </div>
        )}
      >
        {running && (
          <div className="thinking-row" role="status">
            <AgentMark provider={provider} />
            <div className="native-thinking-body">
              <div className="thinking">
                {/审批|确认/.test(reply?.Status || '') ? <IconShield size={15} /> : <span className="dots"><i /><i /><i /></span>}
                <span>{reply?.Status || `正在与 ${label} 交互…`}</span>
              </div>
              {!!reply?.Steps?.length && (
                <div className="native-steps-list">
                  {reply.Steps.map((step: ProgressStep, idx: number) => (
                    <div key={`${step.kind}-${step.id || idx}`} className={`native-step-item is-${(step.status || 'in_progress').toLowerCase()}`}>
                      <span className="native-step-kind">{stepKindLabel(step.kind)}</span>
                      <span className="native-step-title">{step.title}</span>
                      <span className="native-step-status">{stepStatusLabel(step.status)}</span>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        )}
        {!running && !!reply?.Steps?.length && (
          <details className="native-steps-done">
            <summary>本轮执行轨迹（{reply.Steps.length} 步）</summary>
            <div className="native-steps-list">
              {reply.Steps.map((step: ProgressStep, idx: number) => (
                <div key={`${step.kind}-${step.id || idx}`} className={`native-step-item is-${(step.status || 'completed').toLowerCase()}`}>
                  <span className="native-step-kind">{stepKindLabel(step.kind)}</span>
                  <span className="native-step-title">{step.title}</span>
                  <span className="native-step-status">{stepStatusLabel(step.status)}</span>
                </div>
              ))}
            </div>
          </details>
        )}
      </VirtualList>

      <div className="composer-dock">
        {(error || (reply?.Done && reply.Error)) && (
          <div className="native-composer-alert">
            <div className="alert alert-err" role="alert">{error || reply?.Error}</div>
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
                  list={directoryList}
                  disabled={workDirDisabled || sending || running}
                  value={conflictingRoot || root}
                  aria-invalid={!!conflictingRoot || (!!root && !validRoot)}
                  onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); textareaRef.current?.focus() } }}
                  placeholder="输入设备上的绝对路径"
                  aria-label="工作目录"
                  onChange={e => onWorkDirChange(e.target.value)}
                />
                {!!workDirOptions?.length && (
                  <>
                    <datalist id={directoryList}>
                      {workDirOptions.map(dir => <option key={dir} value={dir} />)}
                    </datalist>
                    {!workDirDisabled && (
                      <select
                        className="native-workdir-select"
                        aria-label="快速选择工作目录"
                        value={workDirOptions.includes(root) ? root : ''}
                        disabled={sending || running}
                        onChange={e => {
                          if (e.target.value) onWorkDirChange(e.target.value)
                        }}
                      >
                        <option value="">常用目录…</option>
                        {workDirOptions.map(dir => (
                          <option key={dir} value={dir}>{shortPathLabel(dir)}</option>
                        ))}
                      </select>
                    )}
                  </>
                )}
              </div>
            )}

            {(!validRoot || bytes > maxPromptBytes) && <div className="agent-warning" role="alert">
              {conflictingRoot ? '此目录已有同一 Agent 的新对话，请切换标签或继续输入其他路径。'
                : !validRoot ? `请填写设备上的本地绝对路径（如 ${deviceOS === 'windows' ? 'D:\\work' : '/home/user/work'}），不能使用 * 或 ..。` : `草稿 ${bytes} 字节，超过 ${maxPromptBytes} 字节上限，请精简后发送。`}
            </div>}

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
                <label className="native-model-pill" title="可选：选择预设或自定义覆盖本机 CLI 模型">
                  <IconCpu size={13} />
                  {modelPresets.length > 0 && !customModel && (!model || modelPresets.includes(model)) ? (
                    <select
                      className="native-model-select"
                      aria-label="原生模型"
                      value={model}
                      onChange={e => {
                        if (e.target.value === '__custom__') {
                          setCustomModel(true)
                          setModel('')
                        } else {
                          setModel(e.target.value)
                        }
                      }}
                    >
                      <option value="">本机默认模型</option>
                      {modelPresets.map(m => (
                        <option key={m} value={m}>{m}</option>
                      ))}
                      <option value="__custom__">自定义模型…</option>
                    </select>
                  ) : (
                    <>
                      <input
                        aria-label="原生模型"
                        placeholder="输入自定义模型名"
                        value={model}
                        onChange={e => setModel(e.target.value)}
                      />
                      {modelPresets.length > 0 && (
                        <button
                          type="button"
                          className="native-model-reset"
                          title="返回预设列表"
                          onClick={() => { setCustomModel(false); setModel('') }}
                        >
                          预设
                        </button>
                      )}
                    </>
                  )}
                </label>
                <span className="composer-summary" role="status" title={statusText}>{statusText}</span>
              </div>

              <div className="composer-actions">
                {bytes > 5400 && <small className="muted">{bytes}/{maxPromptBytes}</small>}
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
