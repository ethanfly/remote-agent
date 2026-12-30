import { useEffect, useRef, useState, type ReactNode } from 'react'
import { NativeChat } from './NativeChat'
import { req } from './api'
import { Choice, choiceItems } from './Choice'
import { IconArchive, IconChat, IconFolder, IconPencil, IconPin, IconPlus, IconRefresh, IconSearch } from './Icons'
import { collectWorkDirs, nativeSlot } from './nativeSession'
import type { Device } from './types'

type Meta = { Alias: string; Archived: boolean; Pinned: boolean }
type Item = { ID: string; Title: string; Project: string; Preview: string; Updated: number; Partial: boolean; Archived: boolean; ReadOnly: boolean; Meta: Meta }
type Page = { Items: Item[] | null; Messages: { Role: string; Text: string }[] | null; More: boolean; Limited: boolean; Start: number; DefaultRoot: string }
type Props = {
  canChat: boolean
  device: Device
  provider: string
  label: string
  requireLocal?: boolean
  probeLoading?: boolean
  probeError?: string
  leadingControls?: ReactNode
  trailingActions?: ReactNode
}

const title = (item: Item) => item.Meta.Alias || item.Title || item.Preview || '未命名会话'
const baseName = (path: string) => {
  const cleaned = path.replace(/[\\/]+$/, '')
  const parts = cleaned.split(/[\\/]/)
  return parts[parts.length - 1] || path
}
const formatShortTime = (ms: number) => {
  if (!ms) return ''
  const d = new Date(ms)
  const now = new Date()
  if (d.toDateString() === now.toDateString()) {
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  }
  return d.toLocaleDateString([], { month: '2-digit', day: '2-digit' })
}

