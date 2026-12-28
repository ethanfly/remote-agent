import {useEffect, useState} from 'react'
import {Choice} from './Choice'
import {req} from './api'
import {parseSchedule} from './scheduleDraft'

type Step={Session:string;Kind:string;Text:string;Depends:number;Continue:boolean}
type Item={ID:string;Name:string;At:string;Zone:string;Weekdays:boolean;CatchUp:boolean;Steps:Step[];Enabled:boolean;Revision:number;History?:{Task:string;Date:string;Status:string}[]}
const kinds:Record<string,string>={test:'脚本 · 项目测试',build:'脚本 · 项目构建',ai:'AI · 项目模型',health:'服务巡检 · 不用 AI',health_ai:'服务巡检 · 仅异常时 AI 分析',report:'工作报告 · 本人近 24 小时'}
const standalone=(kind:string)=>['health','health_ai','report'].includes(kind)
const path='/api/v1/schedules'
export function Schedules({session,show,active}:{session:string;show:(id:string)=>void;active:boolean}){
 const step=():Step=>({Session:session,Kind:'test',Text:'',Depends:0,Continue:false})
 const fresh=():Item=>({ID:crypto.getRandomValues(new Uint32Array(4)).join('-'),Name:'',At:'09:00',Zone:Intl.DateTimeFormat().resolvedOptions().timeZone||'UTC',Weekdays:false,CatchUp:false,Steps:[step()],Enabled:false,Revision:0})
 const [draft,set]=useState(fresh),[input,type]=useState(''),[message,say]=useState(''),[busy,lock]=useState(false)
 const [data,load]=useState<{Items:Item[];Options:Record<string,string>}>({Items:[],Options:{}})
 const update=(patch:Partial<Item>)=>set({...draft,...patch})
 const change=(i:number,p:Partial<Step>)=>update({Steps:draft.Steps.map((x,j)=>i===j?{...x,...p}:x)})
 async function sync(Action='',Item=draft){
 if(busy)return
 if(Action && !confirm(({delete:'删除计划？',pause:'暂停后续触发？',create:'确认启用？',edit:'确认更新并启用？',resume:'确认恢复？'} as Record<string,string>)[Action]+' '+Item.Name+' '+Item.Zone+' '+Item.At+'\n'+Item.Steps.map(s=>(data.Options[s.Session]||'项目不可用')+' '+kinds[s.Kind]+' '+s.Text).join('\n')))return
 lock(true);say('');try{
 if(Action){await req(path,{method:'POST',body:JSON.stringify({Action,Item,Confirmed:true})});if(Action==='create'||Action==='edit')set(fresh());say('已保存')}
 load(await req<typeof data>(path))
 }catch(e){say(String(e))}finally{lock(false)}
 }
 useEffect(()=>{if(active)void sync()},[active])
 return <fieldset disabled={busy} className="workspace-stack">
 <strong>定时工作流 · 巡检与报告</strong>
 <small>仅本人设备最近 100 个会话中的授权项目。脚本使用项目配置，AI 使用项目模型。请勿填写密钥。</small>
 <div className="workspace-inline"><input aria-label="中文计划" placeholder="工作日下午3点半运行测试" value={input} onChange={e=>type(e.target.value)}/>
 <button className="btn" onClick={()=>{const p=parseSchedule(input);if(!p)return say('例如每天 09:30 服务巡检、每天 18:00 工作报告，或手动选择步骤');set({...fresh(),Name:input,At:p.At,Weekdays:p.Weekdays,Steps:[{...step(),Kind:p.Kind,Text:p.Text}]});say('草案待确认，尚未启用')}}>生成中文草案</button></div>
 <label>计划名称<input placeholder="计划名称" value={draft.Name} onChange={e=>update({Name:e.target.value})}/></label>
 <div className="workspace-grid"><label>时区 <input value={draft.Zone} placeholder="Asia/Shanghai" onChange={e=>update({Zone:e.target.value})}/></label>
 <label>执行时间<input type="time" value={draft.At} onChange={e=>update({At:e.target.value})}/></label></div>
 <label><input type="checkbox" checked={draft.Weekdays} onChange={e=>update({Weekdays:e.target.checked})}/> 仅周一至周五（默认每天）</label>
 <label><input type="checkbox" checked={draft.CatchUp} onChange={e=>update({CatchUp:e.target.checked})}/> 错过补跑最近一次（默认跳过）</label>
 {draft.Steps.map((s,i)=><div key={i} className="workspace-card">
 <b>步骤 {i+1}</b><Choice label="设备 / 项目 / 会话" disabled={busy} value={data.Options[s.Session]?s.Session:''} onChange={v=>change(i,{Session:v})}
   items={[{value:'',label:'选择设备 / 项目 / 会话'},...Object.entries(data.Options).map(([value,label])=>({value,label:label+' · '+value.slice(-6)}))]} />
 <Choice label="步骤类型" disabled={busy} value={s.Kind} onChange={v=>change(i,{Kind:v,Text:'',Continue:false})}
   items={Object.entries(kinds).map(([value,label])=>({value,label,disabled:draft.Steps.length>1&&standalone(value)}))} />
 {standalone(s.Kind)&&<small>{s.Kind==='report'?'统计本人全部项目近 24 小时创建的后台任务，按当前状态汇总。无需 AI。':'请选已配置只读服务探针的项目。将按设备审批策略执行项目测试命令，退出码须为 0，仅输出 UP（健康）或 DOWN、TIMEOUT、REFUSED、TLS_ERROR、HTTP_5XX（异常）。其他结果视为巡检失败。健康时静默，恢复时通知。'}{s.Kind==='health_ai'?'仅将异常信号和固定提示发送至项目模型。':''} 沿用通知渠道和免打扰，详情见运行结果的进度日志。</small>}
 {s.Kind==='ai' &&<textarea placeholder="AI 指令" value={s.Text} onChange={e=>change(i,{Text:e.target.value})}/>}
 {!standalone(s.Kind)&&<><Choice label="执行依赖" disabled={busy} value={String(s.Depends)} onChange={v=>change(i,{Depends:+v})}
   items={[{value:'0',label:'按序执行，无依赖'},...draft.Steps.slice(0,i).map((_,j)=>({value:String(j+1),label:`依赖步骤 ${j+1} 成功`}))]} />
 <label><input type="checkbox" checked={s.Continue} onChange={e=>change(i,{Continue:e.target.checked})}/> 失败继续独立步骤（默认停止）</label></>}</div>)}
 <div><button disabled={draft.Steps.length>=12||standalone(draft.Steps[0].Kind)} onClick={()=>update({Steps:[...draft.Steps,step()]})}>添加步骤</button><button disabled={draft.Steps.length===1} onClick={()=>update({Steps:draft.Steps.slice(0,-1)})}>移除末步</button></div>
 <button className="btn btn-primary" disabled={!draft.Name.trim()||draft.Steps.some(s=>!data.Options[s.Session])} onClick={()=>sync(draft.Revision?'edit':'create')}>{draft.Revision?'确认更新并启用':'确认新建并启用'}</button>
 <div role="status">{message}</div><button onClick={()=>sync()}>刷新计划与历史</button>
 <small>停用或删除仅影响未来触发。已入队任务请在任务中心取消。</small>
 {data.Items.map(a=><article key={a.ID}><b>{a.Name} · {a.Enabled?'启用':'暂停'}</b><p>{a.Zone} {a.Weekdays?'周一至五':'每天'} {a.At} · {a.CatchUp?'补跑':'跳过'}</p>
 {a.Steps.map((s,i)=><div key={i}>{i+1}. {data.Options[s.Session]||'项目不可用'} · {kinds[s.Kind]} {s.Text} · {s.Depends?'依赖 '+s.Depends:'独立'} · 失败{s.Continue?'继续':'停止'}</div>)}
 <button onClick={()=>{set(a);say('正在编辑上方计划，保存后启用')}}>编辑</button><button onClick={()=>sync(a.Enabled?'pause':'resume',a)}>{a.Enabled?'暂停':'恢复'}</button><button onClick={()=>{set({...a,ID:fresh().ID,Revision:0,History:undefined,Enabled:false});say('已复制到上方草案，确认后创建新计划')}}>复用工作流</button><button onClick={()=>sync('delete',a)}>删除</button>
 {a.History?.map(h=><div key={h.Date}>{h.Date} {h.Status} {h.Task&&<button onClick={()=>show(h.Task)}>查看运行结果</button>}</div>)}</article>)}
 </fieldset>
}
