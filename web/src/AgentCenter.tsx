import { useState } from 'react'
import { AgentInstall } from './AgentInstall'
import { AgentHistory } from './AgentHistory'
import { useAgentRead } from './useAgentRead'
import { IconArrowLeft, IconRefresh, IconSettings } from './Icons'
import { inventoryState } from './inventoryState'
import { agents, type AgentCard } from './agentWorkspace'
import { AgentMark } from './AgentMark'
import { SourceLink } from './SourceLink'
import { api, req } from './api'
import type { ChatSession, Device } from './types'
import './native.css'
import './agentWorkspace.css'

type Props = { device: Device; sessions: ChatSession[]; hidden: boolean; refreshDevices: () => Promise<void>; back: () => void }

export function AgentCenter(props: Props) {
  return <Inventory key={inventoryState(props.device).key} {...props} />
}

function Inventory({ device, sessions, hidden, refreshDevices, back }: Props) {
  const { reason, enabled } = inventoryState(device)
  const [cards, setCards] = useState<AgentCard[]>([])
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [manage, setManage] = useState(false)
  const [revision, refresh] = useState(0)
  const caps = device.capabilities || []
  const available = cards.filter(c => Object.hasOwn(agents, c.id) && (c.cli || c.desktop || c.read || c.write))
  const card = available.find(c => c.write) || available[0]
  const [launch, setLaunch] = useState<{ provider: string }>()

  useAgentRead(hidden, signal => {
    if (reason) return
    setError('')
    setLoading(true)
    req<AgentCard[]>(`/api/v1/devices/${encodeURIComponent(device.id)}/agents/probe`, {
      method: 'POST', signal,
    }).then(result => {
      if (!signal.aborted) setCards(result || [])
    }).catch(err => {
      if (!signal.aborted) setError(err.message)
    }).finally(() => { if (!signal.aborted) setLoading(false) })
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

  const toggleButton = (
    <button type="button" className={`btn btn-sm ${enabled ? '' : 'btn-primary'}`} disabled={saving} onClick={toggle}>
      {enabled ? '停用设备 Agent' : '启用设备 Agent'}
    </button>
  )

  const backButton = (
    <button type="button" className="btn btn-ghost btn-sm native-back-btn" onClick={back} title="返回 AI 对话">
      <IconArrowLeft size={14} />
      <span className="hide-mobile">AI 对话</span>
    </button>
  )

  const headerActions = !reason ? (
    <>
      <button
        type="button"
        className="btn btn-ghost btn-sm"
        disabled={loading}
        title="重新检测已安装的 Agent"
        aria-label="刷新 Agent 列表"
        onClick={() => refresh(n => n + 1)}
      >
        <IconRefresh size={14} className={loading ? 'spin' : undefined} />
        <span className="hide-mobile">刷新</span>
      </button>
      {card && <button
        type="button"
        className={`btn btn-sm ${manage ? 'btn-primary' : ''}`}
        aria-expanded={manage}
        aria-label={manage ? '返回对话' : '管理 Agent'}
        onClick={() => setManage(!manage)}
      >
        <IconSettings size={13} />
        <span className="hide-mobile">{manage ? '返回对话' : '管理'}</span>
      </button>}
    </>
  ) : null

  const showFallback = !!reason || manage || !card

  return (
    <div className="console-wrap native-center" style={hidden ? { display: 'none' } : undefined}>
      {showFallback && (
        <section className="console-main">
          <div className="console-subbar">
            <div className="session-controls">
              {backButton}
              <span className="native-subbar-sep" aria-hidden="true" />
              <strong className="native-device" title={device.name}>{device.name}</strong>
            </div>
            <div className="session-actions">
              {headerActions}
            </div>
          </div>

          {error && <div className="native-banner-wrap"><div role="alert" className="alert alert-err">{error}</div></div>}

          {reason ? (
            <div className="console-scroll">
              <div className="hero-empty">
                <div className="hero-status">
                  <span className={`dot ${device.status === 'online' ? 'dot-online' : 'dot-offline'}`} />
                  <span>{device.name} · 设备 Agent</span>
                </div>
                <div className="hero-title">{enabled ? '设备 Agent 暂不可用' : '启用本机 Agent 接入'}</div>
                <div className="hero-desc">{reason}</div>
                <div style={{ marginTop: 20 }}>{toggleButton}</div>
              </div>
            </div>
          ) : loading && !card ? (
            <div className="console-scroll">
              <div className="hero-empty">
                <div className="thinking" role="status">
                  <span className="dots"><i /><i /><i /></span>
                  <span>正在检测 {device.name} 上的原生 Agent…</span>
                </div>
              </div>
            </div>
          ) : (
            <div className="native-management">
              <div className="native-management-inner">
                <div className="row-between native-mgmt-head">
                  <div>
                    <h3 className="native-mgmt-title">{card ? '安装状态与升级' : '暂无可用的 Agent'}</h3>
                    <p className="muted native-mgmt-sub">
                      {card ? `管理 ${device.name} 上的原生 CLI 与桌面 Agent 接入状态。` : '请检查设备上的 CLI 安装与登录状态，或点击刷新重试。'}
                    </p>
                  </div>
                  {toggleButton}
                </div>
                <div className="native-cards">
                  {Object.entries(agents).map(([id, label]) => {
                    const c = cards.find(item => item.id === id)
                    const canChat = c?.write && caps.includes('agents.chat')
                    const statusText = canChat ? '可对话' : c?.read ? '仅历史' : c?.desktop ? '桌面版' : c?.cli ? '仅检测到 CLI' : '未安装'
                    return (
                      <article className="card native-card" key={id}>
                        <div className="row-between">
                          <strong className="row"><AgentMark provider={id} />{label}</strong>
                          <span className={`pill ${canChat ? 'pill-ok' : 'pill-low'}`}>{statusText}</span>
                        </div>
                        <p className="muted native-card-meta">
                          {c?.version ? `CLI ${c.version}` : c?.cli ? 'CLI 版本未验证' : '未检测到 CLI'}
                          {c?.desktop && ' · 桌面版'}
                          {c?.read && ' · 有记录目录'}
                        </p>
                        {available.some(a => a.id === id) && <button type="button" className="btn btn-sm"
                          onClick={() => { setLaunch({ provider: id }); setManage(false) }}>
                          打开 {label}
                        </button>}
                        {caps.includes('agents.install') && caps.includes('agents.preview') && (
                          <AgentInstall device={device.id} provider={id} installed={() => refresh(n => n + 1)} />
                        )}
                      </article>
                    )
                  })}
                </div>
                <p className="muted agent-credits">搜索、时间显示和引用功能包含 Kettu 源码 · © 2026 Amigoer · <a href="/Kettu-LICENSE.txt" target="_blank" rel="noreferrer">AGPL-3.0</a> · <a href="/Kettu-LICENSE-EXCEPTION.txt" target="_blank" rel="noreferrer">附加说明</a> · <SourceLink /></p>
              </div>
            </div>
          )}
        </section>
      )}

      {!reason && card && (
        <div className="native-history-shell" style={showFallback ? { display: 'none' } : undefined}>
          <AgentHistory
            device={device}
            sessions={sessions}
            initialProvider={card.id}
            available={available}
            launch={launch}
            hidden={hidden || manage}
            probeLoading={loading}
            probeError={error}
            leadingControls={backButton}
            trailingActions={headerActions}
          />
        </div>
      )}
    </div>
  )
}
