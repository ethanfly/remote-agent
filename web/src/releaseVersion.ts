function parseVersion(v: string): [number, number, number] | null {
  const core = v.trim().replace(/^v/i, '').split(/[-+]/)[0]
  const parts = core.split('.').map((p) => Number(p))
  if (!parts.length || parts.length > 3 || parts.some((n) => !Number.isInteger(n) || n < 0)) return null
  return [parts[0] || 0, parts[1] || 0, parts[2] || 0]
}

export function compareClientVersions(a: string, b: string): number {
  const av = parseVersion(a)
  const bv = parseVersion(b)
  if (!av || !bv) return a.replace(/^v/i, '').localeCompare(b.replace(/^v/i, ''))
  for (let i = 0; i < 3; i++) {
    if (av[i] !== bv[i]) return av[i] - bv[i]
  }
  return 0
}

export function nextClientVersion(serverVersion: string, latestClientVersion?: string): string {
  const server = (serverVersion || '').trim().replace(/^v/i, '') || '1.0.0'
  const latest = (latestClientVersion || '').trim().replace(/^v/i, '')
  if (!latest) return server
  if (compareClientVersions(latest, server) >= 0) {
    const parsed = parseVersion(latest)
    if (parsed) return `${parsed[0]}.${parsed[1]}.${parsed[2] + 1}`
    const fallback = parseVersion(server)
    return fallback ? `${fallback[0]}.${fallback[1]}.${fallback[2] + 1}` : `${server}.1`
  }
  return server
}
