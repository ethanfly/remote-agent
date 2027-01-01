import { useEffect, useRef, useState, type ReactNode } from 'react'
import { req } from './api'
import { AgentMark } from './AgentMark'
import { AgentPane } from './AgentPane'
import { AgentInspector } from './AgentInspector'
import { SourceLink } from './SourceLink'
import { useAgentRead } from './useAgentRead'
import { AgentSwitcher, type SwitchMode } from './AgentSwitcher'
import { Choice, choiceItems } from './Choice'
import { IconArchive, IconChat, IconChevron, IconFolder, IconMenu, IconPin, IconPlus, IconRefresh, IconSearch, IconSplit, IconX } from './Icons'
import { collectWorkDirs } from './nativeSession'
import { formatInboxTime } from './kettu/time-format'
import {
  agents, appendDraft, closeTab, focusTab, groupHistory, openTab, projectSession,
  readOnlyReason, sessionTitle, updateTab, workingPath, workspace, type AgentCard, type AgentTab, type OpenTab, type Page,
} from './agentWorkspace'
import type { ChatSession, Device } from './types'

type Props = {
  device: Device; sessions: ChatSession[]; initialProvider: string; available: AgentCard[]
  launch?: { provider: string }; hidden: boolean; probeLoading?: boolean; probeError?: string
  leadingControls: ReactNode; trailingActions: ReactNode
}

