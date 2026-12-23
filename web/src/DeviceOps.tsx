import React, { useMemo, useRef, useState } from 'react'
import { IconAlert, IconCheck, IconDownload, IconStop, IconTerminal, IconUpload, IconX } from './Icons'
import { formatBytes } from './Attachments'
import type { AgentReleases, Device } from './types'
import { isTerminalStatus, runDeviceToolTracked } from './toolRunner'

interface BatchItem {
  device: Device
  status: string
  callId?: string
  stdout: string
  stderr: string
  error: string
  exitCode?: number | null
  startedAt?: number
  durationMs?: number
}

interface Preset {
  key: string
  label: string
  windows: string
  linux: string
}

const PRESETS: Preset[] = [
  {
    key: 'sysinfo',
    label: '系统与版本信息',
    windows: '(Get-CimInstance Win32_OperatingSystem).Caption + " " + (Get-CimInstance Win32_OperatingSystem).Version + " | PS " + $PSVersionTable.PSVersion.ToString()',
    linux: 'uname -a; grep PRETTY_NAME /etc/os-release 2>/dev/null || true',
  },
  {
    key: 'disk',
    label: '磁盘可用空间（C 盘 / 根分区）',
    windows: 'Get-PSDrive -Name C | Select-Object @{n="UsedGB";e={[math]::Round($_.Used/1GB,1)}},@{n="FreeGB";e={[math]::Round($_.Free/1GB,2)}} | Format-Table -AutoSize | Out-String',
    linux: 'df -h /',
  },
  {
    key: 'uptime',
    label: '系统运行时长 (Uptime)',
    windows: "$u=(Get-Date)-(Get-CimInstance Win32_OperatingSystem).LastBootUpTime; '{0}天 {1}小时 {2}分' -f $u.Days,$u.Hours,$u.Minutes",
    linux: 'uptime -p 2>/dev/null || uptime',
  },
  {
    key: 'hostname',
    label: '主机名与当前用户',
    windows: 'hostname; whoami',
    linux: 'hostname; whoami',
  },
]

