import React, { useCallback, useEffect, useState } from 'react'
import { api } from './api'
import { Choice, choiceItems } from './Choice'
import {
  IconBook,
  IconBrain,
  IconCheck,
  IconPlug,
  IconPlus,
  IconRefresh,
  IconSearch,
  IconTrash,
  IconX,
} from './Icons'
import type {
  AgentSkill,
  MCPServer,
  MCPToolInfo,
  MemoryConfig,
  MemorySearchHit,
  MemoryStatusResult,
  User,
} from './types'

type SubTab = 'skills' | 'mcp' | 'memory'

const fmtTime = (ms: number) => (ms ? new Date(ms).toLocaleString('zh-CN', { hour12: false }) : '—')

export function AgentExtensionsView({
  user,
  flash,
  onMetaChanged,
}: {
  user: User
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
  onMetaChanged?: () => void
}) {
  const [sub, setSub] = useState<SubTab>('skills')
  const isAdmin = user.role === 'admin'

  return (
    <div className="page-container">
      <div className="page-head">
        <div>
          <h2 className="page-title">
            <IconPlug size={20} /> 服务端 Agent 扩展
          </h2>
          <div className="page-desc">
            配置服务端 Agent 的 Skills 技能、MCP 外部工具与 OpenViking 长期记忆系统（密钥均以 AES-256-GCM 加密存储）
          </div>
        </div>
      </div>

      <div className="subtabs">
        <button className={sub === 'skills' ? 'active' : ''} onClick={() => setSub('skills')}>
          <IconBook size={15} /> Skills 技能
        </button>
        <button className={sub === 'mcp' ? 'active' : ''} onClick={() => setSub('mcp')}>
          <IconPlug size={15} /> MCP 工具
        </button>
        <button className={sub === 'memory' ? 'active' : ''} onClick={() => setSub('memory')}>
          <IconBrain size={15} /> 记忆 (OpenViking)
        </button>
      </div>

      {sub === 'skills' && <SkillsPanel isAdmin={isAdmin} flash={flash} onMetaChanged={onMetaChanged} />}
      {sub === 'mcp' && <MCPPanel isAdmin={isAdmin} flash={flash} onMetaChanged={onMetaChanged} />}
      {sub === 'memory' && <MemoryPanel isAdmin={isAdmin} flash={flash} onMetaChanged={onMetaChanged} />}
    </div>
  )
}

// ---------- Skills ----------

