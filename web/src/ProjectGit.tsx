import {useEffect,useRef,useState} from 'react'
import {req} from './api'
import {confirmedGit,gitDraft} from './gitActions'
import { WorkspaceDialog } from './WorkspaceDialog'
import { IconTerminal } from './Icons'

const reads={status:'状态',branches:'本地分支',history:'历史',diff:'未暂存 Diff',staged:'暂存 Diff',conflicts:'冲突',worktrees:'工作树'}
const writes={create:'创建分支',switch:'切换分支',addTree:'创建工作树',removeTree:'移除工作树'}
export function ProjectGit({session,draft}:{session:string,draft:(text:string)=>void}) {
  const [name,setName]=useState(''), [message,setMessage]=useState('')
  const [output,setOutput]=useState(''), [busy,setBusy]=useState(false)
  const active=useRef<AbortController|null>(null)
  const panel=useRef<HTMLDialogElement>(null)
  useEffect(()=>()=>active.current?.abort(),[])
  async function run(action:string,goal?:string){
    if(active.current) return
    const controller=new AbortController()
    active.current=controller
    setBusy(true)
    setOutput('执行中，请留意审批中心')
    const call=(op:string,change:boolean,version='')=>req<{Text:string,Version:string}>(
      '/api/v1/sessions/'+encodeURIComponent(session)+'/tool-run',{
        method:'POST',signal:controller.signal,
        body:JSON.stringify({tool:change?'fs.project_change':'fs.project_read',args:{
          path:'.',action:'git.'+op,id:op in writes?name:'',version,
          content:op==='commit'||op==='previewCommit'?message:''
        }})
      })
    try {
      if(action==='commit'||action==='push'){
        setOutput(await confirmedGit(action,call,text=>!controller.signal.aborted&&window.confirm(text)))
        return
      }
      const change=action in writes
      if(change&&!confirm(writes[action as keyof typeof writes]+' '+(action.endsWith('Tree')?'ra-wt-':'')+name+'？')){setOutput('已取消');return}
      let text=(await call(action,change)).Text
      if(goal && action==='diff') text+='\n'+(await call('staged',false)).Text
      if(goal&&!controller.signal.aborted){
        draft(gitDraft(goal,text))
        panel.current?.close()
      }
      setOutput(text||(change?'操作完成，请刷新状态':'无内容'))
    } catch(err){setOutput((err as Error).message+' · 请刷新核对结果，已完成的操作不会自动回滚')}
    finally {active.current=null;setBusy(false)}
  }
  return <><button className="btn btn-ghost btn-sm" onClick={()=>panel.current?.showModal()}>Git</button>
    <WorkspaceDialog dialog={panel} title="项目 Git" icon={<IconTerminal size={20} />} subtitle="分支、工作树与变更审查"><section className="project-tools">
    {busy&&<button onClick={()=>active.current?.abort()}>取消</button>}
    <pre role="status">{output}</pre>
    <fieldset disabled={busy} style={{border:0,padding:0,minWidth:0}}>
      {Object.entries(reads).map(([op,label])=><button key={op} onClick={()=>run(op)}>{label}</button>)}
      <article>添加到 AI 对话草稿，检查后发送<br/>
        <button onClick={()=>run('diff','Review 暂存及未暂存变更，按严重度列出缺陷、行号及测试建议')}>AI Review</button>
        <button onClick={()=>run('staged','根据暂存区生成简洁的 Git 提交标题和正文')}>AI 提交说明</button>
        <button onClick={()=>run('conflicts','分析合并冲突，解释双方意图并给出解决建议')}>AI 冲突分析</button>
      </article>
      <article><input className="input" maxLength={100} placeholder="分支名或工作树短名" value={name} onChange={e=>setName(e.target.value)}/>
        {Object.entries(writes).map(([op,label])=><button key={op} disabled={!name} onClick={()=>run(op)}>{label}</button>)}
        <small>工作树基于当前 HEAD，使用项目内 ra-wt-短名 目录。仅可移除干净工作树。</small>
      </article>
      <article><input className="input" maxLength={500} value={message} placeholder="提交说明（先在本机暂存）" onChange={e=>setMessage(e.target.value)}/>
        <button disabled={!message.trim()} onClick={()=>run('commit')}>预览并提交暂存区</button>
        <button onClick={()=>run('push')}>预览并推送当前分支</button>
        <small>仅支持项目内本地裸仓库 origin，禁止强推。</small>
      </article>
    </fieldset>
  </section></WorkspaceDialog></>
}
