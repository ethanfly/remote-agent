import type { Device, ModelProfile } from './types'

export type ModelRow = Pick<
  ModelProfile,
  'model' | 'name' | 'temperature' | 'max_tokens' | 'system_prompt' | 'reasoning_hint' | 'auto_effort'
> & {
  id?: string
  reasoning_effort: string
  checked: boolean
  manual?: boolean
}
export type CatalogEntry = { id: string; reasoning_hint?: string; auto_effort?: string }

export function modelRow(model: string, saved?: ModelProfile): ModelRow {
  return {
    model,
    id: saved?.id,
    name: saved?.name || model,
    checked: !!saved,
    temperature: saved?.temperature || 0,
    max_tokens: saved?.max_tokens || 0,
    system_prompt: saved?.system_prompt || '',
    reasoning_effort: saved?.reasoning_effort || 'auto',
    reasoning_hint: saved?.reasoning_hint,
    auto_effort: saved?.auto_effort,
  }
}

export function mergeCatalog(rows: ModelRow[], catalog: CatalogEntry[]) {
  const upstream = new Map<string, CatalogEntry>()
  for (const entry of catalog) {
    const id = entry.id.trim()
    if (id && !upstream.has(id)) upstream.set(id, entry)
  }
  const next: ModelRow[] = []
  for (const row of rows) {
    const match = upstream.get(row.model)
    if (match) {
      next.push({ ...row, auto_effort: match.auto_effort, reasoning_hint: match.reasoning_hint })
      upstream.delete(row.model)
    } else if (row.id || row.manual || row.checked) next.push(row)
  }
  for (const [model, m] of upstream)
    next.push({ ...modelRow(model), reasoning_hint: m.reasoning_hint, auto_effort: m.auto_effort })
  return next
}

export function deviceBlock(d: Device, owner: string) {
  if (d.owner_id !== owner) return '共享设备，仅所有者可绑定'
  if (d.status === 'revoked') return '设备已吊销，需重新配对'
  if (d.paused) return '设备已急停，请在设备端恢复'
  return ''
}
