import { useEffect, useState } from 'react'
import { NativeChat } from './NativeChat'
import { req } from './api'

type Meta = { Alias: string; Archived: boolean; Pinned: boolean }
type Item = { ID: string; Title: string; Project: string; Preview: string; Updated: number; Partial: boolean; Meta: Meta }
type Page = { Items: Item[] | null; Messages: { Role: string; Text: string }[] | null; More: boolean; Limited: boolean }

export function AgentHistory({ device, provider, roots, canChat }: { canChat: boolean; device: string; provider: string; roots: string[] }) {
  const [root, setRoot] = useState(roots.find(value => value !== '*') || '')
  const [search, setSearch] = useState('')
  const [filter, setFilter] = useState('all')
  const [page, setPage] = useState<Page>()
  const [id, setId] = useState('')
  const [offset, setOffset] = useState(0)
  const [listOffset, setListOffset] = useState(0)
  const [request, setRequest] = useState<AbortController>()
  const [error, setError] = useState('')
  useEffect(() => () => request?.abort(), [request])

  async function load(ID = '', Offset = 0, Meta?: Meta) {
    const controller = new AbortController()
    setRequest(controller)
    setError('')
    setPage(undefined)
    try {
      const result = await req<Page>('/api/v1/devices/' + encodeURIComponent(device) + '/agents/history', {
        method: 'POST', signal: controller.signal,
        body: JSON.stringify({ Provider: provider, Root: root, ID, Offset, Search: search, Filter: filter, Meta }),
      })
      if (controller.signal.aborted) return
      setId(ID)
      setOffset(Offset)
      if (!ID) setListOffset(Offset)
      setPage(result)
    } catch (err) {
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : '读取失败')
    } finally {
      setRequest(undefined)
    }
  }

  return <section style={{ overflowWrap: 'anywhere' }}>
    <fieldset disabled={!!request} style={{ border: 0, padding: 0, minWidth: 0 }}>
      <div className="row" style={{ flexWrap: 'wrap' }}>
        <input className="input" aria-label="授权项目目录" placeholder="授权项目绝对路径" list="history-roots" value={root}
          onChange={e => { setRoot(e.target.value); setPage(undefined) }} />
        <datalist id="history-roots">{roots.filter(v => v !== '*').map(v => <option key={v} value={v} />)}</datalist>
        <input className="input" placeholder="搜索标题、项目或摘要" maxLength={80} value={search}
          onChange={e => { setSearch(e.target.value); setPage(undefined) }} />
        <select aria-label="归档状态" value={filter} onChange={e => { setFilter(e.target.value); setPage(undefined) }}>
          <option value="all">全部</option><option value="active">未归档</option><option value="archived">已归档</option>
        </select>
        <button className="btn" disabled={!root} onClick={() => load()}>查询会话</button>
      </div>
      {!request && canChat && ['codex','claude','pi'].includes(provider) && root && <NativeChat key={JSON.stringify([root, page && id])} device={device} provider={provider} root={page && id ? page.Items?.[0]?.Project || root : root} id={page ? id : ''} />}
      {page?.Limited && <p>达到扫描上限，部分会话未列出。</p>}
      {page && id && <button className="btn" onClick={() => load('', listOffset)}>返回列表</button>}
      {page && !page.Items?.length && <p>此页暂无匹配的会话</p>}
      {page?.Items?.map(item => {
        const meta = item.Meta
        return <article className="card" key={item.ID} style={{ marginBlock: 8 }}>
          <strong>{meta.Pinned && '置顶 · '}{meta.Alias || item.Title || '未命名会话'}</strong>
          <div className="muted">{item.Project} · {item.Updated ? new Date(item.Updated).toLocaleString() : '时间未知'} · {meta.Archived ? '已归档' : '未归档'}</div>
          {item.Partial && <div>部分记录超长或格式异常，已跳过或截短。</div>}
          {!id ? <><p>{item.Preview}</p><button className="btn" onClick={() => load(item.ID)}>查看详情</button></> : <>
            <div className="row" style={{ flexWrap: 'wrap' }}>
              <button className="btn" onClick={() => load(id, offset, { ...meta, Pinned: !meta.Pinned })}>{meta.Pinned ? '取消置顶' : '置顶'}</button>
              <button className="btn" onClick={() => {
                const Alias = window.prompt('本系统别名，留空恢复原标题', meta.Alias)
                if (Alias !== null) void load(id, offset, { ...meta, Alias })
              }}>重命名</button>
              <button className="btn" onClick={() => load(id, offset, { ...meta, Archived: !meta.Archived })}>{meta.Archived ? '取消归档' : '归档'}</button>
            </div>
            {provider === 'antigravity' ? <p>仅有官方摘要 · {item.Preview}</p> : !page.Messages?.length && <p>暂无可展示的正文</p>}
            {page.Messages?.map((msg, i) => <p key={i} style={{ whiteSpace: 'pre-wrap' }}><b>{msg.Role === 'user' ? '用户' : '助手'}</b><br />{msg.Text}</p>)}
          </>}
        </article>
      })}
      {page && offset > 0 && <button className="btn" onClick={() => load(id, offset - 20)}>上一页</button>}
      {page?.More && <button className="btn" onClick={() => load(id, offset + 20)}>下一页</button>}
    </fieldset>
    {request && <button className="btn" onClick={() => request.abort()}>取消读取</button>}
    <div role="status">{request ? '等待审批或读取中…' : error}</div>
  </section>
}
