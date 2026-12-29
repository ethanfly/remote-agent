import { useCallback, useEffect, useRef, useState } from 'react'
import { Terminal } from '@xterm/xterm'
import { IconChevron, IconCopy, IconPlus, IconRefresh, IconSend, IconShield, IconTerminal, IconX } from './Icons'
import { req } from './api'
import '@xterm/xterm/css/xterm.css'
import { analysisDraft } from './terminalSelection'
import { shortcuts, terminalCursor, terminalEndpoint, terminalSize, terminalTheme, type TerminalTone } from './terminalWire'
import './terminal.css'

type Props = {
  device: string
  deviceName?: string
  deviceOS?: string
  requireLocal?: boolean
  analyze: (draft: string) => void
}

type TabInfo = { id: number; n: number; initial: string }
type TabState = { label: string; tone: TerminalTone }

type TabControls = {
  send: (value: string) => void
  reconnect: () => void
  takeover: () => void
  snapshot: () => void
  select: () => void
  copy: () => void
  clear: () => void
  focus: () => void
  paste: () => void
}

const shellNameFor = (os?: string) => (os === 'windows' ? 'cmd.exe' : os === 'linux' ? 'sh' : 'Shell')

const deniedReasons: Record<string, string> = {
  limit: '已达到 4 个终端上限，请先关闭不用的会话',
  pty: '设备无法启动终端，请检查系统 PTY 支持、Shell 和用户主目录',
  attach: '终端已失效或正在其他窗口使用', expired: '终端已失效，请重新连接', replay: '恢复输出失败，请重新连接',
}

const finishedText: Record<string, (requireLocal: boolean) => string> = {
  denied: r => (r ? '本机拒绝或授权不可用' : '设备拒绝连接，请检查执行端版本与本机目录授权'),
  revoked: () => '会话已主动结束',
  expired: () => '会话已到期结束',
  ended: () => '远端 Shell 已退出',
  taken: () => '已由其他连接接管',
}

