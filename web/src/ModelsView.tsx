import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from './api'
import { Choice, choiceItems } from './Choice'
import { IconBrain, IconCheck, IconCpu, IconPlus, IconRefresh, IconTrash } from './Icons'
import { mergeCatalog, modelRow, type ModelRow } from './endpointModels'
import { WorkspaceDialog } from './WorkspaceDialog'
import type { ModelProfile, User } from './types'

const presets: Record<string, string> = {
  vllm: 'http://127.0.0.1:8000/v1',
  ollama: 'http://127.0.0.1:11434/v1',
  deepseek: 'https://api.deepseek.com/v1',
  openai: 'https://api.openai.com/v1',
  custom: '',
}
const types: Record<string, string> = {
  vllm: 'vLLM',
  ollama: 'Ollama',
  deepseek: 'DeepSeek',
  openai: 'OpenAI',
  custom: 'OpenAI 兼容',
}
const levels: Record<string, string> = {
  default: '沿用上游',
  none: '关闭',
  minimal: '最低',
  low: '低',
  medium: '中',
  high: '高',
  xhigh: '极高',
  max: '最大',
}
const autoText = (m: Pick<ModelProfile, 'auto_effort'>) => `自动 · ${levels[m.auto_effort || 'default'] || '沿用上游'}`
const endpointTitle = (m: ModelProfile) => m.endpoint_name || types[m.provider] || m.provider
type TestResult = { ok: boolean; latency_ms?: number; reply?: string; error?: string; busy?: boolean }

