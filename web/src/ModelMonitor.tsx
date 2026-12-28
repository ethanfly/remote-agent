import {useEffect, useState} from 'react'
import {req} from './api'
import {sample,estimate,type Metric} from './monitor'

const day=(offset:number)=>new Date(Date.now()-offset*86400000).toISOString().slice(0,10)
const prices={Input:'未缓存输入',Cache:'缓存输入',Output:'输出'} as const
export function ModelMonitor({active}:{active:boolean}){
 const [from,start]=useState(()=>day(6)),[to,end]=useState(()=>day(0))
 const [data,set]=useState<Record<string,Metric>>({}),[busy,lock]=useState(false),[note,say]=useState('')
 async function refresh(body?:string){
  if(busy)return
  lock(true);say('读取中…')
  const path='/api/v1/monitor?'+new URLSearchParams({from,to})
  try{
   if(body)await req(path,{method:'POST',body})
   const rows=await req<typeof data>(path)
   set(rows);say(Object.keys(rows).length?(body?'价格已保存，已重新估算':''):'所选日期暂无模型调用')
  }catch(e){set({});say(String(e))}finally{lock(false)}
 }
 useEffect(()=>{if(active)void refresh()},[active])
 return <fieldset disabled={busy} className="workspace-stack">
   <strong>模型用量与价格</strong>
   <small>仅本人 · UTC 含首尾日期，最多 31 天。重试分次，熔断跳过不计。按模型名汇总，价格变更会重算历史估值。</small>
   <div className="workspace-grid"><label>开始日期<input type="date" value={from} onChange={e=>{start(e.target.value);set({});say('请刷新')}}/></label>
   <label>结束日期<input type="date" value={to} onChange={e=>{end(e.target.value);set({});say('请刷新')}}/></label></div>
   <button type="button" className="btn btn-primary" onClick={()=>void refresh()}>刷新统计</button><span role="status">{note}</span>
   {Object.entries(data).map(([model,m])=>{
    const n=m.Count,rate=(v:number)=>(100*v/n).toFixed(1)+'%'
    return <section className="workspace-card" key={model+JSON.stringify(m.Price)}>
     <strong>{model} · {n} 次</strong>
     <p>成功 {rate(m.Success)} · 超时 {rate(m.Timeout)}</p>
     <p>平均首字 {sample(m.First,n,true)} · 准备 {sample(m.Prepare,n,true)} · 调用 {sample(m.Call,n,true)} · 全程 {sample(m.Total,n,true)}</p>
     <p>Token {sample(m.Tokens,n)} · 输入 {sample(m.Input,n)} · 其中缓存 {sample(m.Cache,n)} · 输出 {sample(m.Output,n)}</p>
     <b>估算 {estimate(m)}</b>
     <form onSubmit={e=>{e.preventDefault();const form=new FormData(e.currentTarget);void refresh(JSON.stringify({Model:model,...Object.fromEntries(Object.keys(prices).map(k=>[k,Number(form.get(k))]))}))}}>
      <small>{m.Price?'已配置':'未定价'} · 元 / 百万 Token</small>
      <div className="workspace-grid">{(Object.keys(prices) as (keyof typeof prices)[]).map(k=><label key={k}>{prices[k]} <input name={k} required type="number" min="0" max="100000000" step="any" defaultValue={m.Price?.[k]}/></label>)}</div>
      <button>保存价格</button>
     </form>
    </section>
   })}
  </fieldset>
}
