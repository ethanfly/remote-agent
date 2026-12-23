import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { api, ApiError } from './api'
import { IconExternal, IconMouse, IconRefresh, IconSend, IconShield, IconStop, IconTerminal, IconX } from './Icons'
import { formatBytes } from './Attachments'
import type { Device, InputControlArgsPayload, InputGrant, ScreenPreview } from './types'

type CaptureFailureKind = 'locked' | 'blocked' | 'owner_only' | 'approval' | 'offline' | 'generic'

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
  const [imageLoading, setImageLoading] = useState(false)
  const [failure, setFailure] = useState<{ kind: CaptureFailureKind; message: string } | null>(null)
  const [auto, setAuto] = useState(false)
  const [monitorSel, setMonitorSel] = useState<string>('1')
  const [maxWidth, setMaxWidth] = useState('1920')
  const [monitorCount, setMonitorCount] = useState(1)
  const inFlight = useRef(false)
  const monitorSelRef = useRef(monitorSel)
  const maxWidthRef = useRef(maxWidth)
  monitorSelRef.current = monitorSel
  maxWidthRef.current = maxWidth

  // Remote input state
  const [grant, setGrant] = useState<InputGrant | null>(liveGrant || null)
  const [myUserId, setMyUserId] = useState('')
  const [isAdmin, setIsAdmin] = useState(false)
  const [allowPolicy, setAllowPolicy] = useState(Boolean(device.policy?.allow_remote_input))
  const [mouseEnabled, setMouseEnabled] = useState(false)
  const [captureKeys, setCaptureKeys] = useState(false)
  const [grantBusy, setGrantBusy] = useState(false)
  const [actionBusy, setActionBusy] = useState(false)
  const [inputMsg, setInputMsg] = useState<{ text: string; ok: boolean } | null>(null)
  const [typeText, setTypeText] = useState('')
  const [nowTs, setNowTs] = useState(() => Date.now())
  const [autoRevokeOnClose, setAutoRevokeOnClose] = useState(true)

  const stageFocusRef = useRef<HTMLDivElement | null>(null)
  const imgWrapRef = useRef<HTMLDivElement | null>(null)
  const lastWheelAt = useRef(0)
  const grantRef = useRef<InputGrant | null>(grant)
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
    if (liveGrant !== undefined) setGrant(liveGrant)
  }, [liveGrant])

  const refreshGrant = useCallback(async () => {
    try {
      const st = await api.getInputControl(device.id)
      setGrant(st.grant)
      setMyUserId(st.my_user_id)
      setIsAdmin(st.is_admin)
      setAllowPolicy(st.allow_remote_input)
      return st.grant
    } catch {
      return null
    }
  }, [device.id])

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

  const isHolder = Boolean(grant && myUserId && grant.user_id === myUserId && grant.expires_at > nowTs)
  const heldByOther = Boolean(grant && myUserId && grant.user_id !== myUserId && grant.expires_at > nowTs)
  const remainingSec = isHolder && grant ? Math.max(0, Math.ceil((grant.expires_at - nowTs) / 1000)) : 0

  // If grant disappears/expired or paused, stop mouse/key modes.
  useEffect(() => {
    if (!isHolder) {
      setMouseEnabled(false)
      setCaptureKeys(false)
    }
  }, [isHolder])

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
      if (inFlight.current) return
      inFlight.current = true
      setLoading(true)
      if (!opts?.skipUnchanged) setFailure(null)
      const msel = opts?.monitorOverride ?? monitorSelRef.current
      const monIdx = Number(msel)
      try {
        const res = await api.captureScreen(device.id, {
          monitor_index: monIdx,
          all_monitors: monIdx === -1,
          max_width: Number(maxWidthRef.current) || 1920,
          skip_unchanged: opts?.skipUnchanged ?? false,
        })
        setPreview(res)
        if (!res.unchanged) setImageLoading(true)
        if (res.monitors > 0) setMonitorCount(res.monitors)
        setFailure(null)
      } catch (err) {
        const info = classifyCaptureError(err)
        setFailure(info)
      } finally {
        setLoading(false)
        inFlight.current = false
      }
    },
    [device.id]
  )

  // Initial load: show last stored frame immediately, then take a fresh screenshot.
  useEffect(() => {
    api.getScreenPreview(device.id)
      .then((pv) => {
        setPreview((cur) => (cur ? cur : pv))
        if (pv.monitors > 0) setMonitorCount(pv.monitors)
      })
      .catch(() => {})
    void capture({ skipUnchanged: false })
  }, [capture])

  useEffect(() => {
    if (!auto) return
    const t = window.setInterval(() => {
      void capture({ skipUnchanged: true })
    }, 4000)
    return () => window.clearInterval(t)
  }, [auto, capture])

  const handleClose = useCallback(() => {
    const g = grantRef.current
    const uid = myUserIdRef.current
    if (autoRevokeRef.current && g && uid && g.user_id === uid && g.expires_at > Date.now()) {
      void api.revokeInputControl(device.id, 'operator closed preview').catch(() => {})
    }
    onClose()
  }, [device.id, onClose])

  // Global Esc handling only closes modal when keyboard capture is OFF.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !captureKeysRef.current) {
        e.preventDefault()
        handleClose()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [handleClose])

  const startControl = async (force: boolean) => {
    setGrantBusy(true)
    setInputMsg(null)
    try {
      const res = await api.grantInputControl(device.id, { ttl_sec: 300, force })
      setGrant(res.grant)
      setMouseEnabled(true)
      setInputMsg({ text: force ? '已强制接管远程控制授权，正在下发到执行端…' : '授权已下发，开启鼠标控制（若策略要求本机确认，请留意被控电脑弹窗）', ok: true })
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
    setMouseEnabled(false)
    setCaptureKeys(false)
    try {
      await api.revokeInputControl(device.id, 'operator clicked emergency stop')
      setGrant(null)
      setInputMsg({ text: '已撤销远程键鼠控制授权（急停生效）', ok: true })
    } catch (err) {
      setInputMsg({ text: `撤销失败：${(err as Error).message}`, ok: false })
    }
  }, [device.id])

  const sendInput = useCallback(
    async (args: InputControlArgsPayload, silent?: boolean) => {
      if (actionBusy) return
      setActionBusy(true)
      try {
        const res = await api.runInputControl(device.id, args)
        if (!res.ok && res.error) {
          setInputMsg({ text: `控制指令被拒绝：${res.error}`, ok: false })
          if (res.error.includes('grant')) void refreshGrant()
        } else if (!silent) {
          setInputMsg({ text: `已发送：${args.action}${args.key ? ' ' + args.key : ''}${args.text ? ' 「' + args.text.slice(0, 24) + '」' : ''}`, ok: true })
        }
      } catch (err) {
        setInputMsg({ text: `控制失败：${(err as Error).message}`, ok: false })
      } finally {
        setActionBusy(false)
      }
    },
    [device.id, actionBusy, refreshGrant]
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
      const now = Date.now()
      if (now - lastWheelAt.current < 70) return
      lastWheelAt.current = now
      const rect = el.getBoundingClientRect()
      // Image is object-fit: contain inside el; compute the actual painted rect.
      const img = el.querySelector('img')
      const targetRect = img ? img.getBoundingClientRect() : rect
      const pv = preview
      if (!pv) return
      const rx = Math.min(1, Math.max(0, (e.clientX - targetRect.left) / targetRect.width))
      const ry = Math.min(1, Math.max(0, (e.clientY - targetRect.top) / targetRect.height))
      const x = Math.round((pv.origin_x || 0) + rx * pv.width)
      const y = Math.round((pv.origin_y || 0) + ry * pv.height)
      void sendInput({ action: 'wheel', x, y, delta: -Math.sign(e.deltaY) * 3 }, true)
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
  }, [preview, sendInput])

  const coordsFromEvent = (clientX: number, clientY: number, target: HTMLElement): { x: number; y: number } | null => {
    if (!preview) return null
    const rect = target.getBoundingClientRect()
    if (rect.width <= 0 || rect.height <= 0) return null
    const rx = Math.min(1, Math.max(0, (clientX - rect.left) / rect.width))
    const ry = Math.min(1, Math.max(0, (clientY - rect.top) / rect.height))
    return {
      x: Math.round((preview.origin_x || 0) + rx * preview.width),
      y: Math.round((preview.origin_y || 0) + ry * preview.height),
    }
  }

  const handleImgClick = (e: React.MouseEvent<HTMLImageElement>) => {
    if (!mouseEnabled || !isHolder) return
    const c = coordsFromEvent(e.clientX, e.clientY, e.currentTarget)
    if (c) void sendInput({ action: 'click', x: c.x, y: c.y, button: 'left' }, true)
    if (captureKeys) stageFocusRef.current?.focus()
  }

  const handleContextMenu = (e: React.MouseEvent<HTMLImageElement>) => {
    if (!mouseEnabled || !isHolder) return
    e.preventDefault()
    const c = coordsFromEvent(e.clientX, e.clientY, e.currentTarget)
    if (c) void sendInput({ action: 'click', x: c.x, y: c.y, button: 'right' }, true)
  }

  const domKeyToName = (k: string): string | null => {
    const simple: Record<string, string> = {
      ' ': 'space', Enter: 'enter', Backspace: 'backspace', Tab: 'tab',
      Delete: 'delete', Insert: 'insert', Home: 'home', End: 'end',
      PageUp: 'pageup', PageDown: 'pagedown',
      ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right',
    }
    if (simple[k]) return simple[k]
    if (/^F([1-9]|1[0-2])$/.test(k)) return k.toLowerCase()
    return null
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
    if (['Control', 'Shift', 'Alt', 'Meta'].includes(e.key)) return

    const named = domKeyToName(e.key)
    if (e.ctrlKey || e.altKey || e.metaKey) {
      const keys: string[] = []
      if (e.ctrlKey) keys.push('ctrl')
      if (e.altKey) keys.push('alt')
      if (e.metaKey) keys.push('win')
      if (e.shiftKey) keys.push('shift')
      const base = named || (e.key.length === 1 ? e.key.toLowerCase() : null)
      if (base) {
        keys.push(base)
        void sendInput({ action: 'hotkey', keys })
      }
      return
    }
    if (named) {
      void sendInput({ action: 'key', key: named }, true)
    } else if (Array.from(e.key).length === 1) {
      // Unicode `type` handles uppercase, punctuation and CJK reliably across layouts.
      void sendInput({ action: 'type', text: e.key }, true)
    }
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

  const busyOverlay = loading && !preview
  const specialFailure = failure && failure.kind !== 'generic' && failure.kind !== 'approval' ? failure : null

  return (
    <div className="modal-mask" onClick={handleClose}>
      <div className="modal preview-modal preview-modal-v14" onClick={(e) => e.stopPropagation()}>
        <div className="preview-head">
          <div className="row" style={{ gap: 10, flexWrap: 'wrap' }}>
            <span className={`dot ${loading ? 'dot-paused' : 'dot-online'}`} />
            <strong style={{ fontSize: 15 }}>屏幕预览与远程控制</strong>
            <span className="muted">{device.name}</span>
            {preview && (
              <span className="mono muted" style={{ fontSize: 11.5 }}>
                {preview.width}×{preview.height}
                {preview.origin_x || preview.origin_y ? ` (${preview.origin_x ?? 0},${preview.origin_y ?? 0})` : ''}
                {monitorCount > 1 ? ` · 共 ${monitorCount} 屏` : ''}
              </span>
            )}
          </div>
          <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
            <select
              className="select"
              style={{ width: 'auto', padding: '4px 8px', fontSize: 12 }}
              value={monitorSel}
              onChange={(e) => {
                setMonitorSel(e.target.value)
                void capture({ skipUnchanged: false, monitorOverride: e.target.value })
              }}
              title="选择要查看的显示器"
            >
              <option value="1">主屏（显示器 1）</option>
              {Array.from({ length: Math.max(0, monitorCount - 1) }, (_, idx) => idx + 2).map((n) => (
                <option key={n} value={String(n)}>显示器 {n}</option>
              ))}
              <option value="-1">全部屏幕（完整桌面）</option>
            </select>
            <select
              className="select mono"
              style={{ width: 'auto', padding: '4px 8px', fontSize: 12 }}
              value={maxWidth}
              onChange={(e) => setMaxWidth(e.target.value)}
              title="截图最大输出宽度"
            >
              <option value="1280">1280px</option>
              <option value="1600">1600px</option>
              <option value="1920">1920px</option>
              <option value="2560">2560px</option>
            </select>
            <label className="toggle-inline" title="每 4 秒自动截屏；画面未变化时客户端直接复用缓存、不重复传输也不产生审计记录">
              <input type="checkbox" checked={auto} onChange={(e) => setAuto(e.target.checked)} /> 自动刷新
            </label>
            <button className="btn btn-sm" onClick={() => void capture({ skipUnchanged: false })} disabled={loading} title="强制重新截取（不走去重缓存）">
              <IconRefresh size={13} className={loading ? 'spin' : undefined} /> 刷新
            </button>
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
                  {grant.active ? `控制已激活 · 剩余 ${Math.floor(remainingSec / 60)}:${String(remainingSec % 60).padStart(2, '0')}` : `等待本机确认 / 下发中 · ${remainingSec}s`}
                </span>
                <label className="toggle-inline">
                  <input type="checkbox" checked={mouseEnabled} onChange={(e) => setMouseEnabled(e.target.checked)} />
                  鼠标控制
                </label>
                <button
                  type="button"
                  className={`btn btn-sm ${captureKeys ? 'btn-primary' : ''}`}
                  onClick={() => {
                    const next = !captureKeys
                    setCaptureKeys(next)
                    if (next) window.setTimeout(() => stageFocusRef.current?.focus(), 30)
                  }}
                  title="开启后键盘按键会发送到远端电脑（Esc 退出捕获）"
                >
                  <IconTerminal size={12} /> {captureKeys ? '键盘捕获中（Esc 退出）' : '开启键盘捕获'}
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

        {isHolder && (
          <div className="ic-tools-row">
            <div className="row" style={{ gap: 5, flexWrap: 'wrap' }}>
              {quickHotkeys.map((h) => (
                <button key={h.label} type="button" className="btn btn-sm btn-ghost mono" style={{ padding: '2px 7px', fontSize: 11.5 }} onClick={() => sendQuickKey(h.keys)} disabled={actionBusy && h.keys.length > 1}>
                  {h.label}
                </button>
              ))}
            </div>
            <form
              className="row"
              style={{ gap: 6, flex: 1, minWidth: 220, justifyContent: 'flex-end' }}
              onSubmit={(e) => {
                e.preventDefault()
                if (!typeText) return
                void sendInput({ action: 'type', text: typeText })
                setTypeText('')
              }}
            >
              <input
                className="input"
                style={{ maxWidth: 280, width: '100%', padding: '4px 9px', fontSize: 12.5 }}
                value={typeText}
                onChange={(e) => setTypeText(e.target.value)}
                placeholder="输入文本发送到远端（支持中文，回车发送）"
                onKeyDown={(e) => e.stopPropagation()}
              />
              <button type="submit" className="btn btn-sm" disabled={!typeText || actionBusy}>
                <IconSend size={12} /> 发送文本
              </button>
            </form>
          </div>
        )}

        <div
          ref={stageFocusRef}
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
          {preview && !specialFailure && (
            <div ref={imgWrapRef} className="preview-img-wrap">
              <img
                key={preview.captured_at}
                src={preview.url}
                alt={`${device.name} 屏幕 ${formatTime(preview.captured_at)}`}
                draggable={false}
                onLoad={() => setImageLoading(false)}
                onError={() => setImageLoading(false)}
                onClick={handleImgClick}
                onContextMenu={handleContextMenu}
                style={{ cursor: mouseEnabled && isHolder ? 'crosshair' : 'default' }}
              />
              {captureKeys && <div className="key-capture-badge mono">键盘捕获已开启 · 正在向远端发送按键 · 按 Esc 退出捕获</div>}
            </div>
          )}

          {busyOverlay && !specialFailure && (
            <div className="preview-overlay"><IconRefresh size={16} className="spin" /> 正在向设备请求截屏…</div>
          )}

          {specialFailure && (
            <div className="preview-special-state">
              <IconShield size={34} style={{ color: '#d8a04b' }} />
              <strong style={{ color: '#f2f1ed', fontSize: 15 }}>
                {specialFailure.kind === 'locked' ? '设备屏幕已锁定或处于 UAC 安全桌面' : specialFailure.kind === 'blocked' ? '截屏已被设备策略禁用' : specialFailure.kind === 'owner_only' ? '仅限设备所有者查看屏幕' : '设备当前不可截屏'}
              </strong>
              <p style={{ margin: 0, maxWidth: 560, lineHeight: 1.65 }}>{specialFailure.message}</p>
              <div className="muted-light" style={{ fontSize: 12 }}>
                {specialFailure.kind === 'locked'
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

          {!preview && failure && !specialFailure && (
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
            {preview
              ? `更新于 ${new Date(preview.captured_at).toLocaleTimeString('zh-CN', { hour12: false })} · ${preview.captured_by} · ${formatBytes(preview.bytes)}${preview.duration_ms ? ` · ${preview.duration_ms} ms` : ''}${preview.unchanged ? ' · 画面未变化（复用缓存，未写审计）' : ''}`
              : '尚无截图'}
          </span>
          <span className="muted" style={{ fontSize: 11 }}>
            {mouseEnabled && isHolder
              ? '鼠标控制已开启：左键点击画面点击远端，右键点击远端右键，滚轮滚动远端页面。远程键鼠不开放给 AI 模型。'
              : '截屏遵循审批与目录策略并记入审计；画面无变化时自动去重不写审计。'}
          </span>
        </div>
      </div>
    </div>
  )
}

function formatTime(ms: number) {
  return ms ? new Date(ms).toLocaleString('zh-CN', { hour12: false }) : ''
}

