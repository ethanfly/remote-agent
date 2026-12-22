import { useCallback, useEffect, useState } from 'react'
import { api } from './api'
import { IconCheck, IconCpu, IconPlus, IconRefresh, IconTrash, IconX } from './Icons'
import type { ModelProfile, User } from './types'

const PRESETS = [
  { key: 'vllm', label: 'vLLM 本地/内网', base_url: 'http://127.0.0.1:8000/v1', api_key: '', model: '' },
  { key: 'ollama', label: 'Ollama', base_url: 'http://127.0.0.1:11434/v1', api_key: '', model: '' },
  { key: 'deepseek', label: 'DeepSeek', base_url: 'https://api.deepseek.com/v1', api_key: '', model: 'deepseek-chat' },
  { key: 'openai', label: 'OpenAI', base_url: 'https://api.openai.com/v1', api_key: '', model: 'gpt-4o-mini' },
]

export function ModelsView({
  user,
  onModelsUpdated,
  flash,
}: {
  user: User
  onModelsUpdated: (list: ModelProfile[]) => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [models, setModels] = useState<ModelProfile[]>([])
  const [activeSource, setActiveSource] = useState('none')
  const [showModal, setShowModal] = useState(false)
  const [editing, setEditing] = useState<ModelProfile | null>(null)
  const [testResults, setTestResults] = useState<Record<string, { ok: boolean; latency_ms?: number; reply?: string; error?: string; busy?: boolean }>>({})

  const load = useCallback(async () => {
    try {
      const res = await api.listModels()
      setModels(res.models)
      setActiveSource(res.active_source)
      onModelsUpdated(res.models)
    } catch (err) {
      flash((err as Error).message, 'err')
    }
  }, [onModelsUpdated, flash])

  useEffect(() => {
    load()
  }, [load])

  const isAdmin = user.role === 'admin'

  const runTest = async (m: ModelProfile) => {
    setTestResults((p) => ({ ...p, [m.id]: { ok: false, busy: true } }))
    try {
      const res = await api.testModel({ model_id: m.id })
      setTestResults((p) => ({ ...p, [m.id]: res }))
      flash(res.ok ? `连接成功 (${res.latency_ms}ms)` : `连接失败: ${res.error}`, res.ok ? 'ok' : 'err')
    } catch (err) {
      setTestResults((p) => ({ ...p, [m.id]: { ok: false, error: (err as Error).message } }))
      flash((err as Error).message, 'err')
    }
  }

  return (
    <div style={{ maxWidth: 960, margin: '0 auto' }}>
      <div className="row-between" style={{ marginBottom: 14 }}>
        <div>
          <h2 style={{ margin: 0, fontSize: 19, display: 'flex', alignItems: 'center', gap: 8 }}>
            <IconCpu size={20} /> 模型管理（vLLM / OpenAI 兼容）
          </h2>
          <div className="muted" style={{ marginTop: 4 }}>
            支持无 API Key 的本地 vLLM、Ollama 及任意 OpenAI 兼容接口；Key 在服务端使用 AES-256-GCM 加密存储
          </div>
        </div>
        {isAdmin && (
          <button
            className="btn btn-primary"
            onClick={() => {
              setEditing(null)
              setShowModal(true)
            }}
          >
            <IconPlus size={15} /> 添加模型
          </button>
        )}
      </div>

      {activeSource === 'env' && models.length === 0 && (
        <div className="alert alert-info">当前正在使用服务端 <code>.env</code> 中的默认模型配置。添加模型后会优先使用网页端配置。</div>
      )}

      {models.length === 0 && activeSource === 'none' && (
        <div className="card" style={{ textAlign: 'center', padding: 38 }}>
          <div className="hero-badge"><IconCpu size={24} /></div>
          <div style={{ fontSize: 16, fontWeight: 600, marginBottom: 6 }}>还没有配置任何模型</div>
          <div className="muted" style={{ marginBottom: 16 }}>
            点击「添加模型」接入你的 vLLM 服务（例如 <code>http://你的IP:8000/v1</code>），支持一键拉取 <code>/v1/models</code> 列表。
          </div>
          {isAdmin && (
            <button className="btn btn-primary" onClick={() => { setEditing(null); setShowModal(true) }}>
              <IconPlus size={15} /> 添加首个 vLLM 模型
            </button>
          )}
        </div>
      )}

      <div className="grid-2">
        {models.map((m) => {
          const tr = testResults[m.id]
          return (
            <div key={m.id} className={`card ${m.is_default ? 'model-card-active' : ''}`}>
              <div className="row-between">
                <div className="row">
                  <strong style={{ fontSize: 15 }}>{m.name}</strong>
                  <span className="pill">{m.provider.toUpperCase()}</span>
                  {m.is_default && <span className="pill pill-ok">默认</span>}
                </div>
                {tr && !tr.busy && (
                  <span className={`pill ${tr.ok ? 'pill-ok' : 'pill-critical'}`}>
                    {tr.ok ? `${tr.latency_ms}ms` : '失败'}
                  </span>
                )}
              </div>
              <div className="muted mono" style={{ marginTop: 8, wordBreak: 'break-all' }}>
                模型: <span style={{ color: '#e2e8f0' }}>{m.model}</span>
              </div>
              <div className="muted mono" style={{ marginTop: 3, wordBreak: 'break-all' }}>
                地址: {m.base_url}
              </div>
              <div className="muted" style={{ marginTop: 3 }}>
                API Key: {m.has_api_key ? <span className="mono">{m.api_key_masked}</span> : '无（免鉴权模式）'}
                {m.max_tokens > 0 ? ` · max_tokens=${m.max_tokens}` : ''}
                {m.temperature > 0 ? ` · temp=${m.temperature}` : ''}
              </div>
              {tr && tr.error && <div className="alert alert-err" style={{ marginTop: 8, marginBottom: 0 }}>{tr.error}</div>}
              {tr && tr.ok && tr.reply && <div className="muted" style={{ marginTop: 6 }}>测试回复: “{tr.reply}”</div>}

              {isAdmin && (
                <div className="row" style={{ marginTop: 12 }}>
                  {!m.is_default && (
                    <button
                      className="btn btn-primary btn-sm"
                      onClick={async () => {
                        await api.activateModel(m.id)
                        flash(`已设为默认模型: ${m.name}`)
                        await load()
                      }}
                    >
                      <IconCheck size={13} /> 设为默认
                    </button>
                  )}
                  <button className="btn btn-sm" disabled={tr?.busy} onClick={() => runTest(m)}>
                    <IconRefresh size={13} /> {tr?.busy ? '测试中...' : '测试连接'}
                  </button>
                  <button className="btn btn-sm" onClick={() => { setEditing(m); setShowModal(true) }}>
                    编辑
                  </button>
                  <button
                    className="btn btn-danger btn-sm"
                    onClick={async () => {
                      if (!confirm(`确定删除模型配置 "${m.name}"？`)) return
                      await api.deleteModel(m.id)
                      flash('已删除模型配置')
                      await load()
                    }}
                  >
                    <IconTrash size={13} />
                  </button>
                </div>
              )}
            </div>
          )
        })}
      </div>

      {showModal && (
        <ModelFormModal
          editing={editing}
          onClose={() => setShowModal(false)}
          onSaved={async () => {
            setShowModal(false)
            await load()
            flash(editing ? '模型配置已更新' : '模型已添加')
          }}
          flash={flash}
        />
      )}
    </div>
  )
}

function ModelFormModal({
  editing,
  onClose,
  onSaved,
  flash,
}: {
  editing: ModelProfile | null
  onClose: () => void
  onSaved: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [name, setName] = useState(editing?.name || '')
  const [provider, setProvider] = useState(editing?.provider || 'vllm')
  const [baseURL, setBaseURL] = useState(editing?.base_url || 'http://127.0.0.1:8000/v1')
  const [apiKey, setApiKey] = useState('')
  const [clearKey, setClearKey] = useState(false)
  const [model, setModel] = useState(editing?.model || '')
  const [temperature, setTemperature] = useState(editing ? String(editing.temperature || '') : '')
  const [maxTokens, setMaxTokens] = useState(editing ? String(editing.max_tokens || '') : '')
  const [systemPrompt, setSystemPrompt] = useState(editing?.system_prompt || '')
  const [isDefault, setIsDefault] = useState(editing?.is_default ?? false)
  const [discovered, setDiscovered] = useState<string[]>([])
  const [discovering, setDiscovering] = useState(false)
  const [saving, setSaving] = useState(false)

  const handleDiscover = async () => {
    if (!baseURL.trim()) return
    setDiscovering(true)
    try {
      const res = await api.discoverModels({
        model_id: editing?.id,
        base_url: baseURL.trim(),
        api_key: apiKey.trim() || undefined,
      })
      const ids = (res.models || []).map((m) => m.id)
      setDiscovered(ids)
      if (ids.length > 0 && !model) setModel(ids[0])
      flash(ids.length > 0 ? `探测到 ${ids.length} 个模型` : '服务连通，但未返回模型列表', ids.length > 0 ? 'ok' : 'info')
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setDiscovering(false)
    }
  }

  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    setSaving(true)
    try {
      const payload = {
        name: name.trim() || model.trim(),
        provider,
        base_url: baseURL.trim(),
        model: model.trim(),
        temperature: temperature ? Number(temperature) : 0,
        max_tokens: maxTokens ? Number(maxTokens) : 0,
        system_prompt: systemPrompt,
        is_default: isDefault,
      }
      if (editing) {
        await api.updateModel(editing.id, {
          ...payload,
          ...(apiKey.trim() ? { api_key: apiKey.trim() } : {}),
          clear_api_key: clearKey,
        })
      } else {
        await api.createModel({
          ...payload,
          api_key: apiKey.trim(),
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
        <div className="row-between" style={{ marginBottom: 14 }}>
          <strong style={{ fontSize: 16 }}>{editing ? '编辑模型配置' : '添加 vLLM / OpenAI 兼容模型'}</strong>
          <button type="button" className="btn btn-sm" onClick={onClose}><IconX size={14} /></button>
        </div>

        {!editing && (
          <div className="row" style={{ marginBottom: 12 }}>
            {PRESETS.map((p) => (
              <button
                key={p.key}
                type="button"
                className={`btn btn-sm ${provider === p.key ? 'btn-primary' : ''}`}
                onClick={() => {
                  setProvider(p.key)
                  setBaseURL(p.base_url)
                  if (p.model) setModel(p.model)
                }}
              >
                {p.label}
              </button>
            ))}
          </div>
        )}

        <div className="grid-2">
          <div className="field">
            <label>显示备注名称</label>
            <input className="input" value={name} onChange={(e) => setName(e.target.value)} placeholder="例如: Qwen2.5-Coder-32B (vLLM)" />
          </div>
          <div className="field">
            <label>类型</label>
            <select className="select" value={provider} onChange={(e) => setProvider(e.target.value)}>
              <option value="vllm">vLLM</option>
              <option value="ollama">Ollama</option>
              <option value="deepseek">DeepSeek</option>
              <option value="openai">OpenAI</option>
              <option value="custom">自定义 OpenAI 兼容</option>
            </select>
          </div>
        </div>

        <div className="field">
          <label>API Base URL（含 /v1）</label>
          <div className="row" style={{ flexWrap: 'nowrap' }}>
            <input className="input mono" value={baseURL} onChange={(e) => setBaseURL(e.target.value)} placeholder="http://127.0.0.1:8000/v1" required />
            <button type="button" className="btn btn-sm" style={{ flexShrink: 0, whiteSpace: 'nowrap' }} disabled={discovering} onClick={handleDiscover}>
              <IconRefresh size={13} /> {discovering ? '探测中...' : '拉取模型'}
            </button>
          </div>
        </div>

        <div className="field">
          <label>API Key（本地 vLLM 免密可留空{editing?.has_api_key ? ` · 已保存 ${editing.api_key_masked}，留空保留原 Key` : ''}）</label>
          <input className="input mono" type="password" value={apiKey} onChange={(e) => { setApiKey(e.target.value); setClearKey(false) }} placeholder={editing?.has_api_key ? '留空不修改' : '可选，免密 vLLM 直接留空'} />
          {editing?.has_api_key && (
            <label className="row muted" style={{ marginTop: 6, cursor: 'pointer' }}>
              <input type="checkbox" checked={clearKey} onChange={(e) => setClearKey(e.target.checked)} /> 清除已保存的 API Key
            </label>
          )}
        </div>

        <div className="field">
          <label>模型名称（Model ID）</label>
          {discovered.length > 0 ? (
            <select className="select mono" value={model} onChange={(e) => setModel(e.target.value)}>
              {discovered.map((id) => <option key={id} value={id}>{id}</option>)}
            </select>
          ) : (
            <input className="input mono" value={model} onChange={(e) => setModel(e.target.value)} placeholder="例如: Qwen/Qwen2.5-Coder-32B-Instruct" required />
          )}
          {discovered.length > 0 && (
            <button type="button" className="btn btn-sm" style={{ marginTop: 6 }} onClick={() => setDiscovered([])}>改为手动输入</button>
          )}
        </div>

        <div className="grid-2">
          <div className="field">
            <label>Temperature（可选，0=默认）</label>
            <input className="input mono" type="number" step="0.1" min="0" max="2" value={temperature} onChange={(e) => setTemperature(e.target.value)} placeholder="0.2" />
          </div>
          <div className="field">
            <label>Max Tokens（可选，0=默认）</label>
            <input className="input mono" type="number" min="0" max="131072" value={maxTokens} onChange={(e) => setMaxTokens(e.target.value)} placeholder="4096" />
          </div>
        </div>

        <div className="field">
          <label>附加系统提示词（可选）</label>
          <textarea className="textarea" style={{ minHeight: 60 }} value={systemPrompt} onChange={(e) => setSystemPrompt(e.target.value)} placeholder="可选：给该模型追加的团队规范或习惯" />
        </div>

        <label className="toggle" style={{ marginBottom: 12 }}>
          <span>设为默认模型</span>
          <input type="checkbox" checked={isDefault} onChange={(e) => setIsDefault(e.target.checked)} />
        </label>

        <button className="btn btn-primary btn-block" disabled={saving}>
          {saving ? '保存中...' : editing ? '保存修改' : '添加模型'}
        </button>
      </form>
    </div>
  )
}
