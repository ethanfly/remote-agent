import type { LiveInputMode, PendingInput } from './types'

export function normalizeLiveInputMode(value: unknown): LiveInputMode {
  return value === 'queue' ? 'queue' : 'steer'
}

export function isSlashCommandPrompt(text: string): boolean {
  return /^\/(compact|context|clear)(?:\s|$)/.test(text.trim())
}

function toPendingInput(raw: unknown): PendingInput | null {
  if (!raw || typeof raw !== 'object') return null
  const r = raw as Record<string, unknown>
  if (typeof r.id !== 'string' || !r.id || typeof r.content !== 'string') return null
  const mode: LiveInputMode = r.mode === 'queue' ? 'queue' : 'steer'
  return {
    id: r.id,
    session_id: typeof r.session_id === 'string' ? r.session_id : '',
    mode,
    status: typeof r.status === 'string' && r.status ? r.status : (mode === 'queue' ? 'queued' : 'pending'),
    content: r.content,
    model_id: typeof r.model_id === 'string' ? r.model_id : undefined,
    user_id: typeof r.user_id === 'string' ? r.user_id : '',
    username: typeof r.username === 'string' ? r.username : undefined,
    attachment_ids: Array.isArray(r.attachment_ids) ? r.attachment_ids.filter((x): x is string => typeof x === 'string') : undefined,
    attachments: Array.isArray(r.attachments) ? (r.attachments as PendingInput['attachments']) : undefined,
    enqueued_at: typeof r.enqueued_at === 'number' && Number.isFinite(r.enqueued_at) ? r.enqueued_at : 0,
  }
}

export function parsePendingInputs(raw: unknown): PendingInput[] {
  if (!Array.isArray(raw)) return []
  const seen = new Set<string>()
  const out: PendingInput[] = []
  for (const entry of raw) {
    const item = toPendingInput(entry)
    if (!item || seen.has(item.id)) continue
    seen.add(item.id)
    out.push(item)
  }
  return out
}

export function parsePendingInputsEvent(data: string): PendingInput[] | null {
  try {
    const parsed = JSON.parse(data) as unknown
    if (Array.isArray(parsed)) return parsePendingInputs(parsed)
    if (parsed && typeof parsed === 'object' && Array.isArray((parsed as { items?: unknown }).items)) {
      return parsePendingInputs((parsed as { items: unknown }).items)
    }
    return null
  } catch {
    return null
  }
}

export function parseAgentDoneContinued(data: string): boolean {
  try {
    const parsed = JSON.parse(data) as { continued?: unknown } | null
    return parsed?.continued === true
  } catch {
    return false
  }
}

export function pendingInputModeLabel(mode: LiveInputMode): string {
  return mode === 'queue' ? '排队' : '引导'
}

export function pendingInputStatusLabel(item: Pick<PendingInput, 'mode' | 'status'>): string {
  if (item.mode === 'queue') return '排队中'
  switch (item.status) {
    case 'injecting':
      return '注入中'
    case 'steering':
      return '待模型读取'
    default:
      return '待注入'
  }
}

export function attachmentCountOf(item: Pick<PendingInput, 'attachment_ids' | 'attachments'>): number {
  if (item.attachment_ids?.length) return item.attachment_ids.length
  return item.attachments?.length || 0
}
