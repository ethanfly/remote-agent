import { createContext, useContext, useEffect, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { IconDownload, IconEye, IconFile, IconRefresh, IconX } from './Icons'
import { formatBytes } from './Attachments'
import { classifyRemoteFile, mimeForFileName, type RemoteFileRef, type SessionTarget } from './deviceFiles'
import { base64ToBytes, runDeviceToolTracked, saveBlobDownload } from './toolRunner'
import './remoteFiles.css'

export interface RemoteFileContextValue {
  deviceId?: string
  sessionId?: string
  target: SessionTarget
  flash?: (text: string, kind?: 'ok' | 'err' | 'info') => void
}

export const RemoteFileContext = createContext<RemoteFileContextValue>({ target: 'device' })

const READ_CHUNK = 768 * 1024
const MAX_IMAGE_PREVIEW_BYTES = 20 * 1024 * 1024
const MAX_TEXT_PREVIEW_BYTES = 4 * 1024 * 1024
const MAX_DOWNLOAD_BYTES = 512 * 1024 * 1024

type FetchBlobOptions = {
  inline?: boolean
  maxBytes: number
  signal?: AbortSignal
  onProgress?: (loaded: number, total: number) => void
}

async function fetchSandboxBlob(ref: RemoteFileRef, ctx: RemoteFileContextValue, opts: FetchBlobOptions): Promise<Blob> {
  if (!ctx.sessionId) throw new Error('缺少会话 ID，无法读取沙箱文件')
  const u = '/api/v1/sessions/' + encodeURIComponent(ctx.sessionId) + '/sandbox-file?path=' + encodeURIComponent(ref.path) + (opts.inline ? '&inline=1' : '')
  opts.onProgress?.(0, 0)
  const res = await fetch(u, { credentials: 'include', signal: opts.signal })
  if (!res.ok) {
    let msg = `HTTP ${res.status}`
    try {
      const data = await res.json()
      if (data && typeof data.error === 'string') msg = data.error
    } catch {
      // ignore non-JSON error body
    }
    throw new Error(msg)
  }
  const len = Number(res.headers.get('content-length') || 0)
  if (len > opts.maxBytes) throw new Error(`文件大小 ${formatBytes(len)} 超出预览上限 ${formatBytes(opts.maxBytes)}，请直接下载`)
  const buf = await res.arrayBuffer()
  if (buf.byteLength > opts.maxBytes) throw new Error(`文件大小 ${formatBytes(buf.byteLength)} 超出上限，请直接下载`)
  opts.onProgress?.(buf.byteLength, buf.byteLength)
  const mime = res.headers.get('content-type') || mimeForFileName(ref.name)
  return new Blob([buf], { type: mime.split(';')[0] })
}

async function fetchDeviceBlob(ref: RemoteFileRef, ctx: RemoteFileContextValue, opts: FetchBlobOptions): Promise<Blob> {
  if (!ctx.deviceId) throw new Error('缺少目标设备信息，无法从设备读取文件')
  const chunks: Uint8Array[] = []
  let offset = 0
  let total = Infinity
  const maxRounds = Math.ceil(opts.maxBytes / READ_CHUNK) + 4
  let round = 0
  while (offset < total && round++ < maxRounds) {
    if (opts.signal?.aborted) throw new DOMException('已取消', 'AbortError')
    const r = await runDeviceToolTracked(ctx.deviceId, 'fs.read_base64', {
      path: ref.path,
      offset,
      length: READ_CHUNK,
    }, { signal: opts.signal })
    if (r.status !== 'succeeded') {
      if (r.status === 'pending_approval') throw new Error('设备要求审批但未及时批准，读取已停止')
      if (r.status === 'denied') throw new Error('设备策略或目录白名单拒绝读取：' + (r.error_text || r.output_text || '权限被拒'))
      throw new Error(r.error_text || r.output_text || `读取失败（状态 ${r.status}）`)
    }
    const out = r.output || {}
    const size = Number(out.size || 0)
    if (size > 0) {
      total = size
      if (size > opts.maxBytes) throw new Error(`文件大小 ${formatBytes(size)} 超出本次操作上限 ${formatBytes(opts.maxBytes)}`)
    } else {
      total = Number(out.bytes || 0) + offset || (out.eof ? offset : total)
    }
    const b64 = String(out.data_base64 || '')
    const bytes = b64 ? base64ToBytes(b64) : new Uint8Array(0)
    if (bytes.length) chunks.push(bytes)
    offset += bytes.length
    opts.onProgress?.(offset, Number.isFinite(total) ? total : 0)
    if (out.eof || bytes.length === 0) break
  }
  let sum = 0
  for (const c of chunks) sum += c.length
  const merged = new Uint8Array(sum)
  let pos = 0
  for (const c of chunks) {
    merged.set(c, pos)
    pos += c.length
  }
  return new Blob([merged as BlobPart], { type: mimeForFileName(ref.name) })
}

async function fetchRemoteBlob(ref: RemoteFileRef, ctx: RemoteFileContextValue, opts: FetchBlobOptions): Promise<Blob> {
  return ref.kind === 'sandbox' ? fetchSandboxBlob(ref, ctx, opts) : fetchDeviceBlob(ref, ctx, opts)
}

// Module-level image preview cache so a Markdown image and its download chip share bytes.
const previewCache = new Map<string, { url: string; size: number }>()
const inflightCache = new Map<string, Promise<{ url: string; size: number }>>()
const CACHE_LIMIT = 12

function cacheKeyFor(ref: RemoteFileRef, ctx: RemoteFileContextValue): string {
  return `${ref.kind}|${ref.kind === 'device' ? ctx.deviceId || '' : ctx.sessionId || ''}|${ref.path}`
}

async function loadPreviewUrl(ref: RemoteFileRef, ctx: RemoteFileContextValue): Promise<{ url: string; size: number }> {
  const key = cacheKeyFor(ref, ctx)
  const hit = previewCache.get(key)
  if (hit) return hit
  const running = inflightCache.get(key)
  if (running) return running
  const p = fetchRemoteBlob(ref, ctx, { inline: true, maxBytes: MAX_IMAGE_PREVIEW_BYTES })
    .then(blob => {
      const item = { url: URL.createObjectURL(blob), size: blob.size }
      previewCache.set(key, item)
      while (previewCache.size > CACHE_LIMIT) {
        const oldestKey = previewCache.keys().next().value
        if (!oldestKey) break
        const old = previewCache.get(oldestKey)
        if (old) URL.revokeObjectURL(old.url)
        previewCache.delete(oldestKey)
      }
      return item
    })
    .finally(() => inflightCache.delete(key))
  inflightCache.set(key, p)
  return p
}

function shortPath(p: string, max = 52): string {
  if (p.length <= max) return p
  const half = Math.floor((max - 3) / 2)
  return p.slice(0, half) + '…' + p.slice(-half)
}

function ModalShell({ onClose, children }: { onClose: () => void; children: ReactNode }) {
  useEffect(() => {
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation()
        onClose()
      }
    }
    window.addEventListener('keydown', onKey, true)
    return () => {
      document.body.style.overflow = prevOverflow
      window.removeEventListener('keydown', onKey, true)
    }
  }, [onClose])
  return createPortal(
    <div className="rf-modal-mask" onClick={onClose} role="dialog" aria-modal="true">
      {children}
    </div>,
    document.body,
  )
}

