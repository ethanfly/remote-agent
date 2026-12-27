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
