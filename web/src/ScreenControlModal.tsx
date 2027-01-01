import { bytesToBase64, joinChildPath, runDeviceToolTracked } from './toolRunner'
import { beginFrame, canControl, profile, transfer, inputQueue, keyboardInput, drawFrame, frameResume, screenPoint, captureNeedsRetry } from './screenStream'
import { startScreenVideo, videoSupported, type VideoInfo, type VideoStats } from './screenVideo'
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { api, ApiError } from './api'
import { Choice } from './Choice'
import { DesktopAssistant } from './DesktopAssistant'
import { IconExternal, IconMouse, IconRefresh, IconSend, IconShield, IconStop, IconTerminal, IconX } from './Icons'
import { formatBytes } from './Attachments'
import type { Device, InputControlArgsPayload, InputGrant, ScreenPreview } from './types'

type CaptureFailureKind = 'locked' | 'blocked' | 'owner_only' | 'approval' | 'offline' | 'generic' | 'desktop'

function classifyCaptureError(err: unknown): { kind: CaptureFailureKind; message: string } {
  const e = err as Error
  const code = err instanceof ApiError ? err.code : undefined
  const status = err instanceof ApiError ? err.status : 0
  const msg = e?.message || String(err)
  if (code === 'screen_blocked') return { kind: 'blocked', message: msg }
  if (code === 'screen_locked' || msg.includes('锁屏') || msg.includes('锁定') || msg.includes('UAC') || msg.includes('交互桌面') || msg.includes('Winlogon')) {
    return { kind: 'locked', message: msg }
  }
  if (code === 'owner_only' || msg.includes('owner_only')) return { kind: 'owner_only', message: msg }
  if (status === 409 && (msg.includes('审批') || msg.includes('approval'))) return { kind: 'approval', message: msg }
  if (msg.includes('离线')) return { kind: 'offline', message: msg }
  return { kind: 'generic', message: msg }
}