export function AgentHistory({ device, sessions, initialProvider, available, launch, hidden, probeLoading, probeError, leadingControls, trailingActions }: Props) {
  const roots = device.allowed_roots || []
  const v2 = device.capabilities?.includes('agents.history.v2')
  const initial = roots.includes('*') ? v2 ? '*' : device.os === 'windows' ? 'C:\\' : '/' : roots[0] || ''
  const [w, set] = useState(() => workspace(initialProvider, initial))
  const current = w.tabs.find(t => t.key === w.focus)!
  const provider = current.provider
  const writable = (id: string) => !!device.capabilities?.includes('agents.chat') && available.some(c => c.id === id && c.write)
  const [drawer, setDrawer] = useState(false)
  const [collapsed, collapse] = useState(false)
  const [folders, fold] = useState<string[]>([])
  const [switcher, showSwitcher] = useState<SwitchMode>()
  const [inspect, setInspect] = useState(false)
  const [scope, setScope] = useState(initial)
  const [directory, setDirectory] = useState(initial)
  const [search, setSearch] = useState('')
  const [query, setQuery] = useState({ text: '', filter: 'all', provider, offset: 0, revision: 0 })
  const offset = query.provider === provider ? query.offset : 0
  const pageKey = JSON.stringify([provider, scope, query.text, query.filter, offset])
  const [result, setResult] = useState<{ key: string; data: Page }>()
  const [home, setHome] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const url = `/api/v1/devices/${encodeURIComponent(device.id)}/agents/history`
  const page = result?.key === pageKey ? result.data : undefined
  const items = page?.Items || []
  const defaultDir = scope === '*' ? home : scope
  const dirs = collectWorkDirs(defaultDir ? [defaultDir, ...roots] : roots, defaultDir, items.map(x => x.Project))
  // Let live chats finish while the user is on the approvals page. Defer
  // their device history scan (which can itself require approval) until return.
  const pendingRefresh = useRef(false)
  const refresh = () => {
    if (hidden) { pendingRefresh.current = true; return }
    setQuery(q => ({ ...q, revision: q.revision + 1 }))
  }
  useEffect(() => {
    if (!hidden && pendingRefresh.current) {
      pendingRefresh.current = false
      refresh()
    }
  }, [hidden])
  const split = !!w.right && !inspect
  const activeTab = useRef<HTMLButtonElement>(null)

  useAgentRead(hidden, signal => {
    if (!scope) return
    setLoading(true)
    setError('')
    req<Page>(url, { method: 'POST', signal, body: JSON.stringify({
      Provider: provider, Root: scope, Search: query.text, Filter: query.filter, Offset: offset,
    }) }).then(data => {
      if (signal.aborted) return
      setResult({ key: pageKey, data })
      if (scope === '*' && !home && data.DefaultRoot && workingPath(data.DefaultRoot, device.os)) {
        setHome(data.DefaultRoot)
        set(prev => {
          let next = prev
          for (const t of prev.tabs) {
            if (t.root || t.conflictingRoot || t.session || prev.tabs.some(other => other.provider === t.provider && !other.session && other.root === data.DefaultRoot)) continue
            next = updateTab(next, t.key, { root: data.DefaultRoot })
          }
          return next
        })
      }
      set(prev => {
        let next = prev
        for (const t of prev.tabs) {
          if (t.provider !== provider || !t.session || t.item) continue
          const item = data.Items?.find(row => row.ID === t.session && row.Project === t.root)
          if (item) next = updateTab(next, t.key, { item, title: sessionTitle(item) })
        }
        return next
      })
    }).catch(e => { if (!signal.aborted) setError(e.message) })
      .finally(() => { if (!signal.aborted) setLoading(false) })
  }, [url, scope, provider, query, offset, pageKey, device.os])

  useEffect(() => {
    activeTab.current?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }, [w.focus, hidden])

  useEffect(() => {
    if (hidden) {
      setDrawer(false)
      showSwitcher(undefined)
      return
    }
    function shortcuts(e: KeyboardEvent) {
      if (e.defaultPrevented || e.isComposing || document.querySelector('dialog[open], .modal-mask, .sheet-panel')) return
      if (e.key === 'Escape') { setDrawer(false); setInspect(false) }
      if ((e.ctrlKey || e.metaKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        showSwitcher({ kind: 'switch' })
      }
    }
    window.addEventListener('keydown', shortcuts)
    return () => window.removeEventListener('keydown', shortcuts)
  }, [hidden])

  function display(key: number, beside = false) {
    setDrawer(false)
    setInspect(false)
    set(prev => focusTab(prev, key, beside))
  }

  function open(target: OpenTab) {
    setDrawer(false)
    setInspect(false)
    set(prev => openTab(prev, target))
  }

  function choose(id: string) {
    const existing = w.tabs.find(t => t.provider === id)
    if (existing) display(existing.key)
    else open({ provider: id, root: current.root || defaultDir })
  }

  useEffect(() => {
    if (launch) choose(launch.provider)
  }, [launch])

  function close(t: AgentTab) {
    if (t.running || (t.draft && !confirm(`关闭「${t.title}」并丢弃未发送的草稿？`))) return
    if (w.focus === t.key) setInspect(false)
    set(prev => closeTab(prev, t.key))
  }

  function newChat(root = current.root || defaultDir) { open({ provider, root }) }
  function changeRoot(tab: AgentTab, root: string) {
    setInspect(false)
    set(prev => updateTab(prev, tab.key, { root }))
  }

  const running = w.tabs.filter(t => t.running).length
  const canNew = writable(provider)
  const toggleRail = () => window.matchMedia('(max-width: 1023px)').matches ? setDrawer(true) : collapse(v => !v)
  return <>
    {drawer && <button type="button" className="native-mask" aria-label="关闭历史会话" onClick={() => setDrawer(false)} />}
    <aside className={`session-rail native-rail${drawer ? ' open' : ''}${collapsed ? ' collapsed' : ''}`} aria-label="Agent 会话导航">
      <div className="agent-rail-heading"><strong>Agent 中心</strong><button className="icon-btn mobile-only" aria-label="收起会话" onClick={() => setDrawer(false)}><IconX size={16} /></button></div>
      <Choice label="设备 Agent" className="native-provider-choice" value={provider} placeholder={agents[provider]}
        items={available.map(c => ({ value: c.id, label: agents[c.id], badge: writable(c.id) ? '可对话' : '只读',
          hint: c.version || (c.desktop ? '桌面版' : '本机记录'), icon: <AgentMark provider={c.id} />,
          running: w.tabs.some(t => t.provider === c.id && t.running),
        }))} onChange={choose} />
      <button type="button" className="agent-rail-command" disabled={!canNew} onClick={() => newChat()}><IconPlus size={16} />新建对话</button>
      <button type="button" className="agent-rail-command" onClick={() => showSwitcher({ kind: 'switch' })}>
        <IconSearch size={15} />快速切换 <kbd>Ctrl K</kbd>
      </button>
      <form className="native-filters" onSubmit={e => {
        e.preventDefault()
        if (!directory.trim()) return
        setScope(directory.trim())
        setQuery({ ...query, text: search.trim(), offset: 0 })
      }}>
        <div className="native-search-field">
          <IconSearch size={13} />
          <input type="search" aria-label="搜索会话" placeholder="搜索标题、项目或摘要" maxLength={80} value={search}
            onChange={e => { setSearch(e.target.value); if (!e.target.value && query.text) setQuery({ ...query, text: '', offset: 0 }) }} />
        </div>
        <div className="native-scope-row">
          <div className="native-dir-field" title={initial === '*' ? '* 表示全部授权目录' : '筛选历史会话目录'}>
            <IconFolder size={12} />
            <input list="history-roots" aria-label="历史目录" placeholder="历史目录" value={directory} onChange={e => setDirectory(e.target.value)} />
          </div>
          <datalist id="history-roots">{Array.from(new Set([...roots, ...dirs])).map(v => <option key={v} value={v} />)}</datalist>
          <button type="submit" className="btn btn-sm native-query-btn" disabled={!directory.trim()}>查询</button>
        </div>
      </form>
      <div className="native-list-head">
        <span className="side-section-label">历史会话 · {items.length}</span>
        <div className="native-list-tools">
          <Choice label="归档状态" className="compact native-filter-choice" value={query.filter}
            items={choiceItems({ all: '全部', active: '未归档', archived: '已归档' })} onChange={filter => setQuery({ ...query, offset: 0, filter })} />
          <button type="button" className="icon-btn native-rail-refresh" disabled={loading} title="刷新会话列表" aria-label="刷新会话列表" onClick={refresh}>
            <IconRefresh size={13} className={loading ? 'spin' : undefined} />
          </button>
        </div>
      </div>
      {loading && !page && <div className="native-rail-note" role="status">正在读取历史会话…</div>}
      {page?.Limited && <div className="native-rail-note">达到扫描上限，部分会话未列出。</div>}
      {error && <div className="native-rail-note" role="alert">{error}</div>}
      <div className="session-list">
        {page && !items.length && !loading && <div className="muted native-rail-empty">暂无匹配的会话</div>}
        {groupHistory(items).map(group => {
          const id = JSON.stringify([provider, group.path])
          const expanded = !folders.includes(id)
          return <div className="agent-group" key={id}>
            <div className="agent-group-head">
              <button type="button" aria-expanded={expanded} data-pinned={group.path === null} title={group.path || group.name}
                onClick={() => fold(prev => expanded ? [...prev, id] : prev.filter(f => f !== id))}>
                <IconChevron size={12} />{group.path === null ? <IconPin size={14} /> : <IconFolder size={15} />}
                <span>{group.name}</span><small>{group.items.length}</small>
              </button>
              {canNew && group.path && <button type="button" className="icon-btn" title={`在 ${group.path} 新建对话`} onClick={() => newChat(group.path!)}><IconPlus size={14} /></button>}
            </div>
            {expanded && group.items.map(s => {
              const opened = w.tabs.find(t => t.provider === provider && t.session === s.ID && t.root === s.Project)
              return <div key={s.ID} className={`session-item native-session-item ${opened?.key === w.focus ? 'active' : ''}`}>
                <button type="button" className="session-item-btn native-item-btn" title={`${sessionTitle(s)}\n${s.Project}\n${s.Preview}`}
                  onClick={() => open({ provider, root: s.Project, item: s })}>
                  {opened?.running ? <span className="session-spinner" aria-label="执行中" /> : s.Meta.Archived ? <IconArchive size={13} /> : <IconChat size={13} />}
                  <span className="session-item-title">{sessionTitle(s)}</span>
                  <small>{opened?.draft ? '草稿' : formatInboxTime(s.Updated, 'zh-CN')}</small>
                </button>
                {opened?.key !== w.focus && <button type="button" className="icon-btn agent-side-open" title="并排打开" aria-label={`并排打开 ${sessionTitle(s)}`}
                  onClick={() => open({ provider, root: s.Project, item: s, beside: true })}><IconSplit size={13} /></button>}
              </div>
            })}
          </div>
        })}
      </div>
      {(offset > 0 || page?.More) && <div className="native-pager">
        <button type="button" className="btn btn-ghost btn-sm" disabled={offset <= 0 || loading} onClick={() => setQuery({ ...query, provider, offset: Math.max(0, offset - 20) })}>上一页</button>
        <button type="button" className="btn btn-ghost btn-sm" disabled={!page?.More || loading} onClick={() => setQuery({ ...query, provider, offset: offset + 20 })}>下一页</button>
      </div>}
      <div className="agent-rail-foot">{leadingControls}<SourceLink /><span>{running > 0 ? `${running} 个运行中` : `${w.tabs.length} 个已打开`}</span></div>
    </aside>

    <section className="agent-desk">
      <header className="agent-toolbar">
        <button className="icon-btn" type="button" title="会话列表" aria-label="会话列表" onClick={toggleRail}><IconMenu size={16} /></button>
        <nav aria-label="打开的会话" className="agent-tab-list">
          {w.tabs.map(t => <div key={t.key} className="agent-tab" data-selected={t.key === w.focus}>
            <button type="button" title={`${agents[t.provider]} · ${t.title}\n${t.root}`} ref={t.key === w.focus ? activeTab : undefined}
              aria-current={t.key === w.focus ? 'page' : undefined} onClick={() => display(t.key)}>
              {t.running ? <span className="session-spinner" aria-label="执行中" /> : <AgentMark provider={t.provider} />}
              <span>{t.title === '新对话' ? agents[t.provider] : t.title}</span>
              {t.draft && <i title="未发送的草稿" />}
            </button>
            <button type="button" className="icon-btn" disabled={t.running} title={t.running ? '请先停止或等待执行完成' : '关闭会话标签'} aria-label={`关闭 ${t.title}`} onClick={() => close(t)}><IconX size={12} /></button>
          </div>)}
        </nav>
        <button type="button" className="icon-btn" title="切换或新建会话 (Ctrl K)" aria-label="切换或新建会话" onClick={() => showSwitcher({ kind: 'switch' })}><IconPlus size={16} /></button>
        <button type="button" className="btn btn-ghost btn-sm agent-split" aria-label={split ? '结束分屏' : '并排对话'} title={split ? '结束分屏' : '并排对话'} aria-pressed={split}
          onClick={() => split ? set(prev => ({ ...prev, left: prev.focus, right: undefined })) : showSwitcher({ kind: 'split' })}>
          <IconSplit size={16} /><span>{split ? '单栏' : '并排'}</span>
        </button>
        <button type="button" className="btn btn-ghost btn-sm" title="项目文件与 Git" aria-label="项目文件与 Git" aria-pressed={inspect}
          disabled={!workingPath(current.root, device.os)} onClick={() => setInspect(!inspect)}><IconFolder size={15} /><span className="hide-mobile">文件</span></button>
        {trailingActions}
      </header>
      {(w.notice || probeError || probeLoading) && <div className="agent-notice" role="status">
        <span>{w.notice || probeError || '正在刷新设备 Agent 状态…'}</span>
        {w.notice && <button type="button" className="icon-btn" aria-label="关闭提示" onClick={() => set(prev => ({ ...prev, notice: undefined }))}><IconX size={13} /></button>}
      </div>}
      <div className={`agent-panes${split ? ' split' : ''}`}>
        {w.tabs.map(t => <AgentPane key={t.key} tab={t} device={device} dirs={dirs} writable={writable(t.provider)}
          position={hidden ? 'hidden' : t.key === w.focus ? 'focused' : split && (t.key === w.left || t.key === w.right) ? 'visible' : 'hidden'}
          right={split && t.key === w.right} focus={() => { if (t.key !== w.focus) display(t.key) }}
          change={patch => set(prev => updateTab(prev, t.key, patch))} changeRoot={value => changeRoot(t, value)}
          refresh={() => { if (t.provider === provider) refresh() }}
          handoff={workingPath(t.root, device.os) && available.some(c => c.id !== t.provider && writable(c.id)) ? body => showSwitcher({ kind: 'handoff', source: t, body }) : undefined} />)}
        {inspect && <AgentInspector key={`${current.key}:${current.root}`} device={device} root={current.root} hidden={hidden}
          session={projectSession(device, current.root, sessions)} close={() => setInspect(false)}
          insert={!readOnlyReason(writable(provider), current.item) && !current.running ? text => {
            set(prev => updateTab(prev, current.key, { draft: appendDraft(current.draft, text) }))
            setInspect(false)
          } : undefined} />}
      </div>
    </section>
    {switcher && <AgentSwitcher mode={switcher} available={available} writable={writable} current={current} tabs={w.tabs}
      items={items} open={open} display={display} close={() => showSwitcher(undefined)} />}
  </>
}
