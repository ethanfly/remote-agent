import { useEffect, useState } from 'react'
import { AgentInstall } from './AgentInstall'
import { AgentHistory } from './AgentHistory'
import { Choice } from './Choice'
import { IconArrowLeft, IconCpu, IconRefresh, IconSettings } from './Icons'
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
  const requireLocal = Boolean(device.policy?.require_local_high_risk)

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

  const providerChoice = !reason && available.length > 0 ? (
    <Choice
      label="设备 Agent"
      className="compact native-provider-choice"
      icon={<IconCpu size={14} />}
      value={card?.id || ''}
      placeholder="选择 Agent"
      items={available.map(c => ({
        value: c.id,
        label: providers[c.id],
        hint: c.version || (c.desktop ? '桌面版' : '本机记录'),
        badge: c.write ? '可对话' : '只读',
      }))}
      onChange={value => { select(value); setManage(false) }}
    />
  ) : null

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
      <button
        type="button"
        className={`btn btn-sm ${manage ? 'btn-primary' : ''}`}
        aria-expanded={manage}
        onClick={() => setManage(!manage)}
      >
        <IconSettings size={13} />
        <span>{manage ? '返回对话' : '管理'}</span>
      </button>
    </>
  ) : null

  const showFallback = !!reason || manage || !card

  return (
    <div className="console-wrap native-center">
      {showFallback && (
        <section className="console-main">
          <div className="console-subbar">
            <div className="session-controls">
              {backButton}
              <span className="native-subbar-sep" aria-hidden="true" />
              <strong className="native-device" title={device.name}>{device.name}</strong>
              {providerChoice}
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
                <div className="hero-title">启用本机 Agent 接入</div>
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
                  {Object.entries(providers).map(([id, label]) => {
                    const c = cards.find(item => item.id === id)
                    const statusClass = c?.write ? 'pill-ok' : c?.read || c?.desktop ? 'pill-low' : 'pill-low'
                    const statusText = c?.write ? '可对话' : c?.read ? '仅历史' : c?.desktop ? '桌面版' : '未安装'
                    return (
                      <article className="card native-card" key={id}>
                        <div className="row-between">
                          <strong>{label}</strong>
                          <span className={`pill ${statusClass}`}>{statusText}</span>
                        </div>
                        <p className="muted native-card-meta">
                          {c?.version ? `CLI ${c.version}` : c?.cli ? 'CLI 版本未验证' : '未检测到 CLI'}
                          {c?.desktop && ' · 桌面版'}
                          {c?.read && ' · 有记录目录'}
                        </p>
                        {caps.includes('agents.install') && caps.includes('agents.preview') && (
                          <AgentInstall device={device.id} provider={id} installed={() => refresh(n => n + 1)} />
                        )}
                      </article>
                    )
                  })}
                </div>
              </div>
            </div>
          )}
        </section>
      )}

      {!reason && card && (
        <div className="native-history-shell" style={showFallback ? { display: 'none' } : undefined}>
          <AgentHistory
            key={card.id}
            device={device}
            provider={card.id}
            label={providers[card.id]}
            canChat={card.write && caps.includes('agents.chat')}
            requireLocal={requireLocal}
            probeLoading={loading}
            probeError={error}
            leadingControls={<>{backButton}<span className="native-subbar-sep" aria-hidden="true" />{providerChoice}</>}
            trailingActions={headerActions}
          />
        </div>
      )}
    </div>
  )
}
