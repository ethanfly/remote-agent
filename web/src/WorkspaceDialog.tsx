import type { ReactNode, RefObject } from 'react'
import { IconX } from './Icons'

export function WorkspaceDialog({ dialog, title, icon, subtitle, tabs, onClose, children }: {
  dialog: RefObject<HTMLDialogElement | null>
  title: string
  icon: ReactNode
  subtitle?: string
  tabs?: ReactNode
  onClose?: () => void
  children: ReactNode
}) {
  return <dialog ref={dialog} className="workspace-dialog" aria-label={title} onClose={onClose}>
    <header className="workspace-header">
      <span className="workspace-icon">{icon}</span>
      <div><h2>{title}</h2>{subtitle && <span title={subtitle}>{subtitle}</span>}</div>
      <button type="button" className="icon-btn" aria-label="关闭" onClick={() => dialog.current?.close()}><IconX size={17} /></button>
    </header>
    {tabs && <div className="subtabs">{tabs}</div>}
    <div className="workspace-body">{children}</div>
  </dialog>
}
