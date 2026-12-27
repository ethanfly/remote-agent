import { useEffect, useRef, useState } from 'react'
import { req } from './api'

type Task = {
  ID: string; Session: string; Title: string; State: string; Created: number; Revision: number
  Done: number; Total: number; Log: string[]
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
  const [filter, setFilter] = useState('')
  const [tasks, setTasks] = useState<Task[]>([])
  const [draft, setDraft] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [offline, setOffline] = useState(false)
  const [refresh, setRefresh] = useState(0)
  const key = useRef('')
  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    let timer: number
    async function load() {
      try {
        const rows = await req<Task[]>('/api/v1/tasks?state=' + filter, { signal: controller.signal })
        if (!controller.signal.aborted) {
          setTasks(rows)
          setOffline(false)
        }
      } catch {
        if (!controller.signal.aborted) setOffline(true)
      }
      if (!controller.signal.aborted) timer = window.setTimeout(load, 2000)
    }
    void load()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [open, filter, refresh])

  async function submit(Action: string, task?: Task) {
    if (['retry', 'confirm'].includes(Action) && !window.confirm('当前步骤可能已执行部分操作。请核查会话，确认允许重新执行此步骤？')) return
    setBusy(true)
    setError('')
    try {
      key.current ||= Array.from(crypto.getRandomValues(new Uint32Array(4))).join('-')
      const body = task ? { Action, ID: task.ID, Revision: task.Revision } : {
        Action, Session: session, ModelID: model, Key: key.current, Steps: draft.trim().split(/\n+/).filter(s => s.trim()),
      }
      await req('/api/v1/tasks', { method: 'POST', body: JSON.stringify(body) })
      if (!task) { setDraft(''); key.current = ''; setFilter('') }
    } catch (e) { setError(String(e)) }
    finally { setBusy(false); setRefresh(v => v + 1) }
  }

  return <>
    <button className="btn btn-ghost btn-sm" type="button" onClick={() => { dialog.current?.showModal(); setOpen(true) }}>任务</button>
    <dialog ref={dialog} onClose={() => setOpen(false)} style={{ width: 'min(94vw, 480px)', maxHeight: '85dvh', overflow: 'auto', borderRadius: 14, border: '1px solid #8886', padding: 16, background: 'var(--surface)', color: 'var(--ink)' }}>
      <button className="btn btn-ghost" style={{ float: 'right' }} onClick={() => dialog.current?.close()}>关闭</button>
      <h3>后台任务</h3>
      {session ? <>
        <textarea style={{ width: '100%' }} rows={4} disabled={busy} value={draft} onChange={e => { key.current = ''; setDraft(e.target.value) }} placeholder="使用当前会话与主模型，每行一步，最多 20 步" />
        <button className="btn btn-primary" disabled={busy || !draft.trim()} onClick={() => submit('create')}>加入队列</button>
      </> : <p>新建或选择会话后可提交任务</p>}
      <p>后台最多同时执行 2 个任务。暂停将在当前步骤结束后生效。</p>
      <select aria-label="状态过滤" value={filter} onChange={e => setFilter(e.target.value)}>
        <option value="">全部状态</option>
        {Object.entries(states).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
      </select> 最近 100 条
      {offline && <p role="alert">读取失败，正在重连</p>}
      {error && <p role="alert">{error}</p>}
      {tasks.map(t => <article key={t.ID} style={{ paddingBlock: 12, borderBottom: '1px solid #8885', overflowWrap: 'anywhere' }}>
        <strong>{states[t.State]} · {t.Done}/{t.Total}</strong> {t.Session === session ? '当前会话' : t.Title || t.Session}
        <div>{new Date(t.Created).toLocaleString()} · {t.ID.slice(-8)}</div>
        <progress style={{ width: '100%' }} max={t.Total} value={t.Done} />
        <details><summary>进度日志（UTC）</summary>{t.Log.map((line, i) => <p key={i}>{line}</p>)}</details>
        {actions[t.State]?.map(a => <button className="btn btn-ghost" key={a} disabled={busy} onClick={() => submit(a, t)}>{labels[a]}</button>)}
      </article>)}
    </dialog>
  </>
}
