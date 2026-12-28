import { useEffect, useState } from 'react'
import { api, req } from './api'
import type { Device, ChatSession } from './types'

type Channel = {
  status: string
  bound: boolean
  device_id: string
  image: string
  chat?: { sender: string; code?: string; pending?: string; projects: string[] }
}
const labels: Record<string,string> = {
  disabled:'未启用', wait:'等待扫码', scanned:'请在微信确认', scaned:'请在微信确认',
  verify_code:'请输入微信验证码', need_verify_code:'请输入微信验证码', expired:'已过期，请重新扫码',
  connected:'已连接', retrying:'正在重连', standby:'备用连接', unauthorized:'设备授权失效',
  decrypt_failed:'账号解密失败', logout_failed:'解绑失败，请重试',
}
export function WeixinSettings({devices}:{devices:Device[]}) {
  const [sessions,setSessions]=useState<ChatSession[]>([])
  const [state,setState]=useState<Channel>()
  const [device,setDevice]=useState('')
  const [projects,setProjects]=useState<string[]>([])
  const [code,setCode]=useState('')
  const [error,setError]=useState('')
  const [busy,setBusy]=useState(false)
  const chat=state?.chat
  useEffect(()=>{
    if(chat?.pending || chat?.sender) api.listSessions().then(setSessions).catch(e=>setError(e.message))
  },[chat?.pending,chat?.sender])
  const verify=state?.status.includes('verify_code')
  const eligible=devices.filter(d=>d.status!=='revoked' && !d.paused && !d.policy.full_control)
  const choices=sessions.filter(s=>s.project && eligible.some(d=>d.id===s.device_id))
  async function update(action='') {
    setBusy(true)
    try {
      const body={action,device_id:device,verify_code:code,projects:action==='confirm'?projects:[]}
      const next=await req<Channel>('/api/v1/weixin',action?{method:'POST',body:JSON.stringify(body)}:undefined)
      setState(next)
      if(action){setCode('');setError('')}
      if(action==='logout'){setProjects([]);setDevice('')}
    } catch(e){setError((e as Error).message)} finally {setBusy(false)}
  }
  useEffect(()=>{
    if(busy || verify || (state && !state.bound && !state.image))return
    const timer=setTimeout(()=>void update(state?.image?'poll':''),state?3000:0)
    return ()=>clearTimeout(timer)
  },[state,busy,verify])
  const name=(id:string)=>devices.find(d=>d.id===id)?.name || id
  const describe=(s:ChatSession)=>name(s.device_id)+' / '+s.project?.Name+' · '+s.title
  return <section className="card" style={{display:'grid',gap:12,overflowWrap:'anywhere'}}>
    <strong className="card-title">机器人渠道 · 个人微信</strong>
    <div role="status">{state?labels[state.status]:'读取中'} {state?.device_id && name(state.device_id)}</div>
    {error && <div role="alert">{error}</div>}
    {state && !state.bound && !state.image && <>
      <select className="input" aria-label="微信绑定设备" value={device} onChange={e=>setDevice(e.target.value)}>
        <option value="">选择本人设备（关闭全控）</option>
        {eligible.map(d=><option key={d.id} value={d.id}>{d.name}</option>)}
      </select>
      <button className="btn btn-primary" disabled={busy||!device} onClick={()=>update('login')}>获取微信登录二维码</button>
    </>}
    {state?.image && <><img style={{width:220,maxWidth:'100%',imageRendering:'pixelated',background:'white',padding:20}} src={state.image} alt="请用微信扫一扫"/>请用微信扫一扫并确认登录</>}
    {(verify || chat?.pending) && <input className="input" value={code} autoComplete="off" maxLength={32} placeholder={verify?'微信验证码':'输入私聊收到的核对码'} onChange={e=>setCode(e.target.value.trim())}/>}
    {verify && <button className="btn" disabled={busy||!code} onClick={()=>update('poll')}>提交验证码</button>}
    {state?.status==='connected' && !chat?.sender && <>
      {chat?.code && <div>3 分钟内私聊机器人发送 <strong>{chat.code}</strong>，最多尝试 5 次。</div>}
      {chat?.pending && <>
        <div>发送者 {chat.pending}。选择允许读取历史和继续对话的项目会话（最多 10 个）。</div>
        {!choices.length && <div>请先在控制台为本人设备创建项目。</div>}
        {choices.map(s=><label key={s.id}><input type="checkbox" checked={projects.includes(s.id)} onChange={e=>setProjects(e.target.checked?[...projects,s.id]:projects.filter(id=>id!==s.id))}/> {describe(s)}</label>)}
        <button className="btn btn-primary" disabled={busy||!code||!projects.length||projects.length>10} onClick={()=>update('confirm')}>确认本人并授权所选会话</button>
      </>}
      <button className="btn" disabled={busy} onClick={()=>update('pair')}>生成一次性配对码</button>
    </>}
    {chat?.sender && <><div>已配对 {chat.sender} · 私聊发送「帮助」查看指令</div>
      <div>发送「设备」查看序号，用「切换 1」选择项目。默认使用 Remote Agent。发送「Agent列表」后，可用「切换 codex」新建原生会话，按提示在设备确认。</div>
      <div>发送「会话列表」查看序号，用「继续 2」恢复对话。删除下方授权会话也会撤销其派生会话的微信访问。</div>
      {chat.projects.map(id=><div key={id}>{choices.filter(s=>s.id===id).map(describe)[0] || '会话不可见或授权失效'}</div>)}
    </>}
    {(state?.bound||state?.image) && <button className="btn" disabled={busy} onClick={()=>update('logout')}>{state.bound?'解绑并撤销微信访问':'取消扫码'}</button>}
  </section>
}
