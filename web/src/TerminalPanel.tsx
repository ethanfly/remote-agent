import { useEffect, useRef, useState } from 'react'
import { Terminal } from '@xterm/xterm'
import { IconTerminal } from './Icons'
import { req } from './api'
import '@xterm/xterm/css/xterm.css'
import { analysisDraft } from './terminalSelection'
import { shortcuts, terminalCursor, terminalEndpoint, terminalSize } from './terminalWire'
import './terminal.css'

const finished: Record<string, string> = {
  denied: '本机拒绝或授权不可用', revoked: '已撤销', expired: '授权到期', ended: '终端已结束', taken: '已由其他连接接管',
}

type Props = { device: string; analyze: (draft: string) => void }

function TerminalTab({ device, analyze, active, close, initial }: Props & {active: boolean; close: () => void; initial: string}) {
  const host = useRef<HTMLDivElement>(null)
  const controls = useRef<{send: (value: string) => void; revoke: () => void; select: () => void; takeover: () => void; snapshot: () => void} | null>(null)
  const [snapshot, setSnapshot] = useState<string | null>(null)
  const excerpt = useRef<HTMLTextAreaElement>(null)
  const [status, setStatus] = useState('等待本机确认')
  const [ready, setReady] = useState(false)
  const [taken, setTaken] = useState(false)
  const [selection, setSelection] = useState(false)
  const [hint, setHint] = useState('')
  const onAnalyze = useRef(analyze)
  onAnalyze.current = analyze
  useEffect(() => {
    const element = host.current!
    const term = new Terminal({ fontSize: 14, scrollback: 2000, disableStdin: true, theme: { background: '#10161e' } })
    term.open(element)
    let socket: WebSocket | undefined
    let session = initial
    let cursor = 0
    let stopped = false
    let live = false
    let retry = 0
    let timer: number
    function change(value: string, enabled = false) {
      setStatus(value)
      setReady(enabled)
      live = enabled
      term.options.disableStdin = !enabled
    }
    function send(data: string) {
      if (!live || socket?.readyState !== WebSocket.OPEN) return
      if (new TextEncoder().encode(data).length > 4096 || socket.bufferedAmount > 65536) {
        setHint('输入过长或连接繁忙，本次输入未发送')
        return
      }
      socket.send(JSON.stringify({ Op: 'input', Data: data }))
    }
    function fit() {
      const screen = element.querySelector('.xterm-screen')
      if (!screen?.clientWidth || !screen.clientHeight || !element.clientWidth) return
      const size = terminalSize(element.clientWidth, element.clientHeight, screen.clientWidth / term.cols, screen.clientHeight / term.rows)
      if (size.Cols === term.cols && size.Rows === term.rows) return
      term.resize(size.Cols, size.Rows)
      if (live && socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ Op: 'resize', ...size }))
    }
    function connect(takeover = false) {
      if (stopped) return
      fit()
      const ws = new WebSocket(terminalEndpoint(window.location, device))
      socket = ws
      ws.onopen = () => {
        if (stopped || socket !== ws) return ws.close()
        ws.send(JSON.stringify({ Op: takeover ? 'takeover' : session ? 'resume' : 'open', Session: session, After: cursor, Cols: term.cols, Rows: term.rows }))
      }
      ws.onmessage = message => {
        if (stopped || socket !== ws) return
        const event = JSON.parse(message.data)
        if (session && event.Session !== session) return ws.close()
        if (event.State === 'ready') {
          session = event.Session
          retry = 0
          change('已连接', true)
          ws.send(JSON.stringify({ Op: 'resize', Cols: term.cols, Rows: term.rows }))
        } else if (event.State === 'output' && live) {
          const action = terminalCursor(cursor, event.Seq)
          if (action === 'duplicate') return
          if (action === 'gap') term.writeln('\r\n[部分历史输出已过期]')
          term.write(Uint8Array.from(atob(event.Data), char => char.charCodeAt(0)))
          cursor = event.Seq
        } else if (Object.hasOwn(finished, event.State)) {
          stopped = true
          setTaken(event.State === 'taken')
          change(finished[event.State])
          ws.close()
        }
      }
      ws.onclose = () => {
        if (stopped || socket !== ws) return
        if (!session || retry >= 6) return change('连接失败，请检查设备授权')
        change('重连中')
        timer = window.setTimeout(() => connect(), Math.min(5000, 400 * 2 ** retry++))
      }
    }
    const observer = new ResizeObserver(fit)
    observer.observe(element)
    term.onData(send)
    term.onSelectionChange(() => setSelection(term.hasSelection()))
    controls.current = {
      send,
      snapshot() {
        const buffer = term.buffer.active
        let text = ''
        for (let i = Math.max(0, buffer.length - 100); i < buffer.length; i++) {
          const line = buffer.getLine(i)
          if (line) text += (line.isWrapped || !text ? '' : '\n') + line.translateToString(true)
        }
        setSnapshot(text.trimEnd())
      },
      revoke() {
        if (live && socket?.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ Op: 'revoke' }))
          change('正在撤销')
        }
      },
      takeover() {
        stopped = false
        setTaken(false)
        change('申请接管')
        connect(true)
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
        else setHint('请选择 1 至 4096 字且不含私钥的输出')
      },
    }
    timer = window.setTimeout(() => connect(Boolean(initial)), 0)
    return () => {
      stopped = true
      clearTimeout(timer)
      controls.current?.revoke()
      socket?.close()
      observer.disconnect()
      term.dispose()
    }
  }, [device, initial])
  return <section className="terminal-tab" hidden={!active}>
    <div className="terminal-actions"><span role="status">{status}</span>
      {taken && <button className="btn" onClick={() => controls.current?.takeover()}>人工接管</button>}
      <button className="btn" disabled={!selection} onMouseDown={e => e.preventDefault()} onClick={() => controls.current?.select()}>选区交给 AI</button>
      <button className="btn" onClick={() => snapshot === null ? controls.current?.snapshot() : setSnapshot(null)}>{snapshot === null ? '长按选取' : '返回输入'}</button>
      <button className="btn btn-danger" onClick={close}>{ready ? '撤销并关闭' : '关闭标签'}</button>
    </div>
    <div className="terminal-host" ref={host} hidden={snapshot !== null} />
    {snapshot !== null && <>
      <textarea className="terminal-excerpt" aria-label="长按选取最近 100 行输出" ref={excerpt} value={snapshot} readOnly />
      <button className="btn" onClick={() => {
        const el = excerpt.current!
        const draft = analysisDraft(snapshot, snapshot.slice(el.selectionStart, el.selectionEnd), el.selectionStart)
        if (!draft) return setHint('请长按选取 1 至 4096 字且不含私钥的输出')
        setSnapshot(null)
        analyze(draft)
      }}>把所选文字加入 AI 草稿</button>
    </>}
    {hint && <div role="alert">{hint}</div>}
    {snapshot === null && <div className="terminal-actions">{Object.entries(shortcuts).map(([label, value]) => <button className="btn" key={label} disabled={!ready} onMouseDown={e => e.preventDefault()} onClick={() => controls.current?.send(value)}>{label}</button>)}</div>}
  </section>
}

