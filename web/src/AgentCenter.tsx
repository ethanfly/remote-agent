import { useEffect, useState } from 'react'
import { AgentInstall } from './AgentInstall'
import { AgentHistory } from './AgentHistory'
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
    <Inventory key={key} device={device} reason={reason} />
  </details>
}

function Inventory({ device, reason }: { device: Device; reason: string }) {
  const id = device.id
  const [selected, setSelected] = useState<keyof typeof providers>()
  const [cards, setCards] = useState<Card[]>([])
  const [error, setError] = useState('')
  const [request, setRequest] = useState<AbortController>()
  useEffect(() => () => request?.abort(), [request])
  async function refresh() {
    setSelected(undefined)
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
            <div>会话读取{card.read ? '已检测到记录目录' : '未检测到记录目录'} · 对话{card.write ? '已检测到入口，发送时核验' : '缺少兼容 CLI 或需更新执行端'}</div>
          </> : <div className="muted">待探测</div>}
          {!reason && (device.capabilities?.includes('agents.history')
            ? <button className="btn" onClick={() => setSelected(selected === key ? undefined : key as keyof typeof providers)}>{selected === key ? '收起历史' : device.capabilities?.includes('agents.chat') ? '原生对话与历史' : '历史会话' }</button>
            : <div>更新执行端后可查看历史</div>)}
          {!reason && (device.capabilities?.includes('agents.install') && device.capabilities.includes('agents.preview')
            ? <AgentInstall device={id} provider={key} installed={() => void refresh()} />
            : <div>更新执行端后可检查安装包</div>)}
        </article>
      })}
    </div>
    {selected && !reason && <><h4>{providers[selected]} · 历史会话</h4>
      <AgentHistory canChat={!!device.capabilities?.includes('agents.chat')} key={selected} device={id} provider={selected} roots={device.allowed_roots || []} /></>}
  </>
}
