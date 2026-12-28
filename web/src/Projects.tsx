import { useRef, useState } from 'react'
import { api } from './api'
import { Choice } from './Choice'
import { IconChat, IconCheck, IconFolder, IconPlus, IconTerminal } from './Icons'
import { WorkspaceDialog } from './WorkspaceDialog'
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
  const [creating, setCreating] = useState(false)
  const [model, setModel] = useState('')
  const modelId = models.find(m => m.id === model)?.id || models[0]?.id || ''
  const form = useRef<HTMLFormElement>(null)
  const choices = sessions.filter((row, i) => sessions.findIndex(s => s.project?.ID === row.project?.ID) === i)
  async function create(project?: Partial<Project>) {
    setBusy(true)
    try {
      const row = await api.createSession(device.id, '新对话', undefined, project)
      await refresh()
      select(row.id)
      if (project) { form.current?.reset(); setModel(''); setCreating(false) }
      dialog.current?.close()
    } catch (error) {
      dialog.current?.close()
      fail((error as Error).message)
    } finally {
      setBusy(false)
    }
  }
  return <>
    <button className="btn btn-ghost btn-sm" title={active?.Name || '项目工作区'} onClick={() => dialog.current?.showModal()}>
      <IconFolder size={15} />项目{active && <span className="project-name">{active.Name}</span>}
    </button>
    <WorkspaceDialog dialog={dialog} title="项目工作区" icon={<IconFolder size={20} />} subtitle={device.name} tabs={<>
      <button className={!creating ? 'active' : ''} onClick={() => setCreating(false)}>切换工作区</button>
      <button className={creating ? 'active' : ''} onClick={() => setCreating(true)}><IconPlus size={14} />新建项目</button>
    </>}>
      {!creating && <div className="workspace-stack">
        {choices.map(s => <button className="workspace-item" key={s.id} disabled={busy} aria-pressed={active?.ID === s.project?.ID}
          onClick={() => { select(s.id); dialog.current?.close() }}>
          {s.project ? <IconFolder size={17} /> : <IconChat size={17} />}
          <span>{s.project?.Name || '普通会话'}<small>{s.project?.Root || '使用设备授权目录'}</small></span>
          {active?.ID === s.project?.ID && <IconCheck size={16} />}
        </button>)}
        {!choices.some(s => !s.project) && <button className="btn" disabled={busy} onClick={() => create()}><IconPlus size={14} />新建普通会话</button>}
        {!choices.some(s => s.project) && <div className="workspace-empty">
          <IconFolder size={23} /><strong>还没有项目</strong><span>为项目指定工作目录、模型和常用命令。</span>
          <button className="btn btn-primary" onClick={() => setCreating(true)}><IconPlus size={14} />新建项目</button>
        </div>}
        {active && <section className="workspace-card">
          <strong>{[active.Name, active.Branch, active.Stack].filter(Boolean).join(' · ')}</strong>
          {[active.Build, active.Test, ...active.Commands.split('\n')].filter(Boolean).map((command,i) =>
            <button className="btn" key={i} onClick={() => { prepare(command); dialog.current?.close() }}><IconTerminal size={14} />填入工具 · {command}</button>)}
          {(['Rules','Skills','Memory','Env'] as const).map(k => active[k] && <p key={k}>{labels[k]} · {active[k]}</p>)}
        </section>}
      </div>}
      <div hidden={!creating}>
        <form className="workspace-stack" ref={form} onSubmit={event => {
          event.preventDefault()
          if (modelId && !busy) void create({...Object.fromEntries(new FormData(event.currentTarget)), Model:modelId})
        }}>
          <div className="workspace-grid">
            <label>项目名<input name="Name" required placeholder="例如：管理后台" /></label>
            <label>项目模型<Choice label="项目模型" value={modelId} onChange={setModel} placeholder="请先添加模型"
              items={models.map(m => ({value:m.id,label:m.name,hint:`${m.endpoint_name || m.provider} · ${m.model}`}))} /></label>
          </div>
          <label>设备绝对目录<input name="Root" required placeholder={device.os === 'windows' ? 'D:\\work\\app' : '/home/user/app'} />
            <small>授权目录 · {device.allowed_roots.join('、')}</small></label>
          <details className="workspace-fold"><summary>分支、技术栈与命令</summary>
            <div className="workspace-grid">{(['Branch','Stack','Build','Test'] as const).map(k => <label key={k}>{labels[k]}<input name={k} /></label>)}</div>
            <label>{labels.Commands}<textarea name="Commands" rows={3} /></label>
          </details>
          <details className="workspace-fold"><summary>规则、技能与环境</summary>
            {(['Rules','Skills','Memory','Env'] as const).map(k => <label key={k}>{labels[k]}<textarea name={k} rows={k === 'Env' ? 1 : 3} /></label>)}
          </details>
          <div className="workspace-footer"><button type="button" className="btn" onClick={() => setCreating(false)}>返回</button>
            <button className="btn btn-primary" disabled={busy || !modelId}>{busy ? '正在创建…' : '创建并打开会话'}</button></div>
        </form>
      </div>
    </WorkspaceDialog>
  </>
}