export function BatchExecModal({
  devices,
  initialDeviceIds,
  onClose,
  flash,
}: {
  devices: Device[]
  initialDeviceIds?: string[]
  onClose: () => void
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const candidates = useMemo(() => devices.filter((d) => d.my_role !== 'viewer' && d.status !== 'revoked'), [devices])
  const [selectedIds, setSelectedIds] = useState<string[]>(() => {
    if (initialDeviceIds && initialDeviceIds.length) {
      return initialDeviceIds.filter((id) => candidates.some((d) => d.id === id))
    }
    return candidates.filter((d) => d.status === 'online').map((d) => d.id)
  })
  const [presetKey, setPresetKey] = useState('sysinfo')
  const [customCmd, setCustomCmd] = useState('hostname')
  const [items, setItems] = useState<Record<string, BatchItem>>({})
  const [order, setOrder] = useState<string[]>([])
  const [running, setRunning] = useState(false)
  const abortRef = useRef<AbortController | null>(null)

  const commandFor = (d: Device): string => {
    if (presetKey === 'custom') return customCmd.trim()
    const p = PRESETS.find((x) => x.key === presetKey) || PRESETS[0]
    return d.os === 'windows' ? p.windows : p.linux
  }

  const updateItem = (id: string, patch: Partial<BatchItem>) => {
    setItems((prev) => (prev[id] ? { ...prev, [id]: { ...prev[id], ...patch } } : prev))
  }

  const run = async () => {
    const targets = candidates.filter((d) => selectedIds.includes(d.id))
    if (!targets.length) {
      flash('请至少选择一台目标设备', 'info')
      return
    }
    if (presetKey === 'custom' && !customCmd.trim()) {
      flash('请输入要执行的命令', 'info')
      return
    }
    const controller = new AbortController()
    abortRef.current = controller
    setRunning(true)
    const initMap: Record<string, BatchItem> = {}
    for (const d of targets) {
      initMap[d.id] = {
        device: d,
        status: 'waiting',
        stdout: '',
        stderr: '',
        error: '',
        startedAt: Date.now(),
      }
    }
    setItems(initMap)
    setOrder(targets.map((d) => d.id))

    let cursor = 0
    const worker = async () => {
      while (cursor < targets.length) {
        if (controller.signal.aborted) return
        const idx = cursor++
        const d = targets[idx]
        if (d.status !== 'online') {
          updateItem(d.id, { status: 'offline', error: '设备当前离线，已跳过' })
          continue
        }
        const cmd = commandFor(d)
        const t0 = Date.now()
        updateItem(d.id, { status: 'running', error: '', startedAt: t0 })
        try {
          const r = await runDeviceToolTracked(
            d.id,
            'shell.exec',
            { command: cmd, timeout_ms: 60000 },
            {
              wait: false,
              signal: controller.signal,
              onUpdate: (live) => {
                if (!isTerminalStatus(live.status)) {
                  updateItem(d.id, {
                    status: live.status,
                    callId: live.call_id || live.id || d.id,
                    error: live.error_text || '',
                  })
                }
              },
            }
          )
          const out = (r.output || {}) as Record<string, unknown>
          const stdout = typeof out.stdout === 'string' ? out.stdout : r.output_text || ''
          const stderr = typeof out.stderr === 'string' ? out.stderr : ''
          updateItem(d.id, {
            status: r.status,
            callId: r.call_id || r.id,
            stdout,
            stderr,
            exitCode: typeof out.exit_code === 'number' ? out.exit_code : r.exit_code,
            error: r.error_text || '',
            durationMs: Date.now() - t0,
          })
        } catch (err) {
          updateItem(d.id, {
            status: controller.signal.aborted ? 'cancelled' : 'failed',
            error: (err as Error).message,
            durationMs: Date.now() - t0,
          })
        }
      }
    }

    await Promise.all([worker(), worker(), worker()])
    setRunning(false)
    abortRef.current = null
  }

  const cancel = () => {
    abortRef.current?.abort()
    for (const id of Object.keys(items)) {
      const it = items[id]
      if (it.callId && !isTerminalStatus(it.status)) {
        updateItem(id, { status: 'cancelled', error: '已手动取消' })
      }
    }
  }

  const exportCsv = () => {
    const rows = order.map((id) => items[id]).filter(Boolean)
    if (!rows.length) return
    const header = ['设备名称', '主机名', '系统', '客户端版本', '执行命令', '状态', '退出码', '耗时(ms)', '标准输出', '错误输出', '备注/错误']
    const esc = (v: unknown) => `"${String(v ?? '').replace(/"/g, '""')}"`
    const lines = [header.map(esc).join(',')]
    for (const r of rows) {
      lines.push(
        [
          r.device.name,
          r.device.hostname,
          `${r.device.os}/${r.device.arch}`,
          r.device.version,
          commandFor(r.device),
          r.status,
          r.exitCode ?? '',
          r.durationMs ?? '',
          r.stdout,
          r.stderr,
          r.error,
        ]
          .map(esc)
          .join(',')
      )
    }
    const blob = new Blob(['\uFEFF' + lines.join('\r\n')], { type: 'text/csv;charset=utf-8' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    const stamp = new Date().toISOString().replace(/[:T]/g, '-').slice(0, 19)
    a.download = `batch-exec-${stamp}.csv`
    document.body.appendChild(a)
    a.click()
    a.remove()
    window.setTimeout(() => URL.revokeObjectURL(url), 5000)
  }

  const doneCount = order.filter((id) => items[id] && isTerminalStatus(items[id].status)).length

  return (
    <div className="modal-mask" onClick={() => { if (!running) onClose() }}>
      <div className="modal modal-wide" style={{ maxWidth: 1060 }} onClick={(e) => e.stopPropagation()}>
        <div className="row-between" style={{ marginBottom: 12 }}>
          <div>
            <strong style={{ fontSize: 16.5 }}><IconTerminal size={17} style={{ verticalAlign: -3, marginRight: 6 }} />批量命令执行</strong>
            <div className="muted" style={{ fontSize: 12, marginTop: 3 }}>并发上限 3 台，逐台实时显示状态与输出；命令遵循各设备审批策略并记入审计。</div>
          </div>
          <button className="icon-btn" onClick={onClose} disabled={running} title={running ? '请先取消执行' : '关闭'}><IconX size={17} /></button>
        </div>

        <div className="field">
          <label>选择目标设备（已选 {selectedIds.length} / {candidates.length} 台，仅显示 operator 及以上权限设备）</label>
          <div className="batch-device-grid">
            {candidates.map((d) => {
              const checked = selectedIds.includes(d.id)
              return (
                <label key={d.id} className={`batch-device-chip ${checked ? 'checked' : ''} ${running ? 'disabled' : ''}`}>
                  <input
                    type="checkbox"
                    checked={checked}
                    disabled={running}
                    onChange={() =>
                      setSelectedIds((prev) => (checked ? prev.filter((x) => x !== d.id) : [...prev, d.id]))
                    }
                  />
                  <span className={`dot ${d.status === 'online' ? 'dot-online' : 'dot-offline'}`} />
                  <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{d.name}</span>
                  <span className="mono muted" style={{ fontSize: 10.5 }}>v{d.version}</span>
                </label>
              )
            })}
            {!candidates.length && <div className="muted" style={{ padding: 8 }}>暂无可操作的设备</div>}
          </div>
        </div>

        <div className="field">
          <label>命令预设</label>
          <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
            {PRESETS.map((p) => (
              <button key={p.key} type="button" className={`btn btn-sm ${presetKey === p.key ? 'btn-primary' : ''}`} disabled={running} onClick={() => setPresetKey(p.key)}>
                {p.label}
              </button>
            ))}
            <button type="button" className={`btn btn-sm ${presetKey === 'custom' ? 'btn-primary' : ''}`} disabled={running} onClick={() => setPresetKey('custom')}>
              自定义命令
            </button>
          </div>
          {presetKey === 'custom' ? (
            <textarea
              className="textarea mono"
              style={{ marginTop: 8, minHeight: 72, fontSize: 12.5 }}
              value={customCmd}
              disabled={running}
              onChange={(e) => setCustomCmd(e.target.value)}
              placeholder="输入要在目标设备执行的命令（Windows 使用 PowerShell，Linux 使用 /bin/sh）"
            />
          ) : (
            <div className="mono muted preset-preview">
              {candidates.some((d) => selectedIds.includes(d.id) && d.os === 'linux') &&
                `Linux: ${(PRESETS.find((p) => p.key === presetKey) || PRESETS[0]).linux}`}
              {candidates.some((d) => selectedIds.includes(d.id) && d.os !== 'linux') &&
                `${candidates.some((d) => selectedIds.includes(d.id) && d.os === 'linux') ? '\n' : ''}Windows: ${(PRESETS.find((p) => p.key === presetKey) || PRESETS[0]).windows}`}
            </div>
          )}
        </div>

        <div className="row-between" style={{ marginBottom: 12, flexWrap: 'wrap', gap: 8 }}>
          <div className="row" style={{ gap: 8 }}>
            {!running ? (
              <button className="btn btn-primary" onClick={() => void run()} disabled={!selectedIds.length}>
                <IconTerminal size={14} /> 开始执行
              </button>
            ) : (
              <button className="btn btn-danger" onClick={cancel}>
                <IconStop size={14} /> 取消剩余任务
              </button>
            )}
            {order.length > 0 && (
              <span className="muted mono" style={{ fontSize: 12 }}>已完成 {doneCount} / {order.length}</span>
            )}
          </div>
          <button className="btn btn-sm" onClick={exportCsv} disabled={!order.length}>
            <IconDownload size={13} /> 导出 CSV（UTF-8 BOM）
          </button>
        </div>

        {order.length > 0 && (
          <div className="stack" style={{ gap: 8 }}>
            {order.map((id) => {
              const it = items[id]
              if (!it) return null
              const labelMap: Record<string, string> = {
                waiting: '等待中',
                queued: '排队中',
                pending_approval: '等待审批',
                running: '执行中',
                succeeded: '成功',
                failed: '失败',
                denied: '已拒绝',
                cancelled: '已取消',
                timeout: '超时',
                offline: '离线跳过',
              }
              const pillClass =
                it.status === 'succeeded'
                  ? 'pill-ok'
                  : it.status === 'failed' || it.status === 'timeout'
                    ? 'pill-critical'
                    : it.status === 'pending_approval'
                      ? 'pill-high'
                      : it.status === 'denied' || it.status === 'cancelled'
                        ? 'pill-medium'
                        : ''
              return (
                <div key={id} className="batch-result-row">
                  <div className="row-between" style={{ gap: 8, flexWrap: 'wrap' }}>
                    <div className="row" style={{ gap: 8 }}>
                      <strong>{it.device.name}</strong>
                      <span className="mono muted" style={{ fontSize: 11 }}>{it.device.hostname}</span>
                      <span className={`pill ${pillClass}`}>{labelMap[it.status] || it.status}</span>
                    </div>
                    <span className="mono muted" style={{ fontSize: 11 }}>
                      {it.exitCode !== undefined && it.exitCode !== null ? `exit=${it.exitCode} · ` : ''}
                      {it.durationMs !== undefined ? `${it.durationMs} ms` : ''}
                    </span>
                  </div>
                  {(it.stdout || it.stderr || it.error) && (
                    <pre className="batch-result-out">{[it.stdout, it.stderr ? `[stderr]\n${it.stderr}` : '', it.error ? `[error] ${it.error}` : ''].filter(Boolean).join('\n').trim()}</pre>
                  )}
                  {it.status === 'pending_approval' && (
                    <div className="muted" style={{ fontSize: 12, marginTop: 4 }}>该命令需要审批：请到「审批中心」批准或在本机确认，或点击「取消剩余任务」终止等待。</div>
                  )}
                </div>
              )
            })}
          </div>
        )}
      </div>
    </div>
  )
}

export function ReleaseHistoryModal({
  releases,
  devices,
  selectedDeviceIds,
  onClose,
  onRefreshReleases,
  onDevicesRefresh,
  flash,
  isAdmin,
}: {
  releases: AgentReleases | null
  devices: Device[]
  selectedDeviceIds?: string[]
  onClose: () => void
  onRefreshReleases: () => Promise<void>
  onDevicesRefresh: () => Promise<void>
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
  isAdmin: boolean
}) {
  const platforms = useMemo(() => {
    const set = new Set<string>()
    for (const r of releases?.releases || []) set.add(`${r.os}/${r.arch}`)
    return Array.from(set).sort()
  }, [releases])
  const [platFilter, setPlatFilter] = useState('all')
  const manageable = useMemo(() => devices.filter((d) => d.my_role === 'owner' || d.my_role === undefined), [devices])
  const [targetIds, setTargetIds] = useState<string[]>(() =>
    (selectedDeviceIds && selectedDeviceIds.length ? selectedDeviceIds : manageable.map((d) => d.id)).filter((id) =>
      manageable.some((d) => d.id === id)
    )
  )
  const [busyKey, setBusyKey] = useState('')

  const list = (releases?.releases || []).filter((r) => {
    if (!r.available) return false
    return platFilter === 'all' || `${r.os}/${r.arch}` === platFilter
  })

  const pushVersion = async (version: string) => {
    const ids = targetIds.filter((id) => manageable.some((d) => d.id === id))
    if (!ids.length) {
      flash('请至少勾选一台你有 owner 权限的目标设备', 'info')
      return
    }
    setBusyKey(`push-${version}`)
    let pushed = 0
    let queued = 0
    let already = 0
    let failed = 0
    for (const id of ids) {
      try {
        const res = await apiPush(id, version)
        if (res.already_current) already++
        else if (res.queued) queued++
        else pushed++
      } catch {
        failed++
      }
    }
    setBusyKey('')
    flash(`v${version} 推送结果：下发 ${pushed} 台，离线排队 ${queued} 台，已是该版本 ${already} 台${failed ? `，失败 ${failed} 台` : ''}`, failed ? 'info' : 'ok')
    await onDevicesRefresh()
  }

  const activate = async (osName: string, arch: string, version: string) => {
    if (!window.confirm(`确定将 ${osName}/${arch} 的「当前最新版」通道切换回 v${version}？\n之后设备自动检查更新与默认推送都会以该版本为目标。`)) return
    setBusyKey(`act-${version}`)
    try {
      await apiActivate(osName, arch, version)
      flash(`已将 ${osName}/${arch} 当前最新版本切换为 v${version}`, 'ok')
      await onRefreshReleases()
      await onDevicesRefresh()
    } catch (err) {
      flash((err as Error).message, 'err')
    } finally {
      setBusyKey('')
    }
  }

  return (
    <div className="modal-mask" onClick={onClose}>
      <div className="modal modal-wide" style={{ maxWidth: 1040 }} onClick={(e) => e.stopPropagation()}>
        <div className="row-between" style={{ marginBottom: 12 }}>
          <div>
            <strong style={{ fontSize: 16.5 }}>版本历史、回滚与指定版本推送</strong>
            <div className="muted" style={{ fontSize: 12, marginTop: 3 }}>
              每次发布会归档历史二进制（每平台保留最近 20 个版本）；离线设备自动排队，上线即补推。
            </div>
          </div>
          <button className="icon-btn" onClick={onClose}><IconX size={17} /></button>
        </div>

        <div className="field" style={{ paddingBottom: 12, borderBottom: '1px solid var(--border)', marginBottom: 14 }}>
          <label>推送目标设备（勾选后点击下方任意版本的「推送此版本」）</label>
          <div className="batch-device-grid">
            {manageable.map((d) => {
              const checked = targetIds.includes(d.id)
              return (
                <label key={d.id} className={`batch-device-chip ${checked ? 'checked' : ''}`}>
                  <input
                    type="checkbox"
                    checked={checked}
                    onChange={() => setTargetIds((prev) => (checked ? prev.filter((x) => x !== d.id) : [...prev, d.id]))}
                  />
                  <span className={`dot ${d.status === 'online' ? 'dot-online' : 'dot-offline'}`} />
                  <span>{d.name}</span>
                  <span className="mono muted" style={{ fontSize: 10.5 }}>v{d.version}</span>
                </label>
              )
            })}
          </div>
        </div>

        <div className="row" style={{ gap: 6, marginBottom: 12, flexWrap: 'wrap' }}>
          <button type="button" className={`btn btn-sm ${platFilter === 'all' ? 'btn-primary' : ''}`} onClick={() => setPlatFilter('all')}>全部平台</button>
          {platforms.map((p) => (
            <button key={p} type="button" className={`btn btn-sm mono ${platFilter === p ? 'btn-primary' : ''}`} onClick={() => setPlatFilter(p)}>{p}</button>
          ))}
        </div>

        <div className="table-wrap" style={{ border: '1px solid var(--border)', borderRadius: 'var(--r-md)' }}>
          <table>
            <thead>
              <tr>
                <th>版本</th>
                <th>平台</th>
                <th>大小 / 发布时间</th>
                <th>SHA-256</th>
                <th style={{ textAlign: 'right' }}>操作</th>
              </tr>
            </thead>
            <tbody>
              {list.map((r) => {
                const canPushTargets = targetIds.some((id) =>
                  manageable.some((d) => d.id === id && (d.os || 'windows') === r.os && (d.arch || 'amd64') === r.arch)
                )
                return (
                  <tr key={`${r.os}-${r.arch}-${r.version}`}>
                    <td>
                      <div className="row" style={{ gap: 6 }}>
                        <strong className="mono">v{r.version}</strong>
                        {r.current ? <span className="pill pill-ok">当前最新</span> : <span className="pill">历史归档</span>}
                      </div>
                      {r.notes && <div className="muted" style={{ fontSize: 11.5, marginTop: 4, maxWidth: 240, whiteSpace: 'normal' }}>{r.notes}</div>}
                    </td>
                    <td className="mono" style={{ fontSize: 12 }}>{r.os}/{r.arch}</td>
                    <td className="mono muted" style={{ fontSize: 11.5 }}>
                      {formatBytes(r.size || 0)}
                      <div>{r.published_at ? new Date(r.published_at).toLocaleString('zh-CN', { hour12: false }) : '—'}</div>
                    </td>
                    <td className="mono muted" style={{ fontSize: 11 }} title={r.sha256}>{r.sha256.slice(0, 12)}…</td>
                    <td onClick={(e) => e.stopPropagation()}>
                      <div className="row" style={{ gap: 6, justifyContent: 'flex-end', flexWrap: 'wrap' }}>
                        <button
                          className="btn btn-sm btn-primary"
                          disabled={Boolean(busyKey) || !canPushTargets}
                          title={canPushTargets ? `向勾选中平台匹配的 ${r.os}/${r.arch} 设备推送 v${r.version}` : '勾选的目标设备中没有该平台的设备'}
                          onClick={() => void pushVersion(r.version)}
                        >
                          <IconUpload size={12} /> {busyKey === `push-${r.version}` ? '推送中…' : '推送此版本'}
                        </button>
                        {isAdmin && !r.current && (
                          <button
                            className="btn btn-sm"
                            disabled={Boolean(busyKey)}
                            onClick={() => void activate(r.os, r.arch, r.version)}
                            title="将此历史版本设为该平台的当前最新发布（用于通道回滚）"
                          >
                            <IconCheck size={12} /> {busyKey === `act-${r.version}` ? '切换中…' : '设为当前最新'}
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                )
              })}
              {!list.length && (
                <tr>
                  <td colSpan={5} style={{ textAlign: 'center', padding: '32px 16px' }} className="muted">
                    暂无已发布的可下载版本归档。新版本通过「上传新版」发布会自动归档到此列表。
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
        <div className="muted" style={{ fontSize: 12, marginTop: 10, display: 'flex', alignItems: 'center', gap: 6 }}>
          <IconAlert size={13} /> 提示：向低版本回滚推送时，若目标设备更新失败会自动回滚到原版本；版本号低于当前版本属于正常的指定版本安装。
        </div>
      </div>
    </div>
  )
}

import { api as apiClient } from './api'
function apiPush(id: string, version: string) {
  return apiClient.pushDeviceUpdate(id, version)
}
function apiActivate(osName: string, arch: string, version: string) {
  return apiClient.activateRelease({ os: osName, arch, version })
}
