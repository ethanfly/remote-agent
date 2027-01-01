import { useState } from 'react'
import { req } from './api'
import { formatBytes } from './Attachments'
import { IconArrowLeft, IconFile, IconFolder, IconRefresh, IconSearch, IconX } from './Icons'
import { draftQuote, fileNameAllowed, workingPath } from './agentWorkspace'
import { joinChildPath, runDeviceToolTracked } from './toolRunner'
import { useAgentRead } from './useAgentRead'
import type { Device } from './types'

type Props = {
  device: Device; root: string; hidden: boolean; session?: string; close: () => void; insert?: (text: string) => void
}
type Entry = { name: string; is_dir: boolean; size?: number }
type Preview = { text?: string; entries?: Entry[]; truncated?: boolean; error?: string }
const gitReads = { status: '状态', diff: '未暂存', staged: '已暂存', history: '提交' }
type GitRead = keyof typeof gitReads

export function AgentInspector({ device, root, hidden, session, close, insert }: Props) {
  const [stack, setStack] = useState<string[]>([])
  const [file, setFile] = useState('')
  const [query, setQuery] = useState('')
  const [git, setGit] = useState<GitRead>()
  const [version, refresh] = useState(0)
  const dir = stack.reduce(joinChildPath, root)
  const path = file ? joinChildPath(dir, file) : dir
  const project = git ? session : undefined
  const source = JSON.stringify([device.id, path, file, git, project, version])
  const [result, setResult] = useState<{ source: string; data: Preview }>()
  const [pending, setPending] = useState('')
  const data = result?.source === source ? result.data : undefined
  const tool = file ? 'fs.read' : 'fs.list'
  const supported = device.capabilities?.includes(tool)

  useAgentRead(hidden, signal => {
    setPending('读取中…')
    async function read(): Promise<Preview> {
      if (!workingPath(root, device.os) || device.paused || device.status !== 'online') throw Error('请检查工作目录和设备状态。')
      if (git) {
        if (!project) throw Error('需要当前设备、本人账号和相同目录下的 AI 项目会话才能读取 Git。')
        const view = await req<{ Text: string }>(`/api/v1/sessions/${encodeURIComponent(project)}/tool-run`, {
          method: 'POST', signal, body: JSON.stringify({ tool: 'fs.project_read', args: { path: '.', action: `git.${git}` } }),
        })
        return { text: view.Text }
      }
      if (!supported) throw Error(`设备未提供 ${tool} 能力。`)
      const res = await runDeviceToolTracked(device.id, tool, file ? { path, offset: 1, limit: 1000 } : {
        path, max_depth: 1, all: true, limit: 1000,
      }, { signal, timeoutMs: 0, onUpdate: r => {
        if (!signal.aborted && r.status === 'pending_approval') setPending('等待审批…')
      } })
      if (res.status !== 'succeeded' || !res.output) throw Error(res.error_text || '读取失败，请检查目录权限及审批。')
      const truncated = !!res.output.truncated
      if (file) return { text: String(res.output.content ?? ''), truncated }
      // Navigate by a single child name. Do not follow absolute paths or the
      // parent returned by the device; the stack ends at the current project.
      const entries = (res.output.entries || []) as Entry[]
      return { truncated, entries: entries.filter(e => fileNameAllowed(e.name)).sort((a, b) =>
        Number(!!b.is_dir) - Number(!!a.is_dir) || a.name.localeCompare(b.name, 'zh-CN', { numeric: true })) }
    }
    read().then(data => { if (!signal.aborted) setResult({ source, data }) })
      .catch(e => { if (!signal.aborted) setResult({ source, data: { error: e.message } }) })
  }, [source, path, root, file, git, project, tool, supported, device.id, device.os, device.status, device.paused], 80)

  const entries = data?.entries?.filter(e => e.name.toLowerCase().includes(query.trim().toLowerCase()))
  const diff = git === 'diff' || git === 'staged'
  const title = git ? `Git · ${gitReads[git]}` : [...stack, file].filter(Boolean).join('/')
  return <aside className="agent-inspector" aria-label="项目预览">
    <header>
      <button className="btn btn-sm btn-ghost" aria-pressed={!git} onClick={() => setGit(undefined)}>文件</button>
      <button className="btn btn-sm btn-ghost" aria-pressed={!!git} onClick={() => setGit(git || 'status')}>Git</button>
      <button className="icon-btn" aria-label="刷新预览" onClick={() => refresh(v => v + 1)}><IconRefresh size={14} /></button>
      <button className="icon-btn" aria-label="关闭预览" onClick={close}><IconX size={15} /></button>
    </header>
    <div className="agent-breadcrumb">
      {!git && (stack.length > 0 || file) && <button className="icon-btn" aria-label="返回上级目录" onClick={() => {
        if (file) setFile('')
        else setStack(stack.slice(0, -1))
        setQuery('')
      }}><IconArrowLeft size={14} /></button>}
      <span title={git ? root : path} className="mono">{git ? root : path}</span>
    </div>
    {git && session && <div className="agent-git-reads">
      {(Object.keys(gitReads) as GitRead[]).map(op => <button key={op} aria-pressed={git === op} className="btn btn-sm btn-ghost"
        onClick={() => setGit(op)}>{gitReads[op]}</button>)}
    </div>}
    {!data && <p className="muted" role="status">{pending}</p>}
    {data?.error && <p className="muted" role="alert">{data.error}</p>}
    {data?.truncated && <p className="agent-warning">已达到预览上限，仅显示部分内容。</p>}
    {entries && <>
      <label className="native-search-field"><IconSearch size={13} /><input aria-label="筛选文件" placeholder="筛选当前目录" value={query} onChange={e => setQuery(e.target.value)} /></label>
      <div className="agent-files">
        {!entries.length && <p className="muted">没有匹配的文件</p>}
        {entries.map(e => <button key={e.name} type="button" title={e.name} data-dir={e.is_dir} onClick={() => {
          if (e.is_dir) { setStack([...stack, e.name]); setQuery('') }
          else setFile(e.name)
        }}>{e.is_dir ? <IconFolder size={15} /> : <IconFile size={15} />}<span>{e.name}</span>
          {!e.is_dir && <small>{formatBytes(e.size || 0)}</small>}
        </button>)}
      </div>
    </>}
    {data?.text !== undefined && <>
      <pre className="agent-source" key={source}>{diff ? data.text.split('\n').map((line, i) =>
        <span key={i} className={line.startsWith('+') ? 'add' : line.startsWith('-') ? 'del' : ''}>{line}{'\n'}</span>) : data.text || (git ? '暂无变更或记录' : '空文件')}</pre>
      {insert && <footer>
        {!git && <button className="btn btn-sm" onClick={() => insert(`项目文件：${title}`)}>插入路径</button>}
        <button className="btn btn-primary btn-sm" disabled={!data.text} onClick={() => insert(
          `请分析以下${title} 的内容，引用仅作参考。${data.truncated ? '（部分内容）' : ''}\n\n${draftQuote(data.text!)}`
        )}>引用到草稿</button>
      </footer>}
    </>}
  </aside>
}
