import { useEffect, useState } from 'react'
import { AgentInstall } from './AgentInstall'
import { AgentHistory } from './AgentHistory'
import { Choice } from './Choice'
import { IconRefresh } from './Icons'
import { inventoryState } from './inventoryState'
import { api, req } from './api'
import type { Device } from './types'
import './native.css'

const providers: Record<string, string> = {
  pi: 'Pi', codex: 'Codex', claude: 'Claude Code', opencode: 'OpenCode',
  antigravity: 'Antigravity CLI', valimart: 'Valimart Harness',
}
type Card = { id: string; cli: boolean; desktop: boolean; version: string; read: boolean; write: boolean }
type Props = { device: Device; refreshDevices: () => Promise<void>; back: () => void }

export function AgentCenter(props: Props) {
  return <Inventory key={inventoryState(props.device).key} {...props} />
}

function Inventory({ device, refreshDevices, back }: Props) {
  const { reason, enabled } = inventoryState(device)
  const [selected, select] = useState('')
  const [cards, setCards] = useState<Card[]>([])
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [manage, setManage] = useState(false)
  const [revision, refresh] = useState(0)
  const caps = device.capabilities || []
  const available = cards.filter(c => c.cli || c.desktop || c.read || c.write)
  const card = available.find(c => c.id === selected) || available.find(c => c.write) || available[0]
  useEffect(() => {
    if (reason) return
    const controller = new AbortController()
    setError('')
    setLoading(true)
    req<Card[]>(`/api/v1/devices/${encodeURIComponent(device.id)}/agents/probe`, {
      method: 'POST', signal: controller.signal,
    }).then(result => {
      if (!controller.signal.aborted) setCards(result)
    }).catch(err => {
      if (!controller.signal.aborted) setError(err.message)
    }).finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [device.id, reason, revision])

  async function toggle() {
    if (enabled && !confirm(`停用 ${device.name} 的设备 Agent？会话记录仍保留在设备上。`)) return
    setSaving(true)
    setError('')
    try {
      await api.updateDevice(device.id, { policy: { ...device.policy, agent_center_owner: enabled ? '' : device.owner_id } })
      await refreshDevices()
    } catch (err) { setError((err as Error).message) } finally { setSaving(false) }
  }
  const toggleButton = <button className={`btn btn-sm ${enabled ? '' : 'btn-primary'}`} disabled={saving} onClick={toggle}>{enabled ? '停用设备 Agent' : '启用设备 Agent'}</button>
  return <section className="console-main native-center">
    <div className="native-bar">
      <button className="btn btn-sm" onClick={back}>← AI 对话</button>
      <strong className="native-device" title={device.name}>{device.name}</strong>
      {!reason && <>
        <Choice label="设备 Agent" className="compact" value={card?.id || ''} placeholder="选择 Agent"
          items={available.map(c => ({ value: c.id, label: providers[c.id], hint: c.version || (c.desktop ? '桌面版' : '本机记录'), badge: c.write ? '可对话' : '只读' }))}
          onChange={value => { select(value); setManage(false) }} />
        <button className="btn btn-sm" disabled={loading} title="重新检测已安装的 Agent" onClick={() => refresh(n => n + 1)}><IconRefresh size={14} />刷新</button>
        <button className="btn btn-sm" aria-expanded={manage} onClick={() => setManage(!manage)}>{manage ? '收起管理' : '管理 Agent'}</button>
      </>}
    </div>
    {error && <div role="alert" className="alert alert-err">{error}</div>}
    {reason ? <div className="native-empty"><h3>设备 Agent</h3><p>{reason}</p>{toggleButton}</div> : <>
      {loading && <div className="native-status" role="status">正在检测设备上的 Agent，可能需要审批…</div>}
      {(manage || (!loading && !card)) && <div className="native-management">
        <div className="row-between"><strong>{card ? '安装状态与升级' : '暂无可用的 Agent，请检查安装或登录状态'}</strong>{toggleButton}</div>
        <div className="native-cards">{Object.entries(providers).map(([id, label]) => {
          const c = cards.find(c => c.id === id)
          return <article className="card" key={id}>
            <strong>{label}</strong>
            <p className="muted">{c?.version ? `CLI ${c.version}` : c?.cli ? 'CLI 版本未验证' : '未检测到 CLI'}{c?.desktop && ' · 桌面版'}{c?.read && ' · 有记录目录'}</p>
            {caps.includes('agents.install') && caps.includes('agents.preview') && <AgentInstall device={device.id} provider={id} installed={() => refresh(n => n + 1)} />}
          </article>
        })}</div>
      </div>}
      {card && <div className="console-wrap" style={manage ? { display: 'none' } : undefined}>
        <AgentHistory key={card.id} device={device} provider={card.id} label={providers[card.id]} canChat={card.write && caps.includes('agents.chat')} />
      </div>}
    </>}
  </section>
}
