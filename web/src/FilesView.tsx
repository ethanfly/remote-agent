import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  IconAlert,
  IconArrowUp,
  IconDownload,
  IconEye,
  IconFile,
  IconFolder,
  IconFolderPlus,
  IconPencil,
  IconRefresh,
  IconSearch,
  IconTrash,
  IconUpload,
  IconX,
} from './Icons'
import { formatBytes } from './Attachments'
import type { Device } from './types'
import { base64ToBytes, bytesToBase64, joinChildPath, runDeviceToolTracked, saveBlobDownload } from './toolRunner'

interface FSEntryView {
  name: string
  path: string
  is_dir: boolean
  size?: number
  mod_time?: string
}

interface FSListView {
  root: string
  parent?: string
  entries: FSEntryView[]
  truncated?: boolean
}

const CHUNK_SIZE = 768 * 1024 // 768KB raw -> ~1MB base64 (well below 4MB WS frame limit)
const IMAGE_EXT = /\.(png|jpe?g|gif|webp|bmp|ico|svg)$/i
const TEXT_EXT = /\.(txt|md|json|ya?ml|toml|xml|csv|log|ini|conf|cfg|env|go|py|js|ts|tsx|jsx|rs|java|c|cpp|h|hpp|cs|sh|ps1|bat|cmd|sql|html|css|vue)$/i

function callIdStatusLabel(s?: string): string {
  switch (s) {
    case 'pending_approval':
      return '等待审批中'
    case 'queued':
      return '排队中'
    case 'running':
      return '执行中'
    case 'succeeded':
      return '成功'
    case 'failed':
      return '失败'
    case 'denied':
      return '已拒绝'
    case 'cancelled':
      return '已取消'
    case 'timeout':
      return '超时'
    default:
      return s || '未知'
  }
}

function statusPillClass(s: string): string {
  if (s === 'succeeded') return 'pill-ok'
  if (s === 'failed' || s === 'timeout') return 'pill-critical'
  if (s === 'denied' || s === 'cancelled') return 'pill-medium'
  if (s === 'pending_approval') return 'pill-high'
  return ''
}

