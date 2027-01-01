export type Scope = { device: string; provider: string; root: string; id: string }
export type ProgressStep = { id?: string; kind: string; title: string; status?: string }
export type Reply = {
  Done: boolean
  Previous: string
  Status: string
  ID: string
  Text: string
  Steps?: ProgressStep[]
  Error?: string
  Key?: string
  Active?: boolean
}

export function nativeSlot({ device, provider, root, id }: Scope) {
  return JSON.stringify(['native', device, provider, root, id])
}

export type NativeEvent = {
  device: string; provider: string; root: string; session_id: string; key: string; state: Reply
}
export function matchesNativeEvent(scope: Scope, key: string, event: NativeEvent) {
  return !!key && event.device === scope.device && event.key === key && event.provider === scope.provider &&
    event.root === scope.root && event.session_id === scope.id && !!event.state && (!event.state.Key || event.state.Key === key)
}

export function nativeControl(Action: 'status' | 'stop', Key: string, Root: string, Provider: string, ID: string) {
  return { Action, Key, Root, Provider, ID }
}

export function canResumeNative(state: Reply, id: string, lastKey: string): state is Reply & { Key: string } {
  return !!state.Active && !state.Done && !!state.Key && state.Key !== lastKey && state.Previous === id
}

export function nativeActive(Root: string, Provider: string, ID: string) {
  return { Action: 'active' as const, Root, Provider, ID }
}

export function resumeID(selected: string, reply?: Reply) {
  return reply?.ID || reply?.Previous || selected
}

const MODEL_PRESETS: Record<string, string[]> = {
  codex: ['gpt-5.4', 'gpt-5.3-codex', 'o3', 'o4-mini'],
  claude: ['claude-sonnet-4-6', 'claude-opus-4-6', 'claude-haiku-4-5'],
  opencode: ['anthropic/claude-sonnet-4-6', 'openai/gpt-5.4', 'google/gemini-2.5-pro'],
  antigravity: ['gemini-2.5-pro', 'gemini-2.5-flash'],
  valimart: ['anthropic/claude-sonnet-4-6', 'openai/gpt-5.4', 'google/gemini-2.5-pro'],
  pi: ['claude-sonnet-4-6', 'gpt-5.4', 'gemini-2.5-pro'],
}

export function providerModelPresets(provider: string): string[] {
  return MODEL_PRESETS[provider] || []
}

export function collectWorkDirs(
  allowedRoots: string[] | undefined,
  defaultRoot: string | undefined,
  historyRoots: string[] = [],
): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  const push = (raw?: string) => {
    const v = (raw || '').trim()
    if (!v || v === '*' || seen.has(v)) return
    seen.add(v)
    out.push(v)
  }
  push(defaultRoot)
  for (const r of historyRoots) push(r)
  for (const r of allowedRoots || []) push(r)
  return out.slice(0, 12)
}
