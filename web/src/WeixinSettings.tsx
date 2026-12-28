import { useEffect, useState } from 'react'
import { api, req } from './api'
import { Choice } from './Choice'
import { IconChat, IconFolderPlus, IconMonitor, IconShield } from './Icons'
import { deviceBlock } from './endpointModels'
import type { Device, ChatSession, ModelProfile } from './types'

type Channel = {
  status: string
  bound: boolean
  device_id: string
  image: string
  chat?: { sender: string; code?: string; pending?: string; projects: string[] | null }
}
const labels: Record<string, string> = {
  disabled: '未启用',
  wait: '等待扫码',
  scanned: '请在微信确认',
  scaned: '请在微信确认',
  verify_code: '请输入微信验证码',
  need_verify_code: '请输入微信验证码',
  expired: '已过期，请重新扫码',
  connected: '已连接',
  retrying: '正在重连',
  standby: '备用连接',
  unauthorized: '设备授权失效',
  decrypt_failed: '账号解密失败',
  logout_failed: '解绑失败，请重试',
}

export function WeixinSettings({
  devices,
  owner,
  models,
  onCreated,
  onDevices,
}: {
  devices: Device[]
  owner: string
  models: ModelProfile[]
  onCreated: (s: ChatSession) => void
  onDevices: () => void
}) {
  const [sessions, setSessions] = useState<ChatSession[]>([])
  const [state, setState] = useState<Channel>()
  const [device, setDevice] = useState('')
  const [projects, setProjects] = useState<string[]>([])
  const [editing, setEditing] = useState(false)
  const [creating, setCreating] = useState(false)
  const [model, setModel] = useState('')
  const [code, setCode] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [saving, setSaving] = useState(false)
  const chat = state?.chat
  const grants = chat?.projects || []
  const editingGrants = !!chat?.pending || editing
  useEffect(() => {
    let active = true
    if (state?.bound)
      req<ChatSession[]>('/api/v1/weixin/projects')
        .then((rows) => {
          if (active) setSessions(rows)
        })
        .catch((e) => {
          if (active) setError(e.message)
        })
    return () => {
      active = false
    }
  }, [chat?.pending, chat?.sender, state?.bound, editing])
  useEffect(() => {
    setCode('')
    setProjects([])
  }, [chat?.pending])
  const verify = state?.status.includes('verify_code')
  const eligible = devices.filter((d) => !deviceBlock(d, owner))
  const selected = eligible.find((d) => d.id === (device || state?.device_id))
  const choices = sessions.filter((s) => s.project && eligible.some((d) => d.id === s.device_id))
  const modelId = models.find((m) => m.id === model)?.id || models.find((m) => m.is_default)?.id || models[0]?.id || ''
  const options = devices.map((d) => ({
    value: d.id,
    label: d.name,
    disabled: !!deviceBlock(d, owner),
    badge: d.status === 'revoked' ? '已吊销' : d.paused ? '已急停' : d.status === 'online' ? '在线' : '离线',
    icon: <span className={`dot ${d.paused ? 'dot-paused' : d.status === 'online' ? 'dot-online' : 'dot-offline'}`} />,
    hint: deviceBlock(d, owner) || `${d.os} · ${d.policy.full_control ? 'Web 完全控制' : '标准权限'} · 微信逐次审批`,
  }))
  const picker = (
    <Choice
      label="微信绑定设备"
      value={selected?.id || ''}
      onChange={(id) => {
        setDevice(id)
        setError('')
      }}
      placeholder={eligible.length ? '选择本人设备' : '暂无可绑定设备'}
      items={options}
      icon={<IconMonitor size={15} />}
    />
  )
  const valid = projects.length > 0 && projects.length <= 10 && projects.every((id) => choices.some((s) => s.id === id))
  async function update(action = '') {
    setBusy(true)
    try {
      const body = {
        action,
        device_id: selected?.id,
        verify_code: action === 'confirm' || action === 'poll' ? code : '',
        projects: action === 'confirm' || action === 'projects' ? projects : [],
      }
      const next = await req<Channel>(
        '/api/v1/weixin',
        action ? { method: 'POST', body: JSON.stringify(body) } : undefined,
      )
      setState(next)
      if (action) {
        setCode('')
        setError('')
        setEditing(false)
        setCreating(false)
      }
      if (action === 'logout') {
        setProjects([])
        setDevice('')
      }
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  useEffect(() => {
    if (busy || verify || (state && !state.bound && !state.image)) return
    const timer = setTimeout(() => void update(state?.image ? 'poll' : ''), state || error ? 3000 : 0)
    return () => clearTimeout(timer)
  }, [state, busy, verify])
  const name = (id: string) => devices.find((d) => d.id === id)?.name || id
  const describe = (s: ChatSession) => name(s.device_id) + ' / ' + s.project?.Name + ' · ' + s.title
  const ready = state?.status === 'connected'
  return (
    <section className="card workspace-stack wx-settings">
      <div className="row-between">
        <strong className="card-title">
          <IconChat size={17} />
          个人微信机器人
        </strong>
        <span role="status" className={`pill ${ready ? 'pill-ok' : 'pill-low'}`}>
          {state ? labels[state.status] || state.status : '读取中'}
        </span>
      </div>
      <div className="wx-note">
        <IconShield size={16} />
        <span>微信发起的工具调用均需在网页或设备端审批。Web 完全控制和交互终端权限保持不变。</span>
      </div>
      {error && (
        <div role="alert" className="alert alert-err">
          {error}
        </div>
      )}
      {state && !state.bound && !state.image && (
        <>
          <div className="stack">
            <strong>绑定设备</strong>
            {picker}
            {!eligible.length ? (
              <>
                <div className="muted">
                  {devices.length
                    ? devices.map((d) => (
                        <div key={d.id}>
                          {d.name} · {deviceBlock(d, owner)}
                        </div>
                      ))
                    : '请先在设备管理中添加本人设备。'}
                </div>
                <button className="btn" onClick={onDevices}>
                  前往设备管理
                </button>
              </>
            ) : (
              <div className="muted">
                {selected?.status === 'offline' ? '此设备离线，可先绑定，上线后才能执行。' : ''}
                扫码后可为多台设备分别授权项目。
              </div>
            )}
          </div>
          <button className="btn btn-primary" disabled={busy || !selected} onClick={() => update('login')}>
            获取微信登录二维码
          </button>
        </>
      )}
      {state?.image && (
        <div className="wx-qr">
          <img src={state.image} alt="微信登录二维码" />
          请用微信扫一扫并确认登录
        </div>
      )}
      {state?.bound && (
        <div className="muted">
          绑定设备 · {name(state.device_id)} {chat?.sender && ` · 已配对 ${chat.sender}`}
        </div>
      )}
      {(verify || chat?.pending) && (
        <input
          className="input"
          value={code}
          autoComplete="off"
          maxLength={32}
          aria-label={verify ? '微信验证码' : '私聊核对码'}
          placeholder={verify ? '微信验证码' : '输入私聊收到的核对码'}
          onChange={(e) => setCode(e.target.value.trim())}
        />
      )}
      {verify && (
        <button className="btn btn-primary" disabled={busy || !code} onClick={() => update('poll')}>
          提交验证码
        </button>
      )}
      {ready && !chat?.sender && !chat?.pending && (
        <>
          {chat?.code ? (
            <div>
              3 分钟内私聊机器人发送 <strong className="mono">{chat.code}</strong>，最多尝试 5 次。
            </div>
          ) : (
            <div className="muted">请先准备项目，再生成配对码。可授权最多 10 个项目会话。</div>
          )}
          <button className="btn btn-primary" disabled={busy || creating || saving} onClick={() => update('pair')}>
            生成一次性配对码
          </button>
        </>
      )}
      {ready && (
        <>
          <div className="row-between">
            <strong>项目授权 {editingGrants ? `${projects.length} / 10` : `· ${grants.length} 个会话`}</strong>
            {chat?.sender && !editing && (
              <button
                className="btn btn-sm"
                onClick={() => {
                  setProjects(grants)
                  setEditing(true)
                }}
              >
                管理授权
              </button>
            )}
          </div>
          {chat?.pending && <div>发送者：{chat.pending}。请核对身份，勾选允许读取历史和继续对话的项目。</div>}
          {(!chat?.sender || editing) && (
            <>
              {!choices.length && <div className="muted">还没有可授权的项目。请选择设备、工作目录和项目模型。</div>}
              {editingGrants && (
                <div className="stack">
                  {eligible.map((d) => {
                    const list = choices.filter((s) => s.device_id === d.id)
                    return (
                      <div className="workspace-card" key={d.id}>
                        <div className="row">
                          <IconMonitor size={14} />
                          <strong>{d.name}</strong>
                          <span className="pill">{d.status === 'online' ? '在线' : '离线'}</span>
                          <span className="pill pill-low">{d.policy.full_control ? 'Web 完全控制' : '标准权限'}</span>
                        </div>
                        {!list.length && <small className="muted">暂无项目</small>}
                        {list.map((s) => (
                          <label className="wx-project" key={s.id}>
                            <input
                              type="checkbox"
                              checked={projects.includes(s.id)}
                              disabled={!projects.includes(s.id) && projects.length >= 10}
                              onChange={(e) =>
                                setProjects(
                                  e.target.checked ? [...projects, s.id] : projects.filter((id) => id !== s.id),
                                )
                              }
                            />
                            <span>
                              {s.project?.Name} · {s.title}
                              <small className="muted">{s.project?.Root}</small>
                            </span>
                          </label>
                        ))}
                      </div>
                    )
                  })}
                  {projects
                    .filter((id) => !choices.some((s) => s.id === id))
                    .map((id) => (
                      <button
                        className="btn btn-sm"
                        key={id}
                        onClick={() => setProjects(projects.filter((p) => p !== id))}
                      >
                        移除不可用的会话 · {id}
                      </button>
                    ))}
                </div>
              )}
              {!creating ? (
                <button className="btn" onClick={() => setCreating(true)}>
                  <IconFolderPlus size={15} />
                  新建项目会话
                </button>
              ) : (
                <form
                  className="workspace-card"
                  onSubmit={async (e) => {
                    e.preventDefault()
                    if (!selected || !modelId || saving) return
                    const data = new FormData(e.currentTarget)
                    setSaving(true)
                    setError('')
                    try {
                      const row = await api.createSession(selected.id, '微信项目', undefined, {
                        Name: String(data.get('name')).trim(),
                        Root: String(data.get('root')).trim(),
                        Model: modelId,
                      })
                      setSessions((prev) => [row, ...prev.filter((s) => s.id !== row.id)])
                      onCreated(row)
                      setCreating(false)
                    } catch (err) {
                      setError((err as Error).message)
                    } finally {
                      setSaving(false)
                    }
                  }}
                >
                  <strong>新建项目会话</strong>
                  {picker}
                  <input className="input" required name="name" aria-label="项目名称" placeholder="项目名称" />
                  <input
                    className="input mono"
                    key={selected?.id}
                    required
                    name="root"
                    aria-label="设备绝对目录"
                    placeholder={selected?.os === 'windows' ? 'D:\\work\\app' : '/home/user/app'}
                  />
                  {selected && <small className="muted">设备授权目录 · {selected.allowed_roots.join('、')}</small>}
                  <Choice
                    label="项目模型"
                    placeholder="请先在模型中心配置模型"
                    items={models.map((m) => ({ value: m.id, label: m.name, hint: m.endpoint_name || m.provider }))}
                    value={modelId}
                    onChange={setModel}
                  />
                  <div className="workspace-footer">
                    <button type="button" className="btn" onClick={() => setCreating(false)}>
                      取消
                    </button>
                    <button className="btn btn-primary" disabled={saving || !selected || !modelId}>
                      创建项目
                    </button>
                  </div>
                </form>
              )}
              {editingGrants && (
                <div className="workspace-footer">
                  {editing && (
                    <button
                      className="btn"
                      onClick={() => {
                        setEditing(false)
                        setCreating(false)
                      }}
                    >
                      取消
                    </button>
                  )}
                  <button
                    className="btn btn-primary"
                    disabled={busy || saving || !valid || (!editing && !code)}
                    onClick={() => update(editing ? 'projects' : 'confirm')}
                  >
                    {editing ? '保存项目授权' : '确认本人并授权所选会话'}
                  </button>
                </div>
              )}
            </>
          )}
          {chat?.sender && !editing && (
            <>
              {grants.map((id, i) => (
                <div className="row" key={id}>
                  <span className="pill pill-low">{i + 1}</span>
                  {choices.filter((s) => s.id === id).map(describe)[0] || '会话不可见或授权失效'}
                </div>
              ))}
              <div className="muted">
                私聊发送「设备」查看项目序号，「切换 2」切换到第 2 项。「会话列表」和「继续
                2」可恢复对话，「Agent列表」查看可用助手，「帮助」查看全部指令。撤销项目会同时撤销派生会话的微信访问。
              </div>
            </>
          )}
        </>
      )}
      {(state?.bound || state?.image) && (
        <button
          className="btn"
          disabled={busy || saving}
          onClick={() => {
            if (!state.bound || confirm('解绑后将撤销全部微信项目授权，确定继续？')) void update('logout')
          }}
        >
          {state.bound ? '解绑并撤销微信访问' : '取消扫码'}
        </button>
      )}
    </section>
  )
}
