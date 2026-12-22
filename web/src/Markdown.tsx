import React, { useState } from 'react'
import { IconCheck, IconCopy } from './Icons'

function renderInline(text: string): React.ReactNode[] {
  const tokens: React.ReactNode[] = []
  const re = /(`[^`]+`|\*\*[^*]+\*\*|\*[^*]+\*|\[([^\]]+)\]\((https?:\/\/[^\s)]+)\))/g
  let last = 0
  let m: RegExpExecArray | null
  let key = 0
  while ((m = re.exec(text)) !== null) {
    if (m.index > last) tokens.push(text.slice(last, m.index))
    const tok = m[0]
    if (tok.startsWith('`')) {
      tokens.push(<code key={key++} className="md-inline-code">{tok.slice(1, -1)}</code>)
    } else if (tok.startsWith('**')) {
      tokens.push(<strong key={key++}>{tok.slice(2, -2)}</strong>)
    } else if (tok.startsWith('*')) {
      tokens.push(<em key={key++}>{tok.slice(1, -1)}</em>)
    } else if (m[2] && m[3]) {
      tokens.push(
        <a key={key++} href={m[3]} target="_blank" rel="noopener noreferrer" className="md-link">
          {m[2]}
        </a>
      )
    }
    last = re.lastIndex
  }
  if (last < text.length) tokens.push(text.slice(last))
  return tokens
}

function CodeFence({ lang, code }: { lang: string; code: string }) {
  const [copied, setCopied] = useState(false)
  return (
    <div className="md-code-wrap">
      <div className="md-code-head">
        <span>{lang || 'text'}</span>
        <button
          type="button"
          className="md-copy-btn"
          onClick={() => {
            navigator.clipboard?.writeText(code)
            setCopied(true)
            setTimeout(() => setCopied(false), 1600)
          }}
        >
          {copied ? <><IconCheck size={12} /> 已复制</> : <><IconCopy size={12} /> 复制</>}
        </button>
      </div>
      <pre className="md-code-pre"><code>{code}</code></pre>
    </div>
  )
}

export function Markdown({ text }: { text: string }) {
  const parts = text.split(/(```[\s\S]*?```)/g)
  return (
    <div className="md-body">
      {parts.map((part, idx) => {
        if (part.startsWith('```') && part.endsWith('```')) {
          const inner = part.slice(3, -3)
          const nl = inner.indexOf('\n')
          const lang = nl >= 0 ? inner.slice(0, nl).trim() : ''
          const code = (nl >= 0 ? inner.slice(nl + 1) : inner).replace(/\n$/, '')
          return <CodeFence key={idx} lang={lang} code={code} />
        }
        const lines = part.split('\n')
        const blocks: React.ReactNode[] = []
        let listItems: string[] = []
        let listOrdered = false
        const flushList = (k: string) => {
          if (listItems.length === 0) return
          const Tag = listOrdered ? 'ol' : 'ul'
          blocks.push(
            <Tag key={k} className="md-list">
              {listItems.map((it, i) => <li key={i}>{renderInline(it)}</li>)}
            </Tag>
          )
          listItems = []
        }
        lines.forEach((rawLine, li) => {
          const line = rawLine.trimEnd()
          const ul = line.match(/^\s*[-*]\s+(.+)/)
          const ol = line.match(/^\s*\d+\.\s+(.+)/)
          if (ul) {
            if (listItems.length > 0 && listOrdered) flushList(`${idx}-l-${li}`)
            listOrdered = false
            listItems.push(ul[1])
            return
          }
          if (ol) {
            if (listItems.length > 0 && !listOrdered) flushList(`${idx}-l-${li}`)
            listOrdered = true
            listItems.push(ol[1])
            return
          }
          flushList(`${idx}-l-${li}`)
          if (!line.trim()) return
          const h = line.match(/^(#{1,4})\s+(.+)/)
          if (h) {
            const level = h[1].length
            blocks.push(<div key={`${idx}-h-${li}`} className={`md-h md-h${level}`}>{renderInline(h[2])}</div>)
            return
          }
          if (line.startsWith('> ')) {
            blocks.push(<blockquote key={`${idx}-q-${li}`} className="md-quote">{renderInline(line.slice(2))}</blockquote>)
            return
          }
          blocks.push(<p key={`${idx}-p-${li}`} className="md-p">{renderInline(line)}</p>)
        })
        flushList(`${idx}-end`)
        return <React.Fragment key={idx}>{blocks}</React.Fragment>
      })}
    </div>
  )
}