function TerminalTab({ device, deviceOS, requireLocal = false, analyze, active, initial, id, fontSize, showKeys, onToggleKeys, report }: Props & {
  id: number
  active: boolean
  initial: string
  fontSize: number
  showKeys: boolean
  onToggleKeys: () => void
  report: (id: number, label: string, tone: TerminalTone) => void
}) {
  const host = useRef<HTMLDivElement>(null)
  const termRef = useRef<Terminal | null>(null)
  const controls = useRef<TabControls | null>(null)
  const fitRef = useRef<(() => void) | null>(null)
  const [snapshot, setSnapshot] = useState<string | null>(null)
  const excerpt = useRef<HTMLTextAreaElement>(null)
  const [statusLabel, setStatusLabel] = useState(requireLocal ? '等待本机确认' : '正在连接')
  const [tone, setTone] = useState<TerminalTone>('busy')
  const [ready, setReady] = useState(false)
  const [taken, setTaken] = useState(false)
  const [dims, setDims] = useState('')
  const [sessionShort, setSessionShort] = useState(initial ? '…' + initial.slice(-6) : '新会话')
  const [selection, setSelection] = useState(false)
  const [hint, setHint] = useState('')
  const onAnalyze = useRef(analyze)
  onAnalyze.current = analyze
  const reportRef = useRef(report)
  reportRef.current = report

  useEffect(() => {
    reportRef.current(id, statusLabel, tone)
  }, [id, statusLabel, tone])

  useEffect(() => {
    if (!hint) return
    const t = window.setTimeout(() => setHint(''), 5000)
    return () => window.clearTimeout(t)
  }, [hint])

  useEffect(() => {
    const element = host.current!
    const term = new Terminal({
      fontSize,
      fontFamily: "'Cascadia Code', 'JetBrains Mono', 'Sarasa Mono SC', Consolas, 'Microsoft YaHei UI', monospace",
      lineHeight: 1.24,
      letterSpacing: 0.2,
      scrollback: 4000,
      cursorBlink: true,
      cursorStyle: 'bar',
      disableStdin: true,
      theme: terminalTheme,
    })
    termRef.current = term
    term.open(element)
    term.focus()

    let socket: WebSocket | undefined
    let session = initial
    let cursor = 0
    let stopped = false
    let live = false
    let retry = 0
    let timer = 0
    let fallbackUsed = false

    function change(value: string, enabled = false, nextTone?: TerminalTone) {
      setStatusLabel(value)
      setReady(enabled)
      setTone(nextTone || (enabled ? 'live' : 'busy'))
      live = enabled
      term.options.disableStdin = !enabled
      if (enabled) term.focus()
    }

    function send(data: string) {
      if (!live || socket?.readyState !== WebSocket.OPEN) return
      if (new TextEncoder().encode(data).length > 4096 || socket.bufferedAmount > 65536) {
        setHint('输入过长或连接繁忙，本次输入未发送')
        return
      }
      socket.send(JSON.stringify({ Op: 'input', Data: data }))
    }

    function sendChunked(text: string) {
      if (!text) return
      if (socket?.readyState !== WebSocket.OPEN || !live) {
        setHint('终端尚未连接，无法粘贴')
        return
      }
      const enc = new TextEncoder()
      const parts: string[] = []
      let buf = ''
      let bytes = 0
      for (const ch of text) {
        const n = enc.encode(ch).length
        if (bytes + n > 3000) {
          parts.push(buf)
          buf = ch
          bytes = n
        } else {
          buf += ch
          bytes += n
        }
      }
      if (buf) parts.push(buf)
      let i = 0
      const pump = () => {
        if (!live || socket?.readyState !== WebSocket.OPEN || i >= parts.length) return
        if (socket.bufferedAmount > 131072) {
          window.setTimeout(pump, 40)
          return
        }
        socket.send(JSON.stringify({ Op: 'input', Data: parts[i++] }))
        if (i < parts.length) window.setTimeout(pump, 15)
      }
      pump()
    }

    function fit() {
      const screen = element.querySelector('.xterm-screen') as HTMLElement | null
      if (!screen?.clientWidth || !screen.clientHeight || !element.clientWidth || !element.clientHeight) return
      const size = terminalSize(element.clientWidth, element.clientHeight, screen.clientWidth / term.cols, screen.clientHeight / term.rows)
      setDims(prev => (prev === `${size.Cols}×${size.Rows}` ? prev : `${size.Cols}×${size.Rows}`))
      if (size.Cols === term.cols && size.Rows === term.rows) return
      term.resize(size.Cols, size.Rows)
      if (live && socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ Op: 'resize', ...size }))
    }
    fitRef.current = fit

    function connect(mode: 'open' | 'resume' | 'takeover') {
      if (stopped) return
      window.clearTimeout(timer)
      fit()
      if (mode === 'open') cursor = 0
      if (mode !== 'open' && !session) {
        connect('open')
        return
      }
      const ws = new WebSocket(terminalEndpoint(window.location, device))
      socket = ws
      ws.onopen = () => {
        if (stopped || socket !== ws) {
          ws.close()
          return
        }
        ws.send(JSON.stringify({
          Op: mode,
          Session: mode === 'open' ? '' : session,
          After: mode === 'open' ? 0 : cursor,
          Cols: term.cols,
          Rows: term.rows,
        }))
      }
      ws.onmessage = message => {
        if (stopped || socket !== ws) return
        const event = JSON.parse(message.data)
        if (event.Session && mode !== 'open' && session && event.Session !== session) {
          ws.close()
          return
        }
        if (event.State === 'ready') {
          session = event.Session || session
          setSessionShort(session ? '…' + session.slice(-6) : '会话')
          retry = 0
          fallbackUsed = false
          setTaken(false)
          change('已连接', true, 'live')
          ws.send(JSON.stringify({ Op: 'resize', Cols: term.cols, Rows: term.rows }))
        } else if (event.State === 'output' && live) {
          let action: string
          try {
            action = terminalCursor(cursor, event.Seq)
          } catch {
            return
          }
          if (action === 'duplicate') return
          if (action === 'gap') term.writeln('\r\n\x1b[2m[部分历史输出已过期]\x1b[0m')
          term.write(Uint8Array.from(atob(event.Data), char => char.charCodeAt(0)))
          cursor = event.Seq
        } else if (event.State === 'denied' && (mode === 'resume' || mode === 'takeover') && !fallbackUsed) {
          fallbackUsed = true
          session = ''
          term.writeln('\r\n\x1b[2m[原会话已结束，已为你开启新终端]\x1b[0m\r\n')
          socket = undefined
          ws.close()
          connect('open')
        } else if (Object.hasOwn(finishedText, event.State)) {
          stopped = true
          const isTaken = event.State === 'taken'
          setTaken(isTaken)
          const reason = event.State === 'denied' && Object.hasOwn(deniedReasons, event.Reason) ? deniedReasons[event.Reason] : ''
          change(reason || finishedText[event.State](requireLocal), false, isTaken ? 'busy' : 'down')
          socket = undefined
          ws.close()
        }
      }
      ws.onclose = () => {
        if (stopped || socket !== ws) return
        socket = undefined
        if (retry < 6) {
          change(session ? '连接中断，正在恢复…' : '正在重试连接…', false, 'busy')
          const delay = Math.min(5000, 400 * 2 ** retry++)
          timer = window.setTimeout(() => connect(session ? 'resume' : 'open'), delay)
        } else {
          change('连接失败，请检查设备在线状态', false, 'down')
        }
      }
    }

    const observer = new ResizeObserver(fit)
    observer.observe(element)

    term.onData(send)
    term.onSelectionChange(() => setSelection(term.hasSelection()))
    term.attachCustomKeyEventHandler(e => {
      if (e.type !== 'keydown') return true
      if (e.ctrlKey && e.shiftKey && (e.key === 'C' || e.key === 'c')) {
        const sel = term.getSelection()
        if (sel) navigator.clipboard?.writeText(sel).then(() => setHint('已复制所选内容')).catch(() => {})
        return false
      }
      if (e.ctrlKey && e.shiftKey && (e.key === 'V' || e.key === 'v')) {
        navigator.clipboard?.readText().then(sendChunked).catch(() => setHint('请使用 Ctrl+V 直接粘贴'))
        return false
      }
      return true
    })

    controls.current = {
      send,
      focus: () => term.focus(),
      clear: () => term.clear(),
      copy: () => {
        const sel = term.getSelection()
        if (!sel) {
          setHint('请先用鼠标拖选终端文字，再点击复制（或按 Ctrl+Shift+C）')
          return
        }
        navigator.clipboard?.writeText(sel).then(() => setHint('已复制所选内容')).catch(() => setHint('浏览器未允许写入剪贴板，请按 Ctrl+Shift+C'))
      },
      paste: () => {
        navigator.clipboard?.readText().then(t => {
          if (t) sendChunked(t)
        }).catch(() => setHint('浏览器未允许读取剪贴板，请直接按 Ctrl+V 或长按粘贴'))
      },
      snapshot() {
        const buffer = term.buffer.active
        let text = ''
        for (let i = Math.max(0, buffer.length - 100); i < buffer.length; i++) {
          const line = buffer.getLine(i)
          if (line) text += (line.isWrapped || !text ? '' : '\n') + line.translateToString(true)
        }
        setSnapshot(text.trimEnd())
      },
      select() {
        const position = term.getSelectionPosition()
        if (!position) return
        const buffer = term.buffer.active
        const line = buffer.getLine(position.start.y)
        const prefix = line?.translateToString(false, 0, position.start.x) ?? ''
        const suffix = buffer.getLine(position.end.y)?.translateToString(true, position.end.x) ?? ''
        const value = term.getSelection()
        const draft = analysisDraft(prefix + value + suffix, value, prefix.length)
        if (draft) onAnalyze.current(draft)
        else setHint('请选择 1 至 4096 字且不含私钥、密码的输出')
      },
      reconnect() {
        stopped = false
        fallbackUsed = false
        setTaken(false)
        retry = 0
        change(session ? '正在恢复会话…' : '正在连接…', false, 'busy')
        connect(session ? 'resume' : 'open')
      },
      takeover() {
        if (!session) {
          controls.current?.reconnect()
          return
        }
        stopped = false
        fallbackUsed = false
        setTaken(false)
        retry = 0
        change('正在接管会话…', false, 'busy')
        connect('takeover')
      },
    }

    change(initial ? '正在接管会话…' : requireLocal ? '等待本机确认' : '正在启动终端…', false, 'busy')
    timer = window.setTimeout(() => connect(initial ? 'takeover' : 'open'), 0)
    const raf = window.requestAnimationFrame(() => fit())
    return () => {
      stopped = true
      clearTimeout(timer)
      window.cancelAnimationFrame(raf)
      try {
        if (socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ Op: 'revoke' }))
      } catch {
        // socket already closing
      }
      socket?.close()
      observer.disconnect()
      term.dispose()
      termRef.current = null
    }
    // fontSize updates via termRef effect below; do not recreate the PTY on font zoom.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [device, initial, id, requireLocal])

  useEffect(() => {
    const term = termRef.current
    if (!term) return
    term.options.fontSize = fontSize
    fitRef.current?.()
  }, [fontSize])

  useEffect(() => {
    if (!active) return
    const raf = window.requestAnimationFrame(() => {
      fitRef.current?.()
      controls.current?.focus()
    })
    return () => window.cancelAnimationFrame(raf)
  }, [active])

  const shellLabel = shellNameFor(deviceOS)

  return (
    <section className="term-tab-pane" hidden={!active} aria-label={shellLabel}>
      <div className="term-subbar">
        <span className="term-sub-status" role="status">
          <span className={`term-dot ${tone}`} />
          {statusLabel}
          {ready && <span className="term-ready-hint">· 可直接输入</span>}
        </span>
        {taken && (
          <button type="button" className="term-pill-btn accent" onMouseDown={e => e.preventDefault()} onClick={() => controls.current?.takeover()}>
            重新接管
          </button>
        )}
        <button type="button" className="term-pill-btn accent" disabled={!selection} title="将选中的输出交给 AI 分析（自动过滤常见密钥）" onMouseDown={e => e.preventDefault()} onClick={() => controls.current?.select()}>
          <IconSend size={12} />选区交给 AI
        </button>
        <button type="button" className="term-pill-btn" disabled={!selection} title="复制所选文字（或按 Ctrl+Shift+C）" onMouseDown={e => e.preventDefault()} onClick={() => controls.current?.copy()}>
          <IconCopy size={12} /><span className="term-hide-mobile">复制</span>
        </button>
        <button type="button" className="term-pill-btn" disabled={!ready} title="提取最近 100 行文本，便于触屏长按或鼠标选取" onMouseDown={e => e.preventDefault()} onClick={() => snapshot === null ? controls.current?.snapshot() : setSnapshot(null)}>
          {snapshot === null ? '文本选取' : '返回输入'}
        </button>
        <button type="button" className="term-pill-btn term-hide-mobile" title="清空本地屏幕显示（不影响远端进程）" onMouseDown={e => e.preventDefault()} onClick={() => controls.current?.clear()}>
          清屏
        </button>
        <button type="button" className="term-pill-btn term-hide-mobile" title="断开并重新连接此标签" onMouseDown={e => e.preventDefault()} onClick={() => controls.current?.reconnect()}>
          <IconRefresh size={12} />重连
        </button>
      </div>

      <div className="term-stage">
        <div className="terminal-host" ref={host} hidden={snapshot !== null} onClick={() => controls.current?.focus()} />
        {snapshot !== null && (
          <div className="term-snapshot">
            <div className="term-snapshot-bar">
              <span>最近 100 行输出 · 请拖选或长按选择文字</span>
              <button type="button" className="term-pill-btn" onClick={() => setSnapshot(null)}>返回终端</button>
            </div>
            <textarea className="terminal-excerpt" aria-label="最近 100 行终端输出" ref={excerpt} value={snapshot} readOnly />
            <div className="term-snapshot-bar">
              <span>选中内容会先过滤私钥、令牌与密码</span>
              <button type="button" className="term-primary-btn" style={{ height: 30, fontSize: 12 }} onClick={() => {
                const el = excerpt.current
                if (!el) return
                const draft = analysisDraft(snapshot, snapshot.slice(el.selectionStart, el.selectionEnd), el.selectionStart)
                if (!draft) {
                  setHint('请先选中 1 至 4096 字且不含密钥的文字')
                  return
                }
                setSnapshot(null)
                onAnalyze.current(draft)
              }}>
                <IconSend size={13} />把所选文字加入 AI 草稿
              </button>
            </div>
          </div>
        )}

        {snapshot === null && (taken || tone === 'down') && (
          <div className="term-notice" role="status">
            <span>{taken ? '此会话已被另一个窗口接管，原输出仍可查看' : statusLabel}</span>
            <button type="button" className="term-primary-btn" style={{ height: 30 }} onClick={() => taken ? controls.current?.takeover() : controls.current?.reconnect()}>
              {taken ? '重新接管' : '重新连接'}
            </button>
          </div>
        )}
      </div>

      {snapshot === null && showKeys && (
          <div className="term-keybar" role="toolbar" aria-label="终端快捷键">
            {Object.entries(shortcuts).map(([label, value]) => (
              <button type="button" key={label} className="term-key" disabled={!ready} onMouseDown={e => e.preventDefault()} onClick={() => { controls.current?.send(value); controls.current?.focus() }}>
                {label}
              </button>
            ))}
            <button type="button" className="term-key term-key-paste" disabled={!ready} title="从剪贴板粘贴命令" onMouseDown={e => e.preventDefault()} onClick={() => controls.current?.paste()}>
              粘贴
            </button>
          </div>
      )}

      {hint && <div className="term-hint" role="alert">{hint}</div>}

      <div className="term-statusbar">
        <div className="term-statusbar-left">
          <span>{shellLabel}</span>
          {dims && <span>{dims}</span>}
          <span title={statusLabel}>{sessionShort}</span>
        </div>
        <div className="term-statusbar-right">
          <button type="button" className="term-status-key-toggle" aria-pressed={showKeys} onClick={onToggleKeys}>快捷键栏 {showKeys ? '开' : '关'}</button>
        </div>
      </div>
    </section>
  )
}

