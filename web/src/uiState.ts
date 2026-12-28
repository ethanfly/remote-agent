export interface UiPrefs {
  deviceId?: string
  sessionId?: string
  modelId?: string
  inputMode?: 'steer' | 'queue'
}

interface PrefsStorage {
  getItem(key: string): string | null
  setItem(key: string, value: string): void
  removeItem(key: string): void
}

const KEY_PREFIX = 'ra_ui_state_v1:'

function storageKey(userId: string) {
  return KEY_PREFIX + userId
}

function fallbackStorage(): PrefsStorage | null {
  try {
    return typeof localStorage === 'undefined' ? null : localStorage
  } catch {
    return null
  }
}

export function readUiPrefs(userId: string, storage: PrefsStorage | null = fallbackStorage()): UiPrefs {
  if (!userId || !storage) return {}
  try {
    const raw = storage.getItem(storageKey(userId))
    if (!raw) return {}
    const value = JSON.parse(raw) as Record<string, unknown>
    const prefs: UiPrefs = {}
    if (typeof value?.deviceId === 'string' && value.deviceId) prefs.deviceId = value.deviceId
    if (typeof value?.sessionId === 'string' && value.sessionId) prefs.sessionId = value.sessionId
    if (typeof value?.modelId === 'string' && value.modelId) prefs.modelId = value.modelId
    if (value?.inputMode === 'steer' || value?.inputMode === 'queue') prefs.inputMode = value.inputMode
    return prefs
  } catch {
    return {}
  }
}

export function writeUiPrefs(
  userId: string,
  patch: UiPrefs,
  storage: PrefsStorage | null = fallbackStorage()
): UiPrefs {
  const next = { ...readUiPrefs(userId, storage) }
  for (const key of ['deviceId', 'sessionId', 'modelId'] as const) {
    if (!(key in patch)) continue
    const value = patch[key]
    if (typeof value === 'string' && value) next[key] = value
    else delete next[key]
  }
  if ('inputMode' in patch) {
    if (patch.inputMode === 'steer' || patch.inputMode === 'queue') next.inputMode = patch.inputMode
    else delete next.inputMode
  }
  if (!userId || !storage) return next
  try {
    storage.setItem(storageKey(userId), JSON.stringify(next))
  } catch {
    // localStorage may be full or disabled; persistence is best-effort
  }
  return next
}

export function chooseRestoredId(current: string, saved: string | undefined, validIds: string[]): string {
  if (current && validIds.includes(current)) return current
  if (saved && validIds.includes(saved)) return saved
  return validIds[0] || ''
}

export function chooseRestoredModel(current: string, saved: string | undefined, models: Array<{ id: string; is_default?: boolean }>): string {
  const validIds = models.map((m) => m.id)
  if (current && validIds.includes(current)) return current
  if (saved && validIds.includes(saved)) return saved
  return models.find((m) => m.is_default)?.id || validIds[0] || ''
}
