import React, { useState } from 'react'
import { IconCheck, IconCopy } from './Icons'
import { matchMarkdownImageAt, matchMarkdownLinkAt } from './deviceFiles'
import { RemoteInlineRef } from './RemoteFileCards'

type Align = 'left' | 'center' | 'right' | undefined

function safeURL(raw: string): string | null {
  const s = raw.trim()
  if (/^(https?:\/\/|mailto:)/i.test(s)) return s
  return null
}

function unescapeMD(text: string): string {
  return text.replace(/\\([\\`*_{}[\]()#+\-.!|>~<])/g, '$1')
}

function renderInline(text: string, keyPrefix = 'i'): React.ReactNode[] {
  const out: React.ReactNode[] = []
  let i = 0
  let buf = ''
  let k = 0

  const flush = () => {
    if (buf) {
      out.push(buf)
      buf = ''
    }
  }

  while (i < text.length) {
    const ch = text[i]

    // 1. Backslash escape (e.g. \*, \_, \|, \<br>)
    if (ch === '\\' && i + 1 < text.length) {
      const next = text[i + 1]
      if (/[\\`*_{}[\]()#+\-.!|>~<]/.test(next)) {
        buf += next
        i += 2
        continue
      }
    }

    // 2. Inline HTML <br> / <br/> / <br /> (common in GFM table cells)
    if (ch === '<') {
      const brMatch = text.slice(i).match(/^<br\s*\/?>/i)
      if (brMatch) {
        flush()
        out.push(<br key={`${keyPrefix}-br-${k++}`} />)
        i += brMatch[0].length
        continue
      }
    }

    // 3. Inline code (`...` or ``...``)
    if (ch === '`') {
      let tickLen = 0
      while (i + tickLen < text.length && text[i + tickLen] === '`') tickLen++
      const delim = '`'.repeat(tickLen)
      const closeIdx = text.indexOf(delim, i + tickLen)
      if (closeIdx > i + tickLen) {
        flush()
        let inner = text.slice(i + tickLen, closeIdx)
        if (tickLen > 1 && inner.startsWith(' ') && inner.endsWith(' ') && inner.length >= 2) {
          inner = inner.slice(1, -1)
        }
        out.push(
          <code key={`${keyPrefix}-c-${k++}`} className="md-inline-code">
            {inner}
          </code>
        )
        i = closeIdx + tickLen
        continue
      }
      buf += delim
      i += tickLen
      continue
    }

    // 4. Images ![alt](url) — remote device/sandbox paths render preview cards
    if (ch === '!' && text[i + 1] === '[') {
      const im = matchMarkdownImageAt(text.slice(i))
      if (im) {
        const href = safeURL(im.dest)
        flush()
        if (href) {
          out.push(
            <img
              key={`${keyPrefix}-img-${k++}`}
              src={href}
              alt={unescapeMD(im.alt)}
              className="md-img"
              loading="lazy"
            />
          )
        } else {
          out.push(
            <RemoteInlineRef
              key={`${keyPrefix}-rimg-${k++}`}
              raw={im.dest}
              label={unescapeMD(im.alt)}
              isImageMarkdown
              fallback={im.alt || im.dest}
            />
          )
        }
        i += im.length
        continue
      }
    }

    // 5. Links [label](url) — remote device/sandbox paths render file chips
    if (ch === '[') {
      const lm = matchMarkdownLinkAt(text.slice(i))
      if (lm) {
        const href = safeURL(lm.dest)
        flush()
        if (href) {
          out.push(
            <a
              key={`${keyPrefix}-a-${k++}`}
              href={href}
              target="_blank"
              rel="noopener noreferrer"
              className="md-link"
            >
              {renderInline(lm.label, `${keyPrefix}-al-${k}`)}
            </a>
          )
        } else {
          out.push(
            <RemoteInlineRef
              key={`${keyPrefix}-ra-${k++}`}
              raw={lm.dest}
              label={unescapeMD(lm.label)}
              isImageMarkdown={false}
              fallback={lm.label}
            />
          )
        }
        i += lm.length
        continue
      }
    }

    // 6. Bare URL autolink
    if ((ch === 'h' || ch === 'H') && /^https?:\/\//i.test(text.slice(i))) {
      const prev = i > 0 ? text[i - 1] : ''
      if (!prev || /[\s([<，。：；、]/.test(prev)) {
        const m = text.slice(i).match(/^https?:\/\/[^\s<>()[\]"'`，。；：、]+/)
        if (m) {
          const url = m[0].replace(/[.,;:!?]+$/, '')
          flush()
          out.push(
            <a
              key={`${keyPrefix}-u-${k++}`}
              href={url}
              target="_blank"
              rel="noopener noreferrer"
              className="md-link"
            >
              {url}
            </a>
          )
          i += url.length
          continue
        }
      }
    }

    // 7. Strong + Em ***...***
    if (text.startsWith('***', i)) {
      const end = findClosing(text, '***', i + 3)
      if (end > i + 3) {
        flush()
        out.push(
          <strong key={`${keyPrefix}-se-${k++}`}>
            <em>{renderInline(text.slice(i + 3, end), `${keyPrefix}-sei-${k}`)}</em>
          </strong>
        )
        i = end + 3
        continue
      }
    }

    // 8. Strong **...** or __...__
    if (text.startsWith('**', i) || text.startsWith('__', i)) {
      const marker = text.slice(i, i + 2)
      const end = findClosing(text, marker, i + 2)
      if (end > i + 2 && (marker === '**' || isWordBoundary(text, i, end + 2))) {
        flush()
        out.push(
          <strong key={`${keyPrefix}-b-${k++}`}>
            {renderInline(text.slice(i + 2, end), `${keyPrefix}-bi-${k}`)}
          </strong>
        )
        i = end + 2
        continue
      }
    }

    // 9. Strikethrough ~~...~~
    if (text.startsWith('~~', i)) {
      const end = findClosing(text, '~~', i + 2)
      if (end > i + 2) {
        flush()
        out.push(
          <del key={`${keyPrefix}-d-${k++}`} className="md-del">
            {renderInline(text.slice(i + 2, end), `${keyPrefix}-di-${k}`)}
          </del>
        )
        i = end + 2
        continue
      }
    }

    // 10. Emphasis *...* or _..._
    if ((ch === '*' || ch === '_') && text[i + 1] !== ' ' && text[i + 1] !== ch) {
      const end = findClosingSingle(text, ch, i + 1)
      if (end > i + 1 && (ch === '*' || isWordBoundary(text, i, end + 1))) {
        flush()
        out.push(
          <em key={`${keyPrefix}-e-${k++}`}>
            {renderInline(text.slice(i + 1, end), `${keyPrefix}-ei-${k}`)}
          </em>
        )
        i = end + 1
        continue
      }
    }

    buf += ch
    i++
  }

  flush()
  return out
}

function isWordBoundary(text: string, start: number, end: number): boolean {
  const before = start > 0 ? text[start - 1] : ''
  const after = end < text.length ? text[end] : ''
  return !/[a-zA-Z0-9]/.test(before) && !/[a-zA-Z0-9]/.test(after)
}

function findClosing(text: string, marker: string, from: number): number {
  let idx = from
  while (idx < text.length) {
    const pos = text.indexOf(marker, idx)
    if (pos < 0) return -1
    if (pos > 0 && text[pos - 1] === '\\') {
      idx = pos + 1
      continue
    }
    // Avoid closing on empty whitespace edge for ** foo **
    if (text[pos - 1] === ' ' && pos === from) {
      idx = pos + 1
      continue
    }
    return pos
  }
  return -1
}

function findClosingSingle(text: string, ch: string, from: number): number {
  let idx = from
  while (idx < text.length) {
    const c = text[idx]
    if (c === '\\') {
      idx += 2
      continue
    }
    if (c === '`') {
      const close = text.indexOf('`', idx + 1)
      if (close > idx) {
        idx = close + 1
        continue
      }
    }
    if (c === ch && text[idx - 1] !== ' ' && text[idx + 1] !== ch) {
      return idx
    }
    idx++
  }
  return -1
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
          {copied ? (
            <>
              <IconCheck size={12} /> 已复制
            </>
          ) : (
            <>
              <IconCopy size={12} /> 复制
            </>
          )}
        </button>
      </div>
      <pre className="md-code-pre">
        <code>{code}</code>
      </pre>
    </div>
  )
}

function splitTableRow(line: string): string[] {
  let s = line.trim()
  if (s.startsWith('|')) s = s.slice(1)
  if (s.endsWith('|') && !s.endsWith('\\|')) s = s.slice(0, -1)
  const cells: string[] = []
  let cur = ''
  let inCode = false
  for (let i = 0; i < s.length; i++) {
    const ch = s[i]
    if (ch === '\\' && i + 1 < s.length && s[i + 1] === '|') {
      cur += '|'
      i++
      continue
    }
    if (ch === '`') {
      inCode = !inCode
      cur += ch
      continue
    }
    if (ch === '|' && !inCode) {
      cells.push(cur.trim())
      cur = ''
      continue
    }
    cur += ch
  }
  cells.push(cur.trim())
  return cells
}

function parseTableSeparator(line: string): Align[] | null {
  const trimmed = line.trim()
  if (!trimmed.includes('|') && !trimmed.includes('-')) return null
  const cells = splitTableRow(trimmed)
  if (cells.length === 0) return null
  const aligns: Align[] = []
  for (const c of cells) {
    if (!/^:?-{2,}:?$/.test(c.replace(/\s+/g, ''))) {
      return null
    }
    const clean = c.replace(/\s+/g, '')
    if (clean.startsWith(':') && clean.endsWith(':')) aligns.push('center')
    else if (clean.endsWith(':')) aligns.push('right')
    else if (clean.startsWith(':')) aligns.push('left')
    else aligns.push(undefined)
  }
  return aligns
}

type ListNode = {
  ordered: boolean
  start: number
  items: Array<{
    text: string
    task?: boolean
    children: ListNode[]
  }>
}

function listIndent(line: string): number {
  let n = 0
  for (const ch of line) {
    if (ch === ' ') n++
    else if (ch === '\t') n += 2
    else break
  }
  return n
}

function matchListItem(line: string): { indent: number; ordered: boolean; start: number; text: string; task?: boolean } | null {
  const indent = listIndent(line)
  const rest = line.slice(line.search(/\S|$/))
  const ul = rest.match(/^[-*+]\s+(.*)$/)
  if (ul) {
    const task = ul[1].match(/^\[([ xX])\]\s*(.*)$/)
    if (task) {
      return { indent, ordered: false, start: 1, task: task[1].toLowerCase() === 'x', text: task[2] }
    }
    return { indent, ordered: false, start: 1, text: ul[1] }
  }
  const ol = rest.match(/^(\d+)[.)]\s+(.*)$/)
  if (ol) {
    return { indent, ordered: true, start: parseInt(ol[1], 10) || 1, text: ol[2] }
  }
  return null
}

function renderListNode(node: ListNode, key: string): React.ReactNode {
  const Tag = node.ordered ? 'ol' : 'ul'
  const startProps = node.ordered && node.start !== 1 ? { start: node.start } : {}
  return (
    <Tag key={key} className={`md-list ${node.ordered ? 'md-ol' : 'md-ul'}`} {...startProps}>
      {node.items.map((it, idx) => (
        <li key={idx} className={it.task !== undefined ? 'md-task-item' : undefined}>
          {it.task !== undefined && (
            <input type="checkbox" checked={it.task} readOnly className="md-task-check" />
          )}
          <span>{renderInline(it.text, `${key}-${idx}`)}</span>
          {it.children.map((child, ci) => renderListNode(child, `${key}-${idx}-c${ci}`))}
        </li>
      ))}
    </Tag>
  )
}

function renderBlocks(lines: string[], keyPrefix: string): React.ReactNode[] {
  const blocks: React.ReactNode[] = []
  let i = 0
  let bk = 0

  while (i < lines.length) {
    const rawLine = lines[i]
    const trimmed = rawLine.trim()

    if (!trimmed) {
      i++
      continue
    }

    // 1. Fenced code block (handles unclosed trailing fences during streaming)
    const fenceMatch = rawLine.match(/^\s*(`{3,}|~{3,})(.*)$/)
    if (fenceMatch) {
      const marker = fenceMatch[1]
      const fenceChar = marker[0]
      const fenceLen = marker.length
      const lang = fenceMatch[2].trim().split(/\s+/)[0] || ''
      const codeLines: string[] = []
      i++
      const closeRe = new RegExp(`^\\s*${fenceChar}{${fenceLen},}\\s*$`)
      while (i < lines.length && !closeRe.test(lines[i])) {
        codeLines.push(lines[i])
        i++
      }
      if (i < lines.length) i++ // consume closing fence
      blocks.push(<CodeFence key={`${keyPrefix}-cf-${bk++}`} lang={lang} code={codeLines.join('\n')} />)
      continue
    }

    // 2. Horizontal rule
    if (/^\s*([-*_])(?:\s*\1){2,}\s*$/.test(rawLine)) {
      blocks.push(<hr key={`${keyPrefix}-hr-${bk++}`} className="md-hr" />)
      i++
      continue
    }

    // 3. ATX Heading (# - ######)
    const hMatch = trimmed.match(/^(#{1,6})\s+(.+?)\s*#*\s*$/)
    if (hMatch) {
      const level = hMatch[1].length
      blocks.push(
        <div key={`${keyPrefix}-h-${bk++}`} className={`md-h md-h${level}`}>
          {renderInline(hMatch[2], `${keyPrefix}-hi-${bk}`)}
        </div>
      )
      i++
      continue
    }

    // 4. GFM Table (header row + separator row)
    if (rawLine.includes('|') && i + 1 < lines.length) {
      const aligns = parseTableSeparator(lines[i + 1])
      if (aligns) {
        const headers = splitTableRow(rawLine)
        i += 2
        const rows: string[][] = []
        while (i < lines.length) {
          const rLine = lines[i]
          if (!rLine.trim() || !rLine.includes('|')) break
          if (/^\s*(`{3,}|~{3,})/.test(rLine)) break
          rows.push(splitTableRow(rLine))
          i++
        }
        const colCount = Math.max(aligns.length, headers.length)
        const tableKey = `${keyPrefix}-tbl-${bk++}`
        blocks.push(
          <div key={tableKey} className="md-table-wrap">
            <table className="md-table">
              <thead>
                <tr>
                  {Array.from({ length: colCount }).map((_, ci) => (
                    <th key={ci} style={aligns[ci] ? { textAlign: aligns[ci] } : undefined}>
                      {renderInline(headers[ci] ?? '', `${tableKey}-th-${ci}`)}
                    </th>
                  ))}
                </tr>
              </thead>
              <tbody>
                {rows.map((row, ri) => (
                  <tr key={ri}>
                    {Array.from({ length: colCount }).map((_, ci) => (
                      <td key={ci} style={aligns[ci] ? { textAlign: aligns[ci] } : undefined}>
                        {renderInline(row[ci] ?? '', `${tableKey}-r${ri}-c${ci}`)}
                      </td>
                    ))}
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )
        continue
      }
    }

    // 5. Blockquote (multi-line, recursive block parsing)
    if (/^\s*>\s?/.test(rawLine)) {
      const qLines: string[] = []
      while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
        qLines.push(lines[i].replace(/^\s*>\s?/, ''))
        i++
      }
      blocks.push(
        <blockquote key={`${keyPrefix}-q-${bk++}`} className="md-quote">
          {renderBlocks(qLines, `${keyPrefix}-qi-${bk}`)}
        </blockquote>
      )
      continue
    }

    // 6. Nested lists (ul / ol / task lists)
    const firstList = matchListItem(rawLine)
    if (firstList) {
      const stack: Array<{ indent: number; node: ListNode }> = []
      const rootNodes: ListNode[] = []

      while (i < lines.length) {
        const cur = lines[i]
        if (!cur.trim()) {
          // Look ahead: stay in list only if next non-empty line is also a list item
          let next = i + 1
          while (next < lines.length && !lines[next].trim()) next++
          if (next < lines.length && matchListItem(lines[next])) {
            i = next
            continue
          }
          break
        }
        const m = matchListItem(cur)
        if (!m) {
          // Continuation line indented beneath current list item
          if (stack.length > 0 && listIndent(cur) > stack[stack.length - 1].indent) {
            const top = stack[stack.length - 1].node
            const lastItem = top.items[top.items.length - 1]
            if (lastItem) {
              lastItem.text += '\n' + cur.trim()
              i++
              continue
            }
          }
          break
        }

        while (stack.length > 0 && m.indent < stack[stack.length - 1].indent) {
          stack.pop()
        }

        if (stack.length === 0) {
          const node: ListNode = { ordered: m.ordered, start: m.start, items: [] }
          rootNodes.push(node)
          stack.push({ indent: m.indent, node })
        } else if (m.indent > stack[stack.length - 1].indent) {
          const parentNode = stack[stack.length - 1].node
          const parentItem = parentNode.items[parentNode.items.length - 1]
          const child: ListNode = { ordered: m.ordered, start: m.start, items: [] }
          if (parentItem) parentItem.children.push(child)
          else rootNodes.push(child)
          stack.push({ indent: m.indent, node: child })
        } else if (m.ordered !== stack[stack.length - 1].node.ordered) {
          stack.pop()
          const node: ListNode = { ordered: m.ordered, start: m.start, items: [] }
          if (stack.length > 0) {
            const pItem = stack[stack.length - 1].node.items[stack[stack.length - 1].node.items.length - 1]
            if (pItem) pItem.children.push(node)
            else rootNodes.push(node)
          } else {
            rootNodes.push(node)
          }
          stack.push({ indent: m.indent, node })
        }

        stack[stack.length - 1].node.items.push({
          text: m.text,
          task: m.task,
          children: [],
        })
        i++
      }

      rootNodes.forEach((rn, rIdx) => {
        blocks.push(renderListNode(rn, `${keyPrefix}-l-${bk++}-${rIdx}`))
      })
      continue
    }

    // 7. Paragraph (merge consecutive non-block lines)
    const pLines: string[] = [rawLine.trimEnd()]
    i++
    while (i < lines.length) {
      const next = lines[i]
      if (!next.trim()) break
      if (/^\s*(`{3,}|~{3,})/.test(next)) break
      if (/^\s*([-*_])(?:\s*\1){2,}\s*$/.test(next)) break
      if (/^\s*#{1,6}\s+/.test(next)) break
      if (/^\s*>\s?/.test(next)) break
      if (matchListItem(next)) break
      if (next.includes('|') && i + 1 < lines.length && parseTableSeparator(lines[i + 1])) break
      pLines.push(next.trimEnd())
      i++
    }
    const pKey = `${keyPrefix}-p-${bk++}`
    blocks.push(
      <div key={pKey} className="md-p">
        {pLines.map((pl, pi) => (
          <React.Fragment key={pi}>
            {pi > 0 && <br />}
            {renderInline(pl.replace(/\s{2,}$/, ''), `${pKey}-${pi}`)}
          </React.Fragment>
        ))}
      </div>
    )
  }

  return blocks
}

export function Markdown({ text }: { text: string }) {
  const normalized = (text || '').replace(/\r\n/g, '\n')
  return <div className="md-body">{renderBlocks(normalized.split('\n'), 'md')}</div>
}
