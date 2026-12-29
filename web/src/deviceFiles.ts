export type SessionTarget = 'device' | 'sandbox'
export type RemoteFileKind = 'device' | 'sandbox'

export interface RemoteFileRef {
  kind: RemoteFileKind
  path: string
  name: string
  ext: string
  isImage: boolean
  isText: boolean
}

export interface RemoteFileOpts {
  sessionTarget?: SessionTarget
}

export const IMAGE_FILE_RE = /\.(png|jpe?g|gif|webp|bmp|avif|ico|svg)$/i
export const TEXT_FILE_RE = /\.(txt|md|markdown|json|ya?ml|toml|xml|csv|tsv|log|ini|conf|cfg|py|js|mjs|cjs|ts|tsx|jsx|go|rs|java|c|h|cpp|cs|sh|bash|zsh|ps1|bat|cmd|sql|html?|css|vue|env\.example)$/i

// Deliverable extensions worth surfacing from bare paths / inline code in prose.
const DELIVERABLE_EXT_RE = /\.(png|jpe?g|gif|webp|bmp|avif|svg|pdf|zip|7z|rar|tar|gz|tgz|bz2|xz|mp4|mov|webm|avi|mp3|wav|flac|m4a|xlsx?|csv|docx?|pptx?|epub|html?|apk|dmg|exe|iso)$/i

const MD_DEST_PATTERN = String.raw`(?:<[^>\n]*>|(?:[^()\n\\]|\\.|\([^()\n]*\))+?)`
export const MD_IMAGE_GLOBAL_RE = new RegExp(String.raw`!\[([^\]]*)\]\((\s*` + MD_DEST_PATTERN + String.raw`(?:\s+"(?:[^"\\]|\\.)*")?\s*)\)`, 'g')
export const MD_LINK_GLOBAL_RE = new RegExp(String.raw`\[([^\]]+)\]\((\s*` + MD_DEST_PATTERN + String.raw`(?:\s+"(?:[^"\\]|\\.)*")?\s*)\)`, 'g')

export function extractLinkDestination(inner: string): string {
  let s = (inner || '').trim()
  if (s.startsWith('<')) {
    const end = s.lastIndexOf('>')
    if (end > 0) return s.slice(1, end).trim()
  }
  s = s.replace(/\s+"(?:[^"\\]|\\.)*"\s*$/, '')
  s = s.replace(/\s+'(?:[^'\\]|\\.)*'\s*$/, '')
  return s.trim()
}

export function matchMarkdownImageAt(text: string): { alt: string; dest: string; length: number } | null {
  const m = text.match(new RegExp('^' + MD_IMAGE_GLOBAL_RE.source))
  if (!m) return null
  return { alt: m[1], dest: extractLinkDestination(m[2]), length: m[0].length }
}

export function matchMarkdownLinkAt(text: string): { label: string; dest: string; length: number } | null {
  const m = text.match(new RegExp('^' + MD_LINK_GLOBAL_RE.source))
  if (!m) return null
  return { label: m[1], dest: extractLinkDestination(m[2]), length: m[0].length }
}

