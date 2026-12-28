import { useRef, useState } from 'react'
import { api } from './api'
import type { ChatSession, Device, ModelProfile, Project } from './types'

const labels = {
  Name: '项目名', Root: '设备绝对目录', Branch: '预期 Git 分支', Stack: '技术栈',
  Build: '构建命令', Test: '测试命令', Commands: '常用命令（每行一条）',
  Rules: '项目规则', Skills: '项目 Skills 指令', Memory: '项目记忆', Env: '环境变量名（英文逗号分隔）',
}

export function Projects({ device, sessions, active, models, select, refresh, fail, prepare }: {
  device: Device
  sessions: ChatSession[]
  active?: Project
  models: ModelProfile[]
  select: (id: string) => void
  refresh: () => Promise<void>
  fail: (message: string) => void
  prepare: (command: string) => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  const [busy, setBusy] = useState(false)
  const choices = sessions.filter((row, i) => sessions.findIndex(s => s.project?.ID === row.project?.ID) === i)
  async function create(project?: Partial<Project>) {
    setBusy(true)
    try {
      const row = await api.createSession(device.id, '新对话', undefined, project)
      await refresh()
      select(row.id)
      dialog.current?.close()
    } catch (error) {
      dialog.current?.close()
      fail((error as Error).message)
    } finally {
      setBusy(false)
    }
  }
  return <>
    <button className="btn btn-ghost btn-sm" onClick={() => dialog.current?.showModal()}>{active ? '项目 · ' + active.Name.slice(0, 8) : '项目'}</button>
    <dialog className="projects" ref={dialog}>
      <button style={{float:'right'}} onClick={() => dialog.current?.close()}>关闭</button>
      <h3>项目工作区</h3>
      {choices.map(s => <button key={s.id} onClick={() => { select(s.id); dialog.current?.close() }}>
        {s.project ? s.project.Name + ' · ' + s.project.Root : '普通会话'}
      </button>)}
      {!choices.some(s => !s.project) && <button disabled={busy} onClick={() => create()}>新建普通会话</button>}
      {active && <section>
        <h4>{active.Name} · {active.Branch} · {active.Stack}</h4>
        {[active.Build, active.Test, ...active.Commands.split('\n')].filter(Boolean).map((command,i) =>
          <button key={i} onClick={() => { prepare(command); dialog.current?.close() }}>填入工具 · {command}</button>)}
        <p>规则 · {active.Rules}</p><p>Skills · {active.Skills}</p><p>记忆 · {active.Memory}</p><p>环境 · {active.Env}</p>
      </section>}
      <details>
        <summary>新建项目</summary>
        <p>授权目录 · {device.allowed_roots.join('、')}</p>
        <form onSubmit={event => {
          event.preventDefault()
          void create(Object.fromEntries(new FormData(event.currentTarget)) as Partial<Project>)
        }}>
          {Object.entries(labels).map(([key,label]) => <label key={key}>{label}
            <textarea name={key} rows={['Skills','Rules','Memory','Commands'].includes(key) ? 3 : 1} required={key==='Name'||key==='Root'} />
          </label>)}
          <label>项目模型<select name="Model" required>{models.map(m => <option key={m.id} value={m.id}>{m.name}</option>)}</select></label>
          <button disabled={busy}>创建并打开会话</button>
        </form>
      </details>
    </dialog>
  </>
}
