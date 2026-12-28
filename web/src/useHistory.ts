import { useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react'
import type { Message, PendingInput, ToolCallRecord } from './types'
import { api } from './api'
import { connectEvents } from './events'
import { batchChunks, combineRows, mergeAssistant } from './stream'
import { parseAgentDoneContinued, parsePendingInputs, parsePendingInputsEvent } from './liveInput'

type Setter<T> = Dispatch<SetStateAction<T>>
export function useHistory(activeSessionId: string, activeDeviceId: string,
  setMessages: Setter<Message[]>, setCalls: Setter<ToolCallRecord[]>,
  setAgentBusy: Setter<{ active: boolean; label: string }>, setMemoryHint: Setter<string>,
  refreshSessions: (id: string) => Promise<void>) {
  const [status, setStatus] = useState('连接中')
  const [before, setBefore] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [pendingInputs, setPendingInputs] = useState<PendingInput[]>([])
  const [generation, restart] = useState(0)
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
    const drafts = new Map<string, Message>()
    const parts = batchChunks((id, content) => {
      const part = { ...drafts.get(id)!, content }
      drafts.delete(id)
      setMessages(prev => mergeAssistant(prev, part, true).slice(-300))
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
        setBefore(detail.next_cursor)
        load.current = () => void refresh(detail.next_cursor)
        setMessages(prev => {
          const pending = prev.filter(m => !m.id.startsWith('opt-') || !detail.messages.some(row => row.role === 'user' && row.content === m.content))
          return combineRows(detail.messages, pending, !!cursor)
        })
        setCalls(prev => combineRows(detail.tool_calls, prev, !!cursor))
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
      setMessages(prev => [...prev.filter(m => m.id.startsWith('opt-') && m.session_id === activeSessionId), ...(draft ? [draft] : [])])
      setCalls([])
      setBefore('')
      void refresh()
    })
    es.addEventListener('assistant_delta', e => {
      revision++
      const part = JSON.parse(e.data) as Message
      if (!drafts.has(part.id)) setAgentBusy(cur => cur.active ? cur : { active: true, label: 'Agent' })
      drafts.set(part.id, part)
      parts.push(part.id, part.content)
    })
    es.addEventListener('agent_start', (e) => {
      revision++
      parts.flush()
      chunks.flush()
      const d = JSON.parse((e as MessageEvent).data) as { model_name?: string; model?: string }
      setAgentBusy({ active: true, label: d.model_name || d.model || 'Agent' })
      setMemoryHint('')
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
        setAgentBusy({ active: false, label: '' })
      } else {
        // Chain turn continues with queued follow-ups: keep busy indicator steady.
        setAgentBusy(cur => cur.active ? cur : { active: true, label: 'Agent' })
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
      parts.flush()
      if (msg.role === 'tool') return
      setMessages((prev) => {
        if (msg.role === 'assistant') return mergeAssistant(prev, msg, false).slice(-300)
        if (prev.some((m) => m.id === msg.id)) return prev
        if (msg.role === 'user') {
          const optIdx = prev.findIndex((m) => m.id.startsWith('opt-') && m.content === msg.content)
          if (optIdx >= 0) {
            const next = prev.slice()
            next[optIdx] = msg
            return next
          }
        }
        return [...prev, msg].slice(-300)
      })
    })
    es.addEventListener('tool_created', (e) => {
      const tc = JSON.parse((e as MessageEvent).data) as ToolCallRecord
      setCalls((prev) => (prev.some((c) => c.id === tc.id) ? prev : [...prev, tc].slice(-300)))
    })
    es.addEventListener('tool_start', (e) => {
      const tc = JSON.parse((e as MessageEvent).data) as ToolCallRecord
      setCalls(prev => combineRows(prev, [{ ...tc, output_text: '' }]))
    })
    es.addEventListener('tool_chunk', (e) => {
      const ch = JSON.parse((e as MessageEvent).data) as { call_id: string; data: string }
      chunks.push(ch.call_id, ch.data)
    })
    es.addEventListener('tool_done', e => {
      chunks.flush()
      const tc = JSON.parse(e.data) as ToolCallRecord
      setCalls(prev => combineRows(prev, [tc]))
    })
    return () => {
      es.close()
      request?.abort()
      clearTimeout(retry)
      chunks.cancel()
      parts.cancel()
    }
  }, [activeSessionId, activeDeviceId, refreshSessions, generation, setMessages, setCalls, setAgentBusy, setMemoryHint])
  return { generation, status, before, loading, error, pendingInputs, older: () => load.current(), latest: () => restart(n => n + 1) }
}
