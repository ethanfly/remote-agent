import { useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react'
import type { Message, PendingInput, ToolCallRecord } from './types'
import { api } from './api'
import { connectEvents } from './events'
import { batchChunks, combineRows, liveWindow, mergeAssistant, refreshTail } from './stream'
import { parseAgentDoneContinued, parsePendingInputs, parsePendingInputsEvent } from './liveInput'

type Setter<T> = Dispatch<SetStateAction<T>>
export function useHistory(activeSessionId: string, activeDeviceId: string,
  setMessages: Setter<Message[]>, setCalls: Setter<ToolCallRecord[]>,
  setAgentBusy: Setter<{ active: boolean; label: string; detail?: string }>, setMemoryHint: Setter<string>,
  refreshSessions: (id: string) => Promise<void>) {
  const [status, setStatus] = useState('连接中')
  const [before, setBefore] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [pendingInputs, setPendingInputs] = useState<PendingInput[]>([])
  const load = useRef<() => void>(() => {})
  useEffect(() => {
    setBefore('')
    setPendingInputs([])
    setError('')
    setLoading(false)
    if (!activeSessionId) return
    const es = connectEvents(`/api/v1/sessions/${activeSessionId}/events`, setStatus)
    let request: AbortController | undefined
    let revision = 0
    let retry = 0
    let loaded = false
    let live: Set<string> | undefined
    const drafts = new Map<string, Message>()
    const parts = batchChunks((id, content) => {
      const part = { ...drafts.get(id)!, content }
      drafts.delete(id)
      setMessages(prev => liveWindow(prev, mergeAssistant(prev, part, true)))
    })
    const chunks = batchChunks((id, text) => {
      setCalls(prev => prev.map(c => c.id === id ? { ...c, output_text: ((c.output_text || '') + text).slice(-262144) } : c))
    })
    const refresh = async (cursor = '') => {
      request?.abort()
      const controller = new AbortController()
      request = controller
      const current = revision
      setLoading(true)
      setError('')
      try {
        const detail = await api.getSession(activeSessionId, cursor, controller.signal)
        if (controller.signal.aborted) return
        if (!cursor && current === revision) setAgentBusy({ active: !!detail.turn_active, label: 'Agent' })
        if (!cursor) setPendingInputs(parsePendingInputs(detail.pending_inputs))
        if (cursor || !loaded) {
          setBefore(detail.next_cursor)
          load.current = () => void refresh(detail.next_cursor)
        }
        const changed = live
        live = undefined
        loaded = true
        setMessages(prev => {
          const pending = prev.filter(m => !m.id.startsWith('opt-') || !detail.messages.some(row => row.role === 'user' && row.content === m.content))
          return changed ? refreshTail(pending, detail.messages, changed) : combineRows(detail.messages, pending, true)
        })
        setCalls(prev => changed ? refreshTail(prev, detail.tool_calls, changed) : combineRows(detail.tool_calls, prev, true))
      } catch (err) {
        if (controller.signal.aborted) return
        setError((err as Error).message)
        if (!cursor) retry = window.setTimeout(() => void refresh(), 3000)
      } finally {
        if (!controller.signal.aborted) setLoading(false)
      }
    }
    es.addEventListener('snapshot', e => {
      clearTimeout(retry)
      parts.cancel()
      chunks.cancel()
      drafts.clear()
      const draft = JSON.parse(e.data) as Message | null
      live = new Set<string>()
      if (draft) live.add(draft.id)
      const reconnect = loaded
      setMessages(prev => {
        const kept = prev.filter(m => m.session_id === activeSessionId && (reconnect || m.id.startsWith('opt-')))
        return draft ? mergeAssistant(kept, draft, false) : kept
      })
      if (!reconnect) setCalls([])
      void refresh()
    })
    es.addEventListener('assistant_delta', e => {
      revision++
      const part = JSON.parse(e.data) as Message
      live?.add(part.id)
      if (!drafts.has(part.id)) setAgentBusy(cur => cur.active ? cur : { active: true, label: 'Agent' })
      drafts.set(part.id, part)
      parts.push(part.id, part.content)
    })
    es.addEventListener('agent_start', (e) => {
      revision++
      parts.flush()
      chunks.flush()
      const d = JSON.parse((e as MessageEvent).data) as { model_name?: string; model?: string }
      setAgentBusy({ active: true, label: d.model_name || d.model || 'Agent', detail: '' })
      setMemoryHint('')
    })
    es.addEventListener('agent_status', (e) => {
      const d = JSON.parse((e as MessageEvent).data) as { detail?: string; phase?: string }
      if (d.detail) {
        setAgentBusy(cur => ({ active: cur.active || d.phase !== 'compaction_done', label: cur.label || 'Agent', detail: d.detail }))
      }
    })
    es.addEventListener('context_compacted', (e) => {
      const d = JSON.parse((e as MessageEvent).data) as { tokens_before?: number; tokens_after?: number }
      if (d.tokens_before && d.tokens_after) {
        setMemoryHint(`已自动压缩上下文（${d.tokens_before} → ${d.tokens_after} tokens）`)
      } else {
        setMemoryHint('已自动压缩上下文')
      }
    })
    es.addEventListener('memory_recalled', (e) => {
      const d = JSON.parse((e as MessageEvent).data) as { count?: number }
      if (d.count) setMemoryHint(`已召回 ${d.count} 条 OpenViking 记忆`)
    })
    es.addEventListener('agent_done', (e) => {
      revision++
      parts.flush()
      chunks.flush()
      const continued = parseAgentDoneContinued((e as MessageEvent).data || '')
      if (!continued) {
        setAgentBusy({ active: false, label: '', detail: '' })
      } else {
        // Chain turn continues with queued follow-ups: keep busy indicator steady.
        setAgentBusy(cur => cur.active ? cur : { active: true, label: 'Agent', detail: '' })
      }
      refreshSessions(activeDeviceId).catch(() => {})
    })
    es.addEventListener('pending_inputs', (e) => {
      const items = parsePendingInputsEvent((e as MessageEvent).data)
      if (items !== null) setPendingInputs(items)
    })
    es.addEventListener('session_updated', () => {
      refreshSessions(activeDeviceId).catch(() => {})
    })
    es.addEventListener('message', (e) => {
      const msg = JSON.parse((e as MessageEvent).data) as Message
      live?.add(msg.id)
      parts.flush()
      if (msg.role === 'tool') return
      setMessages((prev) => {
        if (msg.role === 'assistant') return liveWindow(prev, mergeAssistant(prev, msg, false))
        if (prev.some((m) => m.id === msg.id)) return prev
        if (msg.role === 'user') {
          const optIdx = prev.findIndex((m) => m.id.startsWith('opt-') && m.content === msg.content)
          if (optIdx >= 0) {
            const next = prev.slice()
            next[optIdx] = msg
            return next
          }
        }
        return liveWindow(prev, [...prev, msg])
      })
    })
    es.addEventListener('tool_created', (e) => {
      const tc = JSON.parse((e as MessageEvent).data) as ToolCallRecord
      live?.add(tc.id)
      setCalls((prev) => (prev.some((c) => c.id === tc.id) ? prev : liveWindow(prev, [...prev, tc])))
    })
    es.addEventListener('tool_start', (e) => {
      const tc = JSON.parse((e as MessageEvent).data) as ToolCallRecord
      live?.add(tc.id)
      setCalls(prev => liveWindow(prev, combineRows(prev, [{ ...tc, output_text: '' }], true)))
    })
    es.addEventListener('tool_chunk', (e) => {
      const ch = JSON.parse((e as MessageEvent).data) as { call_id: string; data: string }
      live?.add(ch.call_id)
      chunks.push(ch.call_id, ch.data)
    })
    es.addEventListener('tool_done', e => {
      chunks.flush()
      const tc = JSON.parse(e.data) as ToolCallRecord
      live?.add(tc.id)
      setCalls(prev => liveWindow(prev, combineRows(prev, [tc], true)))
    })
    return () => {
      es.close()
      request?.abort()
      clearTimeout(retry)
      chunks.cancel()
      parts.cancel()
    }
  }, [activeSessionId, activeDeviceId, refreshSessions, setMessages, setCalls, setAgentBusy, setMemoryHint])
  return { status, before, loading, error, pendingInputs, older: () => load.current() }
}
