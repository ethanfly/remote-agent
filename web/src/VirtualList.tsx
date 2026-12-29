import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import type { ToolCallRecord } from './types'
import { api } from './api'

export function ToolOutput({ call, render }: { call: ToolCallRecord; render: (tool: string, text: string) => ReactNode }) {
  const [text, setText] = useState<string>()
  const [error, setError] = useState('')
  const [attempt, retry] = useState(0)
  useEffect(() => {
    const request = new AbortController()
    setError('')
    api.toolOutput(call.session_id, call.id, request.signal).then(result => {
      if (!request.signal.aborted) setText(result.output_text)
    }).catch(err => {
      if (!request.signal.aborted) setError(err.message)
    })
    return () => request.abort()
  }, [call.id, call.session_id, attempt])
  if (error) return <button className="btn" onClick={() => retry(n => n + 1)}>{error} · 重试</button>
  if (text === undefined) return <span>正在加载输出…</span>
  return render(call.tool, text)
}

// Mount on approach, then let the browser skip offscreen layout. Unmounting
// on every crossing lost expanded tool state and changed the scroll range.
function VirtualRow({ initial, children, id }: { id: string; initial: boolean; children: () => ReactNode }) {
  const ref = useRef<HTMLDivElement>(null)
  const [visible, show] = useState(initial)
  useLayoutEffect(() => {
    if (visible) return
    const node = ref.current!
    const observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) show(true)
    }, { root: node.closest('.console-scroll'), rootMargin: '1200px' })
    observer.observe(node)
    return () => observer.disconnect()
  }, [visible])
  return <div ref={ref} data-row={id} style={{ height: visible ? undefined : 120 }}>{visible && children()}</div>
}

export function VirtualList<T extends { data: { id: string } }>({ rows, header, session, empty, renderRow, children }: {
  rows: T[]; header: ReactNode; session: string; empty: ReactNode; renderRow: (row: T) => ReactNode; children: ReactNode
}) {
  const root = useRef<HTMLDivElement>(null)
  const follow = useRef(true)
  const [away, setAway] = useState(false)
  const first = useRef<HTMLElement | null>(null)
  const jump = () => {
    const node = root.current!
    follow.current = true
    node.scrollTop = node.scrollHeight
    setAway(false)
  }
  useLayoutEffect(() => {
    const node = root.current!
    follow.current = true
    setAway(false)
    const onScroll = () => {
      follow.current = node.scrollHeight - node.scrollTop - node.clientHeight <= 2
      setAway(!follow.current)
    }
    const onWheel = (event: WheelEvent) => {
      if (event.deltaY < 0 && node.scrollTop > 0) follow.current = false
    }
    node.addEventListener('wheel', onWheel, { passive: true })
    node.addEventListener('scroll', onScroll, { passive: true })
    const pin = () => {
      if (follow.current && node.querySelector('[data-row]')) node.scrollTop = node.scrollHeight
    }
    const observer = new ResizeObserver(pin)
    observer.observe(node)
    observer.observe(node.firstElementChild!)
    pin()
    return () => {
      observer.disconnect()
      node.removeEventListener('wheel', onWheel)
      node.removeEventListener('scroll', onScroll)
    }
  }, [session])
  useLayoutEffect(() => {
    const node = root.current!
    const next = node.querySelector<HTMLElement>('[data-row]')
    // At scrollTop=0 the browser suppresses automatic scroll anchoring.
    if (next && first.current && first.current !== next && node.contains(first.current) && node.scrollTop === 0) {
      follow.current = false
      node.scrollTop = first.current.offsetTop - next.offsetTop
      setAway(true)
    }
    first.current = next
  }, [rows])
  return <div className="timeline-frame">
    <div className="console-scroll" ref={root}>
      <div className="timeline">
        {header}
        {empty}
        {rows.map((row, i) => <VirtualRow key={row.data.id} id={row.data.id} initial={i >= rows.length - 10}>{() => renderRow(row)}</VirtualRow>)}
        {children}
      </div>
    </div>
    {away && <button className="btn jump-latest" onClick={jump}><span aria-hidden>↓</span> 回到最新</button>}
  </div>
}