export function FilesView({
  devices,
  initialDeviceId,
  flash,
}: {
  devices: Device[]
  initialDeviceId?: string
  flash: (text: string, kind?: 'ok' | 'err' | 'info') => void
}) {
  const operable = useMemo(() => devices.filter((d) => d.my_role !== 'viewer'), [devices])
  const [deviceId, setDeviceId] = useState('')
  const [cwd, setCwd] = useState('')
  const [pathInput, setPathInput] = useState('')
  const [listing, setListing] = useState<FSListView | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<{ status: string; text: string; approvalId?: string } | null>(null)
  const [liveStatus, setLiveStatus] = useState('')
  const [filter, setFilter] = useState('')
  const [selected, setSelected] = useState<string>('')

  const [renameTarget, setRenameTarget] = useState<FSEntryView | null>(null)
  const [renameValue, setRenameValue] = useState('')
  const [mkdirOpen, setMkdirOpen] = useState(false)
  const [mkdirName, setMkdirName] = useState('')
  const [deleteTarget, setDeleteTarget] = useState<FSEntryView | null>(null)
  const [deleteRecursive, setDeleteRecursive] = useState(false)

  const [preview, setPreview] = useState<{
    title: string
    kind: 'text' | 'image'
    text?: string
    url?: string
    truncated?: boolean
    loading?: boolean
  } | null>(null)

  const [uploadState, setUploadState] = useState<{
    fileName: string
    index: number
    total: number
    pct: number
    active: boolean
  } | null>(null)
  const uploadAbort = useRef<AbortController | null>(null)
  const fileInputRef = useRef<HTMLInputElement | null>(null)

  useEffect(() => {
    if (deviceId && operable.some((d) => d.id === deviceId)) return
    const preferred = (initialDeviceId && operable.find((d) => d.id === initialDeviceId)) || operable.find((d) => d.status === 'online') || operable[0]
    setDeviceId(preferred?.id || '')
    setListing(null)
    setCwd('')
  }, [operable, initialDeviceId, deviceId])

  const device = devices.find((d) => d.id === deviceId) || null

  const exec = useCallback(
    async (tool: string, args: Record<string, unknown>, opts?: { signal?: AbortSignal; onStatus?: (s: string) => void }) => {
      const res = await runDeviceToolTracked(deviceId, tool, args, {
        signal: opts?.signal,
        onUpdate: (r) => opts?.onStatus?.(r.status),
      })
      if (res.status !== 'succeeded') {
        const msg = res.error_text || `工具返回状态：${callIdStatusLabel(res.status)}`
        const e = new Error(msg) as Error & { status?: string; approvalId?: string }
        e.status = res.status
        e.approvalId = res.approval_id
        throw e
      }
      return res.output || {}
    },
    [deviceId]
  )

  const loadDir = useCallback(
    async (targetPath: string) => {
      if (!deviceId) return
      if (device && (device.status !== 'online' || device.paused)) {
        setError({ status: 'offline', text: device.paused ? '设备已本机急停，请恢复后重试' : '设备当前离线，无法访问文件' })
        return
      }
      setLoading(true)
      setError(null)
      setLiveStatus('')
      setSelected('')
      try {
        const out = (await exec(
          'fs.list',
          { path: targetPath, max_depth: 1, all: true, limit: 1000 },
          { onStatus: (s) => setLiveStatus(s) }
        )) as unknown as FSListView
        const root = out.root || targetPath
        const isAbs = (p: string) => /^[A-Za-z]:[\\/]/.test(p) || p.startsWith('/') || p.startsWith('\\\\')
        const normalized: FSListView = {
          ...out,
          root,
          entries: (out.entries || []).map((e) => ({
            ...e,
            path: e.path && isAbs(e.path) ? e.path : joinChildPath(root, e.path || e.name),
          })),
        }
        setListing(normalized)
        setCwd(root)
        setPathInput(root)
      } catch (err) {
        const e = err as Error & { status?: string; approvalId?: string }
        setError({ status: e.status || 'error', text: e.message, approvalId: e.approvalId })
      } finally {
        setLoading(false)
        setLiveStatus('')
      }
    },
    [deviceId, device, exec]
  )

  useEffect(() => {
    if (deviceId) void loadDir('')
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [deviceId])

  const sep = cwd.includes('\\') ? '\\' : '/'

  const breadcrumbs = useMemo(() => {
    if (!cwd) return [] as Array<{ label: string; path: string }>
    const parts = cwd.split(/[\\/]+/).filter(Boolean)
    const out: Array<{ label: string; path: string }> = []
    if (/^[A-Za-z]:$/.test(parts[0] || '')) {
      out.push({ label: parts[0], path: parts[0] + '\\' })
      let acc = parts[0] + '\\'
      for (let i = 1; i < parts.length; i++) {
        acc = acc.endsWith('\\') ? acc + parts[i] : acc + '\\' + parts[i]
        out.push({ label: parts[i], path: acc })
      }
    } else if (cwd.startsWith('/')) {
      out.push({ label: '/', path: '/' })
      let acc = ''
      for (const p of parts) {
        acc = acc + '/' + p
        out.push({ label: p, path: acc })
      }
    } else {
      return [{ label: cwd, path: cwd }]
    }
    return out
  }, [cwd])

  const entries = useMemo(() => {
    const list = listing?.entries || []
    const q = filter.trim().toLowerCase()
    const filtered = q ? list.filter((e) => e.name.toLowerCase().includes(q)) : list
    return [...filtered].sort((a, b) => {
      if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1
      return a.name.localeCompare(b.name, 'zh-CN', { numeric: true, sensitivity: 'base' })
    })
  }, [listing, filter])

  const drives = useMemo(() => {
    if (!device) return [] as string[]
    if (device.os === 'windows') {
      const base = ['C:\\', 'D:\\', 'E:\\', 'F:\\']
      const cur = cwd.match(/^[A-Za-z]:/)?.[0]?.toUpperCase()
      if (cur && !base.some((b) => b.startsWith(cur))) base.unshift(cur + ':\\')
      return base
    }
    return ['/', '/tmp', '/home', '/root']
  }, [device, cwd])

  const doReadText = async (entry: FSEntryView) => {
    setPreview({ title: entry.name, kind: 'text', loading: true, text: '' })
    try {
      const out = await exec('fs.read', { path: entry.path, offset: 1, limit: 2000 })
      const content = String(out.content ?? '')
      setPreview({
        title: entry.name,
        kind: 'text',
        text: content,
        truncated: Boolean(out.truncated),
      })
    } catch (err) {
      setPreview(null)
      flash((err as Error).message, 'err')
    }
  }

  const readWholeBase64 = async (entry: FSEntryView, maxBytes: number, signal?: AbortSignal): Promise<{ bytes: Uint8Array; size: number }> => {
    const chunks: Uint8Array[] = []
    let offset = 0
    let total = Infinity
    while (offset < total) {
      if (signal?.aborted) throw new DOMException('已取消', 'AbortError')
      const out = await exec(
        'fs.read_base64',
        { path: entry.path, offset, length: CHUNK_SIZE },
      )
      const size = Number(out.size || 0)
      total = size || Number(out.bytes || 0) + offset
      if (size > maxBytes) throw new Error(`文件大小 ${formatBytes(size)} 超出预览/下载安全上限 ${formatBytes(maxBytes)}`)
      const b64 = String(out.data_base64 || '')
      if (!b64) break
      const b = base64ToBytes(b64)
      chunks.push(b)
      offset += b.length
      if (out.eof || b.length === 0) break
    }
    let sum = 0
    for (const c of chunks) sum += c.length
    const merged = new Uint8Array(sum)
    let pos = 0
    for (const c of chunks) {
      merged.set(c, pos)
      pos += c.length
    }
    return { bytes: merged, size: total === Infinity ? sum : total }
  }

  const doPreviewImage = async (entry: FSEntryView) => {
    setPreview({ title: entry.name, kind: 'image', loading: true, url: '' })
    try {
      const { bytes } = await readWholeBase64(entry, 12 * 1024 * 1024)
      const mime = entry.name.toLowerCase().endsWith('.png')
        ? 'image/png'
        : entry.name.toLowerCase().endsWith('.gif')
          ? 'image/gif'
          : entry.name.toLowerCase().endsWith('.webp')
            ? 'image/webp'
            : entry.name.toLowerCase().endsWith('.svg')
              ? 'image/svg+xml'
              : 'image/jpeg'
      const url = URL.createObjectURL(new Blob([bytes as BlobPart], { type: mime }))
      setPreview((cur) => {
        if (cur?.url) URL.revokeObjectURL(cur.url)
        return { title: entry.name, kind: 'image', url }
      })
    } catch (err) {
      setPreview(null)
      flash((err as Error).message, 'err')
    }
  }

  const doPreviewEntry = (entry: FSEntryView) => {
    if (IMAGE_EXT.test(entry.name)) {
      if (entry.size && entry.size > 12 * 1024 * 1024) {
        flash('图片超过 12MB，请直接下载查看', 'info')
        return
      }
      void doPreviewImage(entry)
      return
    }
    if (entry.size && entry.size > 2 * 1024 * 1024 && !TEXT_EXT.test(entry.name)) {
      flash('文件超过 2MB 或不是常见文本格式，请直接下载', 'info')
      return
    }
    void doReadText(entry)
  }

  const doDownload = async (entry: FSEntryView) => {
    const id = `${entry.path}-dl`
    setSelected(id)
    setError(null)
    try {
      flash(`开始下载 ${entry.name}…`, 'info')
      const { bytes } = await readWholeBase64(entry, 512 * 1024 * 1024)
      const blob = new Blob([bytes as BlobPart], { type: 'application/octet-stream' })
      saveBlobDownload(blob, entry.name)
      flash(`已下载 ${entry.name}（${formatBytes(bytes.length)}）`)
    } catch (err) {
      flash(`下载失败：${(err as Error).message}`, 'err')
    } finally {
      setSelected('')
    }
  }

  const doUpload = async (files: FileList | null) => {
    if (!files || !files.length || !cwd) return
    const list = Array.from(files)
    const existingNames = new Set((listing?.entries || []).map((e) => e.name))
    const conflicts = list.filter((f) => existingNames.has(f.name))
    let allowOverwrite = true
    if (conflicts.length) {
      allowOverwrite = window.confirm(
        `以下 ${conflicts.length} 个文件在目标目录已存在：\n${conflicts.map((f) => f.name).join('、')}\n\n是否覆盖？（取消则中止本次上传）`
      )
      if (!allowOverwrite) return
    }

    const controller = new AbortController()
    uploadAbort.current = controller
    setUploadState({ fileName: list[0].name, index: 1, total: list.length, pct: 0, active: true })
    setError(null)
    try {
      for (let fi = 0; fi < list.length; fi++) {
        const file = list[fi]
        const dest = joinChildPath(cwd, file.name)
        const totalChunks = Math.max(1, Math.ceil(file.size / CHUNK_SIZE))
        if (file.size === 0) {
          await exec('fs.write_base64', { path: dest, content_base64: '', overwrite: true, append: false }, { signal: controller.signal })
        } else {
          for (let ci = 0; ci < totalChunks; ci++) {
            if (controller.signal.aborted) throw new DOMException('已取消', 'AbortError')
            const start = ci * CHUNK_SIZE
            const slice = file.slice(start, start + CHUNK_SIZE)
            const b64 = await bytesToBase64(await slice.arrayBuffer())
            await exec(
              'fs.write_base64',
              {
                path: dest,
                content_base64: b64,
                overwrite: ci === 0,
                append: ci > 0,
              },
              { signal: controller.signal }
            )
            setUploadState({
              fileName: file.name,
              index: fi + 1,
              total: list.length,
              pct: Math.round(((ci + 1) / totalChunks) * 100),
              active: true,
            })
          }
        }
      }
      flash(`已上传 ${list.length} 个文件到 ${cwd}`)
      await loadDir(cwd)
    } catch (err) {
      if ((err as Error).name === 'AbortError') flash('上传已取消，未完成的文件可能为部分内容', 'info')
      else flash(`上传失败：${(err as Error).message}`, 'err')
      await loadDir(cwd)
    } finally {
      setUploadState(null)
      uploadAbort.current = null
      if (fileInputRef.current) fileInputRef.current.value = ''
    }
  }

  const submitRename = async () => {
    if (!renameTarget || !renameValue.trim()) return
    try {
      await exec('fs.rename', { path: renameTarget.path, new_path: renameValue.trim() })
      flash('已重命名')
      setRenameTarget(null)
      await loadDir(cwd)
    } catch (err) {
      flash(`重命名失败：${(err as Error).message}`, 'err')
    }
  }

  const submitMkdir = async () => {
    if (!mkdirName.trim() || !cwd) return
    try {
      await exec('fs.mkdir', { path: joinChildPath(cwd, mkdirName.trim()) })
      flash('文件夹已创建')
      setMkdirOpen(false)
      setMkdirName('')
      await loadDir(cwd)
    } catch (err) {
      flash(`新建文件夹失败：${(err as Error).message}`, 'err')
    }
  }

  const submitDelete = async () => {
    if (!deleteTarget) return
    if (deleteTarget.is_dir && !deleteRecursive) {
      // Non-recursive removal only succeeds for empty directories; try it and surface executor error.
    }
    try {
      await exec('fs.remove', { path: deleteTarget.path, recursive: deleteTarget.is_dir ? deleteRecursive : false })
      flash(`已删除 ${deleteTarget.name}`)
      setDeleteTarget(null)
      await loadDir(cwd)
    } catch (err) {
      flash(`删除失败：${(err as Error).message}`, 'err')
    }
  }

  const rootsChips = useMemo(() => {
    if (!device) return [] as string[]
    const r = device.allowed_roots || []
    if (r.length === 1 && r[0] === '*') return []
    return r.slice(0, 8)
  }, [device])

  return (
    <div className="page-container">
      <div className="page-head">
        <div>
          <h2 className="page-title"><IconFile size={21} /> 文件管理</h2>
          <div className="page-desc">直接浏览、上传、下载与维护远端执行端工作目录文件（受目录白名单、审批与审计策略约束）</div>
        </div>
        <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
          <select
            className="select"
            style={{ minWidth: 200 }}
            value={deviceId}
            onChange={(e) => {
              setDeviceId(e.target.value)
              setCwd('')
              setListing(null)
            }}
          >
            {operable.length === 0 && <option value="">无可操作设备（viewer 只读角色不可浏览文件）</option>}
            {operable.map((d) => (
              <option key={d.id} value={d.id}>
                {d.name}（{d.status === 'online' ? '在线' : '离线'}）
              </option>
            ))}
          </select>
          <button className="btn" onClick={() => loadDir(cwd)} disabled={!deviceId || loading || !cwd}>
            <IconRefresh size={14} className={loading ? 'spin' : undefined} /> 刷新目录
          </button>
        </div>
      </div>

      {!operable.length ? (
        <div className="card" style={{ textAlign: 'center', padding: '40px 20px' }}>
          <div className="muted">你当前没有可操作的设备。请联系设备所有者在「策略与共享」中授予 operator 或 owner 角色。</div>
        </div>
      ) : (
        <>
          <section className="card" style={{ padding: '12px 14px', marginBottom: 14 }}>
            <div className="row" style={{ gap: 8, flexWrap: 'wrap', marginBottom: 10 }}>
              <button
                className="btn btn-sm"
                onClick={() => listing?.parent && loadDir(listing.parent)}
                disabled={!listing?.parent || loading}
                title="上级目录"
              >
                <IconArrowUp size={13} /> 上级
              </button>
              <form
                style={{ flex: 1, display: 'flex', gap: 6, minWidth: 220 }}
                onSubmit={(e) => {
                  e.preventDefault()
                  if (pathInput.trim()) void loadDir(pathInput.trim())
                }}
              >
                <input
                  className="input mono"
                  style={{ flex: 1, fontSize: 12.5, padding: '6px 10px' }}
                  value={pathInput}
                  onChange={(e) => setPathInput(e.target.value)}
                  placeholder="输入绝对路径后回车，例如 C:\Users 或 /var/log"
                />
                <button type="submit" className="btn btn-sm btn-primary" disabled={loading || !pathInput.trim()}>
                  前往
                </button>
              </form>
            </div>

            <div className="row-between" style={{ gap: 10, flexWrap: 'wrap' }}>
              <div className="crumb-bar">
                {breadcrumbs.map((b, i) => (
                  <React.Fragment key={b.path}>
                    {i > 0 && <span className="crumb-sep">/</span>}
                    <button type="button" className={`crumb-btn ${b.path === cwd ? 'active' : ''}`} onClick={() => loadDir(b.path)}>
                      {b.label}
                    </button>
                  </React.Fragment>
                ))}
                {!breadcrumbs.length && <span className="mono muted">{cwd || '—'}</span>}
              </div>
              <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
                {drives.map((d) => (
                  <button key={d} type="button" className="btn btn-sm btn-ghost mono" style={{ padding: '2px 7px' }} onClick={() => loadDir(d)}>
                    {d}
                  </button>
                ))}
                {rootsChips.map((r) => (
                  <button key={r} type="button" className="btn btn-sm btn-ghost mono" style={{ padding: '2px 7px' }} title="允许目录白名单快捷入口" onClick={() => loadDir(r)}>
                    {r}
                  </button>
                ))}
              </div>
            </div>

            {sep && device?.os === 'windows' && rootsChips.length === 0 && (
              <div className="muted" style={{ fontSize: 11.5, marginTop: 8 }}>
                提示：点击上方盘符按钮可切换盘符根目录；双击或单击文件夹名称进入子目录。
              </div>
            )}

            {uploadState && (
              <div className="upload-tracker">
                <div className="row-between" style={{ marginBottom: 6 }}>
                  <span className="mono" style={{ fontSize: 12 }}>
                    正在上传 ({uploadState.index}/{uploadState.total})：{uploadState.fileName} — {uploadState.pct}%
                  </span>
                  <button className="btn btn-danger btn-sm" onClick={() => uploadAbort.current?.abort()}>取消上传</button>
                </div>
                <div className="progress"><i style={{ width: `${uploadState.pct}%` }} /></div>
              </div>
            )}
          </section>

          {error && (
            <div className="ops-alert-banner">
              <div className="row" style={{ gap: 8, alignItems: 'flex-start' }}>
                <IconAlert size={16} />
                <div style={{ flex: 1 }}>
                  <div style={{ fontWeight: 600 }}>
                    操作未完成 <span className={`pill ${statusPillClass(error.status)}`} style={{ marginLeft: 6 }}>{callIdStatusLabel(error.status)}</span>
                  </div>
                  <div style={{ marginTop: 4, whiteSpace: 'pre-wrap' }}>{error.text}</div>
                  {error.approvalId && (
                    <div className="muted" style={{ marginTop: 4, fontSize: 12 }}>
                      审批单号：<span className="mono">{error.approvalId}</span> — 可前往「审批中心」批准；若已取消或超时请重新操作。
                    </div>
                  )}
                </div>
                <button className="icon-btn" onClick={() => setError(null)}><IconX size={15} /></button>
              </div>
            </div>
          )}

          <div className="card" style={{ padding: 0, overflow: 'hidden' }}>
            <div className="fm-toolbar">
              <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
                <input type="file" ref={fileInputRef} multiple style={{ display: 'none' }} onChange={(e) => void doUpload(e.target.files)} />
                <button
                  className="btn btn-sm btn-primary"
                  disabled={!cwd || loading || Boolean(uploadState?.active) || device?.status !== 'online'}
                  onClick={() => fileInputRef.current?.click()}
                >
                  <IconUpload size={13} /> 上传文件
                </button>
                <button
                  className="btn btn-sm"
                  disabled={!cwd || loading || device?.status !== 'online'}
                  onClick={() => { setMkdirName(''); setMkdirOpen(true) }}
                >
                  <IconFolderPlus size={13} /> 新建文件夹
                </button>
              </div>
              <div className="row" style={{ gap: 8, flexWrap: 'wrap' }}>
                <div className="search-box-inline">
                  <IconSearch size={13} />
                  <input value={filter} onChange={(e) => setFilter(e.target.value)} placeholder="筛选当前目录…" />
                </div>
                <span className="mono muted" style={{ fontSize: 11.5 }}>
                  {entries.length} 项{listing?.truncated ? '（已达单次 1000 项上限）' : ''}
                </span>
              </div>
            </div>

            {liveStatus === 'pending_approval' && (
              <div className="fm-inline-notice">
                <span className="pill pill-high">等待审批</span>
                <span className="muted">该文件操作需要审批，正在等待批准或本地确认（也可在「审批中心」查看）…</span>
              </div>
            )}

            <div className="table-wrap">
              <table className="fm-table">
                <thead>
                  <tr>
                    <th style={{ width: '48%' }}>名称</th>
                    <th style={{ width: '13%' }}>大小</th>
                    <th style={{ width: '19%' }}>修改时间</th>
                    <th style={{ width: '20%', textAlign: 'right' }}>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {entries.map((entry) => (
                    <tr
                      key={entry.path}
                      className={selected === entry.path ? 'row-selected' : ''}
                      onClick={() => {
                        if (entry.is_dir && !loading) void loadDir(entry.path)
                        else setSelected(entry.path)
                      }}
                      style={{ cursor: entry.is_dir ? 'pointer' : 'default' }}
                    >
                      <td>
                        <div className="row" style={{ gap: 8, flexWrap: 'nowrap', alignItems: 'center' }}>
                          {entry.is_dir ? (
                            <IconFolder size={16} style={{ color: 'var(--accent-text)', flexShrink: 0 }} />
                          ) : IMAGE_EXT.test(entry.name) ? (
                            <IconEye size={16} className="muted" style={{ flexShrink: 0 }} />
                          ) : (
                            <IconFile size={16} className="muted" style={{ flexShrink: 0 }} />
                          )}
                          <span
                            className="fm-name"
                            title={entry.path}
                            onDoubleClick={(e) => {
                              e.stopPropagation()
                              if (!entry.is_dir) doPreviewEntry(entry)
                            }}
                          >
                            {entry.name}
                          </span>
                        </div>
                      </td>
                      <td className="mono muted">{entry.is_dir ? '—' : formatBytes(entry.size || 0)}</td>
                      <td className="mono muted" style={{ fontSize: 11.5 }}>
                        {entry.mod_time ? formatTimeShort(entry.mod_time) : '—'}
                      </td>
                      <td onClick={(e) => e.stopPropagation()}>
                        <div className="row" style={{ gap: 4, justifyContent: 'flex-end', flexWrap: 'nowrap' }}>
                          {!entry.is_dir && (
                            <>
                              <button className="btn btn-sm btn-ghost" onClick={() => doPreviewEntry(entry)} title="预览文本或图片">
                                <IconEye size={13} />
                              </button>
                              <button className="btn btn-sm btn-ghost" onClick={() => void doDownload(entry)} disabled={selected.endsWith('-dl')} title="下载到本地">
                                <IconDownload size={13} />
                              </button>
                            </>
                          )}
                          <button
                            className="btn btn-sm btn-ghost"
                            onClick={() => { setRenameTarget(entry); setRenameValue(entry.name) }}
                            title="重命名 / 移动"
                          >
                            <IconPencil size={13} />
                          </button>
                          <button
                            className="btn btn-sm btn-ghost"
                            style={{ color: 'var(--danger-text)' }}
                            onClick={() => { setDeleteTarget(entry); setDeleteRecursive(false) }}
                            title="删除"
                          >
                            <IconTrash size={13} />
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                  {!entries.length && !loading && (
                    <tr>
                      <td colSpan={4} style={{ textAlign: 'center', padding: '36px 16px' }} className="muted">
                        {error ? '目录加载失败，请查看上方提示或检查目录白名单权限' : filter ? '没有匹配筛选条件的文件' : '当前目录为空'}
                      </td>
                    </tr>
                  )}
                  {loading && (
                    <tr>
                      <td colSpan={4} style={{ textAlign: 'center', padding: '36px 16px' }} className="muted mono">
                        正在加载目录…
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}

      {mkdirOpen && (
        <div className="modal-mask" onClick={() => setMkdirOpen(false)}>
          <div className="modal" style={{ maxWidth: 420 }} onClick={(e) => e.stopPropagation()}>
            <div className="row-between" style={{ marginBottom: 14 }}>
              <strong>新建文件夹</strong>
              <button className="icon-btn" onClick={() => setMkdirOpen(false)}><IconX size={15} /></button>
            </div>
            <div className="muted mono" style={{ fontSize: 12, marginBottom: 10 }}>{cwd}</div>
            <div className="field">
              <label>文件夹名称</label>
              <input className="input mono" autoFocus value={mkdirName} onChange={(e) => setMkdirName(e.target.value)} placeholder="例如 logs-2026" onKeyDown={(e) => e.key === 'Enter' && submitMkdir()} />
            </div>
            <button className="btn btn-primary btn-block" onClick={submitMkdir} disabled={!mkdirName.trim()}>创建</button>
          </div>
        </div>
      )}

      {renameTarget && (
        <div className="modal-mask" onClick={() => setRenameTarget(null)}>
          <div className="modal" style={{ maxWidth: 460 }} onClick={(e) => e.stopPropagation()}>
            <div className="row-between" style={{ marginBottom: 14 }}>
              <strong>重命名 / 移动</strong>
              <button className="icon-btn" onClick={() => setRenameTarget(null)}><IconX size={15} /></button>
            </div>
            <div className="field">
              <label>新名称（不含路径分隔符）或新的绝对路径</label>
              <input className="input mono" autoFocus value={renameValue} onChange={(e) => setRenameValue(e.target.value)} onKeyDown={(e) => e.key === 'Enter' && submitRename()} />
            </div>
            <div className="muted" style={{ fontSize: 12, marginBottom: 12 }}>目标已存在同名文件时执行端会拒绝覆盖，保护数据安全。</div>
            <button className="btn btn-primary btn-block" onClick={submitRename} disabled={!renameValue.trim()}>确认重命名</button>
          </div>
        </div>
      )}

      {deleteTarget && (
        <div className="modal-mask" onClick={() => setDeleteTarget(null)}>
          <div className="modal" style={{ maxWidth: 440 }} onClick={(e) => e.stopPropagation()}>
            <div className="row-between" style={{ marginBottom: 14 }}>
              <strong style={{ color: 'var(--danger-text)' }}>确认删除{deleteTarget.is_dir ? '目录' : '文件'}？</strong>
              <button className="icon-btn" onClick={() => setDeleteTarget(null)}><IconX size={15} /></button>
            </div>
            <div className="code-block mono" style={{ marginBottom: 12, wordBreak: 'break-all' }}>{deleteTarget.path}</div>
            {deleteTarget.is_dir && (
              <>
                <label className="toggle-inline" style={{ marginBottom: 10 }}>
                  <input type="checkbox" checked={deleteRecursive} onChange={(e) => setDeleteRecursive(e.target.checked)} />
                  递归删除所有子文件与子目录（危险，high / critical 风险）
                </label>
                {!deleteRecursive && (
                  <div className="muted" style={{ fontSize: 12, marginBottom: 10 }}>未勾选递归时，非空目录将被执行端拒绝删除。</div>
                )}
              </>
            )}
            <div className="row" style={{ gap: 8, justifyContent: 'flex-end', marginTop: 14 }}>
              <button className="btn" onClick={() => setDeleteTarget(null)}>取消</button>
              <button className="btn btn-danger" onClick={submitDelete}>确认删除</button>
            </div>
          </div>
        </div>
      )}

      {preview && (
        <div className="modal-mask" onClick={() => { if (preview.url) URL.revokeObjectURL(preview.url); setPreview(null) }}>
          <div className="modal modal-wide" style={{ maxWidth: preview.kind === 'image' ? 1000 : 860 }} onClick={(e) => e.stopPropagation()}>
            <div className="row-between" style={{ marginBottom: 12 }}>
              <strong style={{ wordBreak: 'break-all' }}>{preview.title}</strong>
              <button className="icon-btn" onClick={() => { if (preview.url) URL.revokeObjectURL(preview.url); setPreview(null) }}><IconX size={16} /></button>
            </div>
            {preview.loading ? (
              <div className="muted mono" style={{ padding: '32px 0', textAlign: 'center' }}>正在从设备读取内容…</div>
            ) : preview.kind === 'image' ? (
              <div style={{ background: '#0e0e0d', borderRadius: 'var(--r-sm)', textAlign: 'center', padding: 10 }}>
                <img src={preview.url} alt={preview.title} style={{ maxWidth: '100%', maxHeight: '70dvh', objectFit: 'contain' }} />
              </div>
            ) : (
              <>
                <pre className="code-block" style={{ maxHeight: '68dvh', overflow: 'auto', whiteSpace: 'pre-wrap', wordBreak: 'break-all', fontSize: 12.5 }}>{preview.text}</pre>
                {preview.truncated && <div className="muted" style={{ fontSize: 12, marginTop: 6 }}>内容超过 2000 行已截断显示，完整内容请点击下载。</div>}
              </>
            )}
          </div>
        </div>
      )}
    </div>
  )
}

function formatTimeShort(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString('zh-CN', { hour12: false, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}
