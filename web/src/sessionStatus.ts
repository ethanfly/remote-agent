export type SessionRunningUpdate = { session_id: string; running: boolean }
export type SessionRunningOverride = { running: boolean; seq: number }

export function readSessionRunning(value: unknown): SessionRunningUpdate | null {
  if (!value || typeof value !== 'object') return null
  const data = value as Record<string, unknown>
  if (typeof data.session_id !== 'string' || !data.session_id || typeof data.running !== 'boolean') return null
  return { session_id: data.session_id, running: data.running }
}

export function applySessionRunning<T extends { id: string; running?: boolean }>(
  list: T[],
  sessionId: string,
  running: boolean,
): T[] {
  let changed = false
  const next = list.map((item) => {
    if (item.id !== sessionId || Boolean(item.running) === running) return item
    changed = true
    return { ...item, running }
  })
  return changed ? next : list
}

export function recordSessionRunning(
  overrides: Map<string, SessionRunningOverride>,
  sessionId: string,
  running: boolean,
  seq: number,
  limit = 300,
) {
  overrides.delete(sessionId)
  overrides.set(sessionId, { running, seq })
  while (overrides.size > limit) {
    const oldest = overrides.keys().next().value
    if (oldest === undefined) break
    overrides.delete(oldest)
  }
}

export function mergeSessionList<T extends { id: string; running?: boolean }>(
  list: T[],
  overrides: Map<string, SessionRunningOverride>,
  sinceSeq: number,
): T[] {
  return list.map((item) => {
    const override = overrides.get(item.id)
    const running = override && override.seq > sinceSeq ? override.running : Boolean(item.running)
    return { ...item, running }
  })
}
