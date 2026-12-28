import { useEffect, useState } from 'react'
import { req } from './api'
import { IconCpu, IconRefresh } from './Icons'

type Settings = {
  freehand_max_turns: number
  classic_max_steps: number
  auto_compact: boolean
  repeat_guard: boolean
}
type View = { settings: Settings; overridden: boolean }
const path = '/api/v1/system/execution'
const limits = [
  ['freehand_max_turns', 'FreeHand 轮次上限', '轮'],
  ['classic_max_steps', '经典多工具步数上限', '步'],
] as const

export function ExecutionSettings({ flash }: { flash: (message: string, kind?: 'ok' | 'err') => void }) {
  const [saved, setSaved] = useState<View>()
  const [draft, setDraft] = useState<Settings>()
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const [reset, setReset] = useState(false)
  function apply(view: View) {
    setSaved(view)
    setDraft(view.settings)
    setReset(false)
  }
  useEffect(() => {
    const controller = new AbortController()
    setError('')
    req<View>(path, { signal: controller.signal }).then(view => {
      if (!controller.signal.aborted) apply(view)
    }).catch(e => { if (!controller.signal.aborted) setError(e.message) })
    return () => controller.abort()
  }, [retry])

  const valid = draft && limits.every(([key]) => Number.isSafeInteger(draft[key]) && draft[key] >= 0)
  const dirty = draft && saved && (Object.keys(draft) as (keyof Settings)[]).some(key => saved.settings[key] !== draft[key])
  async function save(restore: boolean) {
    if (saving || (!restore && !valid)) return
    setSaving(true)
    try {
      const result = await req<View>(path, restore ? { method: 'DELETE' } : { method: 'PUT', body: JSON.stringify(draft) })
      apply(result)
      flash(restore ? '已恢复服务端默认设置' : '执行设置已保存，从下一条消息生效', 'ok')
    } catch (e) {
      flash((e as Error).message, 'err')
    } finally {
      setSaving(false)
    }
  }
  return (
    <section className="card execution-settings" aria-label="Agent 执行设置">
      <div className="card-head">
        <strong className="card-title"><IconCpu size={17} />Agent 执行设置</strong>
        {saved && <span className="pill">{saved.overridden ? '自定义' : '服务端默认'}</span>}
      </div>
      {error ? <div className="row-between" role="alert">{error}<button className="btn btn-sm" onClick={() => setRetry(retry + 1)}>重试</button></div>
        : !draft ? <div className="muted" role="status">正在读取设置…</div> : (
        <form onSubmit={e => { e.preventDefault(); void save(false) }}>
          <div className="muted">适用于所有用户，从下一条消息生效。填 0 表示不限，长任务可能消耗更多 Token。</div>
          <div className="grid-2 execution-limits">
            {limits.map(([key, label, unit]) => (
              <label key={key}>
                {label}
                <span className="execution-value">
                  <input aria-label={label} type="number" min="0" step="1" inputMode="numeric" className="input mono" required
                    value={Number.isNaN(draft[key]) ? '' : draft[key]} disabled={saving || reset}
                    onChange={e => setDraft({ ...draft, [key]: e.currentTarget.valueAsNumber })} />
                  <span>{draft[key] === 0 ? '不限' : unit}</span>
                </span>
              </label>
            ))}
          </div>
          {!valid && <small role="alert">请输入 0 或正整数。</small>}
          <label className="toggle">
            <span>FreeHand 自动压缩上下文<small>长对话会调用模型生成摘要，保留最近的消息和原始记录。</small></span>
            <input type="checkbox" checked={draft.auto_compact} disabled={saving || reset} onChange={e => setDraft({ ...draft, auto_compact: e.target.checked })} />
          </label>
          <label className="toggle">
            <span>重复操作保护<small>连续 5 次执行相同操作且结果不变时暂停，避免反复消耗额度。</small></span>
            <input type="checkbox" checked={draft.repeat_guard} disabled={saving || reset} onChange={e => setDraft({ ...draft, repeat_guard: e.target.checked })} />
          </label>
          <div className="row-between execution-footer">
            {reset ? <>
              <span>清除自定义设置并恢复服务端默认值？</span>
              <div className="row">
                <button type="button" className="btn btn-sm" disabled={saving} onClick={() => setReset(false)}>取消</button>
                <button type="button" className="btn btn-primary btn-sm" disabled={saving} onClick={() => void save(true)}>确认恢复</button>
              </div>
            </> : <>
              <button type="button" className="btn btn-sm btn-ghost" disabled={saving || !saved?.overridden} onClick={() => setReset(true)}><IconRefresh size={13} />恢复服务端默认</button>
              <button type="submit" className="btn btn-sm btn-primary" disabled={saving || !dirty || !valid}>{saving ? '保存中…' : '保存执行设置'}</button>
            </>}
          </div>
        </form>
      )}
    </section>
  )
}
