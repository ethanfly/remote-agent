import { useEffect, useState } from 'react'
import { req } from './api'

type Preferences = {
  Minutes: number; Start: string; End: string; Zone: string
  Channels: Record<string, string>; PublicKey: string
}
const channels = [
  ['wecom', '企微', '群机器人 Webhook 地址'],
  ['feishu', '飞书', '自定义机器人 Webhook 地址（无签名）'],
  ['telegram', 'Telegram', 'Bot Token 空格 Chat ID'],
  ['bark', 'Bark', 'api.day.app 设备 Key'],
  ['webhook', 'Webhook', '公网 HTTPS 地址'],
  ['push', 'Web Push', ''],
]
const endpoint = '/api/v1/notifications'
export function Notifications() {
  const [prefs, setPrefs] = useState<Preferences>()
  const [changes, setChanges] = useState<Record<string, string>>({})
  const [status, setStatus] = useState('')
  const [busy, setBusy] = useState(false)
  useEffect(() => {
    req<Preferences>(endpoint).then(setPrefs).catch(() => setStatus('通知配置读取失败'))
  }, [])
  async function save(push = false) {
    if (!prefs) return
    setBusy(true)
    setStatus('')
    try {
      const Channels = { ...changes }
      if (push) {
        if (!('PushManager' in window) || !navigator.serviceWorker) throw Error('请使用支持推送的 HTTPS 浏览器')
        if (await Notification.requestPermission() !== 'granted') throw Error('请允许浏览器通知')
        await navigator.serviceWorker.register('/sw.js')
        const worker = await navigator.serviceWorker.ready
        const key = prefs.PublicKey.replace(/-/g, '+').replace(/_/g, '/')
        const applicationServerKey = Uint8Array.from(atob(key), c => c.charCodeAt(0))
        Channels.push = JSON.stringify(await worker.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey }))
      }
      const body = JSON.stringify({ ...prefs, Channels })
      setPrefs(await req<Preferences>(endpoint, { method: 'POST', body }))
      setChanges({})
      setStatus('已保存通知设置')
    } catch (err) { setStatus((err as Error).message) }
    finally { setBusy(false) }
  }
  return <details>
    <summary>任务与审批通知</summary>
    {prefs && <fieldset disabled={busy} style={{ minWidth: 0 }}>
      <p>发送完成、失败、待审批和长任务提醒，含登录后查看的详情链接。留空保留原配置。</p>
      {channels.map(([id, label, hint]) => <div key={id} style={{ marginBottom: 10 }}>
        <strong>{label}</strong> {changes[id] === '' ? '待移除' : prefs.Channels[id]}
        {prefs.Channels[id] && <button type="button" className="btn btn-ghost btn-sm" onClick={() => setChanges({ ...changes, [id]: '' })}>移除</button>}
        {hint ? <input aria-label={label} type="{{SECRET_nd7yjoqy}}" autoComplete="new-{{SECRET_nd7yjoqy}}" style={{ width: '100%' }} placeholder={hint} value={changes[id] || ''} onChange={e => {
          const next = { ...changes }
          if (e.target.value) next[id] = e.target.value
          else delete next[id]
          setChanges(next)
        }} /> : <button type="button" className="btn btn-ghost" onClick={() => save(true)}>订阅本机并保存全部</button>}
      </div>)}
      <label>累计运行分钟 <input type="number" min={1} max={1440} value={prefs.Minutes} onChange={e => setPrefs({ ...prefs, Minutes: Number(e.target.value) })} /></label>
      <p>免打扰（留空或相同时间关闭）</p>
      <label>从 <input type="time" value={prefs.Start} onChange={e => setPrefs({ ...prefs, Start: e.target.value })} /></label>
      <label>到 <input type="time" value={prefs.End} onChange={e => setPrefs({ ...prefs, End: e.target.value })} /></label>
      <div><label>时区 <input value={prefs.Zone} onChange={e => setPrefs({ ...prefs, Zone: e.target.value })} /></label>
      <button type="button" className="btn btn-ghost" onClick={() => setPrefs({ ...prefs, Zone: Intl.DateTimeFormat().resolvedOptions().timeZone })}>使用本机时区</button></div>
      <button type="button" className="btn btn-primary" onClick={() => save()}>保存通知设置</button>
    </fieldset>}
    <p role="status">{status}</p>
  </details>
}
