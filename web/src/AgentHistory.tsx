import { useEffect, useRef, useState } from 'react'
import { NativeChat } from './NativeChat'
import { req } from './api'
import { Choice, choiceItems } from './Choice'
import { nativeSlot } from './nativeSession'
import type { Device } from './types'

type Meta = { Alias: string; Archived: boolean; Pinned: boolean }
type Item = { ID: string; Title: string; Project: string; Preview: string; Updated: number; Partial: boolean; Archived: boolean; ReadOnly: boolean; Meta: Meta }
type Page = { Items: Item[] | null; Messages: { Role: string; Text: string }[] | null; More: boolean; Limited: boolean; Start: number; DefaultRoot: string }
type Props = { canChat: boolean; device: Device; provider: string; label: string }
const title = (item: Item) => item.Meta.Alias || item.Title || item.Preview || '未命名会话'

export function AgentHistory({ device, provider, label, canChat }: Props) {
  const roots = device.allowed_roots || []
  const v2 = device.capabilities?.includes('agents.history.v2')
  const initial = roots.includes('*') ? v2 ? '*' : device.os === 'windows' ? 'C:\\' : '/' : roots[0] || ''
  const [scope, setScope] = useState(initial)
  const [directory, setDirectory] = useState(initial)
  const [work, setWork] = useState<string>()
  const [created, setCreated] = useState('')
  const [search, setSearch] = useState('')
  const [query, setQuery] = useState({ text: '', filter: 'all', offset: 0, revision: 0 })
  const [page, setPage] = useState<Page>()
  const [detail, setDetail] = useState<Page>()
  const [drawer, setDrawer] = useState(false)
  const [loading, setLoading] = useState(false)
  const [opening, setOpening] = useState('')
  const [error, setError] = useState('')
  const [run, setRun] = useState(false)
  const [draft, setDraft] = useState(0)
  const pending = useRef<AbortController | null>(null)
  const url = `/api/v1/devices/${encodeURIComponent(device.id)}/agents/history`
  const item = detail?.Items?.[0]
  const root = item?.Project ?? work?.trim() ?? (scope === '*' ? page?.DefaultRoot || '' : scope)
  const refresh = () => setQuery(q => ({ ...q, revision: q.revision + 1 }))

  useEffect(() => {
    if (!scope) return
    const controller = new AbortController()
    setLoading(true)
    setError('')
    req<Page>(url, { method: 'POST', signal: controller.signal, body: JSON.stringify({
      Provider: provider, Root: scope, Search: query.text, Filter: query.filter, Offset: query.offset,
    }) }).then(result => {
      if (!controller.signal.aborted) setPage(result)
    }).catch(e => { if (!controller.signal.aborted) setError(e.message) })
      .finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [url, scope, provider, query])
  useEffect(() => () => pending.current?.abort(), [])

  async function open(ID: string, offset?: number, Meta?: Meta) {
    pending.current?.abort()
    const controller = new AbortController()
    pending.current = controller
    setOpening(ID)
    setError('')
    try {
      const result = await req<Page>(url, { method: 'POST', signal: controller.signal, body: JSON.stringify({
        Provider: provider, Root: scope, ID, Offset: offset ?? 0, Latest: !!v2 && offset === undefined, Meta,
      }) })
      if (controller.signal.aborted) return
      if (!result.Items?.[0] || result.Items[0].ID !== ID) throw new Error('未找到该会话')
      if (Meta && detail) {
        setDetail({ ...detail, Items: result.Items })
        refresh()
      } else if (offset !== undefined && detail && v2) {
        const count = detail.Start - offset
        setDetail({ ...result, Messages: [...(result.Messages || []).slice(0, count), ...(detail.Messages || [])] })
      } else {
        setDetail({ ...result, Start: v2 ? result.Start : offset ?? 0 })
        if (offset === undefined) setDraft(n => n + 1)
        setCreated('')
        setDrawer(false)
      }
    } catch (e) { if (!controller.signal.aborted) setError((e as Error).message) }
    finally { if (pending.current === controller) setOpening('') }
  }

  function newChat() {
    pending.current?.abort()
    setOpening('')
    setDetail(undefined)
    setCreated('')
    setDrawer(false)
    setError('')
    setWork(root || undefined)
    const newSlot = nativeSlot({ device: device.id, provider, root, id: '' })
    if (!sessionStorage.getItem(newSlot)) setDraft(n => n + 1)
  }
  const readOnly = !canChat ? '当前设备缺少兼容的 CLI，仅可查看历史。可在「管理 Agent」中检查安装。'
    : item?.Partial ? '部分记录超长或格式异常，此会话仅供查看。'
    : item?.Archived || item?.ReadOnly ? '原生记录已归档或不支持恢复，仅供查看。' : ''
  const busy = run || !!opening
  return <>
    {drawer && <button className="native-mask" aria-label="关闭历史会话" onClick={() => setDrawer(false)} />}
    <aside className={`session-rail native-rail ${drawer ? 'open' : ''}`}>
      <button className="session-new-btn" disabled={run || !canChat} onClick={newChat}>＋ 新建会话</button>
      <form className="native-filters" onSubmit={e => {
        e.preventDefault()
        if (busy || !directory.trim()) return
        if (directory.trim() !== scope) {
          setScope(directory.trim()); setPage(undefined); setDetail(undefined); setWork(undefined); setCreated('')
        }
        setQuery({ ...query, text: search.trim(), offset: 0 })
      }}>
        <label>历史目录{initial === '*' && ' · * 表示全部授权目录'}
          <input className="input" list="history-roots" aria-label="历史目录" value={directory} onChange={e => setDirectory(e.target.value)} />
        </label>
        <datalist id="history-roots">{roots.map(v => <option key={v} value={v} />)}</datalist>
        <input className="input" placeholder="搜索标题、项目或摘要" maxLength={80} value={search} onChange={e => setSearch(e.target.value)} />
        <div className="row-between">
          <Choice label="归档状态" className="compact" value={query.filter} items={choiceItems({ all: '全部', active: '未归档', archived: '已归档' })}
            onChange={filter => setQuery({ ...query, offset: 0, filter })} />
          <button className="btn btn-sm" disabled={busy || !directory.trim()}>查询会话</button>
        </div>
      </form>
      <div className="row-between"><strong>历史会话</strong><button className="btn btn-ghost btn-sm" disabled={loading} onClick={refresh}>刷新</button></div>
      {loading && <small role="status">等待审批或读取中…</small>}
      {page?.Limited && <small>达到扫描上限，部分会话未列出。</small>}
      {error && <small role="alert">{error}</small>}
      <div className="session-list">
        {page && !page.Items?.length && <p className="muted">暂无匹配的会话</p>}
        {page?.Items?.map(s => <button key={s.ID} className={`native-item ${s.ID === (item?.ID || created) ? 'active' : ''}`}
          title={`${title(s)}\n${s.Project}\n${s.Preview}`} disabled={run} onClick={() => open(s.ID)}>
          <strong>{s.Meta.Pinned && '置顶 · '}{s.Meta.Archived && '已归档 · '}{title(s)}</strong>
          <span>{s.Project}</span><small>{opening === s.ID ? '读取中…' : s.Updated ? new Date(s.Updated).toLocaleString() : ''}</small>
        </button>)}
      </div>
      <div className="row-between">
        {query.offset > 0 && <button className="btn btn-sm" onClick={() => setQuery({ ...query, offset: query.offset - 20 })}>上一页</button>}
        {page?.More && <button className="btn btn-sm" onClick={() => setQuery({ ...query, offset: query.offset + 20 })}>下一页</button>}
      </div>
    </aside>
    <div className="console-main">
      <div className="native-bar">
        <button className="btn btn-sm mobile-only" onClick={() => setDrawer(true)}>历史会话</button>
        {item ? <>
          <strong className="native-device" title={item.Project}>{title(item)}</strong>
          <button className="btn btn-sm" disabled={busy} onClick={() => open(item.ID, undefined, { ...item.Meta, Pinned: !item.Meta.Pinned })}>{item.Meta.Pinned ? '取消置顶' : '置顶'}</button>
          <button className="btn btn-sm" disabled={busy} onClick={() => {
            const Alias = window.prompt('本站别名，留空恢复原标题', item.Meta.Alias)
            if (Alias !== null) void open(item.ID, undefined, { ...item.Meta, Alias })
          }}>重命名</button>
          <button className="btn btn-sm" disabled={busy} onClick={() => open(item.ID, undefined, { ...item.Meta, Archived: !item.Meta.Archived })}>{item.Meta.Archived ? '取消归档' : '归档'}</button>
        </> : <label className="native-work">工作目录<input className="input" disabled={busy || !!created} value={work ?? root} placeholder="输入设备上的绝对路径" onChange={e => setWork(e.target.value)} /></label>}
        <button className="btn btn-sm mobile-only" disabled={run || !canChat} onClick={newChat}>＋ 新建</button>
      </div>
      {error && <div role="alert" className="alert alert-err">{error}</div>}
      {opening && <div className="native-status">正在读取会话… <button className="btn btn-sm" onClick={() => { pending.current?.abort(); setOpening('') }}>取消</button></div>}
      <NativeChat key={JSON.stringify([item?.ID, root, draft])} device={device.id} provider={provider} label={label} root={root} id={item?.ID || ''}
        readOnly={readOnly} disabled={!!opening} history={detail?.Messages || []} start={detail?.Start || 0} onRunning={setRun} onComplete={refresh} onSession={setCreated}
        header={item && detail && <div className="native-history-head muted">
          <span>{item.Project}</span>
          {provider === 'antigravity' && <p>仅有官方摘要 · {item.Preview}</p>}
          {detail.Start > 0 && <button className="btn btn-sm" disabled={busy} onClick={() => open(item.ID, Math.max(0, detail.Start - 20))}>加载更早记录</button>}
          {!v2 && detail.More && <button className="btn btn-sm" disabled={busy} onClick={() => open(item.ID, detail.Start + 20)}>下一页消息</button>}
        </div>} />
    </div>
  </>
}
