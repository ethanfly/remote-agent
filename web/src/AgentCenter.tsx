import { useEffect, useState } from 'react'
import { inventoryState } from './inventoryState'
import { req } from './api'
import type { Device } from './types'

const providers = {
  pi: 'Pi', codex: 'Codex', claude: 'Claude Code', opencode: 'OpenCode',
  antigravity: 'Antigravity CLI', valimart: 'Valimart Harness',
}
type Card = { id: string; cli: boolean; desktop: boolean; version: string; read: boolean; write: boolean }

export function AgentCenter({ device }: { device: Device }) {
  const { reason, key } = inventoryState(device)
  return <details style={{ marginTop: 12 }}>
    <summary style={{ cursor: 'pointer', paddingBlock: 10 }}>Agent 中心</summary>
    <Inventory key={key} id={device.id} reason={reason} />
  </details>
}

function Inventory({ id, reason }: { id: string; reason: string }) {
  const [cards, setCards] = useState<Card[]>([])
  const [error, setError] = useState('')
  const [request, setRequest] = useState<AbortController>()
  useEffect(() => () => request?.abort(), [request])
  async function refresh() {
    const controller = new AbortController()
    setRequest(controller)
    setError('')
    try {
      setCards(await req<Card[]>('/api/v1/devices/' + encodeURIComponent(id) + '/agents/probe', {
        method: 'POST', signal: controller.signal,
      }))
    } catch (err) {
      setCards([])
      if (!controller.signal.aborted) setError(err instanceof Error ? err.message : '刷新失败')
    } finally {
      setRequest(undefined)
    }
  }
  return <>
    <div className="row" style={{ flexWrap: 'wrap' }}>
      <button className="btn" disabled={!!reason || !!request} onClick={refresh}>{request ? '等待审批或探测中…' : '刷新状态'}</button>
      {request && <button className="btn" onClick={() => request.abort()}>取消</button>}
      <span role="status">{reason || error}</span>
    </div>
    <div style={{ display: 'grid', gap: 8, marginTop: 10, gridTemplateColumns: 'repeat(auto-fit,minmax(min(100%,170px),1fr))' }}>
      {Object.entries(providers).map(([key, label]) => {
        const card = cards.find(item => item.id === key)
        return <article key={key} className="card" style={{ padding: 12 }}>
          <strong>{label}</strong>
          {card ? <>
            <div>{card.version ? 'CLI 就绪 · ' + card.version : card.cli ? 'CLI 版本未验证' : '未检测到 CLI'}</div>
            <div className="muted">桌面版{card.desktop ? '已检测到' : '未检测到'} · 登录未知</div>
            <div>会话读取{card.read ? '可用' : '未开放'} · 写入{card.write ? '可用' : '未开放'}</div>
          </> : <div className="muted">待探测</div>}
        </article>
      })}
    </div>
  </>
}
