import {useRef,useState,useEffect} from 'react'
import {req} from './api'
import {groups,applyRows,type Revision} from './projectHistory'
import { WorkspaceDialog } from './WorkspaceDialog'
import { IconFile, IconFolder } from './Icons'
type Entry={name:string;is_dir:boolean}
type Hit={path:string;line:number;text:string}
type Doc={Content:string;Version:string;path:string}
const labels:Record<string,string>={pending:'待处理',keep:'已保留',undo:'已撤销',prepared:'结果未知，请核对磁盘'}
export function ProjectFiles({session}:{session:string}){
 const panel=useRef<HTMLDialogElement>(null)
 const [dir,D]=useState(''),[entries,E]=useState<Entry[]>([]),[hits,H]=useState<Hit[]>([]),[pattern,P]=useState(''),[path,F]=useState(''),[doc,O]=useState<Doc>(),[value,V]=useState(''),[rows,R]=useState<Revision[]>([]),[diff,B]=useState(''),[msg,M]=useState('')
 const active=useRef<AbortController|null>(null)
 useEffect(()=>()=>active.current?.abort(),[])
 async function execute(fn:()=>Promise<void>){if(active.current)return;active.current=new AbortController();M('正在执行，如需审批请查看审批中心');try{await fn();M('操作完成')}catch(e){M((e as Error).message+' · 请刷新历史核对，已执行的操作不会自动回滚')}finally{active.current=null}}
 function call<T>(action:string,path='.',data:object={}):Promise<T>{return req<T>('/api/v1/sessions/'+encodeURIComponent(session)+'/tool-run',{method:'POST',signal:active.current!.signal,body:JSON.stringify({tool:['save','keep','undo'].includes(action)?'fs.project_change':'fs.project_read',args:{action,path,...data}})})}
 const tree=(name:string)=>execute(async()=>{const t=await call<{entries:Entry[],truncated?:boolean}>('tree',name||'.');D(name);E(t.entries||[]);H([]);if(t.truncated)throw Error('目录过大，仅显示部分条目')})
 const open=(name:string)=>{if(doc&&doc.Content!==value&&!confirm('放弃未保存的编辑？'))return;execute(async()=>{const d=await call<Doc>('open',name);F(name);O({...d,path:name});V(d.Content)})}
 async function history(){R(await call<Revision[]|null>('history')||[]);B('')}
 function actions(list:Revision[]){const pending=list.filter(r=>r.State==='pending');return <><button onClick={()=>execute(async()=>{B('');for(const r of list){const d=await call<string>('diff',r.Path,{id:r.ID});B(prev=>prev+r.Path+' · '+labels[r.State]+String.fromCharCode(10)+d+String.fromCharCode(10))}})}>查看 Diff</button>{pending.length>0&&['keep','undo'].map(a=><button key={a} onClick={()=>{if(!confirm((a==='keep'?'保留':'撤销')+pending.length+' 条修改？冲突时停止。'))return;execute(async()=>{await applyRows(pending,async r=>{await call(a,r.Path,{id:r.ID})});await history()})}}>{a==='keep'?'保留':'撤销'}</button>)}</>}
 return <><button className="btn btn-ghost btn-sm" title="项目文件 · 搜索与变更" onClick={()=>panel.current?.showModal()}><IconFile size={15}/>文件</button>
 <WorkspaceDialog dialog={panel} title="项目文件" subtitle="搜索、编辑与跨会话变更" icon={<IconFile size={20}/> }>
 <section className="project-tools"><div role="status">{msg} {active.current&&<button onClick={()=>active.current?.abort()}>取消</button>}</div>
 <button onClick={()=>tree('')}>根目录</button><button onClick={()=>tree(dir.split('/').slice(0,-1).join('/'))}>上一级</button> /{dir}
 <div>{entries.map(e=>{const n=[dir,e.name].filter(Boolean).join('/');return <button key={n} onClick={()=>e.is_dir?tree(n):open(n)}>{e.is_dir?<IconFolder size={14}/>:<IconFile size={14}/>}{e.name}</button>})}</div>
 <div className="workspace-inline"><input className="input" placeholder="全项目查找文本（前 100 条）" value={pattern} onChange={e=>P(e.target.value)}/><button disabled={!pattern} onClick={()=>execute(async()=>H(await call<Hit[]>('search','.',{pattern})||[]))}>搜索</button></div>
 {hits.map(h=><button key={h.path+':'+h.line} onClick={()=>open(h.path)}>{h.path}:{h.line} {h.text}</button>)}
 <div className="workspace-inline"><input className="input" placeholder="相对路径，可新建文件" value={path} onChange={e=>F(e.target.value)}/><button disabled={!path} onClick={()=>open(path)}>打开或新建</button></div>
 {doc&&<div>{doc.path} {doc.Version==='missing'?'新文件':''}<textarea spellCheck={false} value={value} onChange={e=>V(e.target.value)}/><button onClick={()=>execute(async()=>{const v=await call<string>('save',doc.path,{content:value,version:doc.Version});O({...doc,Content:value,Version:v});await history()})}>快照并保存</button></div>}
 <h4>跨会话变更 <button onClick={()=>execute(history)}>刷新历史</button></h4>
 <pre>{diff}</pre>{groups(rows).map(list=><article key={list[0].ID}>{list[0].Task&&<div>任务 {list[0].Task} {actions(list)}</div>}{list.map(r=><div key={r.ID}>{r.Path} · {labels[r.State]} <small>{new Date(r.At).toLocaleString()} · {r.Session}</small>{actions([r])}{r.State==='prepared'&&<button onClick={()=>execute(async()=>{await call('keep',r.Path,{id:r.ID});await history()})}>确认磁盘现状</button>}</div>)}</article>)}
 </section></WorkspaceDialog></>
}