export function AgentHistory({
  device, provider, label, canChat, requireLocal, probeLoading, probeError, leadingControls, trailingActions,
}: Props) {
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

  const readOnly = !canChat ? '当前设备缺少兼容的 CLI，仅可查看历史。可在「管理」中检查安装。'
    : item?.Partial ? '部分记录超长或格式异常，此会话仅供查看。'
    : item?.Archived || item?.ReadOnly ? '原生记录已归档或不支持恢复，仅供查看。' : ''
  const busy = run || !!opening
  const itemCount = page?.Items?.length || 0
  const combinedError = error || probeError || ''
  const workDirOptions = collectWorkDirs(roots, page?.DefaultRoot, (page?.Items || []).map(x => x.Project))

  return (
    <>
      {drawer && <button type="button" className="native-mask" aria-label="关闭历史会话" onClick={() => setDrawer(false)} />}
      <aside className={`session-rail native-rail ${drawer ? 'open' : ''}`}>
        <div className="session-rail-head">
          <button type="button" className="session-new-btn" disabled={run || !canChat} onClick={newChat}>
            <span className="session-new-btn-l"><IconPlus size={14} /> 新建对话</span>
          </button>
        </div>

        <form className="native-filters" onSubmit={e => {
          e.preventDefault()
          if (busy || !directory.trim()) return
          if (directory.trim() !== scope) {
            setScope(directory.trim()); setPage(undefined); setDetail(undefined); setWork(undefined); setCreated('')
          }
          setQuery({ ...query, text: search.trim(), offset: 0 })
        }}>
          <div className="native-search-field">
            <IconSearch size={13} />
            <input
              aria-label="搜索会话"
              placeholder="搜索标题、项目或摘要"
              maxLength={80}
              value={search}
              onChange={e => setSearch(e.target.value)}
            />
          </div>
          <div className="native-scope-row">
            <div className="native-dir-field" title={initial === '*' ? '* 表示全部授权目录' : '筛选历史会话目录'}>
              <IconFolder size={12} />
              <input
                list="history-roots"
                aria-label="历史目录"
                placeholder="历史目录"
                value={directory}
                onChange={e => setDirectory(e.target.value)}
              />
            </div>
            <datalist id="history-roots">{roots.map(v => <option key={v} value={v} />)}</datalist>
            <button type="submit" className="btn btn-sm native-query-btn" disabled={busy || !directory.trim()}>查询</button>
          </div>
        </form>

        <div className="native-list-head">
          <span className="side-section-label">历史会话 · {itemCount}</span>
          <div className="native-list-tools">
            <Choice
              label="归档状态"
              className="compact native-filter-choice"
              value={query.filter}
              items={choiceItems({ all: '全部', active: '未归档', archived: '已归档' })}
              onChange={filter => setQuery({ ...query, offset: 0, filter })}
            />
            <button type="button" className="icon-btn native-rail-refresh" disabled={loading} title="刷新会话列表" aria-label="刷新会话列表" onClick={refresh}>
              <IconRefresh size={13} className={loading ? 'spin' : undefined} />
            </button>
          </div>
        </div>

        {loading && <div className="native-rail-note" role="status">正在读取历史会话…</div>}
        {page?.Limited && <div className="native-rail-note">达到扫描上限，部分会话未列出。</div>}

        <div className="session-list">
          {page && !page.Items?.length && !loading && (
            <div className="muted native-rail-empty">暂无匹配的会话</div>
          )}
          {page?.Items?.map(s => {
            const active = s.ID === (item?.ID || created)
            return (
              <div key={s.ID} className={`session-item native-session-item ${active ? 'active' : ''}`}>
                <button
                  type="button"
                  className="session-item-btn native-item-btn"
                  title={`${title(s)}\n${s.Project}\n${s.Preview}`}
                  disabled={run}
                  onClick={() => open(s.ID)}
                >
                  {s.Meta.Pinned ? <IconPin size={13} /> : s.Meta.Archived ? <IconArchive size={13} /> : <IconChat size={13} />}
                  <span className="native-item-body">
                    <span className="session-item-title">{title(s)}</span>
                    <span className="native-item-meta">
                      <span>{baseName(s.Project)}</span>
                      {opening === s.ID ? <span>读取中…</span> : s.Updated > 0 && <span>{formatShortTime(s.Updated)}</span>}
                    </span>
                  </span>
                </button>
              </div>
            )
          })}
        </div>

        {(query.offset > 0 || page?.More) && (
          <div className="native-pager">
            <button type="button" className="btn btn-ghost btn-sm" disabled={query.offset <= 0} onClick={() => setQuery({ ...query, offset: Math.max(0, query.offset - 20) })}>上一页</button>
            <button type="button" className="btn btn-ghost btn-sm" disabled={!page?.More} onClick={() => setQuery({ ...query, offset: query.offset + 20 })}>下一页</button>
          </div>
        )}
      </aside>

      <div className="console-main">
        <div className="console-subbar native-subbar">
          <div className="session-controls">
            <button type="button" className="btn btn-sm mobile-only" onClick={() => setDrawer(true)}>
              <IconChat size={14} /> 会话
            </button>
            {leadingControls}
            {item && (
              <span className="native-current-title hide-mobile" title={`${title(item)}\n${item.Project}`}>
                {title(item)}
              </span>
            )}
          </div>

          <div className="session-actions">
            {item && (
              <div className="native-item-actions">
                <button
                  type="button"
                  className={`icon-btn native-subbar-icon ${item.Meta.Pinned ? 'is-active' : ''}`}
                  disabled={busy}
                  title={item.Meta.Pinned ? '取消置顶' : '置顶会话'}
                  aria-label={item.Meta.Pinned ? '取消置顶' : '置顶'}
                  onClick={() => open(item.ID, undefined, { ...item.Meta, Pinned: !item.Meta.Pinned })}
                >
                  <IconPin size={14} />
                </button>
                <button
                  type="button"
                  className="icon-btn native-subbar-icon"
                  disabled={busy}
                  title="重命名会话"
                  aria-label="重命名"
                  onClick={() => {
                    const Alias = window.prompt('本站别名，留空恢复原标题', item.Meta.Alias)
                    if (Alias !== null) void open(item.ID, undefined, { ...item.Meta, Alias })
                  }}
                >
                  <IconPencil size={13} />
                </button>
                <button
                  type="button"
                  className={`icon-btn native-subbar-icon ${item.Meta.Archived ? 'is-active' : ''}`}
                  disabled={busy}
                  title={item.Meta.Archived ? '取消归档' : '归档会话'}
                  aria-label={item.Meta.Archived ? '取消归档' : '归档'}
                  onClick={() => open(item.ID, undefined, { ...item.Meta, Archived: !item.Meta.Archived })}
                >
                  <IconArchive size={13} />
                </button>
              </div>
            )}
            {trailingActions}
            <button type="button" className="btn btn-sm mobile-only" disabled={run || !canChat} title="新建对话" aria-label="新建对话" onClick={newChat}>
              <IconPlus size={14} />
            </button>
          </div>
        </div>

        {(combinedError || probeLoading || opening) && (
          <div className="native-banner-wrap">
            {combinedError && <div role="alert" className="alert alert-err">{combinedError}</div>}
            {probeLoading && <div className="native-status" role="status">正在刷新设备 Agent 状态…</div>}
            {opening && (
              <div className="native-status" role="status">
                <span>正在读取会话…</span>
                <button type="button" className="btn btn-ghost btn-sm" onClick={() => { pending.current?.abort(); setOpening('') }}>取消</button>
              </div>
            )}
          </div>
        )}

        <NativeChat
          key={JSON.stringify([item?.ID, root, draft])}
          device={device.id}
          deviceName={device.name}
          deviceOnline={device.status === 'online'}
          provider={provider}
          label={label}
          root={root}
          id={item?.ID || ''}
          readOnly={readOnly}
          requireLocal={requireLocal}
          disabled={!!opening}
          workDir={item ? undefined : (work ?? root)}
          workDirOptions={item ? undefined : workDirOptions}
          workDirDisabled={busy || !!created}
          onWorkDirChange={setWork}
          history={detail?.Messages || []}
          start={detail?.Start || 0}
          onRunning={setRun}
          onComplete={refresh}
          onSession={setCreated}
          header={item && detail && (
            <div className="row-between muted native-history-head">
              <span className="mono native-history-path" title={item.Project}>{item.Project}</span>
              <span className="native-history-pager">
                {provider === 'antigravity' && <span className="native-summary-note">仅有官方摘要 · {item.Preview}</span>}
                <span className="native-mobile-item-actions mobile-only">
                  <button type="button" className="btn btn-ghost btn-sm" disabled={busy} onClick={() => open(item.ID, undefined, { ...item.Meta, Pinned: !item.Meta.Pinned })}>
                    <IconPin size={12} /> {item.Meta.Pinned ? '取消置顶' : '置顶'}
                  </button>
                  <button type="button" className="btn btn-ghost btn-sm" disabled={busy} onClick={() => {
                    const Alias = window.prompt('本站别名，留空恢复原标题', item.Meta.Alias)
                    if (Alias !== null) void open(item.ID, undefined, { ...item.Meta, Alias })
                  }}>
                    <IconPencil size={12} /> 重命名
                  </button>
                  <button type="button" className="btn btn-ghost btn-sm" disabled={busy} onClick={() => open(item.ID, undefined, { ...item.Meta, Archived: !item.Meta.Archived })}>
                    <IconArchive size={12} /> {item.Meta.Archived ? '取消归档' : '归档'}
                  </button>
                </span>
                {detail.Start > 0 && (
                  <button type="button" className="btn btn-sm" disabled={busy} onClick={() => open(item.ID, Math.max(0, detail.Start - 20))}>
                    加载更早记录
                  </button>
                )}
                {!v2 && detail.More && (
                  <button type="button" className="btn btn-sm" disabled={busy} onClick={() => open(item.ID, detail.Start + 20)}>
                    下一页消息
                  </button>
                )}
              </span>
            </div>
          )}
        />
      </div>
    </>
  )
}
