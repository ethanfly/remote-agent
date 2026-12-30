// Tool card presentation: turn raw tool names and arguments into compact
// Chinese action labels, an icon hint, a target summary and a small detail.
// Pure TypeScript (no DOM / JSX) so node --test can import it directly.

export type ToolIconName =
  | 'terminal'
  | 'browser'
  | 'mouse'
  | 'key'
  | 'search'
  | 'plug'
  | 'camera'
  | 'file'
  | 'edit'
  | 'folder'
  | 'folder-plus'
  | 'trash'
  | 'grid'

export type ToolKind = 'shell' | 'browser' | 'file' | 'search' | 'mcp' | 'screen' | 'input' | 'other'

export interface ToolDisplay {
  kind: ToolKind
  icon: ToolIconName
  /** Compact Chinese action name, e.g. 读取文件 / 打开网页 / 点击元素. */
  action: string
  /** Sanitized primary object (path, URL, selector, command, …). May be ''. */
  target: string
  /** Optional secondary context (line range, cwd, argument count, …). */
  meta: string
}

type Args = Record<string, unknown>

const str = (value: unknown): string => (typeof value === 'string' ? value : '')
const charLength = (value: string): number => Array.from(value).length

function truncate(value: string, max: number): string {
  if (value.length <= max) return value
  return value.slice(0, Math.max(1, max - 1)).trimEnd() + '…'
}

/* -------------------------------------------------------------------------- */
/* Sanitization — summaries must never echo secrets or huge payloads           */
/* -------------------------------------------------------------------------- */