function useDownloadAction(ref: RemoteFileRef, ctx: RemoteFileContextValue) {
  const [busy, setBusy] = useState(false)
  const [pct, setPct] = useState<number | null>(null)
  const download = async () => {
    if (busy) return
    setBusy(true)
    setPct(null)
    try {
      const blob = await fetchRemoteBlob(ref, ctx, {
        maxBytes: MAX_DOWNLOAD_BYTES,
        onProgress: (loaded, total) => setPct(total > 0 ? Math.min(99, Math.round((loaded / total) * 100)) : null),
      })
      saveBlobDownload(blob, ref.name)
      ctx.flash?.(`已下载 ${ref.name}（${formatBytes(blob.size)}）`, 'ok')
    } catch (err) {
      ctx.flash?.(`下载失败：${(err as Error).message}`, 'err')
    } finally {
      setBusy(false)
      setPct(null)
    }
  }
  return { busy, pct, download }
}

function FileError({ error, onRetry, onDownload, busy }: { error: string; onRetry: () => void; onDownload: () => void; busy: boolean }) {
  return (
    <div className="rf-error" role="alert">
      <span className="rf-error-text">无法预览：{error}</span>
      <span className="rf-error-actions">
        <button type="button" className="rf-mini-btn" onClick={onRetry}><IconRefresh size={12} />重试</button>
        <button type="button" className="rf-mini-btn" disabled={busy} onClick={onDownload}>
          <IconDownload size={12} />{busy ? '下载中…' : '尝试下载'}
        </button>
      </span>
    </div>
  )
}

