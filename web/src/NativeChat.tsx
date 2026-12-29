import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ApiError, req } from './api'
import { Markdown } from './Markdown'
import { VirtualList } from './VirtualList'
import { nativeControl, nativeSlot, resumeID, type Scope, type Reply } from './nativeSession'

type Message = { Role: string; Text: string }
type Props = Scope & {
  label: string; readOnly: string; disabled: boolean; history: Message[]; start: number; header: ReactNode
  onRunning: (value: boolean) => void; onComplete: () => void; onSession: (id: string) => void
}

export function NativeChat({ device, provider, root, id, label, readOnly, disabled, history, start, header, onRunning, onComplete, onSession }: Props) {
  const slot = nativeSlot({ device, provider, root, id })
  const [key, setKey] = useState(() => sessionStorage.getItem(slot) || '')
  const [session, setSession] = useState(id)
  const [reply, setReply] = useState<Reply>()
  const [turns, setTurns] = useState<Message[]>([])
  const [model, setModel] = useState('')
  const [prompt, setPrompt] = useState('')
  const [error, setError] = useState('')
  const [sending, setSending] = useState(false)
  const url = '/api/v1/devices/' + encodeURIComponent(device) + '/agents/chat'
  const running = !!key && !reply?.Done
  const callbacks = useRef({ onComplete, onSession })
  callbacks.current = { onComplete, onSession }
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
        const state = await req<Reply>(url, { method: 'POST', signal: controller.signal,
          body: JSON.stringify(nativeControl('status', key, root, provider)) })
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
      const result = await req<Reply>(url, { method: 'POST', body: JSON.stringify(stop ? nativeControl('stop', key, root, provider) : {
        Action: 'start', Key: next, Root: root, Provider: provider, ID: session, Model: model.trim(), Prompt: prompt,
      }) })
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
  const rows = [
    ...history.map((msg, i) => ({ data: { ...msg, id: `history-${start + i}` } })),
    ...[...turns, ...(reply?.Text ? [{ Role: 'assistant', Text: reply.Text }] : [])].map((msg, i) => ({ data: { ...msg, id: `live-${i}` } })),
  ]
  return <>
    <VirtualList rows={rows} session={slot} header={header} empty={!rows.length && <div className="native-empty">
      <h3>{id ? '暂无可展示的正文' : `与 ${label} 开始对话`}</h3>
      <p>{readOnly || '请选择历史会话，或确认工作目录后发送第一条消息。'}</p>
      {!readOnly && !id && provider === 'codex' && <p>Codex 建议使用设备上的 Git 仓库或已受信任的项目目录。</p>}
      {!readOnly && <p>请在设备上登录 CLI。原生 Agent 可调用本机工具，每轮需在设备上确认。</p>}
    </div>} renderRow={({ data }) => data.Role === 'user' ? <div className="chat-row chat-row-user"><div className="msg-bubble msg-user">{data.Text}</div></div>
      : <div className="chat-row"><div className="msg-assistant-wrap"><div className="msg-author">{label}</div><div className="msg-bubble msg-assistant"><Markdown text={data.Text} /></div></div></div>}>
      {running && <div role="status" className="muted">{reply?.Status || '正在恢复会话…'}</div>}
    </VirtualList>
    <div className="composer-dock">
      {error && <div className="alert alert-err" role="alert">{error}</div>}
      {readOnly && !running ? <p className="muted">{readOnly}</p> : <div className="composer-box">
        <textarea className="composer-input" rows={2} aria-label="原生消息" placeholder={`给 ${label} 发消息 · 每轮需本机确认`} value={prompt}
          disabled={sending} onChange={e => setPrompt(e.target.value)} onKeyDown={e => {
            if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); void send(false) }
          }} />
        <div className="native-send">
          <input className="input" aria-label="原生模型" placeholder="本机默认模型" value={model} onChange={e => setModel(e.target.value)} />
          <small role="status">{reply?.Done ? reply.Status : session ? '续聊' : '新会话'}</small>
          {running ? <button className="btn btn-sm" disabled={sending} onClick={() => send(true)}>停止</button>
            : <button className="btn btn-sm btn-primary" disabled={!canSend} onClick={() => send(false)}>发送</button>}
        </div>
      </div>}
    </div>
  </>
}
