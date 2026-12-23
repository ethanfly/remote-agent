import React, { useEffect, useState } from 'react'
import type { Attachment } from './types'
import { IconDownload, IconFile, IconImage, IconX } from './Icons'

export interface PendingAttachment {
  localId: string
  name: string
  size: number
  mime: string
  previewUrl?: string
  progress: number
  uploading: boolean
  error?: string
  attachment?: Attachment
}

export function formatBytes(n?: number): string {
  if (!n || n <= 0) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

export function AttachmentGallery({
  attachments,
  onPreview,
}: {
  attachments?: Attachment[]
  onPreview: (att: Attachment) => void
}) {
  if (!attachments || attachments.length === 0) return null
  const imgs = attachments.filter((a) => a.kind === 'image')
  const files = attachments.filter((a) => a.kind !== 'image')

  return (
    <>
      {imgs.length > 0 && (
        <div className="att-gallery">
          {imgs.map((a) => (
            <ThumbCard key={a.id} att={a} onClick={() => onPreview(a)} />
          ))}
        </div>
      )}
      {files.length > 0 && (
        <div className="att-gallery">
          {files.map((a) => (
            <a
              key={a.id}
              className="att-file-card"
              href={`${a.url}?download=1`}
              target="_blank"
              rel="noreferrer"
              title={`下载 ${a.name}`}
            >
              <span className="att-file-icon"><IconFile size={18} /></span>
              <span className="att-file-meta">
                <span className="att-file-name">{a.name}</span>
                <span className="att-file-size">{formatBytes(a.size)} · 点击下载</span>
              </span>
              <IconDownload size={14} />
            </a>
          ))}
        </div>
      )}
    </>
  )
}

function ThumbCard({ att, onClick }: { att: Attachment; onClick: () => void }) {
  const [src, setSrc] = useState(att.thumb_url || att.url)
  useEffect(() => {
    setSrc(att.thumb_url || att.url)
  }, [att.id, att.thumb_url, att.url])
  return (
    <button type="button" className="att-img-card" onClick={onClick} title={`${att.name}（点击放大）`}>
      <img
        src={src}
        alt={att.name}
        loading="lazy"
        onError={() => {
          if (src !== att.url) setSrc(att.url)
        }}
      />
    </button>
  )
}

export function AttachmentTray({
  items,
  onRemove,
  onRetry,
}: {
  items: PendingAttachment[]
  onRemove: (localId: string) => void
  onRetry?: (localId: string) => void
}) {
  if (items.length === 0) return null
  return (
    <div className="att-tray">
      {items.map((it) => (
        <div
          key={it.localId}
          className={`att-tray-item ${it.error ? 'has-error' : ''}`}
          title={it.error ? `${it.error}（点击重试上传）` : it.name}
          onClick={() => {
            if (it.error) onRetry?.(it.localId)
          }}
        >
          {it.previewUrl ? (
            <img src={it.previewUrl} alt={it.name} className="att-tray-thumb" />
          ) : (
            <span className="att-tray-file-icon">
              {it.mime.startsWith('image/') ? <IconImage size={20} /> : <IconFile size={20} />}
            </span>
          )}
          <span className="att-tray-info">
            <span className="att-tray-name">{it.name}</span>
            <span className="att-tray-meta">
              {it.error
                ? '失败 · 点重试'
                : it.uploading
                  ? `上传中 ${it.progress}%`
                  : `${formatBytes(it.size)} · 已就绪`}
            </span>
          </span>
          <button
            type="button"
            className="att-tray-remove"
            onClick={(e) => { e.stopPropagation(); onRemove(it.localId) }}
            title="移除附件"
          >
            <IconX size={12} />
          </button>
          {it.uploading && (
            <div className="att-tray-progress">
              <i style={{ width: `${it.progress}%` }} />
            </div>
          )}
        </div>
      ))}
    </div>
  )
}

export function ImageLightbox({ att, onClose }: { att: Attachment | null; onClose: () => void }) {
  useEffect(() => {
    if (!att) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [att, onClose])

  if (!att) return null
  return (
    <div className="lightbox-mask" onClick={onClose}>
      <div className="lightbox-inner" onClick={(e: React.MouseEvent) => e.stopPropagation()}>
        <img src={att.url} alt={att.name} />
        <div className="lightbox-bar">
          <span>{att.name} {att.width && att.height ? `(${att.width}×${att.height})` : ''} · {formatBytes(att.size)}</span>
          <a href={`${att.url}?download=1`} className="btn btn-sm" style={{ textDecoration: 'none' }}>
            <IconDownload size={13} /> 下载原图
          </a>
          <button type="button" className="btn btn-sm" onClick={onClose}>关闭</button>
        </div>
      </div>
    </div>
  )
}