export function ScreenControlModal({
  device,
  liveGrant,
  onClose,
}: {
  device: Device
  liveGrant?: InputGrant | null
  onClose: () => void
}) {
  const [preview, setPreview] = useState<ScreenPreview | null>(null)
  const [loading, setLoading] = useState(true)
  const canvas = useRef<HTMLCanvasElement>(null)
  const videoStop = useRef<(() => void) | null>(null)
  const [streaming, setStreaming] = useState(false)
  const [compact, setCompact] = useState(false)
  const [videoWidth, setVideoWidth] = useState('1920')
  const [video, setVideo] = useState<VideoInfo | null>(null)
  const [rates, setRates] = useState<VideoStats | null>(null)
  const view = video ?? preview
  const frame = useRef({id:'', ms:0, bytes:0, times:[] as number[]})
  const [stats,setStats] = useState('')
  const [zoom,setZoom] = useState(1)
  const [pad,setPad] = useState(false)
  const cursor = useRef({x:0.5,y:0.5})
  const touch = useRef({x:0,y:0,moved:false})
  const upload = useRef<AbortController|null>(null)
  const [sending,setSending] = useState(false)
  const [failure, setFailure] = useState<{ kind: CaptureFailureKind; message: string } | null>(null)
  const [auto, setAuto] = useState(false)
  const autoRef=useRef(auto)
  autoRef.current=auto
  const [monitorSel, setMonitorSel] = useState<string>('1')
  const [maxWidth, setMaxWidth] = useState('auto')
  const [monitorCount, setMonitorCount] = useState(1)
  const inFlight = useRef<AbortController|null>(null)
  const [resumeFrame] = useState(frameResume)
  const monitorSelRef = useRef(monitorSel)
  const maxWidthRef = useRef(maxWidth)
  monitorSelRef.current = monitorSel
  maxWidthRef.current = maxWidth

  // Remote input state
  const [grant, setGrant] = useState<InputGrant | null>(liveGrant || null)
  const [myUserId, setMyUserId] = useState('')
  const [isAdmin, setIsAdmin] = useState(false)
  const [allowPolicy, setAllowPolicy] = useState(Boolean(device.policy?.allow_remote_input))
  const [requiresLocal, setRequiresLocal] = useState(Boolean(device.policy?.require_local_high_risk))
  const [mouseEnabled, setMouseEnabled] = useState(false)
  const [captureKeys, setCaptureKeys] = useState(false)
  const [grantBusy, setGrantBusy] = useState(false)
  const [actionBusy, setActionBusy] = useState(false)
  const [inputMsg, setInputMsg] = useState<{ text: string; ok: boolean } | null>(null)
  const [typeText, setTypeText] = useState('')
  const [nowTs, setNowTs] = useState(() => Date.now())
  const [autoRevokeOnClose, setAutoRevokeOnClose] = useState(true)
  const [assistant, setAssistant] = useState(false)

  const stageFocusRef = useRef<HTMLDivElement | null>(null)
  const imgWrapRef = useRef<HTMLDivElement | null>(null)
  const grantRef = useRef<InputGrant | null>(grant)
  const grantRevision = useRef(0)
  const myUserIdRef = useRef(myUserId)
  const mouseEnabledRef = useRef(mouseEnabled)
  const captureKeysRef = useRef(captureKeys)
  const autoRevokeRef = useRef(autoRevokeOnClose)
  grantRef.current = grant
  myUserIdRef.current = myUserId
  mouseEnabledRef.current = mouseEnabled
  captureKeysRef.current = captureKeys
  autoRevokeRef.current = autoRevokeOnClose

  // Sync external SSE-driven grant updates.
  useEffect(() => {
    if (liveGrant !== undefined) {
      grantRevision.current++
      setGrant(liveGrant)
    }
  }, [liveGrant])

  const refreshGrant = useCallback(async () => {
    const revision = ++grantRevision.current
    try {
      const st = await api.getInputControl(device.id)
      if (revision !== grantRevision.current) return null
      const enabled = st.can_operate && !st.paused && st.allow_remote_input
      setGrant(enabled ? st.grant : null)
      setMyUserId(st.my_user_id)
      setIsAdmin(st.is_admin)
      setAllowPolicy(enabled)
      setRequiresLocal(st.requires_local ?? Boolean(device.policy?.require_local_high_risk))
      return st.grant
    } catch (err) {
      if (revision === grantRevision.current && err instanceof ApiError && [401, 403, 404].includes(err.status)) {
        setGrant(null)
        setAllowPolicy(false)
      }
      return null
    }
  }, [device.id, device.policy?.require_local_high_risk])

  useEffect(() => {
    void refreshGrant()
  }, [refreshGrant])

  // Periodic grant sync + faster poll while waiting for local confirmation.
  useEffect(() => {
    const ms = grant && !grant.active ? 1000 : 5000
    const t = window.setInterval(() => {
      void refreshGrant()
    }, ms)
    return () => window.clearInterval(t)
  }, [grant, refreshGrant])

  // 1-second countdown ticker.
  useEffect(() => {
    const t = window.setInterval(() => setNowTs(Date.now()), 1000)
    return () => window.clearInterval(t)
  }, [])

  const isHolder = Boolean(allowPolicy && device.policy.allow_remote_input && grant && myUserId && grant.user_id === myUserId && grant.expires_at > nowTs)
  const heldByOther = Boolean(grant && myUserId && grant.user_id !== myUserId && grant.expires_at > nowTs)
  const remainingSec = isHolder && grant ? Math.max(0, Math.ceil((grant.expires_at - nowTs) / 1000)) : 0

  const inputs = useMemo(() => inputQueue(async (args, silent, signal) => {
    const g = grantRef.current
    if (!g || g.granted_at !== grant?.granted_at || g.expires_at !== grant.expires_at ||
      !canControl(g.active, g.user_id, myUserIdRef.current, g.expires_at) || document.hidden) return
    if (args.action !== 'move') setActionBusy(true)
    try {
      const res = await api.runInputControl(device.id, args, signal)
      if (signal.aborted) return
      if (!res.ok) throw Error(res.error || '指令被拒绝')
      if (!silent) setInputMsg({ text: `已发送：${args.action}${args.key ? ' ' + args.key : ''}${args.text ? '（文本已隐藏）' : ''}`, ok: true })
    } finally {
      if (args.action !== 'move') setActionBusy(false)
    }
  }, message => {
    setInputMsg({ text: `控制失败：${message}`, ok: false })
    void refreshGrant()
  }), [device.id, grant?.granted_at, grant?.expires_at, refreshGrant])

  useEffect(() => {
    const clearHidden = () => {
      if (!document.hidden) return
      inputs.clear()
      setCaptureKeys(false)
    }
    document.addEventListener('visibilitychange', clearHidden)
    return () => {
      document.removeEventListener('visibilitychange', clearHidden)
      inputs.clear()
    }
  }, [inputs, grant?.active, myUserId, isHolder, assistant])

  useEffect(() => () => videoStop.current?.(), [device.id, grant?.granted_at, grant?.expires_at, grant?.active, myUserId, isHolder])

  // If grant disappears/expired or paused, stop mouse/key modes.
  useEffect(() => {
    if (!isHolder || !grant?.active) {
      setAssistant(false)
      setTypeText('')
      setPad(false)
      upload.current?.abort()
    }
    if (!isHolder) setMouseEnabled(false)
    if (!isHolder || !grant?.active) setCaptureKeys(false)
  }, [isHolder, grant?.active])

  // Revoke own grant on unmount if enabled.
  useEffect(() => {
    return () => {
      const g = grantRef.current
      const uid = myUserIdRef.current
      if (autoRevokeRef.current && g && uid && g.user_id === uid && g.expires_at > Date.now()) {
        void api.revokeInputControl(device.id, 'preview window closed').catch(() => {})
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [device.id])

  const capture = useCallback(
    async (opts?: { skipUnchanged?: boolean; monitorOverride?: string }) => {
      if (videoStop.current) return
      if (opts?.skipUnchanged && resumeFrame.paused) return
      const controller = beginFrame(document.hidden,inFlight)
      if (!controller) return
      resumeFrame.allow()
      const started = performance.now()
      const f = frame.current
      setLoading(true)
      if (!opts?.skipUnchanged) setFailure(null)
      const msel = opts?.monitorOverride ?? monitorSelRef.current
      const monIdx = Number(msel)
      try {
        const res = await api.captureScreen(device.id, {
          monitor_index: monIdx,
          all_monitors: monIdx === -1,
          ...profile(maxWidthRef.current,(stageFocusRef.current?.clientWidth || window.innerWidth)*window.devicePixelRatio,f.ms),
          skip_unchanged: !!opts?.skipUnchanged && !!f.id,
        },controller.signal)
        controller.signal.throwIfAborted()
        const result = await drawFrame(canvas.current!,res.url,f.id,controller.signal,res.frame_id)
        controller.signal.throwIfAborted()
        const end = performance.now()
        f.id = result.id
        f.ms = Math.round(end-started)
        f.bytes += result.bytes
        f.times = f.times.filter(t=>end-t<10000)
        if(result.bytes) f.times.push(end)
        setStats(result.kind+' · '+f.ms+' ms · 图片累计 '+formatBytes(f.bytes))
        setPreview(res)
        if (res.monitors > 0) setMonitorCount(res.monitors)
        setFailure(null)
      } catch (err) {
        if(controller.signal.aborted)return
        f.id = ''
        setPreview(null)
        const info = classifyCaptureError(err)
        const reason = err instanceof ApiError && captureNeedsRetry(err.status, err.code, info.message)
        if (reason) {
          resumeFrame.pause()
          autoRef.current = false
          setAuto(false)
          if (reason === 'desktop') info.kind = 'desktop'
        }
        setFailure(info)
      } finally {
        setLoading(false)
        inFlight.current = null
        resumeFrame.settled()
      }
    },
    [device.id, resumeFrame]
  )

  useEffect(() => {
    let closed=false
    const resume=()=>{
      if(closed)return
      if(document.hidden) {
        resumeFrame.cancel()
        if(inFlight.current) frame.current.id=''
        inFlight.current?.abort()
      }
      else if(autoRef.current || !frame.current.id) resumeFrame.request(inFlight.current,()=>void capture())
    }
    document.addEventListener('visibilitychange',resume)
    queueMicrotask(resume)
    return ()=>{
      closed=true
      resumeFrame.cancel()
      document.removeEventListener('visibilitychange',resume)
      inFlight.current?.abort()
      upload.current?.abort()
    }
  },[capture,resumeFrame])

  useEffect(() => {
    if (!auto) return
    const t = window.setInterval(() => void capture({ skipUnchanged: true }), 1500)
    return () => window.clearInterval(t)
  }, [auto, capture])

  const videoUnavailable = !device.capabilities?.includes('screen.video.h264') ? '需要支持 H.264 的 Windows 执行端'
    : !videoSupported() ? '请使用支持 WebCodecs 的 HTTPS 浏览器'
    : device.policy.screen_capture_owner_only && myUserId !== device.owner_id && !isAdmin ? '仅限设备所有者查看屏幕'
    : !allowPolicy || device.policy.block_screen_capture || device.policy.screen_capture_approval || !device.policy.full_control && !device.policy.auto_approve_read ? '截屏策略不允许连续观看'
    : ''

  useEffect(() => {
    if (videoUnavailable) videoStop.current?.()
  }, [videoUnavailable])

  const toggleVideo = () => {
    if (videoStop.current) {
      videoStop.current()
      void capture()
      return
    }
    const g = grantRef.current
    if (!g || !isHolder || !g.active || !canvas.current || assistant || inFlight.current || videoUnavailable) return
    const allowed = () => {
      const current = grantRef.current
      return !!current && current.granted_at === g.granted_at && current.expires_at === g.expires_at &&
        canControl(current.active, current.user_id, myUserIdRef.current, current.expires_at)
    }
    const ended = (message: string) => {
      videoStop.current = null
      inputs.clear()
      setStreaming(false)
      setCompact(false)
      setZoom(1)
      setCaptureKeys(false)
      setVideo(null)
      setRates(null)
      if (message) {
        setMouseEnabled(false)
        setInputMsg({text: message, ok: false})
      }
    }
    // Video overwrites the canvas: a later JPEG patch must have a fresh base.
    autoRef.current = false
    inputs.clear()
    setCaptureKeys(false)
    setAuto(false)
    setZoom(1)
    resumeFrame.pause()
    frame.current.id = ''
    frame.current.times = []
    setPreview(null)
    setFailure(null)
    setStats('')
    setInputMsg(null)
    setStreaming(true)
    try {
      videoStop.current = startScreenVideo({
        device: device.id, grant: g.granted_at, monitor: Number(monitorSel), width: Number(videoWidth),
        canvas: canvas.current, allowed, ended, stats: setRates,
        ready: info => { setVideo(info); setMonitorCount(info.monitors) },
      })
    } catch (err) { ended((err as Error).message) }
  }

  // The unmount cleanup above handles revocation for every close path.
  const handleClose = onClose

  // Global Esc handling only closes modal when keyboard capture is OFF.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented) return
      e.preventDefault()
      if (captureKeysRef.current) setCaptureKeys(false)
      else if (compact) setCompact(false)
      else handleClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [handleClose, compact])

  const startControl = async (force: boolean) => {
    const revision = ++grantRevision.current
    setGrantBusy(true)
    setInputMsg(null)
    try {
      const res = await api.grantInputControl(device.id, { ttl_sec: 300, force })
      if (revision === grantRevision.current) setGrant(res.grant)
      setMouseEnabled(true)
      setInputMsg({ text: `${force ? '已发起接管' : '授权已下发'}，${requiresLocal ? '请在被控电脑确认' : '无需客户端弹窗确认'}。`, ok: true })
      void refreshGrant()
    } catch (err) {
      const e = err as ApiError
      if (e.status === 409 && e.code === 'input_grant_conflict') {
        setInputMsg({ text: `${e.message}（其他管理员可点击「强制接管」，或请先联系当前操作者释放）`, ok: false })
      } else if (e.status === 409 && e.message.includes('本机急停')) {
        setInputMsg({ text: e.message, ok: false })
      } else {
        setInputMsg({ text: e.message, ok: false })
      }
    } finally {
      setGrantBusy(false)
    }
  }

  const stopControl = useCallback(async () => {
    grantRevision.current++
    inputs.clear()
    upload.current?.abort()
    videoStop.current?.()
    setAssistant(false)
    setMouseEnabled(false)
    setCaptureKeys(false)
    setGrantBusy(true)
    setGrant(null)
    try {
      await api.revokeInputControl(device.id, 'operator clicked emergency stop')
      grantRevision.current++
      setGrant(null)
      setInputMsg({ text: '已撤销远程键鼠控制授权（急停生效）', ok: true })
    } catch (err) {
      setInputMsg({ text: `撤销失败：${(err as Error).message}`, ok: false })
      void refreshGrant()
    } finally { setGrantBusy(false) }
  }, [device.id, inputs, refreshGrant])

  const sendInput = useCallback(
    (args: InputControlArgsPayload, silent?: boolean) => {
      const g=grantRef.current
      if (!g || !canControl(!!g.active,g.user_id,myUserIdRef.current,g.expires_at) || document.hidden || assistant) return
      inputs.push(args, silent)
    },
    [inputs, assistant]
  )

  // Native non-passive wheel listener so page does not scroll when controlling remote mouse.
  useEffect(() => {
    const el = imgWrapRef.current
    if (!el) return
    const onWheel = (e: WheelEvent) => {
      if (!mouseEnabledRef.current) return
      const g = grantRef.current
      if (!g || g.user_id !== myUserIdRef.current || g.expires_at <= Date.now()) return
      e.preventDefault()
      if (!e.deltaY) return
      const rect = el.getBoundingClientRect()
      // Image is object-fit: contain inside el; compute the actual painted rect.
      const img = el.querySelector('canvas')
      const targetRect = img ? img.getBoundingClientRect() : rect
      if (e.clientX < targetRect.left || e.clientX > targetRect.right || e.clientY < targetRect.top || e.clientY > targetRect.bottom) return
      const pv = view
      if (!pv) return
      const point = screenPoint(pv,targetRect,e.clientX,e.clientY)
      if (!point) return
      const steps = e.deltaMode === WheelEvent.DOM_DELTA_PIXEL ? Math.min(3, Math.ceil(Math.abs(e.deltaY)/40)) : 3
      const delta = -Math.sign(e.deltaY) * steps
      sendInput(pad ? { action: 'wheel', delta } : { action: 'wheel', ...point, wheel_at_point: true, delta }, true)
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
  }, [view, sendInput, pad])

  const coordsFromEvent = (clientX: number, clientY: number, target: HTMLElement): { x: number; y: number } | null => {
    if (!view) return null
    return screenPoint(view,target.getBoundingClientRect(),clientX,clientY)
  }

  const handleImgClick = (e: React.MouseEvent<HTMLCanvasElement>) => {
    if (!mouseEnabled || !isHolder) return
    const c = coordsFromEvent(e.clientX, e.clientY, e.currentTarget)
    if (c) void sendInput({ action: 'click', x: c.x, y: c.y, button: 'left' }, true)
    if (captureKeys) stageFocusRef.current?.focus()
  }

  const handleContextMenu = (e: React.MouseEvent<HTMLCanvasElement>) => {
    if (!mouseEnabled || !isHolder) return
    e.preventDefault()
    const c = coordsFromEvent(e.clientX, e.clientY, e.currentTarget)
    if (c) void sendInput({ action: 'click', x: c.x, y: c.y, button: 'right' }, true)
  }

  const handleKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (!captureKeysRef.current || !isHolder) return
    // Capture mode consumes every key so browser/app shortcuts never fire unexpectedly.
    e.preventDefault()
    e.stopPropagation()
    if (e.nativeEvent.isComposing) return
    if (e.key === 'Escape') {
      setCaptureKeys(false)
      setInputMsg({ text: '已退出键盘捕获模式（Esc 仅退出捕获，不会发送到远端）', ok: true })
      return
    }
    const action = keyboardInput(e.nativeEvent)
    if (action) sendInput(action, true)
  }

  const quickHotkeys: Array<{ label: string; keys: string[] }> = [
    { label: 'Ctrl+C', keys: ['ctrl', 'c'] },
    { label: 'Ctrl+V', keys: ['ctrl', 'v'] },
    { label: 'Ctrl+A', keys: ['ctrl', 'a'] },
    { label: 'Alt+Tab', keys: ['alt', 'tab'] },
    { label: 'Win+D', keys: ['win', 'd'] },
    { label: 'Win+R', keys: ['win', 'r'] },
    { label: 'Enter', keys: ['enter'] },
  ]

  const sendQuickKey = (keys: string[]) => {
    if (keys.length === 1 && ['enter', 'esc', 'tab', 'space'].includes(keys[0])) {
      void sendInput({ action: 'key', key: keys[0] })
    } else {
      void sendInput({ action: 'hotkey', keys })
    }
  }

  const padPoint=()=>({
    x:(view?.origin_x||0)+Math.round(cursor.current.x*((view?.width||1)-1)),
    y:(view?.origin_y||0)+Math.round(cursor.current.y*((view?.height||1)-1)),
  })
  const authorized=()=>{
    const g=grantRef.current
    return g && canControl(!!g.active,g.user_id,myUserIdRef.current,g.expires_at)
  }
  const readClipboard=async()=>{
    if(!authorized() || !window.confirm('允许本次读取本机剪贴板纯文本到草稿？检查后点发送，将输入到远端当前窗口。'))return
    try{
      const value=await navigator.clipboard.readText()
      if(!authorized())return
      if(!value || value.length>1024)throw Error('仅支持 1–1024 个字符')
      setTypeText(value)
    }catch(err){setInputMsg({ok:false,text:'剪贴板读取失败 '+String(err)})}
  }
  const drop=async(e:React.DragEvent)=>{
    e.preventDefault()
    if(upload.current)return
    const file=e.dataTransfer.files[0], root=device.allowed_roots?.[0]
    if(!authorized() || !root || e.dataTransfer.files.length!==1){
      setInputMsg({ok:false,text:'请先激活控制，配置授权目录，每次拖入一个文件'})
      return
    }
    const directory=root==='*'?window.prompt('输入远端目标目录的绝对路径')?.trim():root
    if(!directory)return
    const path=joinChildPath(directory,file.name)
    if(!window.confirm('上传至 '+device.name+' 的 '+path+'？不覆盖已有文件，中断可能保留部分内容。'))return
    const controller=new AbortController()
    upload.current=controller
    setSending(true)
    try{
      await transfer(file,controller.signal,async(data,append)=>{
        if(!authorized())throw Error('授权失效')
        const res=await runDeviceToolTracked(device.id,'fs.write_base64',{
          path,content_base64:await bytesToBase64(data),overwrite:false,append
        },{signal:controller.signal,onUpdate:r=>setInputMsg({ok:true,text:'文件传输 '+r.status})})
        if(res.status!=='succeeded')throw Error(res.error_text||res.status)
      })
      setInputMsg({ok:true,text:'已上传 '+path})
    }catch(err){setInputMsg({ok:false,text:'传输未完成 '+String(err)})}
    finally{upload.current=null;setSending(false)}
  }
  const busyOverlay = (loading || streaming) && !view
  const specialFailure = failure && failure.kind !== 'generic' && failure.kind !== 'approval' ? failure : null

  return (
    <div className="modal-mask" onClick={handleClose}>
      <div className={`modal preview-modal preview-modal-v14${streaming ? ' is-video' : ''}${compact ? ' is-compact' : ''}`} onClick={(e) => e.stopPropagation()}>
        <div className="preview-head">
          <div className="row" style={{ gap: 10, flexWrap: 'wrap' }}>
            <span className={`dot ${loading ? 'dot-paused' : 'dot-online'}`} />
            <strong style={{ fontSize: 15 }}>屏幕预览与远程控制</strong>
            <span className="muted">{device.name}</span>
            {view && (
              <span className="mono muted" style={{ fontSize: 11.5 }}>
                {view.width}×{view.height}
                {view.origin_x || view.origin_y ? ` (${view.origin_x ?? 0},${view.origin_y ?? 0})` : ''}
                {monitorCount > 1 ? ` · 共 ${monitorCount} 屏` : ''}
              </span>
            )}
          </div>
          <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
            <Choice label="选择显示器" className="compact" disabled={loading || streaming} value={monitorSel}
              onChange={v => { setMonitorSel(v); void capture({ skipUnchanged: false, monitorOverride: v }) }}
              items={[{value:'1',label:'主屏（显示器 1）'},
                ...Array.from({length:Math.max(0, monitorCount - 1)}, (_, i) => ({value:String(i+2),label:`显示器 ${i+2}`})),
                {value:'-1',label:'全部屏幕（完整桌面）'}]} />
            {!streaming && <>
            <Choice label="截图最大输出宽度" className="compact mono" disabled={loading} value={maxWidth}
              onChange={v => { maxWidthRef.current=v; setMaxWidth(v); void capture() }}
              items={[{value:'auto',label:'自适应'},{value:'hd',label:'高清 4K'},
                ...['1280','1600','1920','2560'].map(value => ({value,label:value+'px'}))]} />
            <label className="toggle-inline" title="每 1.5 秒自动截屏；画面未变化时客户端直接复用缓存、不重复传输也不产生审计记录">
              <input type="checkbox" checked={auto} disabled={assistant} onChange={(e) => {
                if (e.target.checked) resumeFrame.allow()
                setAuto(e.target.checked)
              }} /> 自动刷新
            </label>
            <button className="btn btn-sm" onClick={() => void capture({ skipUnchanged: false })} disabled={loading} title="强制重新截取（不走去重缓存）">
              <IconRefresh size={13} className={loading ? 'spin' : undefined} /> 刷新
            </button>
            </>}
            <label>缩放 <input type="range" min="1" max="4" step="0.25" value={zoom} onChange={e=>setZoom(Number(e.target.value))}/>{zoom}×</label>
            {streaming ? <small className="mono" title="每两秒统计一次。绘制帧率只统计浏览器实际绘制到画布的帧。">
              H.264 {video && `${video.out_width}×${video.out_height}`}
              {rates ? ` · 绘制 ${rates.painted.toFixed(1)} FPS · 接收 ${rates.received.toFixed(1)} · 解码 ${rates.decoded.toFixed(1)} · ${rates.mbps.toFixed(1)} Mbps` : ' · 等待帧率统计…'}
            </small> : stats && <small>{stats} · {(frame.current.times.filter(t=>performance.now()-t<10000).length/10).toFixed(1)} FPS (10s)</small>}
            {preview && (
              <a className="btn btn-sm" href={preview.url} target="_blank" rel="noreferrer" title="在新窗口查看原图">
                <IconExternal size={13} /> 新窗口
              </a>
            )}
            <button className="icon-btn" onClick={handleClose} title="关闭预览 (Esc)"><IconX size={16} /></button>
          </div>
        </div>

        {/* Remote Input Control Bar */}
        <div className="ic-bar">
          <div className="row" style={{ gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
            <IconMouse size={15} />
            <strong style={{ fontSize: 12.5 }}>远程键鼠</strong>
            {allowPolicy && myUserId && !requiresLocal && !heldByOther && <span className="pill pill-low">免本机确认</span>}
            {!allowPolicy && (
              <span className="pill pill-high" title="需由设备所有者在「策略与共享」中开启「允许远程键鼠控制」">策略未允许</span>
            )}
            {!device.capabilities?.includes('input.control') && device.status === 'online' && (
              <span className="pill pill-medium" title="该设备执行端未声明 input.control 能力，请将客户端升级到 v1.4.0">执行端需 ≥v1.4.0</span>
            )}

            {!isHolder && !heldByOther && (
              <button className="btn btn-sm btn-primary" onClick={() => void startControl(false)} disabled={grantBusy || device.status !== 'online' || !allowPolicy}>
                {grantBusy ? '授权中…' : '开启远程控制（5 分钟）'}
              </button>
            )}
            {heldByOther && grant && (
              <>
                <span className="pill pill-high">正由 {grant.by || grant.user_id} 控制中</span>
                <button className="btn btn-sm btn-danger btn-ghost" onClick={() => void stopControl()} title="任何有操作权限的用户都可紧急撤销远程控制">停止其控制（急停撤销）</button>
                {isAdmin && (
                  <button className="btn btn-sm btn-accent" onClick={() => void startControl(true)} disabled={grantBusy}>
                    强制接管（管理员）
                  </button>
                )}
              </>
            )}
            {isHolder && grant && (
              <>
                <span className={`pill ${grant.active ? 'pill-ok' : 'pill-medium'}`}>
                  {grant.active ? `控制已激活 · 剩余 ${Math.floor(remainingSec / 60)}:${String(remainingSec % 60).padStart(2, '0')}` : `${requiresLocal ? '等待本机确认' : '授权下发中'} · ${remainingSec}s`}
                </span>
                {grant.active && !assistant && (videoUnavailable ? <small className="muted">视频：{videoUnavailable}</small> : <>
                  {!streaming && <Choice label="视频分辨率上限" className="compact" value={videoWidth} onChange={setVideoWidth}
                    items={[{value:'1920', label:'1080p'},{value:'1280', label:'720p · 省流'}]} />}
                  <button type="button" className={`btn btn-sm ${streaming ? '' : 'btn-primary'}`} disabled={loading}
                    aria-pressed={streaming} onClick={toggleVideo} title="实时观看当前显示器，切到后台自动停止。实际帧率取决于被控电脑和网络。">
                    {streaming ? '停止视频 · 返回截图' : '实时视频 · 目标 30+ FPS'}
                  </button>
                  {streaming && <button type="button" className="btn btn-sm" aria-pressed={compact} onClick={() => setCompact(!compact)}>
                    {compact ? '显示工具栏' : '放大画面'}
                  </button>}
                </>)}
                <label className="toggle-inline">
                  <input type="checkbox" checked={mouseEnabled} disabled={assistant} onChange={(e) => { if (!e.target.checked) inputs.clear(); setMouseEnabled(e.target.checked) }} />
                  鼠标控制
                </label>
                <button
                  type="button"
                  className={`btn btn-sm ${captureKeys ? 'btn-primary' : ''}`}
                  disabled={assistant || !grant.active || (streaming && !video)}
                  onClick={() => {
                    const next = !captureKeys
                    setCaptureKeys(next)
                    if (next) stageFocusRef.current?.focus({ preventScroll: true })
                  }}
                  title="开启后键盘按键会发送到远端电脑（Esc 退出捕获）"
                >
                  <IconTerminal size={12} /> {captureKeys ? '键盘捕获中（Esc 退出）' : '开启键盘捕获'}
                </button>
                <button className={`btn btn-sm ${assistant ? 'btn-primary' : ''}`} aria-pressed={assistant}
                  disabled={!grant.active || streaming || sending || actionBusy || (!assistant && loading)}
                  onClick={() => {
                    if (!assistant) {
                      setMouseEnabled(false)
                      setCaptureKeys(false)
                      setPad(false)
                      setAuto(false)
                      setInputMsg(null)
                      void capture()
                    }
                    setAssistant(!assistant)
                  }}>
                  {assistant ? '退出桌面助手' : '桌面助手 · Computer Use'}
                </button>
                <button className="btn btn-sm btn-danger" onClick={() => void stopControl()} title="立即停止并撤销远程控制授权">
                  <IconStop size={12} /> 停止控制（急停）
                </button>
              </>
            )}
            <label className="toggle-inline muted" style={{ fontSize: 11 }} title="默认开启：关闭本窗口时自动撤销你本人持有的远程控制授权">
              <input type="checkbox" checked={autoRevokeOnClose} onChange={(e) => setAutoRevokeOnClose(e.target.checked)} />
              关窗自动撤销
            </label>
          </div>
        </div>

        {inputMsg && (
          <div className={`ic-msg ${inputMsg.ok ? '' : 'err'}`}>
            <span style={{ flex: 1 }}>{inputMsg.text}</span>
            <button className="icon-btn" style={{ padding: 2 }} onClick={() => setInputMsg(null)}><IconX size={12} /></button>
          </div>
        )}

        {assistant && grant?.active && isHolder && (
          <DesktopAssistant key={grant.granted_at} deviceId={device.id} grantedAt={grant.granted_at} now={nowTs}
            preview={preview} stage={imgWrapRef.current} loading={loading} refresh={capture} />
        )}

        {isHolder && !assistant && (
          <div className="ic-tools-row">
            <div className="row" style={{ gap: 5, flexWrap: 'wrap' }}>
              {quickHotkeys.map((h) => (
                <button key={h.label} type="button" className="btn btn-sm btn-ghost mono" style={{ padding: '2px 7px', fontSize: 11.5 }} onClick={() => sendQuickKey(h.keys)} disabled={!grant?.active}>
                  {h.label}
                </button>
              ))}
            </div>
            <button className="btn btn-sm" disabled={!grant?.active} onClick={readClipboard}>读取本机剪贴板</button>
            <label><input type="checkbox" disabled={!mouseEnabled} checked={pad} onChange={e=>setPad(e.target.checked)}/>触控板 · 轻点单击</label>
            {sending?<button className="btn btn-sm" onClick={()=>upload.current?.abort()}>取消传输</button>:<small>拖文件到画面上传</small>}
            <form
              className="row"
              style={{ gap: 6, flex: 1, minWidth: 220, justifyContent: 'flex-end' }}
              onSubmit={(e) => {
                e.preventDefault()
                if (!typeText || !authorized()) return
                void sendInput({ action: 'type', text: typeText })
                setTypeText('')
              }}
            >
              <textarea rows={2}
                className="input"
                style={{ maxWidth: 280, width: '100%', padding: '4px 9px', fontSize: 12.5 }}
                maxLength={1024} value={typeText}
                onChange={(e) => setTypeText(e.target.value)}
                placeholder="输入文本发送到远端（支持中文，检查后发送）"
                onKeyDown={(e) => e.stopPropagation()}
              />
              <button type="submit" className="btn btn-sm" disabled={!grant?.active || !typeText || actionBusy}>
                <IconSend size={12} /> 发送文本
              </button>
            </form>
          </div>
        )}

        <div
          ref={stageFocusRef}
          onDragOver={e=>e.preventDefault()} onDrop={assistant ? e => e.preventDefault() : drop}
          style={streaming ? undefined : {overflow:'auto',display:'block',maxHeight:'65dvh'}}
          tabIndex={0}
          className={`preview-stage preview-stage-v14 ${captureKeys ? 'capturing-keys' : ''} ${mouseEnabled && isHolder ? 'mouse-active' : ''}`}
          onKeyDown={handleKeyDown}
          onClick={(e) => {
            // Keep keyboard focus on stage wrapper when clicking around (except links/buttons).
            if (captureKeys && (e.target as HTMLElement).tagName !== 'A') stageFocusRef.current?.focus()
          }}
          onContextMenu={(e) => {
            if (mouseEnabled && isHolder) e.preventDefault()
          }}
        >
          <div ref={imgWrapRef} className="preview-img-wrap" style={{display:view&&!specialFailure?'flex':'none',
            width:video ? `min(${zoom*100}cqw, ${zoom*100*video.out_width/video.out_height}cqh)` : zoom*100+'%'}}>
            <canvas ref={canvas} aria-label={device.name+' 屏幕'}
              style={{width:'100%',height:'auto',touchAction:pad?'none':'auto',cursor:mouseEnabled?'crosshair':'default'}}
              onMouseMove={e=>{
                if(!mouseEnabled || pad)return
                const c=coordsFromEvent(e.clientX,e.clientY,e.currentTarget)
                if(c)sendInput({action:'move',...c},true)
              }}
              onPointerDown={e=>{
                if(!pad)return
                e.currentTarget.setPointerCapture(e.pointerId)
                touch.current={x:e.clientX,y:e.clientY,moved:false}
              }}
              onPointerMove={e=>{
                if(!pad || !view || !mouseEnabled || !e.currentTarget.hasPointerCapture(e.pointerId))return
                const t=touch.current, dx=e.clientX-t.x, dy=e.clientY-t.y
                if(!t.moved && Math.hypot(dx,dy)<4)return
                touch.current={x:e.clientX,y:e.clientY,moved:true}
                const c=cursor.current
                c.x=Math.max(0,Math.min(1,c.x+dx/e.currentTarget.clientWidth))
                c.y=Math.max(0,Math.min(1,c.y+dy/e.currentTarget.clientHeight))
                sendInput({action:'move',...padPoint()},true)
              }}
              onPointerUp={()=>{
                if(pad && mouseEnabled && view)sendInput({action:touch.current.moved?'move':'click',button:'left',...padPoint()},true)
              }}
              onClick={pad?undefined:handleImgClick} onContextMenu={pad?undefined:handleContextMenu}/>
            {captureKeys && <div className="key-capture-badge mono">键盘捕获已开启 · 按 Esc 退出捕获</div>}
          </div>

          {busyOverlay && !specialFailure && (
            <div className="preview-overlay"><IconRefresh size={16} className="spin" /> {streaming ? '正在连接实时视频…' : '正在向设备请求截屏…'}</div>
          )}

          {specialFailure && (
            <div className="preview-special-state">
              <IconShield size={34} style={{ color: '#d8a04b' }} />
              <strong style={{ color: '#f2f1ed', fontSize: 15 }}>
                {specialFailure.kind === 'desktop' ? 'Windows 截屏句柄无效' : specialFailure.kind === 'locked' ? '无法确认设备处于可操作桌面' : specialFailure.kind === 'blocked' ? '截屏已被设备策略禁用' : specialFailure.kind === 'owner_only' ? '仅限设备所有者查看屏幕' : '设备当前不可截屏'}
              </strong>
              <p style={{ margin: 0, maxWidth: 560, lineHeight: 1.65 }}>{specialFailure.message}</p>
              <div className="muted-light" style={{ fontSize: 12 }}>
                {specialFailure.kind === 'desktop'
                  ? '自动刷新已停止。请在被控电脑确认执行端所在的 Windows 会话有可用显示器和可访问的桌面，再手动重试。'
                  : specialFailure.kind === 'locked'
                  ? '为保护隐私与安全，锁屏或 UAC 提权确认时不会返回黑屏图，也不会注入键鼠。请在被控电脑解锁并退出 UAC 界面后重试。'
                  : specialFailure.kind === 'blocked'
                    ? '请由设备所有者在「设备管理 → 策略与共享」中关闭「禁止屏幕截取」后重试。'
                    : '请联系设备所有者检查策略或共享权限。'}
              </div>
              <button className="btn btn-sm btn-primary" onClick={() => void capture({ skipUnchanged: false })} disabled={loading}>
                <IconRefresh size={13} /> 重试截屏
              </button>
            </div>
          )}

          {failure && !specialFailure && (
            <div className="preview-empty" style={{ maxWidth: 620, lineHeight: 1.7 }}>
              <div style={{ marginBottom: 8, color: '#f2f1ed', fontWeight: 600 }}>
                {failure.kind === 'approval' ? '当前策略要求截屏先经过审批' : '无法获取屏幕预览'}
              </div>
              <div>{failure.message}</div>
              {failure.kind === 'approval' && (
                <div style={{ marginTop: 8, fontSize: 12, color: '#b8b4a8' }}>
                  提示：开启「完全控制」且关闭「每次截屏均需审批」后可实时预览；若「自动放行只读」关闭且未开完全控制，实时预览会被安全策略拦截。
                </div>
              )}
              <button className="btn btn-sm btn-primary" style={{ marginTop: 14 }} onClick={() => void capture({ skipUnchanged: false })}>重新尝试</button>
            </div>
          )}

          {!busyOverlay && loading && preview && !specialFailure && (
            <div className="preview-corner-loading mono"><IconRefresh size={11} className="spin" /> 更新中</div>
          )}
        </div>

        <div className="preview-foot">
          <span className="mono muted">
            {streaming ? '实时视频 · 不保存视频帧 · 切到后台自动停止' : preview
              ? `更新于 ${new Date(preview.captured_at).toLocaleTimeString('zh-CN', { hour12: false })} · ${preview.captured_by} · ${formatBytes(preview.bytes)}${preview.duration_ms ? ` · ${preview.duration_ms} ms` : ''}${preview.unchanged ? ' · 画面未变化（复用缓存，未写审计）' : ''}`
              : '尚无截图'}
          </span>
          <span className="muted" style={{ fontSize: 11 }}>
            {mouseEnabled && isHolder
              ? '鼠标控制已开启，支持左键、右键与滚轮。普通对话无法调用远程键鼠。'
              : '截屏遵循审批与目录策略并记入审计；画面无变化时自动去重不写审计。'}
          </span>
        </div>
      </div>
    </div>
  )
}