const LONG_BASE64_RE = /[A-Za-z0-9+/]{400,}={0,2}/g
const JWT_RE = /\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b/g
const PREFIXED_TOKEN_RE = /\b(?:sk|pk|rk|ghp|gho|ghs|ghu|github_pat|xox[abprs]|AKIA)[A-Za-z0-9_-]{12,}\b/g
const SENSITIVE_KEY_SRC = String.raw`\b(?:[a-z0-9]+[_.-])*(?:access[_.-]?token|refresh[_.-]?token|id[_.-]?token|auth[_.-]?token|token|client[_.-]?secret|secret[_.-]?key|secret|password|passwd|pwd|pass|api[_.-]?key|apikey|access[_.-]?key|private[_.-]?key|authorization|auth|cookie|set[_.-]?cookie|session[_.-]?id|sessionid|session|credentials?|signature|sig|jwt|bearer)\b`
const KV_SECRET_RE = new RegExp(`(${SENSITIVE_KEY_SRC})(["']?\\s*[:=]\\s*)(?!(?:bearer|basic)\\b)("[^"]*"|'[^']*'|[^\\s"'&;,|]+)`, 'gi')
const CLI_SECRET_FLAG_RE = /(^|[\s(])(--?(?:[a-z0-9]+[-_])*(?:password|passwd|pwd|token|secret|api-key|apikey|auth|access-key|private-key|cookie|session|bearer))\s+("[^"]*"|'[^']*'|[^\s"';|&]+)/gi
const AUTH_HEADER_RE = /\b(authorization\s*[:=]\s*)(bearer|basic|token)\s+[^\s"';,]+/gi
const BEARER_TOKEN_RE = /\bBearer\s+(?=[A-Za-z0-9._~+/-]*[0-9._~+/-])[A-Za-z0-9._~+/-]{6,}=*/g
const COOKIE_HEADER_RE = /\b((?:set-)?cookie)\s*:\s*[^"'\n]+/gi
const URL_USERINFO_RE = /\b([a-z][a-z0-9+.-]*:\/\/)[^\s/@]+@/gi
const URL_SENSITIVE_PARAM_RE = /(token|secret|pass(?:word|wd)?|pwd|key|auth|sig|session|credential|jwt)|^(?:code|otp|pin)$/i

export function redactLongData(input: string): string {
  return input.replace(LONG_BASE64_RE, (match) => `<base64 数据已折叠，共 ${match.length} 字符>`)
}

export function redactSecrets(input: string): string {
  let out = input
  out = out.replace(JWT_RE, '<令牌已隐藏>')
  out = out.replace(PREFIXED_TOKEN_RE, '<令牌已隐藏>')
  out = out.replace(AUTH_HEADER_RE, '$1$2 <已隐藏>')
  out = out.replace(BEARER_TOKEN_RE, 'Bearer <已隐藏>')
  out = out.replace(COOKIE_HEADER_RE, '$1: <已隐藏>')
  out = out.replace(KV_SECRET_RE, '$1$2<已隐藏>')
  out = out.replace(CLI_SECRET_FLAG_RE, '$1$2 <已隐藏>')
  out = out.replace(URL_USERINFO_RE, '$1')
  return out
}

/** Single-line, secret-free, length-bounded text safe to show in a collapsed card. */
export function safeText(value: unknown, max = 160): string {
  if (value === null || value === undefined) return ''
  const oneLine = String(value).replace(/\s+/g, ' ').trim()
  if (!oneLine) return ''
  return truncate(redactSecrets(redactLongData(oneLine)), max)
}

/** Browser URL with credentials and sensitive query values masked. */
export function sanitizeUrl(raw: string): string {
  let text = raw.trim().replace(/^["']+|["']+$/g, '')
  if (!text) return ''
  text = text.replace(/^([a-z][a-z0-9+.-]*:\/\/)[^/@\s]*@/i, '$1')
  const hashAt = text.indexOf('#')
  const hash = hashAt >= 0 ? text.slice(hashAt) : ''
  const beforeHash = hashAt >= 0 ? text.slice(0, hashAt) : text
  const queryAt = beforeHash.indexOf('?')
  let result = beforeHash
  if (queryAt >= 0) {
    const base = beforeHash.slice(0, queryAt)
    const query = beforeHash
      .slice(queryAt + 1)
      .split('&')
      .map((part) => {
        const eq = part.indexOf('=')
        if (eq < 0) return part
        const rawKey = part.slice(0, eq)
        let key = rawKey
        try {
          key = decodeURIComponent(rawKey)
        } catch {
          // keep the raw key for inspection
        }
        return URL_SENSITIVE_PARAM_RE.test(key) ? `${rawKey}=<已隐藏>` : part
      })
      .join('&')
    result = `${base}?${query}`
  }
  result = redactSecrets(result + hash)
  result = result.replace(/^([a-z][a-z0-9+.-]*:\/\/[^/?#]+)\/$/i, '$1')
  return truncate(result, 160)
}

/* -------------------------------------------------------------------------- */
/* Conservative shell command recognition                                     */
/* -------------------------------------------------------------------------- */

const SHELL_META = /[|&;<>()`\n\r]/

/**
 * Minimal POSIX-like word splitter. Returns null (=> "complex command" fallback)
 * for pipes, redirects, chains, substitutions, variables, unquoted backslashes,
 * unterminated quotes or comments — so we never mislabel a pipeline.
 */
function tokenizeShell(command: string): string[] | null {
  const tokens: string[] = []
  let current = ''
  let started = false
  let quote: '' | "'" | '"' = ''
  for (let i = 0; i < command.length; i++) {
    const ch = command[i]
    if (quote === "'") {
      if (ch === "'") quote = ''
      else current += ch
      continue
    }
    if (quote === '"') {
      if (ch === '"') {
        quote = ''
        continue
      }
      if (ch === '\\') {
        const next = command[i + 1]
        if (next === undefined) return null
        if (next === '"' || next === '\\' || next === '$' || next === '`') {
          current += next
          i++
        } else {
          current += ch
        }
        continue
      }
      if (ch === '`' || (ch === '$' && command[i + 1] === '(')) return null
      current += ch
      continue
    }
    if (ch === "'" || ch === '"') {
      quote = ch
      started = true
      continue
    }
    if (ch === '\\') return null
    if (ch === '$' || ch === '`') return null
    if (ch === '#' && !started) break
    if (SHELL_META.test(ch)) return null
    if (ch === ' ' || ch === '\t') {
      if (started) {
        tokens.push(current)
        current = ''
        started = false
      }
      continue
    }
    current += ch
    started = true
  }
  if (quote) return null
  if (started) tokens.push(current)
  return tokens.length ? tokens : null
}

function baseName(token: string): string {
  const parts = token.split(/[\\/]/)
  return parts[parts.length - 1] || token
}

interface FlagParse {
  positional: string[]
  values: Record<string, string>
  flags: string[]
}

/** Small GNU-style flag parser. Cluster flags like -rn expand to -r and -n. */
function splitFlags(args: string[], valueFlags: string[] = []): FlagParse {
  const valueSet = new Set(valueFlags)
  const positional: string[] = []
  const values: Record<string, string> = {}
  const flags: string[] = []
  for (let i = 0; i < args.length; i++) {
    const token = args[i]
    if (token === '--') {
      positional.push(...args.slice(i + 1))
      break
    }
    if (token.startsWith('-') && token !== '-') {
      const eq = token.indexOf('=')
      const name = eq > 0 ? token.slice(0, eq) : token
      if (eq > 0) {
        flags.push(name)
        if (valueSet.has(name)) values[name] = token.slice(eq + 1)
      } else if (valueSet.has(name)) {
        flags.push(name)
        values[name] = args[i + 1] ?? ''
        i++
      } else if (/^-[A-Za-z]{2,}$/.test(token)) {
        for (const ch of token.slice(1)) flags.push('-' + ch)
      } else {
        flags.push(token)
      }
      continue
    }
    positional.push(token)
  }
  return { positional, values, flags }
}

const hasAny = (flags: string[], names: string[]): boolean => names.some((name) => flags.includes(name))

interface ShellLabel {
  icon: ToolIconName
  action: string
  target: string
  meta: string
}

const S = (icon: ToolIconName, action: string, target = '', meta = ''): ShellLabel => ({ icon, action, target: safeText(target, 120), meta: safeText(meta, 80) })

/* ---- agent-browser (FreeHand's preferred browser CLI) ---- */

const AGENT_BROWSER_VALUE_FLAGS = new Set([
  '--session', '--cdp', '--profile', '--state', '--args', '--user-agent', '--proxy', '--proxy-bypass',
  '--headers', '--executable-path', '--base-url', '--timeout', '--max-output', '--config', '--device',
  '--color-scheme', '--download-path', '--extension', '--init-script', '--provider', '--width', '--height',
])

function isAgentBrowserToken(token: string): boolean {
  const name = baseName(token).toLowerCase()
  return name === 'agent-browser' || name === 'agent-browser.exe' || name === 'agent-browser.cmd'
}

function browserPositionals(tokens: string[], start: number): string[] {
  const out: string[] = []
  for (let i = start; i < tokens.length; i++) {
    const token = tokens[i]
    if (token === '--') {
      out.push(...tokens.slice(i + 1))
      break
    }
    if (token.startsWith('-') && token !== '-') {
      if (!token.includes('=') && AGENT_BROWSER_VALUE_FLAGS.has(token)) i++
      continue
    }
    out.push(token)
  }
  return out
}

const B = (icon: ToolIconName, action: string, target = '', meta = ''): ToolDisplay => ({
  kind: 'browser',
  icon,
  action,
  target,
  meta,
})

const selectorText = (value: string): string => safeText(value, 64)
const shortText = (value: string, max = 24): string => safeText(value, max)

function describeBrowserTokens(tokens: string[]): ToolDisplay | null {
  let start = -1
  if (isAgentBrowserToken(tokens[0])) {
    start = 1
  } else if (['npx', 'bunx', 'pnpx'].includes(baseName(tokens[0]).toLowerCase())) {
    let i = 1
    while (i < tokens.length && ['-y', '--yes', '-q', '--quiet'].includes(tokens[i])) i++
    if (i < tokens.length && isAgentBrowserToken(tokens[i])) start = i + 1
  }
  if (start < 0) return null

  const positionals = browserPositionals(tokens, start)
  if (!positionals.length) return null
  const sub = positionals[0].toLowerCase()
  const a1 = positionals[1] || ''
  const a2 = positionals[2] || ''
  const hasFlag = (names: string[]) => tokens.some((token) => names.includes(token))

  switch (sub) {
    case 'open':
      return B('browser', '打开网页', a1 ? sanitizeUrl(a1) : '')
    case 'close':
      return B('browser', '关闭浏览器')
    case 'back':
      return B('browser', '后退')
    case 'forward':
      return B('browser', '前进')
    case 'reload':
      return B('browser', '刷新页面')
    case 'eval': {
      // Page scripts may embed tokens or session cookies: never echo the code.
      const meta = !a1 ? '' : a1 === '-' || a1 === '--stdin' ? '读取标准输入' : `脚本 ${charLength(a1)} 字符`
      return B('terminal', '执行页面脚本', '', meta)
    }
    case 'click':
      return B('mouse', '点击元素', selectorText(a1))
    case 'dblclick':
      return B('mouse', '双击元素', selectorText(a1))
    case 'fill':
      return B('edit', '填写输入框', selectorText(a1), a2 ? `输入 ${charLength(a2)} 字符` : '')
    case 'type':
      return B('edit', '输入文本', selectorText(a1), a2 ? `输入 ${charLength(a2)} 字符` : '')
    case 'press':
      return B('key', '按下按键', shortText(a1))
    case 'hover':
      return B('mouse', '悬停元素', selectorText(a1))
    case 'focus':
      return B('mouse', '聚焦元素', selectorText(a1))
    case 'select':
      return B('mouse', '选择选项', selectorText(a1))
    case 'check':
      return B('mouse', '勾选选项', selectorText(a1))
    case 'uncheck':
      return B('mouse', '取消勾选', selectorText(a1))
    case 'scroll': {
      const dir = a1.toLowerCase()
      let target = ''
      if (['up', 'down', 'left', 'right'].includes(dir)) {
        target = /^\d+$/.test(a2) ? `${dir} ${a2}px` : dir
      } else {
        target = selectorText(a1)
      }
      return B('mouse', '滚动页面', target)
    }
    case 'screenshot':
      return B('camera', '截取页面截图', a1 ? safeText(a1, 80) : '当前页面')
    case 'snapshot': {
      const interactive = hasFlag(['-i', '--interactive'])
      return B('browser', '获取页面快照', interactive ? '交互元素' : '')
    }
    case 'get': {
      const what = a1.toLowerCase()
      const sel = selectorText(a2)
      switch (what) {
        case 'title':
          return B('browser', '读取页面标题')
        case 'url':
          return B('browser', '读取页面地址')
        case 'text':
          return B('browser', '读取页面文本', sel)
        case 'html':
          return B('browser', '读取页面源码', sel)
        case 'value':
          return B('browser', '读取字段值', sel)
        case 'count':
          return B('browser', '统计元素数量', sel)
        case 'attr':
        case 'attribute':
          return B('browser', '读取元素属性', sel)
        case 'box':
          return B('browser', '读取元素位置', sel)
        case 'styles':
          return B('browser', '读取元素样式', sel)
        case '':
          return B('browser', '读取页面信息')
        default:
          return B('browser', '读取页面信息', sel || shortText(a1, 20))
      }
    }
    case 'wait': {
      const target = !a1 ? '' : /^\d+$/.test(a1) ? `${a1} ms` : selectorText(a1)
      return B('browser', '等待页面', target)
    }
    case 'tabs':
      return B('browser', '查看标签页')
    case 'tab': {
      const op = a1.toLowerCase()
      if (op === 'new') return B('browser', '新建标签页')
      if (op === 'close') return B('browser', '关闭标签页')
      return B('browser', '切换标签页', op ? shortText(a1, 16) : '')
    }
    case 'upload':
      return B('file', '上传文件', selectorText(a1), positionals.length > 2 ? `${positionals.length - 2} 个文件` : '')
    case 'download':
      return B('file', '下载文件', selectorText(a1))
    case 'drag': {
      const target = [selectorText(a1), selectorText(a2)].filter(Boolean).join(' → ')
      return B('mouse', '拖拽元素', target)
    }
    case 'highlight':
      return B('mouse', '高亮元素', selectorText(a1))
    case 'clear':
      return B('edit', '清空输入框', selectorText(a1))
    case 'pdf':
      return B('file', '导出页面 PDF', a1 ? safeText(a1, 80) : '')
    case 'cookies': {
      const op = a1.toLowerCase()
      return B('browser', op === 'set' ? '设置 Cookie' : op === 'clear' ? '清除 Cookie' : '读取 Cookie')
    }
    case 'storage':
      return B('browser', '管理站点存储', shortText(a1, 16))
    case 'state':
      return B('browser', '管理浏览器状态', shortText(a1, 16))
    case 'network':
      return B('browser', '查看网络请求', shortText(a1, 16))
    case 'console':
      return B('browser', '查看控制台日志')
    case 'errors':
      return B('browser', '查看页面错误')
    case 'auth':
      // Credentials are passed as arguments: only name the provider.
      return B('browser', '保存登录凭据', shortText(a1, 24))
    case 'set':
      return B('browser', '设置浏览器参数', shortText(a1, 24))
    case 'mouse':
      return B('mouse', '鼠标操作', shortText(a1, 20))
    case 'keyboard':
      return B('key', '键盘操作', shortText(a1, 20))
    case 'install':
      return B('browser', '安装浏览器组件')
    case 'dialog':
      return B('browser', '处理页面弹窗', shortText(a1, 16))
    case 'frame':
      return B('browser', '切换页面框架', shortText(a1, 24))
    case 'diff':
      return B('browser', '对比页面状态')
    default:
      if (/^[a-z][a-z0-9_-]{0,23}$/.test(sub)) return B('browser', '浏览器操作', sub)
      return null
  }
}

/* ---- Common read / search / build / git commands (conservative) ---- */

function describeLs(args: string[]): ShellLabel | null {
  const { positional } = splitFlags(args, ['-w', '--width', '-I', '--ignore', '-T', '--tabsize', '--format', '--sort', '--time', '--block-size'])
  const target = positionalsFirst(positional, '当前目录')
  return S('folder', '查看目录', target)
}

function positionalsFirst(positional: string[], fallback: string): string {
  if (!positional.length) return fallback
  if (positional.length === 1) return positional[0]
  return `${positional[0]} 等 ${positional.length} 项`
}

function describeReadFiles(args: string[]): ShellLabel | null {
  const { positional } = splitFlags(args)
  if (!positional.length) return null
  const first = positional[0]
  return S('file', '读取文件', positional.length > 1 ? `${first} 等 ${positional.length} 个文件` : first)
}

function describeHeadTail(args: string[], tail: boolean): ShellLabel | null {
  let count = ''
  const files: string[] = []
  for (let i = 0; i < args.length; i++) {
    const token = args[i]
    if (token === '-n' || token === '--lines') {
      count = args[++i] ?? ''
      continue
    }
    if (token.startsWith('--lines=')) {
      count = token.slice(8)
      continue
    }
    if (token.startsWith('-n') && token.length > 2) {
      count = token.slice(2)
      continue
    }
    if (/^-\d+$/.test(token)) {
      count = token.slice(1)
      continue
    }
    if (token === '-q' || token === '-v') continue
    if (token.startsWith('-')) return null
    files.push(token)
  }
  if (!files.length) return null
  const target = files.length === 1 ? files[0] : `${files[0]} 等 ${files.length} 个文件`
  const lines = /^\d+$/.test(count) ? count : ''
  const meta = lines ? (tail ? `末尾 ${lines} 行` : `前 ${lines} 行`) : ''
  return S('file', '读取文件', target, meta)
}

function describeSed(args: string[]): ShellLabel | null {
  const { positional, flags } = splitFlags(args, ['-e', '-f', '--expression', '--file'])
  if (!flags.includes('-n') || hasAny(flags, ['-i', '--in-place', '-e', '-f', '--expression', '--file'])) return null
  const script = positional[0] || ''
  const file = positional[1] || ''
  if (!file || positional.length !== 2) return null
  const match = /^(\d+)(?:,(\d+))?p$/.exec(script)
  if (!match) return null
  const start = match[1]
  const end = match[2]
  const meta = end ? `第 ${start}–${end} 行` : `第 ${start} 行`
  return S('file', '读取文件', file, meta)
}

function describeRg(args: string[]): ShellLabel | null {
  const { positional, values, flags } = splitFlags(args, ['-e', '--regexp', '-g', '--glob', '-t', '--type', '-T', '--type-not', '-A', '--after-context', '-B', '--before-context', '-C', '--context', '-m', '--max-count', '-f', '--file', '--max-depth', '-j', '--threads', '--color', '-E', '--encoding', '--iglob', '--type-add'])
  if (flags.includes('--files')) {
    const scope = positional[0] || ''
    return S('search', '查找文件', '全部文件', scope ? `在 ${scope}` : '')
  }
  let pattern = values['-e'] || values['--regexp'] || ''
  let rest = positional
  if (!pattern) {
    pattern = rest[0] || ''
    rest = rest.slice(1)
  }
  if (!pattern) return null
  const metaParts: string[] = []
  if (rest[0]) metaParts.push(`在 ${rest[0]}`)
  const glob = values['-g'] || values['--glob'] || ''
  if (glob) metaParts.push(glob)
  return S('search', '搜索内容', pattern, metaParts.join(' · '))
}

function describeGrep(args: string[]): ShellLabel | null {
  const { positional, values } = splitFlags(args, ['-e', '--regexp', '-f', '--file', '-m', '--max-count', '-A', '--after-context', '-B', '--before-context', '-C', '--context', '--include', '--exclude', '--exclude-dir', '--color', '--binary-files', '-d', '--directories'])
  let pattern = values['-e'] || values['--regexp'] || ''
  let rest = positional
  if (!pattern) {
    pattern = rest[0] || ''
    rest = rest.slice(1)
  }
  if (!pattern) return null
  return S('search', '搜索内容', pattern, rest[0] ? `在 ${rest[0]}` : '')
}

function describeFind(args: string[]): ShellLabel | null {
  const destructive = ['-exec', '-execdir', '-ok', '-okdir', '-delete', '-fprint', '-fprintf', '-fls', '-fprint0']
  if (args.some((arg) => destructive.includes(arg))) return null
  const stop = args.findIndex((arg) => arg.startsWith('-') || arg === '!' || arg === '(')
  const roots = stop < 0 ? args : args.slice(0, stop)
  if (!roots.length) return null
  let pattern = ''
  let type = ''
  for (let i = roots.length; i < args.length; i++) {
    const token = args[i]
    if (['-name', '-iname', '-path', '-ipath'].includes(token)) {
      pattern = args[i + 1] ?? ''
      i++
      continue
    }
    if (token === '-type') {
      type = args[i + 1] ?? ''
      i++
      continue
    }
    if (token === '-maxdepth' || token === '-mindepth') {
      i++
      continue
    }
    if (['!', '-not', '-a', '-and', '-o', '-or', '-print'].includes(token)) continue
    return null
  }
  const target = pattern || '所有文件'
  const metaParts = [`在 ${roots.join(' ')}`]
  if (pattern && type === 'f') metaParts.push('仅文件')
  if (pattern && type === 'd') metaParts.push('仅目录')
  return S('search', '查找文件', target, metaParts.join(' · '))
}

function describeFd(args: string[]): ShellLabel | null {
  if (args.some((arg) => ['-x', '-X', '--exec', '--exec-batch'].includes(arg))) return null
  const { positional } = splitFlags(args, ['-e', '--extension', '-t', '--type', '-d', '--max-depth', '--min-depth', '-E', '--exclude', '--color', '-c', '--color', '-j', '--threads', '--size', '-S', '--size', '--changed-within', '--changed-before', '--owner'])
  const pattern = positional[0] || ''
  const scope = positional[1] || ''
  return S('search', '查找文件', pattern || '全部文件', scope ? `在 ${scope}` : '')
}

function describeGo(args: string[]): ShellLabel | null {
  const sub = args[0] || ''
  const rest = args.slice(1)
  if (sub === 'build') {
    const { positional, values } = splitFlags(rest, ['-o', '-p', '-tags', '-ldflags', '-gcflags', '-asmflags', '-mod', '-modfile', '-overlay', '-pkgdir', '-toolexec', '-compiler', '-covermode', '-coverpkg'])
    const metaParts: string[] = []
    if (values['-o']) metaParts.push(`输出 ${values['-o']}`)
    if (values['-tags']) metaParts.push(`标签 ${values['-tags']}`)
    return S('terminal', '构建项目', positional.length ? positional.join(' ') : '当前模块', metaParts.join(' · '))
  }
  if (sub === 'test') {
    const { positional, values } = splitFlags(rest, ['-run', '-bench', '-timeout', '-tags', '-count', '-coverprofile', '-covermode', '-p', '-parallel', '-cpu', '-o', '-ldflags', '-gcflags', '-skip', '-benchtime', '-fuzz'])
    const metaParts: string[] = []
    if (values['-run']) metaParts.push(`匹配 ${values['-run']}`)
    if (values['-bench']) metaParts.push(`基准 ${values['-bench']}`)
    return S('terminal', '运行测试', positional.length ? positional.join(' ') : '全部测试', metaParts.join(' · '))
  }
  if (sub === 'vet') {
    const { positional } = splitFlags(rest)
    return S('terminal', '静态检查', positional.length ? positional.join(' ') : '全部包')
  }
  if (sub === 'run') {
    const { positional } = splitFlags(rest, ['-exec', '-tags', '-ldflags', '-gcflags', '-mod', '-overlay', '-p'])
    if (!positional.length) return null
    return S('terminal', '运行程序', positional.join(' '))
  }
  if (sub === 'mod' && (rest[0] === 'tidy' || rest[0] === 'download')) {
    return S('terminal', rest[0] === 'tidy' ? '整理依赖' : '下载依赖', 'go.mod')
  }
  return null
}

function describeNodeScript(script: string, pm: string): ShellLabel {
  switch (script.toLowerCase()) {
    case 'build':
      return S('terminal', '构建前端', '当前项目')
    case 'test':
      return S('terminal', '运行测试', '当前项目')
    case 'lint':
      return S('terminal', '代码检查', '当前项目')
    case 'dev':
      return S('terminal', '启动开发服务', '当前项目')
    case 'start':
      return S('terminal', '启动服务', '当前项目')
    case 'preview':
      return S('terminal', '预览构建产物', '当前项目')
    case 'typecheck':
      return S('terminal', '类型检查', '当前项目')
    default:
      return S('terminal', '运行脚本', script || pm, '')
  }
}

function describeNodePm(pm: string, args: string[]): ShellLabel | null {
  const sub = (args[0] || '').toLowerCase()
  const rest = args.slice(1)
  if (!sub) return null
  if (sub === 'run' || sub === 'run-script') {
    const script = rest.find((arg) => !arg.startsWith('-')) || ''
    if (!script) return null
    return describeNodeScript(script, pm)
  }
  if (['build', 'test', 'lint', 'dev', 'start', 'preview', 'typecheck'].includes(sub)) return describeNodeScript(sub, pm)
  if (sub === 'install' || sub === 'i' || sub === 'ci' || sub === 'add') {
    const pkg = rest.find((arg) => !arg.startsWith('-')) || ''
    return S('terminal', sub === 'ci' ? '安装锁定依赖' : '安装依赖', pkg || '当前项目')
  }
  return null
}

function describeNpx(args: string[]): ShellLabel | null {
  let i = 0
  while (i < args.length && ['-y', '--yes', '-q', '--quiet'].includes(args[i])) i++
  const bin = (args[i] || '').toLowerCase()
  const rest = args.slice(i + 1)
  if (bin === 'tsc' || bin === 'typescript') return S('terminal', '类型检查', '当前项目')
  if (bin === 'vite') {
    const sub = (rest[0] || '').toLowerCase()
    if (sub === 'build') return S('terminal', '构建前端', '当前项目')
    if (sub === 'preview') return S('terminal', '预览构建产物', '当前项目')
    if (!sub || sub === 'dev' || sub === 'serve') return S('terminal', '启动开发服务', '当前项目')
    return null
  }
  if (bin === 'vitest' || bin === 'jest') return describeTestRunner(rest)
  return null
}

function describeTestRunner(args: string[]): ShellLabel {
  const { positional } = splitFlags(args, ['-t', '--testNamePattern', '--test-name-pattern', '-c', '--config', '--maxWorkers', '--max-workers', '--reporter', '--env', '--testPathPattern', '--test-path-pattern'])
  const files = positional.filter((arg) => arg !== 'run' && arg !== 'watch')
  return S('terminal', '运行测试', files.join(' ') || '全部测试')
}

function describePytest(args: string[]): ShellLabel {
  const { positional, values } = splitFlags(args, ['-k', '-m', '-c', '-o', '--rootdir', '-n', '--maxfail', '--tb', '-p', '--ignore', '--deselect'])
  const metaParts: string[] = []
  if (values['-k']) metaParts.push(`匹配 ${values['-k']}`)
  if (values['-m']) metaParts.push(`标记 ${values['-m']}`)
  return S('terminal', '运行测试', positional.join(' ') || '全部测试', metaParts.join(' · '))
}

function describePython(args: string[]): ShellLabel | null {
  if (args[0] === '-m') {
    const module = (args[1] || '').toLowerCase()
    const rest = args.slice(2)
    if (module === 'pytest') return describePytest(rest)
    if (module === 'unittest') return S('terminal', '运行测试', '全部测试')
    return null
  }
  const script = args[0] || ''
  if (!script || script.startsWith('-')) return null
  if (!/\.py$/i.test(script) && !script.includes('/') && !script.includes('\\')) return null
  return S('terminal', '运行脚本', script)
}

function describeMake(args: string[]): ShellLabel | null {
  const { positional, values } = splitFlags(args, ['-f', '--file', '--makefile', '-C', '--directory', '-j', '--jobs', '-l', '--load-average', '-o', '--old-file', '-W', '--what-if', '-I', '--include-dir'])
  const target = positional.length ? positional.join(' ') : '默认目标'
  return S('terminal', '构建项目', target, values['-C'] ? `在 ${values['-C']}` : '')
}

function describeCargo(args: string[]): ShellLabel | null {
  const sub = args[0] || ''
  const rest = args.slice(1)
  const { positional } = splitFlags(rest, ['-p', '--package', '--features', '-F', '--target', '--profile', '--manifest-path', '-j', '--jobs', '--release'])
  if (sub === 'build') return S('terminal', '构建项目', positional.join(' ') || '当前项目')
  if (sub === 'test') return S('terminal', '运行测试', positional.join(' ') || '全部测试')
  if (sub === 'check') return S('terminal', '检查代码', '当前项目')
  if (sub === 'clippy') return S('terminal', '静态检查', '当前项目')
  if (sub === 'run') return S('terminal', '运行程序', '当前项目')
  if (sub === 'fmt') return S('terminal', '格式化代码', '当前项目')
  return null
}

function describeDocker(args: string[]): ShellLabel | null {
  const sub = args[0] || ''
  if (sub !== 'build' && sub !== 'buildx') return null
  const rest = args.slice(1)
  const { positional, values } = splitFlags(rest, ['-t', '--tag', '-f', '--file', '--build-arg', '--target', '--platform', '--secret', '--ssh', '--cache-from', '--cache-to', '--label', '--network', '--progress', '-o', '--output'])
  const tag = values['-t'] || values['--tag'] || ''
  const context = positional[positional.length - 1] || ''
  return S('terminal', '构建镜像', tag || context || '当前目录', context && context !== '.' ? `上下文 ${context}` : '')
}

function describeGit(args: string[]): ShellLabel | null {
  const sub = (args[0] || '').toLowerCase()
  const rest = args.slice(1)
  if (sub === 'status') return S('terminal', '查看变更')
  if (sub === 'diff') {
    const { positional } = splitFlags(rest, ['-U', '--unified', '--diff-filter', '--word-diff-regex', '-l', '--inter-hunk-context'])
    return S('terminal', '查看差异', positional.join(' '))
  }
  if (sub === 'log') return S('terminal', '查看提交历史')
  if (sub === 'show') return S('terminal', '查看提交详情', rest.find((arg) => !arg.startsWith('-')) || '')
  if (sub === 'add') {
    const { positional, flags } = splitFlags(rest)
    return S('terminal', '暂存变更', positional.length ? positional.join(' ') : hasAny(flags, ['-A', '--all', '-u', '--update']) ? '全部变更' : '')
  }
  if (sub === 'commit') return S('terminal', '提交变更')
  if (sub === 'push') {
    const { positional } = splitFlags(rest, ['-o', '--push-option', '--repo', '--receive-pack', '--exec'])
    return S('terminal', '推送代码', positional.join(' '))
  }
  if (sub === 'pull' || sub === 'fetch') {
    const { positional } = splitFlags(rest, ['-o', '--server-option', '--depth', '--deepen', '--shallow-since', '--shallow-exclude', '-j', '--jobs', '--refmap'])
    return S('terminal', sub === 'pull' ? '拉取代码' : '获取远程更新', positional.join(' '))
  }
  if (sub === 'checkout' || sub === 'switch') {
    const { positional, values } = splitFlags(rest, ['-b', '-B', '-c', '-C', '--orphan', '--conflict', '--pathspec-from-file'])
    const branch = positional[0] || values['-b'] || values['-B'] || values['-c'] || values['-C'] || values['--orphan'] || ''
    return S('terminal', '切换分支', branch)
  }
  if (sub === 'branch') {
    const { positional, flags } = splitFlags(rest, ['-u', '--set-upstream-to', '--contains', '--merged', '--no-merged', '--points-at', '--sort', '--format'])
    const mutating = hasAny(flags, ['-d', '-D', '--delete', '-m', '-M', '--move', '-c', '-C', '--copy', '-f', '--force'])
    return S('terminal', mutating || positional.length ? '管理分支' : '查看分支', positional[0] || '')
  }
  return null
}

function describePowerShell(cmd: string, args: string[]): ShellLabel | null {
  const valueParams = new Set(['-path', '-literalpath', '-totalcount', '-head', '-first', '-tail', '-last', '-encoding', '-pattern', '-raw', '-readcount', '-filter', '-include', '-exclude', '-depth'])
  const positional: string[] = []
  const values: Record<string, string> = {}
  for (let i = 0; i < args.length; i++) {
    const token = args[i]
    if (token.startsWith('-')) {
      const name = token.toLowerCase()
      if (valueParams.has(name)) {
        const next = args[i + 1]
        if (next !== undefined && !next.startsWith('-')) {
          values[name] = next
          i++
        }
      }
      continue
    }
    positional.push(token)
  }
  if (cmd === 'get-content' || cmd === 'gc') {
    const file = values['-path'] || values['-literalpath'] || positional[0] || ''
    if (!file) return null
    const count = values['-totalcount'] || values['-head'] || values['-first'] || ''
    const tail = values['-tail'] || values['-last'] || ''
    const meta = /^\d+$/.test(count) ? `前 ${count} 行` : /^\d+$/.test(tail) ? `末尾 ${tail} 行` : ''
    return S('file', '读取文件', file, meta)
  }
  if (cmd === 'get-childitem' || cmd === 'gci') {
    const dir = values['-path'] || values['-literalpath'] || positional[0] || '当前目录'
    return S('folder', '查看目录', dir)
  }
  if (cmd === 'select-string' || cmd === 'sls') {
    const pattern = values['-pattern'] || positional[0] || ''
    if (!pattern) return null
    const scope = values['-path'] || values['-literalpath'] || positional[1] || ''
    return S('search', '搜索内容', pattern, scope ? `在 ${scope}` : '')
  }
  return null
}

function describeShellTokens(tokens: string[]): ShellLabel | null {
  const cmd = baseName(tokens[0]).toLowerCase()
  const args = tokens.slice(1)
  switch (cmd) {
    case 'ls':
      return describeLs(args)
    case 'pwd':
      return S('folder', '查看当前目录')
    case 'cat':
    case 'less':
    case 'more':
      return describeReadFiles(args)
    case 'head':
      return describeHeadTail(args, false)
    case 'tail':
      return describeHeadTail(args, true)
    case 'sed':
      return describeSed(args)
    case 'rg':
    case 'ripgrep':
      return describeRg(args)
    case 'grep':
    case 'egrep':
    case 'fgrep':
      return describeGrep(args)
    case 'find':
      return describeFind(args)
    case 'fd':
      return describeFd(args)
    case 'go':
      return describeGo(args)
    case 'npm':
    case 'pnpm':
    case 'yarn':
    case 'bun':
      return describeNodePm(cmd, args)
    case 'npx':
      return describeNpx(args)
    case 'tsc':
      return S('terminal', '类型检查', '当前项目')
    case 'vite': {
      const sub = (args[0] || '').toLowerCase()
      if (sub === 'build') return S('terminal', '构建前端', '当前项目')
      if (sub === 'preview') return S('terminal', '预览构建产物', '当前项目')
      if (!sub || sub === 'dev' || sub === 'serve') return S('terminal', '启动开发服务', '当前项目')
      return null
    }
    case 'vitest':
    case 'jest':
      return describeTestRunner(args)
    case 'pytest':
      return describePytest(args)
    case 'python':
    case 'python3':
      return describePython(args)
    case 'make':
      return describeMake(args)
    case 'cargo':
      return describeCargo(args)
    case 'docker':
      return describeDocker(args)
    case 'git':
      return describeGit(args)
    case 'get-content':
    case 'gc':
    case 'get-childitem':
    case 'gci':
    case 'select-string':
    case 'sls':
      return describePowerShell(cmd, args)
    default:
      return null
  }
}

function appendCwd(meta: string, cwd: string): string {
  return [meta, cwd ? `@ ${cwd}` : ''].filter(Boolean).join(' · ')
}

function describeShell(args: Args): ToolDisplay {
  const raw = str(args.command)
  const cwd = safeText(str(args.cwd), 60)
  const trimmed = raw.trim()
  if (!trimmed) return { kind: 'shell', icon: 'terminal', action: '执行命令', target: '', meta: cwd ? `@ ${cwd}` : '' }
  // Tolerate a trailing "2>&1", "2>/dev/null" or ";" on an otherwise simple command.
  const cleaned = trimmed
    .replace(/(?:\s+2>&1|\s+2>\s*\/dev\/null)+\s*$/, '')
    .replace(/\s*;\s*$/, '')
    .trim()
  const tokens = cleaned.length <= 8000 ? tokenizeShell(cleaned) : null
  if (tokens && tokens.length <= 80) {
    const browser = describeBrowserTokens(tokens)
    if (browser) return browser
    const known = describeShellTokens(tokens)
    if (known) {
      return { kind: 'shell', icon: known.icon, action: known.action, target: known.target, meta: appendCwd(known.meta, cwd) }
    }
  }
  // Unknown or complex command: keep it honest and hide secrets.
  const target = /\bagent-browser\b/i.test(trimmed) && /\b(?:eval|fill|type|inserttext|auth|select)\b/i.test(trimmed)
    ? 'agent-browser · 参数已隐藏'
    : safeText(trimmed, 180)
  return { kind: 'shell', icon: 'terminal', action: '执行命令', target, meta: cwd ? `@ ${cwd}` : '' }
}

/* -------------------------------------------------------------------------- */
/* Built-in fs.* / search.* / screen.capture / input.control / MCP            */
/* -------------------------------------------------------------------------- */

function positiveInt(value: unknown): number | undefined {
  const num = typeof value === 'number' ? value : typeof value === 'string' && value.trim() ? Number(value) : NaN
  return Number.isFinite(num) && num > 0 ? Math.floor(num) : undefined
}

function pathOf(args: Args): string {
  return safeText(str(args.path), 160)
}

function describeProjectTool(args: Args, path: string, change: boolean): ToolDisplay {
  const action = str(args.action).toLowerCase()
  const pattern = safeText(str(args.pattern), 100)
  if (action.startsWith('git.')) {
    return { kind: 'file', icon: 'terminal', action: change ? '操作项目仓库' : '查看项目仓库', target: path || '项目', meta: '' }
  }
  if (!change) {
    if (action === 'tree') return { kind: 'file', icon: 'folder', action: '查看目录', target: path || '项目根目录', meta: '' }
    if (action === 'search') return { kind: 'search', icon: 'search', action: '搜索内容', target: pattern, meta: path ? `在 ${path}` : '' }
    if (action === 'history') return { kind: 'file', icon: 'file', action: '查看修改历史', target: path, meta: '' }
    if (action === 'diff') return { kind: 'file', icon: 'file', action: '查看文件差异', target: path, meta: '' }
    return { kind: 'file', icon: 'file', action: '读取文件', target: path, meta: '' }
  }
  if (action === 'save') return { kind: 'file', icon: 'edit', action: '保存文件', target: path, meta: '' }
  if (action === 'keep') return { kind: 'file', icon: 'edit', action: '确认修改', target: path, meta: '' }
  if (action === 'undo') return { kind: 'file', icon: 'edit', action: '撤销修改', target: path, meta: '' }
  return { kind: 'file', icon: 'edit', action: '修改项目文件', target: path, meta: '' }
}

function describeFs(tool: string, args: Args): ToolDisplay | null {
  const path = pathOf(args)
  switch (tool) {
    case 'fs.read': {
      const offset = positiveInt(args.offset)
      const limit = positiveInt(args.limit)
      const meta = offset && limit ? `第 ${offset}–${offset + limit - 1} 行` : offset ? `第 ${offset} 行起` : limit ? `前 ${limit} 行` : ''
      return { kind: 'file', icon: 'file', action: '读取文件', target: path, meta }
    }
    case 'fs.read_base64': {
      const offset = positiveInt(args.offset)
      const length = positiveInt(args.length)
      const metaParts = ['二进制']
      if (length) metaParts.push(`${length} 字节`)
      if (offset) metaParts.push(`偏移 ${offset}`)
      return { kind: 'file', icon: 'file', action: '读取文件', target: path, meta: metaParts.join(' · ') }
    }
    case 'fs.write': {
      const content = str(args.content)
      return { kind: 'file', icon: 'edit', action: '写入文件', target: path, meta: content ? `${charLength(content)} 字符` : '' }
    }
    case 'fs.write_base64':
      return { kind: 'file', icon: 'edit', action: '写入文件', target: path, meta: args.append === true ? '二进制 · 追加' : args.overwrite === true ? '二进制 · 覆盖' : '二进制' }
    case 'fs.edit':
      return { kind: 'file', icon: 'edit', action: '编辑文件', target: path, meta: args.replace_all === true ? '全部替换' : '' }
    case 'fs.list': {
      const depth = positiveInt(args.max_depth)
      return { kind: 'file', icon: 'folder', action: '查看目录', target: path || '默认目录', meta: depth ? `深度 ${depth}` : '' }
    }
    case 'fs.mkdir':
      return { kind: 'file', icon: 'folder-plus', action: '创建目录', target: path, meta: '' }
    case 'fs.rename': {
      const next = safeText(str(args.new_path), 160)
      return { kind: 'file', icon: 'edit', action: '重命名', target: next ? `${path || '…'} → ${next}` : path, meta: '' }
    }
    case 'fs.remove':
      return { kind: 'file', icon: 'trash', action: '删除文件', target: path, meta: args.recursive === true ? '包含子目录' : '' }
    case 'fs.project_read':
      return describeProjectTool(args, path, false)
    case 'fs.project_change':
      return describeProjectTool(args, path, true)
    default:
      return null
  }
}

function describeSearch(tool: string, args: Args): ToolDisplay {
  const pattern = safeText(str(args.pattern), 120)
  const scope = safeText(str(args.path), 80)
  if (tool === 'search.glob') {
    return { kind: 'search', icon: 'search', action: '查找文件', target: pattern || '全部文件', meta: scope ? `在 ${scope}` : '' }
  }
  if (tool === 'search.grep') {
    const glob = safeText(str(args.glob), 40)
    const metaParts = [scope ? `在 ${scope}` : '', glob].filter(Boolean)
    return { kind: 'search', icon: 'search', action: '搜索内容', target: pattern, meta: metaParts.join(' · ') }
  }
  return { kind: 'search', icon: 'search', action: '搜索', target: pattern || scope, meta: '' }
}

function describeScreen(args: Args): ToolDisplay {
  const index = typeof args.monitor_index === 'number' && Number.isFinite(args.monitor_index) ? args.monitor_index : undefined
  const target = args.all_monitors === true || index === -1 ? '全部屏幕' : index !== undefined && index > 1 ? `显示器 ${index}` : '主屏幕'
  return { kind: 'screen', icon: 'camera', action: '截取屏幕', target, meta: '' }
}

function describeMcp(tool: string, args: Args): ToolDisplay {
  const parts = tool.split('.')
  const server = safeText(parts[1] || '', 32)
  const name = safeText(parts.slice(2).join('.') || '', 48)
  const target = [server, name].filter(Boolean).join(' / ') || safeText(tool, 48)
  let meta = ''
  for (const key of ['query', 'q', 'pattern', 'path', 'file', 'url', 'name', 'title', 'action', 'id']) {
    const value = args[key]
    if (typeof value === 'string' || typeof value === 'number') {
      const preview = safeText(String(value), 48)
      if (preview) {
        meta = `${key}=${preview}`
        break
      }
    }
  }
  return { kind: 'mcp', icon: 'plug', action: '调用 MCP', target, meta }
}

function pointLabel(x: unknown, y: unknown): string {
  if (typeof x !== 'number' || typeof y !== 'number' || !Number.isFinite(x) || !Number.isFinite(y)) return ''
  return `(${Math.round(x)}, ${Math.round(y)})`
}

function buttonLabel(button: unknown): string {
  return button === 'right' ? '右键' : button === 'middle' ? '中键' : button === 'left' ? '左键' : ''
}

function describeInput(args: Args): ToolDisplay {
  const action = str(args.action).toLowerCase()
  const point = pointLabel(args.x, args.y)
  switch (action) {
    case 'move':
      return { kind: 'input', icon: 'mouse', action: '移动鼠标', target: point, meta: '' }
    case 'click': {
      const target = [buttonLabel(args.button) || '左键', point].filter(Boolean).join(' ')
      return { kind: 'input', icon: 'mouse', action: '点击鼠标', target, meta: '' }
    }
    case 'down': {
      const target = [buttonLabel(args.button) || '左键', point].filter(Boolean).join(' ')
      return { kind: 'input', icon: 'mouse', action: '按下鼠标', target, meta: '' }
    }
    case 'up': {
      const target = [buttonLabel(args.button) || '左键', point].filter(Boolean).join(' ')
      return { kind: 'input', icon: 'mouse', action: '松开鼠标', target, meta: '' }
    }
    case 'wheel': {
      const delta = typeof args.delta === 'number' && Number.isFinite(args.delta) ? args.delta : 0
      const target = delta > 0 ? `向上 ${delta} 格` : delta < 0 ? `向下 ${-delta} 格` : ''
      return { kind: 'input', icon: 'mouse', action: '滚动滚轮', target, meta: '' }
    }
    case 'key':
      return { kind: 'input', icon: 'key', action: '按下按键', target: shortText(str(args.key), 20), meta: '' }
    case 'type': {
      // Typed text may be a password or token: only report the length.
      const text = str(args.text)
      return { kind: 'input', icon: 'edit', action: '输入文本', target: text ? `${charLength(text)} 个字符` : '', meta: '' }
    }
    case 'hotkey': {
      const keys = Array.isArray(args.keys) ? args.keys.filter((key): key is string => typeof key === 'string').map((key) => shortText(key, 12)).filter(Boolean) : []
      return { kind: 'input', icon: 'key', action: '按下组合键', target: keys.join(' + '), meta: '' }
    }
    default:
      return { kind: 'input', icon: 'mouse', action: '控制远程输入', target: shortText(action, 20), meta: '' }
  }
}

const SECRET_ARG_KEY_RE = /(?:^|[_-])(?:key|token|secret|pass(?:word|wd)?|pwd|auth|cookie|credential|signature|session|jwt|otp|pin)(?:$|[_-])|api[_-]?key|authorization/i
const LARGE_ARG_KEYS = new Set(['content', 'content_base64', 'old_string', 'new_string', 'text', 'body', 'data', 'code', 'script'])

/** Compact, sanitized `key=value` preview for unknown tools. */
export function safeArgsSummary(args?: Args | null): string {
  if (!args || typeof args !== 'object') return ''
  const entries = Object.entries(args)
  if (!entries.length) return ''
  const parts: string[] = []
  let index = 0
  for (; index < entries.length && parts.length < 4; index++) {
    const [key, value] = entries[index]
    if (value === undefined || value === null || value === '') continue
    if (SECRET_ARG_KEY_RE.test(key)) {
      parts.push(`${key}=<已隐藏>`)
      continue
    }
    if (LARGE_ARG_KEYS.has(key) && typeof value === 'string') {
      parts.push(`${key}=<${charLength(value)} 字符>`)
      continue
    }
    if (typeof value === 'string') parts.push(`${key}=${safeText(value, 60)}`)
    else if (typeof value === 'number' || typeof value === 'boolean') parts.push(`${key}=${value}`)
    else {
      try {
        parts.push(`${key}=${safeText(JSON.stringify(value), 48)}`)
      } catch {
        parts.push(`${key}=…`)
      }
    }
  }
  const remaining = entries.length - index
  const suffix = remaining > 0 ? ` +${remaining}` : ''
  return truncate(parts.join(', ') + suffix, 180)
}

export function describeToolCall(tool: string, args?: Args | null): ToolDisplay {
  const name = typeof tool === 'string' ? tool : ''
  const a: Args = args && typeof args === 'object' ? args : {}
  if (name === 'shell.exec') return describeShell(a)
  if (name === 'screen.capture') return describeScreen(a)
  if (name === 'input.control') return describeInput(a)
  if (name === 'search.glob' || name === 'search.grep' || name.startsWith('search.')) return describeSearch(name, a)
  if (name.startsWith('fs.')) {
    return describeFs(name, a) || { kind: 'file', icon: 'file', action: '文件操作', target: pathOf(a), meta: '' }
  }
  if (name === 'server_config') {
    const res = typeof a.resource === 'string' ? a.resource : ''
    const act = typeof a.action === 'string' ? a.action : ''
    const id = typeof a.id === 'string' ? safeText(a.id, 32) : ''
    return { kind: 'other', icon: 'grid', action: '服务端配置', target: [res, act].filter(Boolean).join(' · ') || 'config', meta: id }
  }
  if (name === 'device_list') {
    const q = typeof a.query === 'string' ? safeText(a.query, 32) : ''
    return { kind: 'other', icon: 'grid', action: '查看设备', target: a.online_only ? '仅在线设备' : '全部授权设备', meta: q }
  }
  if (name === 'device_exec') {
    const dev = typeof a.device === 'string' ? safeText(a.device, 32) : ''
    const sub = typeof a.tool === 'string' ? a.tool : 'shell.exec'
    return { kind: 'other', icon: 'grid', action: '跨设备调用', target: dev || 'device', meta: sub }
  }
  if (name.startsWith('mcp.')) return describeMcp(name, a)
  return { kind: 'other', icon: 'grid', action: '调用工具', target: safeArgsSummary(a), meta: '' }
}

/* -------------------------------------------------------------------------- */
/* Duration + real diff parsing                                               */
/* -------------------------------------------------------------------------- */

/** Human-friendly elapsed time; '' when the call has not finished yet. */
export function formatToolDuration(startedAt?: number | null, finishedAt?: number | null): string {
  if (!startedAt || !finishedAt || finishedAt < startedAt) return ''
  const ms = finishedAt - startedAt
  if (ms < 995) return `${Math.round(ms)} ms`
  const seconds = ms / 1000
  if (seconds < 59.95) return `${seconds.toFixed(seconds < 9.995 ? 2 : 1)} s`
  const total = Math.round(seconds)
  const minutes = Math.floor(total / 60)
  const rest = total % 60
  return `${minutes} 分 ${String(rest).padStart(2, '0')} 秒`
}

export type DiffLineKind = 'add' | 'del' | 'hunk' | 'meta' | 'ctx'

export interface DiffLine {
  text: string
  kind: DiffLineKind
}

export interface ToolDiff {
  lines: DiffLine[]
  added: number
  removed: number
}

const DIFF_OBJECT_TOOLS = new Set(['fs.write', 'fs.edit', 'fs.write_base64'])
const DIFF_TEXT_TOOLS = new Set(['fs.project_read', 'fs.project_change'])

/** True when text really starts with unified-diff file headers and a hunk. */
export function looksLikeUnifiedDiff(text: string): boolean {
  if (!text) return false
  let minus = 0
  let plus = 0
  for (const line of text.replace(/\r\n/g, '\n').split('\n').slice(0, 40)) {
    if (line.startsWith('--- ')) minus++
    else if (line.startsWith('+++ ')) plus++
    else if (line.startsWith('@@ ')) return minus > 0 && plus > 0
    else if (line.startsWith('diff --git ')) continue
  }
  return false
}

/**
 * Parse a unified-style diff into typed lines with +/- stats. File headers
 * (--- / +++ before the first hunk) are meta, never counted as additions or
 * deletions; inside a hunk, lines starting with + or - are real changes.
 */
export function parseDiff(diff: string): ToolDiff {
  const lines = diff.replace(/\r\n/g, '\n').replace(/\n+$/, '').split('\n')
  const out: DiffLine[] = []
  let added = 0
  let removed = 0
  let inHunk = false
  for (const text of lines) {
    let kind: DiffLineKind
    if (text.startsWith('diff --git ')) {
      kind = 'meta'
      inHunk = false
    } else if (!inHunk && (text.startsWith('--- ') || text.startsWith('+++ '))) {
      kind = 'meta'
    } else if (text.startsWith('@@')) {
      kind = 'hunk'
      inHunk = true
    } else if (text.startsWith('+')) {
      kind = 'add'
      added++
    } else if (text.startsWith('-')) {
      kind = 'del'
      removed++
    } else if (text.startsWith('\\')) {
      kind = 'meta'
    } else if (!inHunk && /^(index |new file mode|deleted file mode|old mode|new mode|similarity index|rename from|rename to)/.test(text)) {
      kind = 'meta'
    } else {
      kind = 'ctx'
    }
    out.push({ text, kind })
  }
  return { lines: out, added, removed }
}

/**
 * Extract a *real* diff from tool output. Never guesses from arguments:
 * fs.write / fs.edit return a JSON object with `diff`, project tools return a
 * JSON string diff, and the returned lines always carry their own +/- text.
 */
export function extractToolDiff(tool: string, text: string): ToolDiff | null {
  if (!text) return null
  const objectTools = DIFF_OBJECT_TOOLS.has(tool) || DIFF_TEXT_TOOLS.has(tool)
  if (!objectTools) return null
  let diff = ''
  try {
    const parsed: unknown = JSON.parse(text)
    if (typeof parsed === 'string') {
      if (DIFF_TEXT_TOOLS.has(tool) && looksLikeUnifiedDiff(parsed)) diff = parsed
    } else if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      const candidate = (parsed as { diff?: unknown }).diff
      if (typeof candidate === 'string' && candidate) diff = candidate
    }
  } catch {
    if (DIFF_TEXT_TOOLS.has(tool) && looksLikeUnifiedDiff(text)) diff = text
  }
  if (!diff) return null
  return parseDiff(diff)
}
