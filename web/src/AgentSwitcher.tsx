import { useEffect, useRef, useState } from 'react'
import { AgentMark } from './AgentMark'
import { IconSearch, IconX } from './Icons'
import { agents, handoffDraft, sameDirectory, sessionTitle, type AgentCard, type AgentTab, type Item, type OpenTab } from './agentWorkspace'
import { filterSearchEntries, haystackOf, markParts, sortSearchEntries, type SearchableEntry } from './kettu/global-search'
import { queryWords } from './kettu/search-fold'

export type SwitchMode = { kind: 'switch' | 'split' } | { kind: 'handoff'; source: AgentTab; body: string }
type Entry = SearchableEntry & { provider: string; hint: string; badge: string; select: () => void }
type Props = {
  mode: SwitchMode; current: AgentTab; available: AgentCard[]; writable: (id: string) => boolean
  tabs: AgentTab[]; items: Item[]; open: (target: OpenTab) => void; close: () => void
  display: (key: number, beside: boolean) => void
}

export function AgentSwitcher({ mode, current, available, writable, tabs, items, open, display, close }: Props) {
  const dialog = useRef<HTMLDialogElement>(null)
  const input = useRef<HTMLInputElement>(null)
  const [search, setSearch] = useState('')
  const [index, setIndex] = useState(0)
  const beside = mode.kind !== 'switch'
  const title = mode.kind === 'handoff' ? '交给其他 Agent' : beside ? '并排打开' : '快速切换'
  const root = mode.kind === 'handoff' ? mode.source.root : current.root
  const entries: Entry[] = []
  function add(entry: Omit<Entry, 'haystack'>, extra = '') {
    entries.push({ ...entry, haystack: haystackOf(entry.title, entry.hint, entry.badge, agents[entry.provider], extra) })
  }
  if (mode.kind !== 'handoff') {
    for (const t of tabs) {
      if (t.key === current.key) continue
      add({ kind: 'session', provider: t.provider, title: t.title, hint: `${agents[t.provider]} · ${t.root}`,
        at: 0, badge: t.running ? '执行中' : t.draft ? '有草稿' : '已打开', select: () => display(t.key, beside) })
    }
  }
  for (const { id } of available) {
    const pending = tabs.find(t => t.provider === id && !t.session && !t.conflictingRoot && sameDirectory(t.root, root))
    if (mode.kind === 'handoff' ? !writable(id) || id === mode.source.provider || pending?.running : !!pending) continue
    add({ kind: 'action', provider: id, title: agents[id], at: 0, hint: root || '选择工作目录',
      badge: mode.kind === 'handoff' ? pending?.draft ? '追加到草稿' : '创建草稿' : writable(id) ? '新对话' : '查看历史',
      select: () => open({ provider: id, root, beside, draft: mode.kind === 'handoff' ? handoffDraft(mode.source.provider, mode.body) : undefined }),
    })
  }
  if (mode.kind !== 'handoff') {
    for (const item of items) {
      if (tabs.some(t => t.session === item.ID && t.provider === current.provider && t.root === item.Project)) continue
      add({ kind: 'session', provider: current.provider, title: sessionTitle(item), hint: item.Project,
        badge: item.Meta.Pinned ? '置顶' : '历史', at: item.Updated,
        select: () => open({ provider: current.provider, item, root: item.Project, beside }),
      }, item.Preview)
    }
  }
  const words = queryWords(search)
  const results = words.length ? sortSearchEntries(filterSearchEntries(entries, words), search, words) : entries
  const active = Math.min(index, results.length - 1)
  const highlight = (s: string) => markParts(s, words).map((p, i) => p.match ? <mark key={i}>{p.text}</mark> : p.text)
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    input.current?.focus()
    return () => el.close()
  }, [])
  useEffect(() => {
    dialog.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: 'nearest' })
  }, [active, search])
  function pick(entry?: Entry) {
    if (!entry) return
    close()
    entry.select()
  }
  return <dialog ref={dialog} className="agent-switcher" aria-label={title} onCancel={close}
    onClick={e => { if (e.target === dialog.current) close() }}>
    <div>
      <header><strong>{title}</strong><button className="icon-btn" aria-label="关闭" onClick={close}><IconX size={16} /></button></header>
      {mode.kind === 'handoff' && <section className="agent-transfer">
        <strong>{agents[mode.source.provider]} · {mode.source.title}</strong><p>{mode.body.slice(0, 220)}</p>
        仅将这段回复加入同目录的草稿。检查内容后，手动发送给目标 Agent。
      </section>}
      <label><IconSearch size={17} /><input ref={input} value={search} maxLength={100} role="combobox" aria-label={title}
        aria-expanded="true" aria-controls="agent-results" aria-activedescendant={active < 0 ? undefined : `agent-result-${active}`}
        placeholder={mode.kind === 'handoff' ? '搜索可对话的 Agent' : '搜索 Agent、已打开的标签或本页历史'}
        onChange={e => { setSearch(e.target.value); setIndex(0) }} onKeyDown={e => {
          if (e.nativeEvent.isComposing || !results.length) return
          if (e.key === 'Enter') { e.preventDefault(); pick(results[active]) }
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            e.preventDefault()
            setIndex((active + (e.key === 'ArrowDown' ? 1 : -1) + results.length) % results.length)
          }
        }} /></label>
      <div id="agent-results" role="listbox" aria-label={title}>
        {results.map((entry, i) => <button type="button" key={i} id={`agent-result-${i}`} role="option" tabIndex={-1}
          aria-selected={i === active} onClick={() => pick(entry)}>
          <AgentMark provider={entry.provider} /><span><strong>{highlight(entry.title)}</strong><small>{highlight(entry.hint)}</small></span>
          <small>{entry.badge}</small>
        </button>)}
        {!results.length && <p className="muted">{mode.kind === 'handoff' ? '暂无匹配的空闲 Agent' : '暂无匹配项'}</p>}
      </div>
      <footer>↑ ↓ 选择　 Enter 打开　 Esc 关闭</footer>
    </div>
  </dialog>
}
