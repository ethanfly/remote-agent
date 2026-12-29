import type { Message } from './types'

export function mergeAssistant(messages: Message[], incoming: Message, delta: boolean): Message[] {
  const index = messages.findIndex(item => item.id === incoming.id)
  if (index < 0) return [...messages, incoming]
  const next = messages.slice()
  next[index] = delta ? { ...incoming, content: messages[index].content + incoming.content } : incoming
  return next
}

export function usageText(usage?: import('./types').ModelUsage) {
  const hit = usage?.prompt_tokens_details?.cached_tokens ?? usage?.prompt_cache_hit_tokens
  const total = usage?.total_tokens ?? (usage?.prompt_tokens != null && usage?.completion_tokens != null
    ? usage.prompt_tokens + usage.completion_tokens : '未知')
  return ['Token', total, '输入', usage?.prompt_tokens ?? '未知', '输出', usage?.completion_tokens ?? '未知', '缓存命中', hit ?? '未知'].join(' ')
}

export function combineRows<T extends { id: string }>(older: T[], newer: T[], paging = false) {
  const rows = new Map(older.map(row => [row.id, row]))
  for (const row of newer) rows.set(row.id, row)
  const all = Array.from(rows.values())
  // A manually loaded page must never evict the live tail. Keep the expanded
  // window until this session closes, bounding automatic stream growth.
  return paging ? all : all.slice(-300)
}

export function liveWindow<T>(previous: T[], next: T[]) {
  return next.slice(-Math.max(300, previous.length))
}

// A new SSE snapshot replaces the live tail. Keep older pages mounted, and
// prefer events received while the corresponding HTTP request was in flight.
export function refreshTail<T extends { id: string; created_at: number }>(previous: T[], page: T[], live: Set<string>) {
  const rows = new Map(previous.map(row => [row.id, row]))
  for (const row of page) {
    if (!live.has(row.id) || !rows.has(row.id)) rows.set(row.id, row)
  }
  return Array.from(rows.values()).sort((a, b) => a.created_at - b.created_at || a.id.localeCompare(b.id))
}

export function batchChunks(consume: (id: string, text: string) => void) {
  const pending = new Map<string, string>()
  let timer: ReturnType<typeof setTimeout> | undefined
  function cancel() {
    clearTimeout(timer)
    timer = undefined
    pending.clear()
  }
  function flush() {
    for (const [id, text] of pending) consume(id, text)
    cancel()
  }
  return {
    push(id: string, text: string) {
      pending.set(id, (pending.get(id) || '') + text)
      timer ??= setTimeout(flush, 75)
    }, flush, cancel,
  }
}
