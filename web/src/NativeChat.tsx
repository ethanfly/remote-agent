import { useEffect, useState } from 'react'
import { ApiError, req } from './api'

import { nativeControl, nativeSlot, resumeID, type Scope, type Reply } from './nativeSession'

export function NativeChat({ device, provider, root, id }: Scope) {
  const slot = nativeSlot({ device, provider, root, id })
  const [key, setKey] = useState(() => sessionStorage.getItem(slot) || '')
  const [session, setSession] = useState(id)
  const [reply, setReply] = useState<Reply>()
  const [model, setModel] = useState('')
  const [prompt, setPrompt] = useState('')
  const [error, setError] = useState('')
  const [sending, setSending] = useState(false)
  const url = '/api/v1/devices/' + encodeURIComponent(device) + '/agents/chat'
  const running = !!key && !reply?.Done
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
        if (state.Done) setSession(resumeID(id, state))
        setError('')
      } catch (e) {
        if (controller.signal.aborted) return
        if (e instanceof ApiError && [400, 401, 403, 404].includes(e.status)) {
          setReply(undefined)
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
  }, [key, running, url, root, provider, id, slot])

  async function send(stop: boolean) {
    const next = stop ? key : Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2, '0')).join('')
    setSending(true)
    setError('')
    if (!stop) sessionStorage.setItem(slot, next)
    try {
      const result = await req<Reply>(url, { method: 'POST', body: JSON.stringify(stop ? nativeControl('stop', key, root, provider) : {
        Action: 'start', Key: next, Root: root, Provider: provider, ID: session, Model: model, Prompt: prompt,
      }) })
      setKey(next)
      setReply(result)
      if (result.Done) setSession(resumeID(id, result))
      if (!stop) setPrompt('')
    } catch (e) {
      if (!stop && e instanceof ApiError && e.status < 500) {
        if (key) sessionStorage.setItem(slot, key)
        else sessionStorage.removeItem(slot)
      } else if (!stop) {
        setReply(undefined)
        setKey(next)
      }
      setError(String(e))
    } finally { setSending(false) }
  }
  return <div style={{ display: 'grid', gap: 8, marginBlock: 12 }}>
    {['opencode', 'antigravity', 'valimart'].includes(provider) && <small>
      请先在设备登录。CLI 帮助须列出 acp，握手须能确认厂商。续聊需支持 resume 或 load，使用默认数据目录。若版本不兼容，请查看历史或在本机继续。
      {provider === 'valimart' && ' opencode-local.db 仅供查看。'}
    </small>}
    <input className="input" aria-label="原生模型" placeholder="模型 ID（留空使用本机默认）" value={model} onChange={e => setModel(e.target.value)} />
    <textarea className="input" rows={3} placeholder="输入消息，每轮需设备本人确认" value={prompt} onChange={e => setPrompt(e.target.value)} />
    <div className="row" style={{ flexWrap: 'wrap' }}>
      {running ? <button className="btn" disabled={sending} onClick={() => send(true)}>停止</button> :
        <button className="btn" disabled={sending || !prompt.trim() || !root} onClick={() => send(false)}>{session ? '继续原生会话' : '新建原生会话'}</button>}
      {key && !running && !sending && <button className="btn" onClick={() => {
        sessionStorage.removeItem(slot); setKey(''); setSession(id); setReply(undefined); setError('')
      }}>{id ? '返回所选会话' : '另开会话'}</button>}
      <span role="status">{error || reply?.Status}</span>
    </div>
    {reply?.Text && <div style={{ whiteSpace: 'pre-wrap' }}>{reply.Text}</div>}
  </div>
}
