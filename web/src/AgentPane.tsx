import { useEffect, useRef, useState } from 'react'
import { req } from './api'
import { agents, projectName, promptBytes, readOnlyReason, sessionTitle, type AgentTab, type Meta, type Page, type TabUpdate } from './agentWorkspace'
import { IconArchive, IconCheck, IconPencil, IconPin, IconShield, IconX } from './Icons'
import { AgentMark } from './AgentMark'
import { NativeChat } from './NativeChat'
import type { Device } from './types'

type Props = {
  tab: AgentTab; device: Device; dirs: string[]; writable: boolean
  position: 'focused' | 'visible' | 'hidden'; right: boolean; focus: () => void
  change: (patch: TabUpdate) => void; changeRoot: (value: string) => void
  refresh: () => void; handoff?: (body: string) => void
}

export function AgentPane({ tab, device, dirs, writable, position, right, focus, change, changeRoot, refresh, handoff }: Props) {
  const { provider, session, root, item, running } = tab
  const v2 = device.capabilities?.includes('agents.history.v2')
  const [detail, setDetail] = useState<Page>()
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [alias, setAlias] = useState<string>()
  // A new conversation already has its live transcript when the CLI returns an ID.
  const openedFromHistory = useRef(!!session).current
  const pending = useRef<AbortController | null>(null)
  const readOnly = readOnlyReason(writable, item)
  const busy = loading || running
  const label = agents[provider]
  const waiting = running && /等待|确认|审批/.test(tab.status || '')

  async function load(offset?: number, meta?: Meta) {
    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    setError('')
    setLoading(true)
    try {
      const result = await req<Page>(`/api/v1/devices/${encodeURIComponent(device.id)}/agents/history`, {
        method: 'POST', signal: controller.signal, body: JSON.stringify({
          Provider: provider, Root: root, ID: session, Latest: !!v2 && offset === undefined, Offset: offset ?? 0, Meta: meta,
        }),
      })
      if (controller.signal.aborted) return
      const row = result.Items?.[0]
      if (!row || row.ID !== session || row.Project !== root) throw new Error('会话或项目已变更，请重新打开。')
      change({ item: row, title: sessionTitle(row) })
      if (meta) { setAlias(undefined); refresh() }
      else if (offset !== undefined && detail && v2) {
        const earlier = (result.Messages || []).slice(0, detail.Start - offset)
        setDetail({ ...result, Messages: [...earlier, ...(detail.Messages || [])] })
      } else setDetail({ ...result, Start: v2 ? result.Start : offset || 0 })
    } catch (e) {
      if (!controller.signal.aborted) setError((e as Error).message)
    } finally {
      if (pending.current === controller) { pending.current = null; setLoading(false) }
    }
  }

  useEffect(() => {
    if (openedFromHistory) void load()
    return () => pending.current?.abort()
  }, [])

  const tooLong = alias !== undefined && promptBytes(alias.trim()) > 160
  return <section className="agent-pane" data-position={position} data-right={right} aria-label={`${label} · ${tab.title}`}
    onPointerDownCapture={focus} onFocusCapture={focus}>
    <header className="agent-pane-head">
      <AgentMark provider={provider} />
      {item && alias !== undefined ? <form className="agent-rename" onSubmit={e => {
        e.preventDefault()
        if (!busy && !tooLong) void load(undefined, { ...item.Meta, Alias: alias.trim() })
      }} onKeyDown={e => {
        if (e.key === 'Escape' && !e.nativeEvent.isComposing) { e.preventDefault(); setAlias(undefined) }
      }}>
        <input autoFocus className="input" aria-label="会话别名" placeholder="本站别名，留空恢复原标题" maxLength={160}
          aria-invalid={tooLong} value={alias} disabled={busy} onFocus={e => e.target.select()} onChange={e => setAlias(e.target.value)} />
        <button type="submit" className="icon-btn" aria-label="保存别名" title="保存别名" disabled={busy || tooLong}><IconCheck size={16} /></button>
        <button type="button" className="icon-btn" aria-label="取消重命名" title="取消重命名" disabled={busy} onClick={() => setAlias(undefined)}><IconX size={15} /></button>
      </form> : <div className="agent-pane-titles">
        <strong title={tab.title}>{session ? tab.title : label}</strong>
        <small title={root}>{session ? `${label} / ` : ''}{projectName(root) || '选择工作目录'}</small>
      </div>}
      <span className={`agent-state${waiting ? ' waiting' : ''}`} title={tab.status || readOnly}>
        {waiting ? <IconShield size={13} /> : running ? <span className="session-spinner" /> : <i />}
        {waiting ? tab.status : running ? '运行中' : readOnly ? '只读' : session ? '可续聊' : '就绪'}
      </span>
      {item && alias === undefined && <div className="agent-meta">
        <button type="button" className="icon-btn" disabled={busy} aria-pressed={item.Meta.Pinned}
          aria-label={item.Meta.Pinned ? '取消置顶' : '置顶'} title={item.Meta.Pinned ? '取消置顶' : '置顶会话'}
          onClick={() => load(undefined, { ...item.Meta, Pinned: !item.Meta.Pinned })}><IconPin size={14} /></button>
        <button type="button" className="icon-btn" disabled={busy} aria-label="重命名" title="重命名会话"
          onClick={() => setAlias(item.Meta.Alias || '')}><IconPencil size={14} /></button>
        <button type="button" className="icon-btn" disabled={busy} aria-pressed={item.Meta.Archived}
          aria-label={item.Meta.Archived ? '取消归档' : '归档'} title={item.Meta.Archived ? '取消归档' : '归档会话'}
          onClick={() => load(undefined, { ...item.Meta, Archived: !item.Meta.Archived })}><IconArchive size={14} /></button>
      </div>}
    </header>
    {tooLong && <div className="agent-notice" role="alert">别名不能超过 160 字节，请缩短后保存。</div>}
    {loading && <div className="agent-notice" role="status">正在读取会话…<button className="btn btn-ghost btn-sm" onClick={() => pending.current?.abort()}>取消</button></div>}
    {error && <div className="agent-notice" role="alert">{error}</div>}
    {openedFromHistory && !detail ? !loading && <button className="btn agent-retry" onClick={() => load()}>重新读取会话</button> :
      <NativeChat device={device.id} deviceName={device.name} deviceOS={device.os} deviceOnline={device.status === 'online'}
        provider={provider} label={label} root={root} id={session} readOnly={readOnly}
        requireLocal={!!device.policy?.require_local_high_risk} disabled={loading}
        workDirOptions={session ? undefined : dirs} workDirDisabled={busy || !!session} onWorkDirChange={changeRoot} conflictingRoot={tab.conflictingRoot}
        prompt={tab.draft} setPrompt={draft => change({ draft })} handoff={handoff} visible={position !== 'hidden'}
        history={detail?.Messages || []} start={detail?.Start || 0}
        onRunning={(running, status) => change({ running, status })} onComplete={refresh}
        onSession={(id, title) => change({ session: id, title: session ? tab.title : title || '新会话' })}
        header={detail && <div className="row-between muted native-history-head">
          <span className="mono native-history-path" title={root}>{root}</span>
          <span className="native-history-pager">
            {provider === 'antigravity' && <span className="native-summary-note">仅有官方摘要 · {item?.Preview}</span>}
            {detail.Start > 0 && <button className="btn btn-sm" disabled={busy} onClick={() => load(Math.max(0, detail.Start - 20))}>加载更早记录</button>}
            {!v2 && detail.More && <button className="btn btn-sm" disabled={busy} onClick={() => load(detail.Start + 20)}>下一页消息</button>}
          </span>
        </div>} />}
  </section>
}