export default function TerminalPanel({ device, deviceName, deviceOS, requireLocal = false, analyze, dismiss }: Props & { dismiss: () => void }) {
  const counter = useRef(1)
  const [tabs, setTabs] = useState<TabInfo[]>(() => [{ id: 1, n: 1, initial: '' }])
  const [active, setActive] = useState(1)
  const [statuses, setStatuses] = useState<Record<number, TabState>>({})
  const [available, setAvailable] = useState<string[]>([])
  const [error, setError] = useState('')
  const [hidden, setHidden] = useState(false)
  const [sessionsOpen, setSessionsOpen] = useState(false)
  const [fontSize, setFontSize] = useState(() => {
    const saved = Number(localStorage.getItem('ra_term_fontsize'))
    return saved >= 11 && saved <= 20 ? saved : (window.innerWidth < 680 ? 13 : 14)
  })
  const [showKeys, setShowKeys] = useState(() => {
    const saved = localStorage.getItem('ra_term_keys')
    if (saved === '1') return true
    if (saved === '0') return false
    return window.matchMedia('(pointer: coarse)').matches || window.innerWidth <= 900
  })
  const popoverWrap = useRef<HTMLDivElement>(null)

  const report = useCallback((id: number, label: string, tone: TerminalTone) => {
    setStatuses(prev => {
      const cur = prev[id]
      if (cur && cur.label === label && cur.tone === tone) return prev
      return { ...prev, [id]: { label, tone } }
    })
  }, [])

  const refresh = useCallback(() => {
    return req<string[]>('/api/v1/devices/' + encodeURIComponent(device) + '/terminal/sessions')
      .then(ids => { setAvailable(ids); setError(''); return ids })
      .catch(() => { setError('无法读取可接管会话'); return [] as string[] })
  }, [device])

  useEffect(() => { void refresh() }, [refresh])

  useEffect(() => {
    if (!sessionsOpen) return
    const onDown = (e: MouseEvent) => {
      if (popoverWrap.current && !popoverWrap.current.contains(e.target as Node)) setSessionsOpen(false)
    }
    document.addEventListener('mousedown', onDown)
    return () => document.removeEventListener('mousedown', onDown)
  }, [sessionsOpen])

  useEffect(() => { localStorage.setItem('ra_term_fontsize', String(fontSize)) }, [fontSize])
  useEffect(() => { localStorage.setItem('ra_term_keys', showKeys ? '1' : '0') }, [showKeys])

  function add(initial = '') {
    if (tabs.length >= 4) return
    const id = ++counter.current
    setTabs(prev => [...prev, { id, n: id, initial }])
    setActive(id)
    setSessionsOpen(false)
  }

  function closeTab(id: number) {
    setTabs(prev => {
      const idx = prev.findIndex(t => t.id === id)
      const remaining = prev.filter(t => t.id !== id)
      if (!remaining.length) {
        setActive(0)
      } else if (active === id) {
        const next = remaining[Math.min(Math.max(0, idx - 1), remaining.length - 1)]
        setActive(next.id)
      }
      return remaining
    })
  }

  const anyLive = Object.values(statuses).some(s => s.tone === 'live')
  const osTag = deviceOS === 'windows' ? 'Windows' : deviceOS === 'linux' ? 'Linux' : (deviceOS || '设备')
  const shellBase = shellNameFor(deviceOS)
  const liveSessions = available.filter(s => !tabs.some(t => t.initial === s && statuses[t.id]?.tone === 'live'))

  return <>
    {hidden && (
      <button type="button" className="term-restore-pill" onClick={() => setHidden(false)}>
        <span className={`term-dot ${anyLive ? 'live' : 'busy'}`} />
        <IconTerminal size={15} />
        <span>交互终端</span>
        <span className="term-restore-meta">{tabs.length} 个会话 · 点击展开</span>
      </button>
    )}
    <aside hidden={hidden} className="terminal-panel" aria-label="交互终端">
      <div className="term-chrome">
        <div className="term-brand">
          <span className="term-brand-icon"><IconTerminal size={17} /></span>
          <div className="term-brand-text">
            <strong>交互终端</strong>
            <span className="term-brand-device">{deviceName || '远程设备'} · {osTag}</span>
          </div>
        </div>
        <span className={`term-mode-badge ${requireLocal ? 'warn' : ''}`} title={requireLocal ? '策略已开启高危操作本机弹窗确认' : '设备所有者直连，无需在客户端点击确认'}>
          <IconShield size={12} />{requireLocal ? '遵循本机确认策略' : '免本机确认直连'}
        </span>
        <div className="term-chrome-spacer" />
        <div className="term-chrome-actions">
          <div className="term-popover-wrap" ref={popoverWrap}>
            <button type="button" className="term-pill-btn" aria-expanded={sessionsOpen} title="查看并接管远端保留的终端会话" onClick={() => { setSessionsOpen(v => !v); if (!sessionsOpen) void refresh() }}>
              会话 <IconChevron size={12} open={sessionsOpen} />
            </button>
            {sessionsOpen && (
              <div className="term-popover" role="dialog" aria-label="可接管会话列表">
                <div className="term-popover-title">
                  <span>远端会话（最多 4 个并行标签）</span>
                  <button type="button" className="term-icon-btn" style={{ width: 26, height: 26 }} title="刷新列表" onClick={() => void refresh()}><IconRefresh size={13} /></button>
                </div>
                {error ? <div className="term-session-empty" style={{ color: '#ffa198', padding: '4px' }}>{error}</div> :
                  liveSessions.length === 0 ? <div className="term-session-empty">暂无可接管的远端保留会话</div> :
                    liveSessions.map(s => (
                      <div className="term-session-row" key={s}>
                        <span>会话 …{s.slice(-8)}</span>
                        <button type="button" className="term-pill-btn" disabled={tabs.length >= 4} onClick={() => add(s)}>接管</button>
                      </div>
                    ))}
                <div className="term-session-empty" style={{ marginTop: 8, lineHeight: 1.5 }}>最小化面板或断网不会杀死远端 Shell；主动关闭标签才会终止会话。</div>
              </div>
            )}
          </div>
          <button type="button" className="term-icon-btn term-hide-mobile" disabled={fontSize <= 11} title="缩小字号" aria-label="缩小字号" onClick={() => setFontSize(v => Math.max(11, v - 1))}>A-</button>
          <button type="button" className="term-icon-btn term-hide-mobile" disabled={fontSize >= 20} title="放大字号" aria-label="放大字号" onClick={() => setFontSize(v => Math.min(20, v + 1))}>A+</button>
          <button type="button" className="term-icon-btn" title="新建终端标签（最多 4 个）" aria-label="新建终端" disabled={tabs.length >= 4} onClick={() => add()}>
            <IconPlus size={16} />
          </button>
          <button type="button" className="term-icon-btn" title="最小化到右下角，终端保持运行" aria-label="最小化终端面板" onClick={() => { setHidden(true); setSessionsOpen(false) }}>
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d="M5 12h14" /></svg>
          </button>
          <button type="button" className="term-icon-btn danger" title="结束本页所有终端并关闭面板" aria-label="关闭并结束所有终端" onClick={dismiss}>
            <IconX size={16} />
          </button>
        </div>
      </div>

      {tabs.length > 0 && (
        <div className="term-tabbar" role="tablist" aria-label="终端标签">
          {tabs.map(t => {
            const st = statuses[t.id]
            const tabTone: TerminalTone = st?.tone || 'busy'
            const label = t.initial ? `接管 …${t.initial.slice(-4)}` : `${shellBase} ${t.n}`
            return (
              <div key={t.id} role="tab" aria-selected={active === t.id} tabIndex={0} className={`term-tab ${active === t.id ? 'active' : ''}`} onClick={() => setActive(t.id)} onKeyDown={e => { if (e.key === 'Enter' || e.key === ' ') setActive(t.id) }}>
                <span className={`term-dot ${tabTone}`} />
                <span className="term-tab-label">{label}</span>
                <button type="button" className="term-tab-close" aria-label={`关闭 ${label}`} title="结束并关闭此终端" onClick={e => { e.stopPropagation(); closeTab(t.id) }}>
                  <IconX size={12} />
                </button>
              </div>
            )
          })}
          {tabs.length < 4 && (
            <button type="button" className="term-icon-btn term-new-tab" title="新建终端标签" aria-label="新建终端标签" onClick={() => add()}>
              <IconPlus size={14} />
            </button>
          )}
        </div>
      )}

      <div className="term-panes">
        {tabs.length === 0 && (
          <div className="term-welcome">
            <div className="term-launcher-card">
              <div className="term-launcher-hero"><IconTerminal size={26} /></div>
              <h2>远程交互终端</h2>
              <p className="term-launcher-sub">{deviceName || '目标设备'}（{osTag}）· 浏览器原生 PTY</p>
              <div className="term-feature-row">
                {requireLocal
                  ? <span className="term-feature-chip">已启用本机弹窗确认策略</span>
                  : <span className="term-feature-chip accent">✓ 无需客户端点击授权</span>}
                <span className="term-feature-chip">多标签并行</span>
                <span className="term-feature-chip">断线自动恢复</span>
                <span className="term-feature-chip">选区交给 AI</span>
              </div>
              <button type="button" className="term-primary-btn" onClick={() => add()}>
                <IconPlus size={15} />启动新终端
              </button>
              <div className="term-sessions-block">
                <div className="term-sessions-head">
                  <span>远端保留会话</span>
                  <button type="button" className="term-pill-btn" style={{ height: 26, fontSize: 11.5 }} onClick={() => void refresh()}>刷新</button>
                </div>
                {error ? <div className="term-session-empty" style={{ color: '#ffa198' }}>{error}</div> :
                  available.length === 0 ? <p className="term-session-empty">暂无可接管的远端会话</p> :
                    available.slice(0, 5).map(s => (
                      <div className="term-session-row" key={s}>
                        <span>…{s.slice(-8)}</span>
                        <button type="button" className="term-pill-btn" disabled={tabs.length >= 4} onClick={() => add(s)}>接管</button>
                      </div>
                    ))}
              </div>
            </div>
          </div>
        )}
        {tabs.map(t => (
          <TerminalTab
            key={t.id}
            id={t.id}
            initial={t.initial}
            device={device}
            deviceName={deviceName}
            deviceOS={deviceOS}
            requireLocal={requireLocal}
            analyze={value => { setHidden(true); analyze(value) }}
            active={active === t.id}
            fontSize={fontSize}
            showKeys={showKeys}
            onToggleKeys={() => setShowKeys(v => !v)}
            report={report}
          />
        ))}
      </div>
    </aside>
  </>
}
