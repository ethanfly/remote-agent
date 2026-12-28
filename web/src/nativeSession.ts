export type Scope = { device: string; provider: string; root: string; id: string }
export type Reply = { Done: boolean; Previous: string; Status: string; ID: string; Text: string }

export function nativeSlot({ device, provider, root, id }: Scope) {
  return JSON.stringify(['native', device, provider, root, id])
}

export function resumeID(selected: string, reply?: Reply) {
  return reply?.ID || reply?.Previous || selected
}