function SkillsPanel({
  isAdmin,
  flash,
  onMetaChanged,
}: {
  isAdmin: boolean
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
  onMetaChanged?: () => void
}) {
  const [skills, setSkills] = useState<AgentSkill[]>([])
  const [showModal, setShowModal] = useState(false)
  const [editing, setEditing] = useState<AgentSkill | null>(null)
  const [syncing, setSyncing] = useState(false)
  const [installingExp, setInstallingExp] = useState(false)

  const load = useCallback(async () => {
    try {
      const res = await api.listSkills()
      setSkills(res.skills)
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }, [flash])

  useEffect(() => {
    load()
  }, [load])

  const toggleEnabled = async (sk: AgentSkill) => {
    try {
      await api.updateSkill(sk.id, { enabled: !sk.enabled })
      await load()
      onMetaChanged?.()
      flash(sk.enabled ? `已禁用技能 ${sk.name}` : `已启用技能 ${sk.name}`)
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }

  const syncFromOV = async () => {
    setSyncing(true)
    try {
      const res = await api.syncMemorySkills()
      await load()
      onMetaChanged?.()
      flash(`已从 OpenViking 同步 ${res.synced} 个技能${res.errors?.length ? `（${res.errors.length} 项警告）` : ''}`)
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setSyncing(false)
    }
  }

  const installExperience = async () => {
    setInstallingExp(true)
    try {
      const res = await api.installExperienceSkill()
      await load()
      onMetaChanged?.()
      if (res.warning) {
        flash(`已启用服务端 ${res.skill.name}（${res.warning}）`, 'info')
      } else {
        flash(res.openviking_installed
          ? `已安装并启用 ${res.skill.name}，同时已加入 OpenViking 技能库`
          : `已安装并启用 ${res.skill.name}（配置 OpenViking 后还会自动同步到远端技能库）`)
      }
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setInstallingExp(false)
    }
  }

  return (
    <div>
      <div className="row-between" style={{ marginBottom: 12, flexWrap: 'wrap', gap: 8 }}>
        <span className="muted">启用的技能会自动注入服务端 Agent 的系统提示词中（ov-experience-memory 会在 OpenViking 已启用时挂载专用检索/读取工具）</span>
        {isAdmin && (
          <div className="row" style={{ flexWrap: 'wrap' }}>
            <button className="btn btn-sm" disabled={installingExp || syncing} onClick={installExperience} title="安装 OpenViking ov-experience-memory 经验检索技能到服务端 Skills，并同步到 OpenViking 技能库">
              <IconBrain size={14} /> {installingExp ? '安装中...' : '安装经验记忆 Skill'}
            </button>
            <button className="btn btn-sm" disabled={syncing} onClick={syncFromOV}>
              <IconRefresh size={14} /> {syncing ? '同步中...' : '从 OpenViking 同步'}
            </button>
            <button
              className="btn btn-primary btn-sm"
              onClick={() => {
                setEditing(null)
                setShowModal(true)
              }}
            >
              <IconPlus size={14} /> 新建技能
            </button>
          </div>
        )}
      </div>

      {skills.length === 0 && (
        <div className="card" style={{ textAlign: 'center', padding: 34 }}>
          <div className="hero-badge"><IconBook size={22} /></div>
          <div style={{ fontWeight: 600, marginBottom: 6 }}>暂无 Agent Skills</div>
          <div className="muted">可以手动编写部署规范/SOP，或先在「记忆」页配置 OpenViking 后一键同步。</div>
        </div>
      )}

      <div className="grid-2">
        {skills.map((sk) => (
          <div key={sk.id} className={`card ${sk.enabled ? 'model-card-active' : ''}`} style={{ marginBottom: 0 }}>
            <div className="row-between" style={{ marginBottom: 6 }}>
              <div className="row" style={{ gap: 6 }}>
                <strong style={{ fontSize: 14.5 }}>{sk.name}</strong>
                <span className={`pill ${sk.source === 'openviking' ? 'pill-low' : ''}`}>
                  {sk.source === 'openviking' ? 'OpenViking' : '手动'}
                </span>
              </div>
              {isAdmin ? (
                <label className="row muted" style={{ cursor: 'pointer', gap: 5 }}>
                  <input type="checkbox" checked={sk.enabled} onChange={() => toggleEnabled(sk)} style={{ accentColor: 'var(--ink)' }} />
                  {sk.enabled ? '已启用' : '已停用'}
                </label>
              ) : (
                <span className={`pill ${sk.enabled ? 'pill-ok' : ''}`}>{sk.enabled ? '已启用' : '已停用'}</span>
              )}
            </div>
            {sk.description && <div className="muted" style={{ marginBottom: 6 }}>{sk.description}</div>}
            <div className="card-inline-preview">
              {sk.content || '（空内容）'}
            </div>
            <div className="row-between" style={{ marginTop: 10 }}>
              <span className="muted">更新于 {fmtTime(sk.updated_at)} · {sk.content.length} 字符</span>
              {isAdmin && (
                <div className="row">
                  <button
                    className="btn btn-sm"
                    onClick={() => {
                      setEditing(sk)
                      setShowModal(true)
                    }}
                  >
                    编辑
                  </button>
                  <button
                    className="btn btn-danger btn-sm"
                    onClick={async () => {
                      if (!confirm(`确定删除技能「${sk.name}」吗？`)) return
                      await api.deleteSkill(sk.id)
                      await load()
                      onMetaChanged?.()
                      flash('已删除技能')
                    }}
                  >
                    <IconTrash size={13} />
                  </button>
                </div>
              )}
            </div>
          </div>
        ))}
      </div>

      {showModal && (
        <SkillModal
          editing={editing}
          onClose={() => setShowModal(false)}
          onSaved={async () => {
            setShowModal(false)
            await load()
            onMetaChanged?.()
            flash(editing ? '已更新技能' : '已创建技能')
          }}
          flash={flash}
        />
      )}
    </div>
  )
}

function SkillModal({
  editing,
  onClose,
  onSaved,
  flash,
}: {
  editing: AgentSkill | null
  onClose: () => void
  onSaved: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [name, setName] = useState(editing?.name || '')
  const [description, setDescription] = useState(editing?.description || '')
  const [content, setContent] = useState(editing?.content || '')
  const [enabled, setEnabled] = useState(editing?.enabled ?? true)
  const [saving, setSaving] = useState(false)

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      if (editing) {
        await api.updateSkill(editing.id, { name, description, content, enabled })
      } else {
        await api.createSkill({ name, description, content, enabled })
      }
      onSaved()
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="modal-mask" onClick={onClose}>
      <form className="modal" onClick={(e) => e.stopPropagation()} onSubmit={submit}>
        <div className="row-between" style={{ marginBottom: 12 }}>
          <strong style={{ fontSize: 16 }}>{editing ? '编辑 Skill' : '新建 Skill'}</strong>
          <button type="button" className="btn btn-sm" onClick={onClose}><IconX size={14} /></button>
        </div>
        <div className="field">
          <label>技能名称（唯一）</label>
          <input className="input mono" value={name} onChange={(e) => setName(e.target.value)} placeholder="例如: deploy-checklist" required />
        </div>
        <div className="field">
          <label>简短描述</label>
          <input className="input" value={description} onChange={(e) => setDescription(e.target.value)} placeholder="说明该技能在什么场景生效" />
        </div>
        <div className="field">
          <label>技能正文（Markdown / SKILL.md）</label>
          <textarea className="textarea" style={{ minHeight: 200 }} value={content} onChange={(e) => setContent(e.target.value)} placeholder="写明执行步骤、注意事项、命令模板..." />
        </div>
        <label className="toggle" style={{ marginBottom: 12 }}>
          <span>启用此技能</span>
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        </label>
        <button className="btn btn-primary btn-block" disabled={saving}>
          {saving ? '保存中...' : '保存技能'}
        </button>
      </form>
    </div>
  )
}

// ---------- MCP Servers ----------

function parseKVText(raw: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const line of raw.split('\n')) {
    const trimmed = line.trim()
    if (!trimmed || trimmed.startsWith('#')) continue
    const sep = trimmed.includes('=') && (!trimmed.includes(':') || trimmed.indexOf('=') < trimmed.indexOf(':')) ? '=' : ':'
    const idx = trimmed.indexOf(sep)
    if (idx > 0) {
      const k = trimmed.slice(0, idx).trim()
      const v = trimmed.slice(idx + 1).trim()
      if (k) out[k] = v
    }
  }
  return out
}

function MCPPanel({
  isAdmin,
  flash,
  onMetaChanged,
}: {
  isAdmin: boolean
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
  onMetaChanged?: () => void
}) {
  const [servers, setServers] = useState<MCPServer[]>([])
  const [showModal, setShowModal] = useState(false)
  const [editing, setEditing] = useState<MCPServer | null>(null)
  const [testMap, setTestMap] = useState<Record<string, { busy?: boolean; ok?: boolean; latency_ms?: number; tools?: MCPToolInfo[]; error?: string }>>({})

  const load = useCallback(async () => {
    try {
      const res = await api.listMCPServers()
      setServers(res.servers)
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }, [flash])

  useEffect(() => {
    load()
  }, [load])

  const testServer = async (srv: MCPServer) => {
    setTestMap((p) => ({ ...p, [srv.id]: { busy: true } }))
    try {
      const res = await api.testMCPServer(srv.id)
      setTestMap((p) => ({ ...p, [srv.id]: res }))
      await load()
      flash(res.ok ? `连接成功，发现 ${res.tool_count ?? 0} 个工具 (${res.latency_ms}ms)` : `测试失败: ${res.error}`, res.ok ? 'ok' : 'err')
    } catch (err) {
      setTestMap((p) => ({ ...p, [srv.id]: { ok: false, error: (err as Error).message } }))
      flash((err as Error).message, 'err')
    }
  }

  return (
    <div>
      <div className="row-between" style={{ marginBottom: 12 }}>
        <span className="muted">支持 Streamable HTTP、旧版 HTTP+SSE 与 stdio 本地进程三种传输，由服务端 Agent 自动发现并调用</span>
        {isAdmin && (
          <button
            className="btn btn-primary btn-sm"
            onClick={() => {
              setEditing(null)
              setShowModal(true)
            }}
          >
            <IconPlus size={14} /> 添加 MCP 服务
          </button>
        )}
      </div>

      {servers.length === 0 && (
        <div className="card" style={{ textAlign: 'center', padding: 34 }}>
          <div className="hero-badge"><IconPlug size={22} /></div>
          <div style={{ fontWeight: 600, marginBottom: 6 }}>暂无 MCP 工具服务</div>
          <div className="muted">添加后服务端 Agent 会在对话中自动发现并调用其提供的工具。</div>
        </div>
      )}

      <div className="grid-2">
        {servers.map((srv) => {
          const tr = testMap[srv.id]
          return (
            <div key={srv.id} className={`card ${srv.enabled ? 'model-card-active' : ''}`} style={{ marginBottom: 0 }}>
              <div className="row-between" style={{ marginBottom: 6 }}>
                <div className="row" style={{ gap: 6 }}>
                  <span className={`dot ${srv.last_status === 'ok' ? 'dot-online' : srv.last_status === 'error' ? 'dot-paused' : 'dot-offline'}`} />
                  <strong style={{ fontSize: 14.5 }}>{srv.name}</strong>
                  <span className="pill pill-low mono">{srv.transport}</span>
                  <span className="pill">{srv.tool_count} 工具</span>
                </div>
                {isAdmin && (
                  <label className="row muted" style={{ cursor: 'pointer', gap: 5 }}>
                    <input
                      type="checkbox"
                      checked={srv.enabled}
                      style={{ accentColor: 'var(--ink)' }}
                      onChange={async () => {
                        await api.updateMCPServer(srv.id, { enabled: !srv.enabled })
                        await load()
                        onMetaChanged?.()
                      }}
                    />
                    {srv.enabled ? '启用' : '停用'}
                  </label>
                )}
              </div>
              <div className="muted mono" style={{ wordBreak: 'break-all' }}>
                {srv.transport === 'stdio' ? `${srv.command} ${(srv.args || []).join(' ')}` : srv.url}
              </div>
              {(srv.header_keys?.length || srv.env_keys?.length) ? (
                <div className="muted" style={{ marginTop: 4 }}>
                  {srv.header_keys?.length ? `Headers: ${srv.header_keys.join(', ')}` : ''}
                  {srv.header_keys?.length && srv.env_keys?.length ? ' · ' : ''}
                  {srv.env_keys?.length ? `Env: ${srv.env_keys.join(', ')}` : ''}
                </div>
              ) : null}
              {srv.last_error && (
                <div className="alert alert-err" style={{ marginTop: 8, marginBottom: 0, padding: '6px 9px', fontSize: 11.5 }}>
                  {srv.last_error}
                </div>
              )}
              {tr?.tools && tr.tools.length > 0 && (
                <div className="code-block" style={{ maxHeight: 120, fontSize: 11.5 }}>
                  {tr.tools.map((t) => `• ${t.name}${t.description ? ` — ${t.description}` : ''}`).join('\n')}
                </div>
              )}
              <div className="row-between" style={{ marginTop: 10 }}>
                <span className="muted">同步: {fmtTime(srv.last_sync_at)}</span>
                {isAdmin && (
                  <div className="row">
                    <button className="btn btn-sm" disabled={tr?.busy} onClick={() => testServer(srv)}>
                      <IconRefresh size={13} /> {tr?.busy ? '探测中...' : '测试/同步'}
                    </button>
                    <button
                      className="btn btn-sm"
                      onClick={() => {
                        setEditing(srv)
                        setShowModal(true)
                      }}
                    >
                      编辑
                    </button>
                    <button
                      className="btn btn-danger btn-sm"
                      onClick={async () => {
                        if (!confirm(`确定删除 MCP 服务「${srv.name}」吗？`)) return
                        await api.deleteMCPServer(srv.id)
                        await load()
                        onMetaChanged?.()
                        flash('已删除 MCP 服务')
                      }}
                    >
                      <IconTrash size={13} />
                    </button>
                  </div>
                )}
              </div>
            </div>
          )
        })}
      </div>

      {showModal && (
        <MCPModal
          editing={editing}
          onClose={() => setShowModal(false)}
          onSaved={async () => {
            setShowModal(false)
            await load()
            onMetaChanged?.()
            flash(editing ? '已更新 MCP 服务' : '已添加 MCP 服务')
          }}
          flash={flash}
        />
      )}
    </div>
  )
}

function MCPModal({
  editing,
  onClose,
  onSaved,
  flash,
}: {
  editing: MCPServer | null
  onClose: () => void
  onSaved: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [name, setName] = useState(editing?.name || '')
  const [transport, setTransport] = useState<string>(editing?.transport || 'http')
  const [url, setUrl] = useState(editing?.url || '')
  const [headersText, setHeadersText] = useState('')
  const [clearHeaders, setClearHeaders] = useState(false)
  const [command, setCommand] = useState(editing?.command || '')
  const [argsText, setArgsText] = useState((editing?.args || []).join('\n'))
  const [envText, setEnvText] = useState('')
  const [clearEnv, setClearEnv] = useState(false)
  const [enabled, setEnabled] = useState(editing?.enabled ?? true)
  const [saving, setSaving] = useState(false)

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      const headersParsed = headersText.trim() ? parseKVText(headersText) : undefined
      const envParsed = envText.trim() ? parseKVText(envText) : undefined
      const args = argsText.split('\n').map((s) => s.trim()).filter(Boolean)
      if (editing) {
        await api.updateMCPServer(editing.id, {
          name,
          transport,
          url,
          command,
          args,
          enabled,
          ...(clearHeaders ? { clear_headers: true } : headersParsed ? { headers: headersParsed } : {}),
          ...(clearEnv ? { clear_env: true } : envParsed ? { env: envParsed } : {}),
        })
      } else {
        await api.createMCPServer({
          name,
          transport,
          url,
          headers: headersParsed,
          command,
          args,
          env: envParsed,
          enabled,
        })
      }
      onSaved()
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="modal-mask" onClick={onClose}>
      <form className="modal" onClick={(e) => e.stopPropagation()} onSubmit={submit}>
        <div className="row-between" style={{ marginBottom: 12 }}>
          <strong style={{ fontSize: 16 }}>{editing ? '编辑 MCP 服务' : '添加 MCP 服务'}</strong>
          <button type="button" className="btn btn-sm" onClick={onClose}><IconX size={14} /></button>
        </div>
        <div className="grid-2">
          <div className="field">
            <label>服务名称（唯一）</label>
            <input className="input mono" value={name} onChange={(e) => setName(e.target.value)} placeholder="例如: github" required />
          </div>
          <div className="field">
            <label>传输方式</label>
            <Choice label="传输方式" value={transport} onChange={setTransport}
              items={choiceItems({http:'Streamable HTTP',sse:'HTTP + SSE (旧版)',stdio:'stdio（服务端本地命令）'})} />
          </div>
        </div>

        {transport === 'stdio' ? (
          <>
            <div className="field">
              <label>启动命令（在控制面服务端运行）</label>
              <input className="input mono" value={command} onChange={(e) => setCommand(e.target.value)} placeholder="例如: npx" required />
            </div>
            <div className="field">
              <label>参数（每行一个）</label>
              <textarea className="textarea" style={{ minHeight: 72 }} value={argsText} onChange={(e) => setArgsText(e.target.value)} placeholder={'-y\n@modelcontextprotocol/server-everything'} />
            </div>
            <div className="field">
              <label>
                环境变量（每行 KEY=VALUE{editing?.has_env ? ` · 已加密保存: ${editing.env_keys?.join(', ') || '有'}，留空保留` : ''}）
              </label>
              <textarea className="textarea" style={{ minHeight: 68 }} value={envText} onChange={(e) => { setEnvText(e.target.value); setClearEnv(false) }} placeholder="API_KEY=xxx" />
              {editing?.has_env && (
                <label className="row muted" style={{ marginTop: 4, cursor: 'pointer' }}>
                  <input type="checkbox" checked={clearEnv} onChange={(e) => setClearEnv(e.target.checked)} /> 清除已保存的环境变量
                </label>
              )}
            </div>
          </>
        ) : (
          <>
            <div className="field">
              <label>MCP 端点 URL</label>
              <input className="input mono" value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://example.com/mcp" required />
            </div>
            <div className="field">
              <label>
                请求头 Headers（每行 Header: Value 或 KEY=VALUE{editing?.has_headers ? ` · 已加密保存: ${editing.header_keys?.join(', ') || '有'}，留空保留` : ''}）
              </label>
              <textarea className="textarea" style={{ minHeight: 72 }} value={headersText} onChange={(e) => { setHeadersText(e.target.value); setClearHeaders(false) }} placeholder="Authorization: Bearer sk-..." />
              {editing?.has_headers && (
                <label className="row muted" style={{ marginTop: 4, cursor: 'pointer' }}>
                  <input type="checkbox" checked={clearHeaders} onChange={(e) => setClearHeaders(e.target.checked)} /> 清除已保存的请求头
                </label>
              )}
            </div>
          </>
        )}

        <label className="toggle" style={{ marginBottom: 12 }}>
          <span>启用此 MCP 服务</span>
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
        </label>
        <button className="btn btn-primary btn-block" disabled={saving}>
          {saving ? '保存中...' : '保存 MCP 服务'}
        </button>
      </form>
    </div>
  )
}

// ---------- OpenViking Memory ----------

function MemoryPanel({
  isAdmin,
  flash,
  onMetaChanged,
}: {
  isAdmin: boolean
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
  onMetaChanged?: () => void
}) {
  const [cfg, setCfg] = useState<MemoryConfig | null>(null)
  const [apiKey, setApiKey] = useState('')
  const [clearKey, setClearKey] = useState(false)
  const [saving, setSaving] = useState(false)
  const [testing, setTesting] = useState(false)
  const [syncing, setSyncing] = useState(false)
  const [status, setStatus] = useState<MemoryStatusResult | null>(null)

  const [query, setQuery] = useState('')
  const [searching, setSearching] = useState(false)
  const [hits, setHits] = useState<MemorySearchHit[] | null>(null)

  const load = useCallback(async () => {
    try {
      const c = await api.getMemoryConfig()
      setCfg(c)
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }, [flash])

  useEffect(() => {
    load()
  }, [load])

  if (!cfg) return <div className="muted">加载中...</div>

  const save = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      const saved = await api.saveMemoryConfig({
        provider: cfg.provider || 'openviking',
        enabled: cfg.enabled,
        base_url: cfg.base_url,
        account: cfg.account,
        ...(clearKey ? { clear_api_key: true } : apiKey.trim() ? { api_key: apiKey.trim() } : {}),
        auto_recall: cfg.auto_recall,
        auto_save: cfg.auto_save,
        recall_limit: cfg.recall_limit,
        recall_max_tokens: cfg.recall_max_tokens,
        sync_skills: cfg.sync_skills,
      })
      setCfg(saved)
      setApiKey('')
      setClearKey(false)
      onMetaChanged?.()
      flash('记忆系统配置已保存')
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setSaving(false)
    }
  }

  const runTest = async () => {
    setTesting(true)
    try {
      const res = await api.testMemory({
        base_url: cfg.base_url,
        account: cfg.account,
        ...(apiKey.trim() ? { api_key: apiKey.trim() } : {}),
      })
      setStatus(res)
      flash(res.ok ? `OpenViking 连接正常 (${res.latency_ms}ms · ${res.total_memories} 条记忆)` : `连接失败: ${res.error}`, res.ok ? 'ok' : 'err')
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setTesting(false)
    }
  }

  const runSearch = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!query.trim()) return
    setSearching(true)
    try {
      const res = await api.searchMemory(query.trim(), 'memory', 8)
      setHits(res.hits)
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setSearching(false)
    }
  }

  const runSyncSkills = async () => {
    setSyncing(true)
    try {
      const res = await api.syncMemorySkills()
      flash(`已同步 ${res.synced} 个 OpenViking 技能到 Skills 列表`)
      onMetaChanged?.()
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setSyncing(false)
    }
  }

  return (
    <div className="stack">
      <form className="card" onSubmit={save} style={{ marginBottom: 0 }}>
        <div className="row-between" style={{ marginBottom: 12 }}>
          <strong style={{ fontSize: 15, display: 'flex', alignItems: 'center', gap: 7 }}>
            <IconBrain size={17} /> OpenViking 长期记忆接入
          </strong>
          <span className={`pill ${cfg.enabled && cfg.base_url ? 'pill-ok' : ''}`}>
            {cfg.enabled && cfg.base_url ? '已启用' : '未启用'}
          </span>
        </div>

        <div className="grid-2">
          <div className="field">
            <label>服务地址 Base URL</label>
            <input
              className="input mono"
              disabled={!isAdmin}
              value={cfg.base_url}
              onChange={(e) => setCfg({ ...cfg, base_url: e.target.value })}
              placeholder="https://memory.example.com"
            />
          </div>
          <div className="field">
            <label>账号 Account / User</label>
            <input
              className="input mono"
              disabled={!isAdmin}
              value={cfg.account}
              onChange={(e) => setCfg({ ...cfg, account: e.target.value })}
              placeholder="demo"
            />
          </div>
        </div>

        <div className="field">
          <label>
            API Key{cfg.has_api_key ? `（已加密保存: ${cfg.api_key_masked}，留空不修改）` : '（通过 X-API-Key 请求头发送）'}
          </label>
          <input
            className="input mono"
            type="password"
            disabled={!isAdmin}
            value={apiKey}
            onChange={(e) => { setApiKey(e.target.value); setClearKey(false) }}
            placeholder={cfg.has_api_key ? '留空保留原 Key' : '粘贴 OpenViking API Key'}
          />
          {isAdmin && cfg.has_api_key && (
            <label className="row muted" style={{ marginTop: 6, cursor: 'pointer' }}>
              <input type="checkbox" checked={clearKey} onChange={(e) => setClearKey(e.target.checked)} /> 清除已保存的 API Key
            </label>
          )}
        </div>

        <div className="grid-2">
          <div className="field">
            <label>每次召回条数 (limit)</label>
            <input
              className="input mono"
              type="number"
              min={1}
              max={20}
              disabled={!isAdmin}
              value={cfg.recall_limit}
              onChange={(e) => setCfg({ ...cfg, recall_limit: parseInt(e.target.value, 10) || 5 })}
            />
          </div>
          <div className="field">
            <label>最大召回 Tokens (max_tokens)</label>
            <input
              className="input mono"
              type="number"
              min={200}
              max={16000}
              step={100}
              disabled={!isAdmin}
              value={cfg.recall_max_tokens}
              onChange={(e) => setCfg({ ...cfg, recall_max_tokens: parseInt(e.target.value, 10) || 1500 })}
            />
          </div>
        </div>

        <div className="card" style={{ padding: '4px 14px', marginBottom: 12, background: 'var(--input-bg)' }}>
          <label className="toggle">
            <span>启用 OpenViking 记忆系统</span>
            <input type="checkbox" disabled={!isAdmin} checked={cfg.enabled} onChange={(e) => setCfg({ ...cfg, enabled: e.target.checked })} />
          </label>
          <label className="toggle">
            <span>对话前自动召回相关长期记忆（注入系统提示词）</span>
            <input type="checkbox" disabled={!isAdmin} checked={cfg.auto_recall} onChange={(e) => setCfg({ ...cfg, auto_recall: e.target.checked })} />
          </label>
          <label className="toggle">
            <span>对话完成后自动保存并提交给 OpenViking 提炼</span>
            <input type="checkbox" disabled={!isAdmin} checked={cfg.auto_save} onChange={(e) => setCfg({ ...cfg, auto_save: e.target.checked })} />
          </label>
        </div>

        {status && (
          <div className={`alert ${status.ok ? 'alert-ok' : 'alert-err'}`}>
            {status.ok ? (
              <div className="stack" style={{ gap: 4 }}>
                <div className="row" style={{ gap: 6 }}>
                  <IconCheck size={14} /> 连接成功 · 账号 <strong>{status.user || cfg.account}</strong> · 延迟 {status.latency_ms}ms · 记忆总数 <strong>{status.total_memories}</strong>
                </div>
                {status.by_category && (
                  <div className="row" style={{ gap: 6 }}>
                    {Object.entries(status.by_category).map(([k, v]) => (
                      <span key={k} className="pill">{k}: {v}</span>
                    ))}
                  </div>
                )}
              </div>
            ) : (
              <>连接失败：{status.error}</>
            )}
          </div>
        )}

        {isAdmin && (
          <div className="row">
            <button className="btn btn-primary" disabled={saving}>
              {saving ? '保存中...' : '保存配置'}
            </button>
            <button type="button" className="btn" disabled={testing} onClick={runTest}>
              <IconRefresh size={14} /> {testing ? '测试中...' : '测试连接'}
            </button>
            <button type="button" className="btn" disabled={syncing || !cfg.base_url} onClick={runSyncSkills}>
              <IconBook size={14} /> {syncing ? '同步中...' : '同步远端技能'}
            </button>
          </div>
        )}
      </form>

      <div className="card" style={{ marginBottom: 0 }}>
        <div style={{ fontWeight: 600, fontSize: 14, marginBottom: 8 }}>记忆检索测试</div>
        <form className="row" style={{ flexWrap: 'nowrap' }} onSubmit={runSearch}>
          <input
            className="input"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="输入关键词测试 OpenViking 语义检索..."
          />
          <button className="btn btn-primary" style={{ flexShrink: 0 }} disabled={searching || !cfg.base_url}>
            <IconSearch size={14} /> {searching ? '检索中...' : '检索'}
          </button>
        </form>
        {hits && (
          <div className="stack" style={{ marginTop: 10 }}>
            {hits.length === 0 ? (
              <div className="muted">未检索到相关记忆</div>
            ) : (
              hits.map((h, i) => (
                <div key={`${h.uri}-${i}`} className="tool-card" style={{ marginLeft: 0, padding: '10px 12px', background: 'var(--surface-subtle)' }}>
                  <div className="row-between">
                    <span className="pill pill-low">{h.context_type || 'memory'}</span>
                    <span className="muted mono">score {h.score.toFixed(3)}</span>
                  </div>
                  <div className="muted mono" style={{ marginTop: 4, wordBreak: 'break-all' }}>{h.uri}</div>
                  {h.abstract && <div style={{ marginTop: 4, fontSize: 13 }}>{h.abstract}</div>}
                </div>
              ))
            )}
          </div>
        )}
      </div>
    </div>
  )
}