export function ModelsView({
  user,
  onModelsUpdated,
  refreshMeta,
  flash,
}: {
  user: User
  onModelsUpdated: (list: ModelProfile[]) => void
  refreshMeta: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const [models, setModels] = useState<ModelProfile[]>([])
  const [source, setSource] = useState('')
  const [editing, setEditing] = useState<ModelProfile[] | null>(null)
  const [tests, setTests] = useState<Record<string, TestResult>>({})
  const [filter, setFilter] = useState('')
  const admin = user.role === 'admin'
  const load = useCallback(async () => {
    try {
      const res = await api.listModels()
      setModels(res.models)
      setSource(res.active_source)
      onModelsUpdated(res.models)
    } catch (e) {
      flash((e as Error).message, 'err')
    }
  }, [onModelsUpdated, flash])
  useEffect(() => {
    void load()
  }, [load])
  async function change(fn: () => Promise<unknown>, msg: string) {
    try {
      await fn()
      flash(msg)
      await load()
      refreshMeta()
    } catch (e) {
      flash((e as Error).message, 'err')
    }
  }
  async function test(m: ModelProfile) {
    setTests((p) => ({ ...p, [m.id]: { busy: true, ok: false } }))
    try {
      const result = await api.testModel({ model_id: m.id })
      setTests((p) => ({ ...p, [m.id]: result }))
    } catch (e) {
      setTests((p) => ({ ...p, [m.id]: { ok: false, error: (e as Error).message } }))
    }
  }
  const endpoints = new Map<string, ModelProfile[]>()
  for (const m of models) {
    const key = m.endpoint_id || m.id
    if (!endpoints.has(key)) endpoints.set(key, [])
    endpoints.get(key)!.push(m)
  }
  const query = filter.trim().toLowerCase()
  const groups = Array.from(endpoints.values())
    .map((rows) => ({
      rows,
      visible: rows.filter((m) =>
        [m.name, m.model, m.base_url, endpointTitle(m)].some((t) => t.toLowerCase().includes(query)),
      ),
    }))
    .filter((g) => g.visible.length)
  return (
    <div className="page-container">
      <div className="page-head">
        <div>
          <h2 className="page-title">
            <IconCpu size={21} />
            模型中心
          </h2>
          <div className="page-desc">
            {endpoints.size} 个供应商端点 · {models.length} 个模型 · 同一端点共用地址和密钥
          </div>
        </div>
        {admin && (
          <button className="btn btn-primary" onClick={() => setEditing([])}>
            <IconPlus size={15} />
            添加端点
          </button>
        )}
      </div>
      {source === 'env' && (
        <div className="alert alert-info">正在使用服务端环境变量中的模型。保存首个端点后将优先使用这里的配置。</div>
      )}
      {!models.length && source && (
        <div className="workspace-empty">
          <IconCpu size={24} />
          <strong>还没有配置模型端点</strong>
          <span>{admin ? '添加供应商地址，即可拉取并勾选多个模型。' : '请联系管理员添加供应商端点。'}</span>
        </div>
      )}
      <div className="workspace-stack endpoint-list">
        {!!models.length && (
          <input
            type="search"
            className="input"
            aria-label="搜索供应商或模型"
            placeholder="搜索供应商、地址或模型 ID"
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          />
        )}
        {!!models.length && !groups.length && <div className="workspace-empty">没有匹配的模型</div>}
        {groups.map(({ rows, visible }) => {
          const endpoint = rows[0]
          return (
            <section className="card endpoint-card" key={endpoint.endpoint_id || endpoint.id}>
              <header className="row-between">
                <div className="endpoint-heading">
                  <span className="workspace-icon">
                    <IconCpu size={19} />
                  </span>
                  <div>
                    <div className="row">
                      <strong>{endpointTitle(endpoint)}</strong>
                      <span className="pill">{rows.length} 个模型</span>
                      {endpoint.endpoint_name && (
                        <span className="pill pill-low">{types[endpoint.provider] || endpoint.provider}</span>
                      )}
                    </div>
                    <div className="muted mono">
                      {endpoint.base_url} · {endpoint.has_api_key ? endpoint.api_key_masked : '免密'}
                    </div>
                  </div>
                </div>
                {admin && (
                  <button className="btn btn-sm" onClick={() => setEditing(rows)}>
                    配置端点
                  </button>
                )}
              </header>
              {visible.map((m) => {
                const tr = tests[m.id]
                return (
                  <div className="endpoint-row" key={m.id}>
                    <div className="row-between">
                      <div className="endpoint-summary">
                        <div className="row">
                          <strong>{m.name}</strong>
                          {m.is_default && <span className="pill pill-ok">默认</span>}
                          <span className="pill pill-low">
                            <IconBrain size={12} />
                            {levels[m.reasoning_effort || 'auto'] || autoText(m)}
                          </span>
                          {tr && !tr.busy && (
                            <span className={`pill ${tr.ok ? 'pill-ok' : 'pill-critical'}`}>
                              {tr.ok ? `${tr.latency_ms} ms` : '连接失败'}
                            </span>
                          )}
                        </div>
                        <div className="muted mono">
                          {[
                            m.model !== m.name ? m.model : '',
                            m.max_tokens ? `Max Tokens ${m.max_tokens}` : '',
                            m.temperature ? `温度 ${m.temperature}` : '',
                          ]
                            .filter(Boolean)
                            .join(' · ')}
                        </div>
                      </div>
                      {admin && (
                        <div className="row">
                          {!m.is_default && (
                            <button
                              className="btn btn-ghost btn-sm"
                              onClick={() => change(() => api.activateModel(m.id), '已更新默认模型')}
                            >
                              <IconCheck size={13} />
                              设为默认
                            </button>
                          )}
                          <button className="btn btn-sm" disabled={tr?.busy} onClick={() => test(m)}>
                            <IconRefresh size={13} />
                            {tr?.busy ? '测试中…' : '测试连接'}
                          </button>
                          <button
                            className="icon-btn"
                            title={`删除 ${m.name}`}
                            onClick={() => {
                              if (confirm(`确定删除模型「${m.name}」？引用此模型的项目将失去模型配置。`))
                                void change(() => api.deleteModel(m.id), '已删除模型')
                            }}
                          >
                            <IconTrash size={15} />
                          </button>
                        </div>
                      )}
                    </div>
                    {tr?.error && (
                      <div role="alert" className="alert alert-err">
                        {tr.error}
                      </div>
                    )}
                    {tr?.ok && tr.reply && <div className="muted">测试回复：{tr.reply}</div>}
                  </div>
                )
              })}
            </section>
          )
        })}
      </div>
      {editing && (
        <EndpointDialog
          initial={editing}
          first={!models.length}
          close={() => setEditing(null)}
          saved={(count) => {
            setEditing(null)
            setTests({})
            setFilter('')
            void load()
            refreshMeta()
            flash(`已保存端点，共 ${count} 个模型`)
          }}
        />
      )}
    </div>
  )
}

function EndpointDialog({
  initial,
  first,
  close,
  saved,
}: {
  initial: ModelProfile[]
  first: boolean
  close: () => void
  saved: (count: number) => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const original = initial[0]
  const [provider, setProvider] = useState(original?.provider || 'vllm')
  const [name, setName] = useState(original?.endpoint_name || '')
  const [url, setURL] = useState(original?.base_url || presets.vllm)
  const [key, setKey] = useState('')
  const [clear, setClear] = useState(false)
  const [rows, setRows] = useState<ModelRow[]>(() => initial.map((m) => modelRow(m.model, m)))
  const [filter, setFilter] = useState('')
  const [onlyChecked, setOnlyChecked] = useState(false)
  const [manual, setManual] = useState('')
  const [active, setActive] = useState(initial.find((m) => m.is_default)?.model || '')
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const [confirmed, setConfirmed] = useState(false)
  useEffect(() => {
    dialog.current?.showModal()
  }, [])
  const base = url.trim().replace(/\/+$/, '')
  const changed = !!original && base !== original.base_url.replace(/\/+$/, '')
  const needKey = changed && original.has_api_key && !clear && !key.trim()
  const selected = rows.filter((m) => m.checked)
  const selectedIds = new Set(selected.map((m) => m.id))
  const removed = initial.filter((m) => !selectedIds.has(m.id))
  const visible = rows.filter(
    (m) => (!onlyChecked || m.checked) && `${m.model} ${m.name}`.toLowerCase().includes(filter.trim().toLowerCase()),
  )
  const mustDefault = first || initial.some((m) => m.is_default)
  const defaultId = selected.some((m) => m.model === active) ? active : mustDefault ? selected[0]?.model || '' : ''
  function edit(id: string, patch: Partial<ModelRow>) {
    if ('checked' in patch) setConfirmed(false)
    setRows((prev) => prev.map((row) => (row.model === id ? { ...row, ...patch } : row)))
  }
  function resetDiscovery() {
    setMessage('')
    setError('')
    setFilter('')
    setOnlyChecked(false)
    setConfirmed(false)
    setRows((prev) =>
      prev.filter((m) => m.id || m.manual).map((m) => ({ ...m, reasoning_hint: undefined, auto_effort: undefined })),
    )
  }
  async function discover() {
    setLoading(true)
    setError('')
    setMessage('')
    try {
      const res = await api.discoverModels({
        model_id: !clear && !changed ? original?.id : undefined,
        base_url: base,
        api_key: key.trim() || undefined,
      })
      const catalog = res.models || []
      setRows((prev) => mergeCatalog(prev, catalog))
      setFilter('')
      setOnlyChecked(false)
      setMessage(
        catalog.length ? `拉取到 ${catalog.length} 个模型，新增项需手动勾选。` : '上游没有返回模型，可手动添加 ID。',
      )
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setLoading(false)
    }
  }
  function add() {
    const id = manual.trim()
    if (!id) return
    if (rows.some((m) => m.model === id)) edit(id, { checked: true })
    else setRows((prev) => [{ ...modelRow(id), manual: true, checked: true }, ...prev])
    setManual('')
    setFilter('')
    setOnlyChecked(false)
    setConfirmed(false)
  }
  async function save() {
    if (saving || loading || !selected.length || needKey || !base || (removed.length && !confirmed)) return
    setSaving(true)
    setError('')
    try {
      const res = await api.saveEndpoint({
        endpoint_id: original?.endpoint_id,
        endpoint_name: name.trim(),
        base_url: base,
        provider,
        api_key: key.trim() || undefined,
        clear_api_key: clear,
        previous: Object.fromEntries(initial.map((m) => [m.id, m.updated_at])),
        remove: removed.map((m) => m.id),
        models: selected.map(
          ({ id, name, model, temperature, max_tokens, system_prompt, reasoning_effort, reasoning_hint }) => ({
            id,
            name: name.trim() || model,
            model,
            temperature,
            max_tokens,
            system_prompt,
            reasoning_effort,
            reasoning_hint,
            is_default: model === defaultId,
          }),
        ),
      })
      saved(res.count)
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setSaving(false)
    }
  }
  return (
    <WorkspaceDialog
      dialog={dialog}
      title={original ? '配置供应商端点' : '添加供应商端点'}
      subtitle="OpenAI 兼容接口 · 密钥在服务端加密保存"
      icon={<IconCpu size={20} />}
      onClose={close}
    >
      <div className="workspace-stack endpoint-form">
        <fieldset disabled={loading || saving} className="workspace-stack">
          <div className="workspace-grid">
            <label>
              供应商名称
              <input value={name} onChange={(e) => setName(e.target.value)} placeholder="选填，例如：团队网关" />
            </label>
            <label>
              接口类型
              <Choice
                label="接口类型"
                value={provider}
                items={choiceItems(types)}
                onChange={(value) => {
                  setProvider(value)
                  setKey('')
                  setClear(false)
                  resetDiscovery()
                  if (!original || url === presets[provider]) setURL(presets[value])
                }}
              />
            </label>
          </div>
          <label>
            API Base URL
            <input
              className="mono"
              type="url"
              value={url}
              onChange={(e) => {
                setURL(e.target.value)
                setKey('')
                resetDiscovery()
              }}
              placeholder="https://api.example.com/v1"
            />
          </label>
          <div className="workspace-inline">
            <label>
              API Key
              <input
                type="password"
                autoComplete="new-password"
                value={key}
                onChange={(e) => {
                  setKey(e.target.value)
                  setClear(false)
                }}
                placeholder={original?.has_api_key ? `留空保留 ${original.api_key_masked}` : '免密端点可留空'}
              />
            </label>
            <button type="button" className="btn btn-primary" onClick={discover} disabled={!base || needKey}>
              <IconRefresh size={14} />
              {loading ? '拉取中…' : '拉取模型列表'}
            </button>
          </div>
          {original?.has_api_key && (
            <label>
              <input
                type="checkbox"
                checked={clear}
                onChange={(e) => {
                  setClear(e.target.checked)
                  setKey('')
                }}
              />
              清除该端点的已保存密钥
            </label>
          )}
          {needKey && <small>地址已修改，请重新输入密钥或勾选清除。</small>}
        </fieldset>
        <fieldset disabled={saving} className="endpoint-catalog">
          <div className="row-between">
            <strong>
              模型列表 · {selected.length} / {rows.length}
            </strong>
            {!!rows.length && (
              <label>
                <input type="checkbox" checked={onlyChecked} onChange={(e) => setOnlyChecked(e.target.checked)} />
                只看已选
              </label>
            )}
          </div>
          <div role="status">{message}</div>
          {!!rows.length && (
            <input
              type="search"
              placeholder="搜索模型名称或 ID"
              aria-label="搜索模型"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
            />
          )}
          {!!rows.length && (
            <div className="catalog-rows">
              {!visible.length && <div className="workspace-empty">没有匹配的模型</div>}
              {visible.map((row) => (
                <div className="catalog-entry" key={row.model}>
                  <div className="catalog-line">
                    <label>
                      <input
                        type="checkbox"
                        checked={row.checked}
                        onChange={(e) => edit(row.model, { checked: e.target.checked })}
                      />
                      <span className="mono">{row.model}</span>
                      {row.id && <span className="pill">已配置</span>}
                    </label>
                    <Choice
                      icon={<IconBrain size={13} />}
                      label={`${row.model} 思考等级`}
                      disabled={!row.checked}
                      value={row.reasoning_effort}
                      onChange={(v) => edit(row.model, { reasoning_effort: v })}
                      items={[
                        {
                          value: 'auto',
                          label: row.manual ? '自动识别' : autoText(row),
                          hint: '优先使用上游建议，否则按模型 ID 识别',
                        },
                        ...choiceItems(levels),
                      ]}
                    />
                  </div>
                  {row.checked && (
                    <details className="catalog-options">
                      <summary>模型别名与高级参数</summary>
                      <div className="workspace-stack">
                        <label>
                          显示名称
                          <input value={row.name} onChange={(e) => edit(row.model, { name: e.target.value })} />
                        </label>
                        <div className="workspace-grid">
                          <label>
                            温度
                            <input
                              type="number"
                              min="0"
                              max="2"
                              step="0.1"
                              placeholder="上游默认"
                              value={row.temperature || ''}
                              onChange={(e) => edit(row.model, { temperature: Number(e.target.value) })}
                            />
                          </label>
                          <label>
                            最大输出 Token
                            <input
                              type="number"
                              min="0"
                              max="131072"
                              placeholder="上游默认"
                              value={row.max_tokens || ''}
                              onChange={(e) => edit(row.model, { max_tokens: Number(e.target.value) })}
                            />
                          </label>
                        </div>
                        <label>
                          附加系统提示词
                          <textarea
                            rows={3}
                            value={row.system_prompt}
                            onChange={(e) => edit(row.model, { system_prompt: e.target.value })}
                          />
                        </label>
                      </div>
                    </details>
                  )}
                </div>
              ))}
            </div>
          )}
          {!rows.length && <div className="workspace-empty">拉取后勾选要使用的模型，或手动添加模型 ID。</div>}
          <div className="workspace-inline">
            <input
              className="mono"
              aria-label="手动输入模型 ID"
              placeholder="手动输入模型 ID"
              value={manual}
              onChange={(e) => setManual(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && !e.nativeEvent.isComposing) add()
              }}
            />
            <button className="btn" disabled={!manual.trim()} onClick={add}>
              <IconPlus size={14} />
              添加
            </button>
          </div>
          <small>思考等级默认自动识别，未知模型沿用上游设置。手动指定前请确认接口支持该等级。</small>
        </fieldset>
        {selected.length > 0 && (
          <label>
            全局默认模型
            <Choice
              disabled={saving}
              label="全局默认模型"
              value={defaultId}
              onChange={setActive}
              items={[
                ...(!mustDefault ? [{ value: '', label: '保留当前默认模型' }] : []),
                ...selected.map((m) => ({ value: m.model, label: m.name || m.model, hint: m.model })),
              ]}
            />
          </label>
        )}
        {!!removed.length && (
          <label className="alert alert-err">
            <input type="checkbox" checked={confirmed} onChange={(e) => setConfirmed(e.target.checked)} />
            确认移除 {removed.map((m) => m.model).join('、')}。使用这些模型的项目将受影响。
          </label>
        )}
        {error && <div role="alert">{error}</div>}
        <div className="workspace-footer">
          <button className="btn" onClick={close} disabled={saving}>
            取消
          </button>
          <button
            className="btn btn-primary"
            disabled={saving || loading || !base || needKey || !selected.length || (!!removed.length && !confirmed)}
            onClick={save}
          >
            {saving ? '保存中…' : `保存 ${selected.length} 个模型`}
          </button>
        </div>
      </div>
    </WorkspaceDialog>
  )
}