export function cleanRemotePath(raw: string): string {
  let s = (raw || '').trim()
  // Unescape Markdown punctuation (e.g. \_ and \-) without breaking Windows \Users / \root.
  s = s.replace(/\\([\\`*_{}[\]()#+\-.!|>~<])/g, '$1')
  s = s.trim()
  if (s.startsWith('<') && s.endsWith('>')) s = s.slice(1, -1).trim()
  while ((s.startsWith('"') && s.endsWith('"')) || (s.startsWith("'") && s.endsWith("'"))) {
    s = s.slice(1, -1).trim()
  }
  if (/^file:\/\//i.test(s)) {
    try {
      const u = new URL(s)
      let p = decodeURIComponent(u.pathname)
      if (/^\/[A-Za-z]:\//.test(p)) p = p.slice(1)
      if (u.host && u.host.toLowerCase() !== 'localhost') p = '//' + u.host + p
      s = p.replace(/\//g, p.includes('\\') ? '\\' : '/')
    } catch {
      s = s.replace(/^file:\/\//i, '')
    }
  } else if (/%[0-9A-Fa-f]{2}/.test(s)) {
    try {
      s = decodeURIComponent(s)
    } catch {
      // keep raw when percent sequence is not valid UTF-8
    }
  }
  return s.trim()
}

function isRemoteCandidatePath(p: string, sessionTarget: SessionTarget): boolean {
  if (!p || p === '/' || p.includes('\0')) return false
  if (p.startsWith('//')) return false // protocol-relative or URL, not a remote file card path
  if (/^\/(api|assets|_next|static)(\/|$)/i.test(p)) return false
  const winAbs = /^[a-zA-Z]:[\\/]/.test(p) || p.startsWith('\\\\')
  const unixAbs = p.startsWith('/')
  const rel = !winAbs && !unixAbs
  if (winAbs || unixAbs) return true
  // Relative path: allow only when it looks like a filename with an extension.
  return rel && /[^/\\]+\.[A-Za-z0-9]{1,10}$/.test(p) && sessionTarget === 'sandbox'
}

export function classifyRemoteFile(raw: string, opts?: RemoteFileOpts): RemoteFileRef | null {
  const trimmed = (raw || '').trim()
  if (!trimmed) return null
  if (/^(https?|mailto|tel|data|blob|javascript|vbscript|ws|wss):/i.test(trimmed)) return null
  if (trimmed.startsWith('#')) return null
  const p = cleanRemotePath(trimmed)
  const sessionTarget: SessionTarget = opts?.sessionTarget || 'device'

  let kind: RemoteFileKind = 'device'
  if (p.startsWith('/fhdata/workspace/')) {
    kind = 'sandbox'
  } else if (/^[a-zA-Z]:[\\/]/.test(p) || p.startsWith('\\\\')) {
    kind = 'device'
  } else if (sessionTarget === 'sandbox') {
    kind = 'sandbox'
  }

  if (!isRemoteCandidatePath(p, sessionTarget) && kind !== 'sandbox') return null
  if (!p || p === '/') return null

  const parts = p.split(/[\\/]+/).filter(Boolean)
  const name = parts[parts.length - 1] || ''
  if (!name || name === '.' || name === '..' || name.length > 240) return null
  const dot = name.lastIndexOf('.')
  const ext = dot > 0 ? name.slice(dot).toLowerCase() : ''
  const hasExt = ext.length >= 2 && ext.length <= 12

  // For non-absolute unix paths in device mode, require a file extension.
  if (!/^([a-zA-Z]:[\\/]|\\\\|\/)/.test(p) && !hasExt) return null

  return {
    kind,
    path: p,
    name,
    ext,
    isImage: IMAGE_FILE_RE.test(name),
    isText: TEXT_FILE_RE.test(name),
  }
}

function isDeliverableBarePath(ref: RemoteFileRef | null): ref is RemoteFileRef {
  if (!ref) return false
  // Auto-surfaced bare paths must be absolute (or container paths) with a deliverable extension.
  const abs = /^([a-zA-Z]:[\\/]|\\\\|\/)/.test(ref.path)
  return abs && DELIVERABLE_EXT_RE.test(ref.name)
}

export interface ExtractedFileLists {
  linked: RemoteFileRef[] // files referenced via markdown links/images (rendered inline)
  extra: RemoteFileRef[] // additional files mentioned in inline code or bare paths
}

export function extractRemoteFileRefs(markdown: string, opts?: RemoteFileOpts): ExtractedFileLists {
  const text = (markdown || '').replace(/```[\s\S]*?(?:```|$)|~~~[\s\S]*?(?:~~~|$)/g, ' ')
  const linked: RemoteFileRef[] = []
  const extra: RemoteFileRef[] = []
  const linkedKeys = new Set<string>()
  const extraKeys = new Set<string>()

  const keyOf = (r: RemoteFileRef) => `${r.kind}|${r.path}`
  const addLinked = (r: RemoteFileRef | null) => {
    if (!r) return
    const k = keyOf(r)
    if (linkedKeys.has(k)) return
    linkedKeys.add(k)
    extraKeys.delete(k)
    linked.push(r)
    // remove from extra if already collected
    for (let i = extra.length - 1; i >= 0; i--) {
      if (keyOf(extra[i]) === k) extra.splice(i, 1)
    }
  }
  const addExtra = (r: RemoteFileRef | null) => {
    if (!r) return
    const k = keyOf(r)
    if (linkedKeys.has(k) || extraKeys.has(k)) return
    if (linked.length + extra.length >= 8) return
    extraKeys.add(k)
    extra.push(r)
  }

  for (const m of text.matchAll(MD_IMAGE_GLOBAL_RE)) {
    addLinked(classifyRemoteFile(extractLinkDestination(m[2]), opts))
  }
  for (const m of text.matchAll(MD_LINK_GLOBAL_RE)) {
    addLinked(classifyRemoteFile(extractLinkDestination(m[2]), opts))
  }

  // Inline code spans like `...path.png` (strip code spans afterwards so bare scan does not re-add).
  const withoutCode = text.replace(/`([^`\n]+)`/g, (_all, code) => {
    const trimmed = String(code).trim()
    addExtra(classifyRemoteFile(trimmed, opts))
    return ' '
  })

  // Bare paths in prose — only strong deliverable file extensions to avoid noise.
  const bareTokens = withoutCode.split(/[\s"'“”‘’<>（）【】\[\]，。；：、|]+/)
  for (const rawTok of bareTokens) {
    if (extra.length >= 8) break
    const tok = rawTok.replace(/^[*(（【]+|[。，；、,.：:）)】】]+$/g, '')
    if (!tok || !DELIVERABLE_EXT_RE.test(tok)) continue
    if (/^file:\/\//i.test(tok) || tok.startsWith('/') || /^[a-zA-Z]:[\\/]/.test(tok)) {
      const r = classifyRemoteFile(tok, opts)
      if (isDeliverableBarePath(r)) addExtra(r)
    }
  }

  return { linked, extra }
}

export function mimeForFileName(name: string): string {
  const ext = name.slice(name.lastIndexOf('.')).toLowerCase()
  switch (ext) {
    case '.png': return 'image/png'
    case '.jpg':
    case '.jpeg': return 'image/jpeg'
    case '.gif': return 'image/gif'
    case '.webp': return 'image/webp'
    case '.bmp': return 'image/bmp'
    case '.svg': return 'image/svg+xml'
    case '.avif': return 'image/avif'
    case '.ico': return 'image/x-icon'
    case '.pdf': return 'application/pdf'
    case '.zip': return 'application/zip'
    case '.mp4': return 'video/mp4'
    case '.mp3': return 'audio/mpeg'
    case '.json': return 'application/json'
    case '.html':
    case '.htm': return 'text/html'
    case '.csv': return 'text/csv'
    case '.txt':
    case '.md':
    case '.log': return 'text/plain'
    default: return 'application/octet-stream'
  }
}
