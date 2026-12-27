import type { Message } from './types'

export function mergeAssistant(messages: Message[], incoming: Message, delta: boolean): Message[] {
  const index = messages.findIndex(item => item.id === incoming.id)
  if (index < 0) return [...messages, incoming]
  const next = messages.slice()
  next[index] = delta ? { ...incoming, content: messages[index].content + incoming.content } : incoming
  return next
}