export function ImagePreviewCard({ fileRef, label }: { fileRef: RemoteFileRef; label?: string }) {
  const ctx = useContext(RemoteFileContext)
  const [url, setUrl] = useState('')
  const [size, setSize] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [progress, setProgress] = useState<number | null>(null)
  const [zoom, setZoom] = useState(false)
  const [retryTick, setRetryTick] = useState(0)
  const dl = useDownloadAction(fileRef, ctx)

  useEffect(() => {
    let alive = true
    setLoading(true)
    setError('')
    setProgress(0)
    loadPreviewUrl(fileRef, ctx).then(res => {
      if (!alive) return
      setUrl(res.url)
      setSize(res.size)
      setLoading(false)
    }).catch(err => {
      if (!alive) return
      setError((err as Error).message || '读取失败')
      setLoading(false)
    })
    return () => { alive = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fileRef.kind, fileRef.path, ctx.deviceId, ctx.sessionId, retryTick])

  return (
    <figure className="rf-card rf-image-card">
      <div className="rf-stage" onClick={() => { if (url && !loading && !error) setZoom(true) }}>
        {loading && (
          <div className="rf-stage-state">
            <span className="rf-spinner" />
            <span>正在从{fileRef.kind === 'sandbox' ? '沙箱工作区' : '远程设备'}读取图片{progress !== null && progress > 0 ? ` ${progress}%` : '…'}</span>
          </div>
        )}
        {!loading && error && (
          <FileError error={error} busy={dl.busy} onRetry={() => setRetryTick(t => t + 1)} onDownload={() => void dl.download()} />
        )}
        {url && !loading && !error && (
          <>
            <img className="rf-thumb" src={url} alt={label || fileRef.name} loading="lazy" />
            <span className="rf-zoom-hint"><IconEye size={14} /> 点击放大</span>
          </>
        )}
      </div>
      <figcaption className="rf-caption">
        <div className="rf-caption-main">
          <span className="rf-name" title={fileRef.name}>{label || fileRef.name}</span>
          {size > 0 && <span className="rf-size">{formatBytes(size)}</span>}
          <span className="rf-path" title={fileRef.path}>{shortPath(fileRef.path, 68)}</span>
        </div>
        <div className="rf-actions">
          <button type="button" className="rf-mini-btn" disabled={!url || loading || !!error} onClick={() => setZoom(true)}>
            <IconEye size={13} />放大
          </button>
          <button type="button" className="rf-mini-btn primary" disabled={dl.busy} onClick={() => void dl.download()}>
            <IconDownload size={13} />{dl.busy ? (dl.pct !== null ? `${dl.pct}%` : '下载中') : '下载原图'}
          </button>
        </div>
      </figcaption>
      {zoom && url && (
        <ModalShell onClose={() => setZoom(false)}>
          <div className="rf-lightbox" onClick={e => e.stopPropagation()}>
            <div className="rf-lightbox-bar">
              <span className="rf-lightbox-title" title={fileRef.path}>{fileRef.name}</span>
              <div className="rf-actions">
                <a className="rf-mini-btn" href={url} target="_blank" rel="noopener noreferrer" title="在新标签页打开">新窗口</a>
                <button type="button" className="rf-mini-btn primary" disabled={dl.busy} onClick={() => void dl.download()}>
                  <IconDownload size={14} />{dl.busy ? (dl.pct !== null ? `${dl.pct}%` : '下载中') : '下载到本地'}
                </button>
                <button type="button" className="rf-mini-btn" onClick={() => setZoom(false)} aria-label="关闭预览"><IconX size={15} /></button>
              </div>
            </div>
            <div className="rf-lightbox-body" onClick={() => setZoom(false)}>
              <img src={url} alt={fileRef.name} />
            </div>
            <div className="rf-lightbox-foot">按 Esc 或点击图片空白处关闭 · 文件保存在 {fileRef.kind === 'sandbox' ? '服务端沙箱工作区' : '远程设备'}：{fileRef.path}</div>
          </div>
        </ModalShell>
      )}
    </figure>
  )
}

export function FileChipCard({ fileRef, label }: { fileRef: RemoteFileRef; label?: string }) {
  const ctx = useContext(RemoteFileContext)
  const dl = useDownloadAction(fileRef, ctx)
  const [busy, setBusy] = useState(false)
  const [lightboxUrl, setLightboxUrl] = useState('')
  const [lightboxName, setLightboxName] = useState('')
  const [textView, setTextView] = useState<{ title: string; content: string; truncated: boolean } | null>(null)
  const [previewErr, setPreviewErr] = useState('')
  const canPreview = fileRef.isImage || fileRef.isText

  const doPreview = async () => {
    if (busy) return
    setBusy(true)
    setPreviewErr('')
    try {
      if (fileRef.isImage) {
        const res = await loadPreviewUrl(fileRef, ctx)
        setLightboxUrl(res.url)
        setLightboxName(fileRef.name)
      } else {
        const blob = await fetchRemoteBlob(fileRef, ctx, { maxBytes: MAX_TEXT_PREVIEW_BYTES })
        let text = await blob.text()
        const truncated = text.length > 200 * 1024
        if (truncated) text = text.slice(0, 200 * 1024)
        setTextView({ title: fileRef.name, content: text, truncated })
      }
    } catch (err) {
      setPreviewErr((err as Error).message || '预览失败')
    } finally {
      setBusy(false)
    }
  }

  return (
    <span className="rf-chip-wrap">
      <span className="rf-chip">
        <span className="rf-chip-icon"><IconFile size={15} /></span>
        <span className="rf-chip-text">
          <span className="rf-chip-label">{label || fileRef.name}</span>
          <span className="rf-chip-sub" title={fileRef.path}>{shortPath(fileRef.path, 60)}</span>
        </span>
        <span className="rf-chip-btns">
          {canPreview && (
            <button type="button" className="rf-mini-btn" disabled={busy} onClick={() => void doPreview()} title="在线预览">
              <IconEye size={13} />{busy ? '读取中' : '预览'}
            </button>
          )}
          <button type="button" className="rf-mini-btn primary" disabled={dl.busy} onClick={() => void dl.download()} title={`从${fileRef.kind === 'sandbox' ? '沙箱' : '远程设备'}下载 ${fileRef.name}`}>
            <IconDownload size={13} />{dl.busy ? (dl.pct !== null ? `${dl.pct}%` : '下载中') : '下载'}
          </button>
        </span>
      </span>
      {previewErr && <span className="rf-chip-error">{previewErr}</span>}
      {lightboxUrl && (
        <ModalShell onClose={() => setLightboxUrl('')}>
          <div className="rf-lightbox" onClick={e => e.stopPropagation()}>
            <div className="rf-lightbox-bar">
              <span className="rf-lightbox-title" title={fileRef.path}>{lightboxName}</span>
              <div className="rf-actions">
                <button type="button" className="rf-mini-btn primary" disabled={dl.busy} onClick={() => void dl.download()}>
                  <IconDownload size={14} />下载到本地
                </button>
                <button type="button" className="rf-mini-btn" onClick={() => setLightboxUrl('')} aria-label="关闭预览"><IconX size={15} /></button>
              </div>
            </div>
            <div className="rf-lightbox-body" onClick={() => setLightboxUrl('')}><img src={lightboxUrl} alt={lightboxName} /></div>
          </div>
        </ModalShell>
      )}
      {textView && (
        <ModalShell onClose={() => setTextView(null)}>
          <div className="rf-text-modal" onClick={e => e.stopPropagation()}>
            <div className="rf-lightbox-bar">
              <span className="rf-lightbox-title">{textView.title}</span>
              <div className="rf-actions">
                <button type="button" className="rf-mini-btn primary" disabled={dl.busy} onClick={() => void dl.download()}>
                  <IconDownload size={14} />下载完整文件
                </button>
                <button type="button" className="rf-mini-btn" onClick={() => setTextView(null)} aria-label="关闭预览"><IconX size={15} /></button>
              </div>
            </div>
            <pre className="rf-text-pre">{textView.content}</pre>
            {textView.truncated && <div className="rf-lightbox-foot">内容较长已截断预览，完整内容请点击「下载完整文件」。</div>}
          </div>
        </ModalShell>
      )}
    </span>
  )
}

// Rendered by Markdown for non-http(s) link/image destinations.
export function RemoteInlineRef({ raw, label, isImageMarkdown, fallback }: {
  raw: string
  label: string
  isImageMarkdown: boolean
  fallback: string
}) {
  const ctx = useContext(RemoteFileContext)
  const ref = classifyRemoteFile(raw, { sessionTarget: ctx.target })
  const usable = ref && (ref.kind === 'sandbox' ? Boolean(ctx.sessionId) : Boolean(ctx.deviceId))
  if (!ref || !usable || (!isImageMarkdown && !ref.ext)) return <span>{label || fallback}</span>
  if (isImageMarkdown && ref.isImage) return <ImagePreviewCard fileRef={ref} label={label} />
  return <FileChipCard fileRef={ref} label={label} />
}

export function RemoteExtraFiles({ refs }: { refs: RemoteFileRef[] }) {
  if (!refs.length) return null
  const imgs = refs.filter(r => r.isImage)
  const files = refs.filter(r => !r.isImage)
  return (
    <>
      {imgs.map(r => (
        <ImagePreviewCard key={`${r.kind}:${r.path}`} fileRef={r} />
      ))}
      {files.length > 0 && (
        <div className="rf-extra">
          <div className="rf-extra-title">回复中提到的产出文件（保存在远程环境，可直接预览或下载到本机）</div>
          <div className="rf-extra-list">
            {files.map(r => (
              <FileChipCard key={`${r.kind}:${r.path}`} fileRef={r} />
            ))}
          </div>
        </div>
      )}
    </>
  )
}
