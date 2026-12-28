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
  return <><button className="btn btn-sm" onClick={() => navigator.clipboard.writeText(text)}>复制输出</button>{render(call.tool, text)}</>
}

// Retain the measured height when expensive Markdown and tool views leave the viewport.
function VirtualRow({ initial, children, id }: { id: string; initial: boolean; children: () => ReactNode }) {
  const ref = useRef<HTMLDivElement>(null)
  const [visible, show] = useState(initial)
  const height = useRef(120)
  useLayoutEffect(() => {
    const node = ref.current!
    const observer = new IntersectionObserver(entries => {
      const entry = entries[entries.length - 1]
      if (!entry.isIntersecting && node.offsetHeight) height.current = node.offsetHeight
      show(entry.isIntersecting)
    }, { root: node.closest('.console-scroll'), rootMargin: '600px' })
    observer.observe(node)
    return () => observer.disconnect()
  }, [])
  return <div ref={ref} data-row={id} style={{ height: visible ? undefined : height.current }}>{visible && children()}</div>
}

export function VirtualList<T extends { data: { id: string } }>({ rows, header, session, empty, renderRow, children }: {
  rows: T[]; header: ReactNode; session: string; empty: ReactNode; renderRow: (row: T) => ReactNode; children: ReactNode
}) {
  const root = useRef<HTMLDivElement>(null)
  const follow = useRef(true)
  const anchor = useRef<{ id: string; offset: number } | null>(null)
  useLayoutEffect(() => {
    const node = root.current!
    const remember = () => {
      const top = node.getBoundingClientRect().top
      const visible = Array.from(node.querySelectorAll<HTMLElement>('[data-row]')).find(row => row.getBoundingClientRect().bottom > top)
      anchor.current = visible ? { id: visible.dataset.row!, offset: visible.offsetTop - node.scrollTop } : null
    }
    const onScroll = () => {
      follow.current = node.scrollHeight - node.scrollTop - node.clientHeight < 32
      if (!follow.current) remember()
    }
    node.addEventListener('scroll', onScroll, { passive: true })
    follow.current = true
    const pin = () => {
      if (follow.current) node.scrollTop = node.querySelector('[data-row]') ? node.scrollHeight : 0
      else if (anchor.current) {
        const row = node.querySelector<HTMLElement>('[data-row="' + CSS.escape(anchor.current.id) + '"]')
        if (row) node.scrollTop = row.offsetTop - anchor.current.offset
      }
    }
    const observer = new ResizeObserver(pin)
    observer.observe(node.firstElementChild!)
    pin()
    return () => {
      observer.disconnect()
      node.removeEventListener('scroll', onScroll)
    }
  }, [session])
  return <div className="console-scroll" ref={root} style={{ overflowAnchor: 'none' }}>
    <div className="timeline">
      {header}
      {empty}
      {rows.map((row, i) => <VirtualRow key={row.data.id} id={row.data.id} initial={i >= rows.length - 6}>{() => renderRow(row)}</VirtualRow>)}
      {children}
    </div>
  </div>
}