export default function TerminalPanel({device, analyze, dismiss}: Props & {dismiss: () => void}) {
  const counter = useRef(0)
  const [tabs, setTabs] = useState<{id:number; initial:string}[]>([])
  const [active, setActive] = useState(0)
  const [available, setAvailable] = useState<string[]>([])
  const [error, setError] = useState('')
  const refresh = () => req<string[]>('/api/v1/devices/' + encodeURIComponent(device) + '/terminal/sessions')
    .then(ids => {setAvailable(ids); setError('')}).catch(() => setError('无法读取可接管会话'))
  useEffect(() => {void refresh()}, [device])
  function add(initial = '') {
    const id = ++counter.current
    setTabs([...tabs, {id, initial}])
    setActive(id)
  }
  const [hidden, setHidden] = useState(false)
  return <>
    {hidden && <button className="btn btn-sm terminal-entry" onClick={() => setHidden(false)}><IconTerminal size={14} />返回终端</button>}
    <aside hidden={hidden} className="terminal-panel" aria-label="交互终端">
      <div className="terminal-actions terminal-header">
        <strong><IconTerminal size={17} />交互终端</strong>
        {tabs.map(({id}) => <button className="btn" key={id} aria-pressed={active === id} onClick={() => setActive(id)}>终端 {id}</button>)}
        <button className="btn btn-primary" disabled={tabs.length >= 4} onClick={() => add()}>新建终端</button>
        <button className="btn" onClick={() => {setActive(0); void refresh()}}>人工接管</button>
        {tabs.length > 0 && <button className="btn" onClick={() => setHidden(true)}>收起</button>}
        <button className="btn btn-danger" onClick={dismiss}>{tabs.length ? '停止本页终端' : '关闭'}</button>
      </div>
      {!active && <div className="terminal-welcome">
        <span className="workspace-icon"><IconTerminal size={21} /></span>
        <h2>连接远程设备</h2>
        <p>选择「新建终端」后，需在远程设备上确认授权，单次连接最长 5 分钟。</p>
        <strong>人工接管</strong><p>接管会断开原控制连接。</p>
        {error ? <span role="alert">{error}</span> : !available.length && <span className="muted">暂无可接管的连接</span>}
        {available.map(session => <button key={session} className="btn" disabled={tabs.length >= 4} onClick={() => add(session)}>接管 …{session.slice(-8)}</button>)}
      </div>}
      {tabs.map(({id, initial}) => <TerminalTab key={id} initial={initial} device={device} active={active === id} analyze={value => {setHidden(true); analyze(value)}} close={() => {
        const remaining = tabs.filter(item => item.id !== id)
        if (!remaining.length) return dismiss()
        setTabs(remaining)
        setActive(remaining[0].id)
      }} />)}
    </aside>
  </>
}
