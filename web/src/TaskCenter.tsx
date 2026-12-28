import { useEffect, useRef, useState } from 'react'
import { req } from './api'
import { ModelMonitor } from './ModelMonitor'
import { Schedules } from './Schedules'
import { Notifications } from './Notifications'

import { stepView, type Step } from './taskPlan'

type Draft = { Text: string; Optional: boolean }
type Task = {
  ScheduleID?: string
  ID: string; Session: string; Title: string; State: string; Created: number; Revision: number
  Done: number; Total: number; Log: string[]; Plan?: Step[]
}
const states: Record<string, string> = {
  queued: '排队中', running: '执行中', pausing: '本步结束后暂停', paused: '已暂停',
  failed: '失败', confirm: '等待确认', cancelling: '正在取消', cancelled: '已取消', completed: '完成',
}
const actions: Record<string, string[]> = {
  queued: ['pause', 'cancel'], running: ['pause', 'cancel'], pausing: ['cancel'],
  paused: ['resume', 'cancel'], failed: ['retry', 'cancel'], confirm: ['confirm', 'cancel'],
}
const labels: Record<string, string> = { pause: '暂停', resume: '继续', cancel: '取消', retry: '重试', confirm: '确认重跑' }

export function TaskCenter({ session, model }: { session: string; model: string }) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [open, setOpen] = useState(false)
  const [target, setTarget] = useState(() => new URLSearchParams(location.hash.slice(1)).get('task') || '')
  useEffect(() => {
    if (target) { dialog.current?.showModal(); setOpen(true) }
  }, [target])
  const [filter, setFilter] = useState('')
  const [tasks, setTasks] = useState<Task[]>([])
  const [draft, setDraft] = useState('')
  const [plan, setPlan] = useState<Draft[]>([])
  const [detail, setDetail] = useState<{ id: string; revision: number; steps: string[] }>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [offline, setOffline] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const key = useRef('')
  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    let timer: number
    async function load() {
      try {
        const rows = await req<Task[]>('/api/v1/tasks?state=' + filter + '&id=' + encodeURIComponent(target), { signal: controller.signal })
        if (!controller.signal.aborted) {
          setTasks(rows)
          setLoaded(true)
          setOffline(false)
        }
      } catch {
        if (!controller.signal.aborted) setOffline(true)
      }
      if (!controller.signal.aborted) timer = window.setTimeout(load, 2000)
    }
    void load()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [open, filter, refresh, target])

  async function submit(Action: string, task?: Task, Index?: number, Text?: string) {
    if (['retry', 'confirm'].includes(Action) && !window.confirm('当前步骤可能已执行部分操作。请核查会话，确认允许重新执行此步骤？')) return
    setBusy(true)
    setError('')
    try {
      key.current ||= Array.from(crypto.getRandomValues(new Uint32Array(4))).join('-')
      const post = <T,>(body: object) => req<T>('/api/v1/tasks', { method: 'POST', body: JSON.stringify(body) })
      if (task) {
        const steps = await post<string[]>({ Action, ID: task.ID, Revision: task.Revision, Index, Text })
        if (Action === 'inspect') setDetail({ id: task.ID, revision: task.Revision, steps })
        return
      }
      const base = { Action, Session: session, ModelID: model }
      if (Action === 'plan') {
        setPlan(await post<Draft[]>({ ...base, Text: draft }))
        key.current = ''
        return
      }
      const rows = plan.length ? plan : draft.split(/\n+/).filter(s => s.trim()).map(Text => ({ Text, Optional: false }))
      await post({ ...base, Key: key.current, Steps: rows.map(s => s.Text), Optional: rows.map(s => s.Optional) })
      setPlan([])
      setDraft('')
      key.current = ''
      setFilter('')
    } catch (e) { setError(String(e)) }
    finally { setBusy(false); setRefresh(v => v + 1) }
  }

  return <>
    <button className="btn btn-ghost btn-sm" type="button" onClick={() => { dialog.current?.showModal(); setOpen(true) }}>任务</button>
    <dialog ref={dialog} onClose={() => setOpen(false)} style={{ width: 'min(94vw, 480px)', maxHeight: '85dvh', overflow: 'auto', borderRadius: 14, border: '1px solid #8886', padding: 16, background: 'var(--surface)', color: 'var(--ink)' }}>
      <button className="btn btn-ghost" style={{ float: 'right' }} onClick={() => dialog.current?.close()}>关闭</button>
      <h3>后台任务</h3>
      {target ? <button className="btn btn-ghost" onClick={() => { setTarget(''); history.replaceState(null, '', location.pathname + location.search) }}>查看全部任务</button> : <>
      {open && <Notifications />}
      {open && !target && <ModelMonitor />}
      {open && !target && <Schedules session={session} show={id=>{setFilter('');setTarget(id)}} />}
      {session ? <>
        <textarea style={{ width: '100%' }} rows={4} disabled={busy} value={draft} onChange={e => { key.current = ''; setPlan([]); setDraft(e.target.value) }} placeholder="使用当前会话与主模型，每行一步，最多 20 步" />
        <button className="btn btn-ghost" disabled={busy || !draft.trim()} onClick={() => submit('plan')}>AI 生成计划</button>
        {plan.map((row, i) => {
          function update(change: Partial<Draft>) {
            key.current = ''
            setPlan(plan.map((item, j) => i === j ? { ...item, ...change } : item))
          }
          return <fieldset key={i} disabled={busy} style={{ minWidth: 0 }}>
            <legend>第 {i + 1} 步</legend>
            <textarea style={{ width: '100%' }} value={row.Text} onChange={e => update({ Text: e.target.value })} />
            <label><input type="checkbox" checked={row.Optional} onChange={e => update({ Optional: e.target.checked })} />可选</label>
            {row.Optional && plan.length > 1 && <button className="btn btn-ghost" onClick={() => { key.current = ''; setPlan(plan.filter((_, j) => j !== i)) }}>移除</button>}
          </fieldset>
        })}
        <button className="btn btn-primary" disabled={busy || !draft.trim() || plan.some(s => !s.Text.trim())} onClick={() => submit('create')}>加入队列</button>
      </> : <p>新建或选择会话后可提交任务</p>}
      <p>后台最多同时执行 2 个任务。暂停将在当前步骤结束后生效。</p>
      <select aria-label="状态过滤" value={filter} onChange={e => setFilter(e.target.value)}>
        <option value="">全部状态</option>
        {Object.entries(states).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
      </select> 最近 100 条
      </>}
      {target && !tasks.length && !offline && <p role="status">{loaded ? '任务不存在或无权查看' : '正在查找任务'}</p>}
      {offline && <p role="alert">读取失败，正在重连</p>}
      {error && <p role="alert">{error}</p>}
      {tasks.map(t => <article key={t.ID} style={{ paddingBlock: 12, borderBottom: '1px solid #8885', overflowWrap: 'anywhere' }}>
        <strong>{states[t.State]} · {t.Done}/{t.Total}</strong> {t.Session === session ? '当前会话' : t.Title || t.Session}
        <div>{new Date(t.Created).toLocaleString()} · {t.ID.slice(-8)}</div>
        <progress style={{ width: '100%' }} max={t.Total} value={t.Done} />
        {t.ScheduleID ? <div>定时工作流 · {t.Title}</div> : <button className="btn btn-ghost" disabled={busy} onClick={() => submit('inspect', t)}>查看步骤内容</button>}
        {t.Plan?.map((step, i) => {
          const view = stepView(t.State, t.Done, i, step, Date.now())
          const text = detail?.id === t.ID && detail.revision === t.Revision ? detail.steps[i] : undefined
          return <div key={i}>
            {i + 1}. {step.Supplement ? '补充' : step.Optional ? '可选' : '必选'} · {view.status} · {(view.elapsed / 1000).toFixed(2)} 秒
            {text && <div style={{ whiteSpace: 'pre-wrap' }}>{text}</div>}
            {view.editable && text && <button disabled={busy} className="btn btn-ghost" onClick={() => {
              const value = window.prompt('调整后续步骤', text)
              if (value?.trim()) void submit('edit', t, i, value)
            }}>调整</button>}
            {view.editable && step.Optional && <button disabled={busy} className="btn btn-ghost" onClick={() => submit('skip', t, i)}>跳过</button>}
          </div>
        })}
        {!t.ScheduleID && ['running', 'pausing', 'queued', 'paused'].includes(t.State) && t.Total < 20 && <button className="btn btn-ghost" disabled={busy} onClick={() => {
          const value = window.prompt('在下一未开始步骤前执行补充指令，按提交顺序执行')
          if (value?.trim()) void submit('supplement', t, undefined, value)
        }}>补充指令</button>}
        <details><summary>进度日志（UTC）</summary>{t.Log.map((line, i) => <p key={i}>{line}</p>)}</details>
        {actions[t.State]?.filter(a=>!t.ScheduleID||a!=='retry').map(a => <button className="btn btn-ghost" key={a} disabled={busy} onClick={() => submit(a, t)}>{labels[a]}</button>)}
      </article>)}
    </dialog>
  </>
}
