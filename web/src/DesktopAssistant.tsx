import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { api, type DesktopPlan } from './api'
import { Choice } from './Choice'
import { IconBrain, IconRefresh } from './Icons'
import type { ScreenPreview } from './types'
import './desktopAssistant.css'

function describe(step: DesktopPlan['step']) {
  switch (step.action) {
    case 'click': return `左键单击 (${step.x}, ${step.y})`
    case 'move': return `移动鼠标至 (${step.x}, ${step.y})`
    case 'key': return `按键 ${step.key}`
    case 'type': return `输入 ${JSON.stringify(step.text)}`
    case 'wheel': return `在指针处向${step.delta! > 0 ? '上' : '下'}滚动 ${Math.abs(step.delta!)} 格`
    case 'stop': return '无需执行'
  }
}

type Props = {
  deviceId: string
  grantedAt: number
  preview: ScreenPreview | null
  stage: HTMLDivElement | null
  loading: boolean
  now: number
  refresh: () => Promise<void>
}

export function DesktopAssistant({ deviceId, grantedAt, preview, stage, loading, now, refresh }: Props) {
  const [models, setModels] = useState<Array<{ id: string; name: string; model: string; base_url?: string }>>([])
  const [modelId, setModelId] = useState('')
  const [goal, setGoal] = useState('')
  const [plan, setPlan] = useState<DesktopPlan>()
  const [busy, setBusy] = useState<'plan' | 'confirm'>()
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const flight = useRef<AbortController | null>(null)
  const model = models.find(m => m.id === modelId)
  const host = model?.base_url && URL.canParse(model.base_url) ? new URL(model.base_url).host : ''
  const left = Math.max(0, Math.ceil(((plan?.expires_at || 0) - now) / 1000))

  useEffect(() => {
    let closed = false
    api.listModels().then(res => {
      if (closed) return
      const list = res.models.length ? res.models : res.active_source === 'env' ? [{id:'', name:'默认模型', model:res.active_model}] : []
      setModels(list)
      setModelId(res.models.find(m => m.is_default)?.id || list[0]?.id || '')
      if (!list.length) setError('请先配置支持图片输入的模型')
    }).catch(e => { if (!closed) setError(e.message) })
    return () => { closed = true }
  }, [])

  useEffect(() => {
    setPlan(undefined)
    setBusy(undefined)
    const hide = () => {
      if (!document.hidden) return
      flight.current?.abort()
      setPlan(undefined)
      setNotice('页面已切至后台，请刷新画面核对结果。')
    }
    document.addEventListener('visibilitychange', hide)
    return () => {
      document.removeEventListener('visibilitychange', hide)
      flight.current?.abort()
      flight.current = null
    }
  }, [preview, loading])

  const run = async (mode: 'plan' | 'confirm') => {
    if (document.hidden || flight.current || loading || !model || !preview?.call_id || !preview.frame_id || !goal.trim()) return
    const ctl = new AbortController()
    flight.current = ctl
    setBusy(mode)
    setPlan(undefined)
    setError('')
    setNotice('')
    try {
      if (mode === 'plan') {
        const result = await api.planDesktop(deviceId, {
          model_id: model.id, model: model.model, base_url: model.base_url, goal: goal.trim(), frame_id: preview.frame_id,
          call_id: preview.call_id, granted_at: grantedAt,
        }, ctl.signal)
        if (!ctl.signal.aborted) setPlan(result)
      } else if (plan?.id && left > 0) {
        await api.confirmDesktop(deviceId, plan.id, ctl.signal)
        if (ctl.signal.aborted) return
        setNotice('已执行一步，请核对新画面。继续时可调整目标。')
        await refresh()
      }
    } catch (e) {
      if (!ctl.signal.aborted) setError((e as Error).message)
    } finally {
      if (flight.current === ctl) {
        flight.current = null
        setBusy(undefined)
      }
    }
  }

  const step = plan?.step
  const ready = !!preview?.frame_id && !!preview.call_id && preview.captured_at >= grantedAt && now - preview.captured_at < 120000
  return <section className="desktop-assistant" aria-label="Computer Use">
    <div className="desktop-form">
      <Choice className="compact" label="视觉模型" placeholder="选择视觉模型" disabled={!!busy} value={modelId}
        items={models.map(m => ({value:m.id, label:m.name || m.model, hint:m.model}))}
        onChange={id => {setModelId(id); setPlan(undefined); setError('')}} />
      <input className="input" aria-label="桌面操作目标" placeholder="例如，点击左侧的下载文件夹" maxLength={500} value={goal} disabled={!!busy}
        onChange={e => {setGoal(e.target.value); setPlan(undefined); setNotice('')}} />
      {busy === 'plan' ? <button className="btn btn-sm" onClick={() => flight.current?.abort()}><IconRefresh size={13} className="spin" /> 停止分析</button>
        : !ready ? <button className="btn btn-sm" disabled={loading || !!busy} onClick={() => void refresh()}>刷新画面</button>
        : <button className="btn btn-sm" disabled={loading || !!busy || !model || !goal.trim()} onClick={() => void run('plan')}>
          <IconBrain size={14} /> 发送画面并分析</button>}
    </div>
    <div className="muted">将当前预览和目标发送给 {model?.model || '所选视觉模型'}{host && `（${host}）`}。请避开敏感信息。自动刷新与手动输入已暂停，每步确认后才执行。</div>
    <div aria-live="polite">
      {error && <span className="desktop-error">{error}</span>}
      {notice && <span>{notice}</span>}
      {busy === 'confirm' && <span>正在复核画面并执行…</span>}
      {plan && step && <div className="desktop-proposal">
        <div><strong>{describe(step)}</strong> · {step.reason}</div>
        {plan.id && (left > 0 ? <button className="btn btn-sm btn-primary" disabled={loading} onClick={() => void run('confirm')}>确认执行一步 · {left}s</button> : <span>已过期，请重新分析</span>)}
        <button className="btn btn-sm btn-ghost" onClick={() => setPlan(undefined)}>放弃建议</button>
      </div>}
    </div>
    {stage && preview && left > 0 && step?.x != null && step.y != null && createPortal(
      <span className="desktop-marker" aria-hidden="true" style={{left:`${(step.x+.5)*100/preview.out_width}%`,top:`${(step.y+.5)*100/preview.out_height}%`}} />, stage)}
  </section>
}
