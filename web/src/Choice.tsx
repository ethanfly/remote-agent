import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { IconCheck, IconChevron } from './Icons'

export type ChoiceItem = {
  value: string
  label: string
  hint?: string
  badge?: string
  icon?: ReactNode
  running?: boolean
  disabled?: boolean
}

export function choiceItems(source: string[] | Record<string, string>): ChoiceItem[] {
  return Array.isArray(source) ? source.map(value => ({ value, label: value }))
    : Object.entries(source).map(([value, label]) => ({ value, label }))
}

type Props = {
  label: string
  value: string
  items: ChoiceItem[]
  onChange: (value: string) => void
  disabled?: boolean
  placeholder?: string
  title?: string
  className?: string
  icon?: ReactNode
  prefix?: string
  above?: boolean
}

// Keep focus on the trigger while navigating. A modal's popup must live inside
// that dialog: the rest of the document is inert while showModal() is active.
export function Choice({ label, value, items, onChange, disabled, placeholder, title, className = '', icon, prefix, above }: Props) {
  const id = useId()
  const anchor = useRef<HTMLButtonElement>(null)
  const popup = useRef<HTMLDivElement>(null)
  const search = useRef({ text: '', time: 0 })
  const [index, setIndex] = useState(-1)
  const selected = items.find(item => item.value === value)
  const locked = disabled || !items.some(item => !item.disabled)
  const open = index >= 0 && !locked
  const current = Math.min(index, items.length - 1)
  const close = () => setIndex(-1)
  const show = () => {
    const chosen = items.findIndex(item => item.value === value && !item.disabled)
    setIndex(chosen < 0 ? items.findIndex(item => !item.disabled) : chosen)
  }
  const choose = (item: ChoiceItem) => {
    if (!item || item.disabled || anchor.current?.matches(':disabled')) return
    close()
    anchor.current?.focus({ preventScroll: true })
    if (value !== item.value) onChange(item.value)
  }
  useLayoutEffect(() => {
    if (locked) close()
    const button = anchor.current, menu = popup.current
    if (!open || !button || !menu) return
    const position = () => {
      const r = button.getBoundingClientRect()
      const view = window.visualViewport
      const w = view?.width ?? innerWidth, h = view?.height ?? innerHeight
      const x = view?.offsetLeft ?? 0, y = view?.offsetTop ?? 0
      const modal = button.closest('dialog')?.getBoundingClientRect()
      const top = r.top - Math.max(y, modal?.top ?? y) - 16
      const bottom = Math.min(h + y, modal?.bottom ?? h + y) - r.bottom - 16
      const width = Math.min(Math.max(276, r.width), w - 20)
      menu.style.width = `${width}px`
      const needed = Math.min(350, menu.scrollHeight + 2)
      const up = above ? top >= needed || top > bottom : bottom < needed && top > bottom
      menu.style.maxHeight = `${Math.max(0, Math.min(350, up ? top : bottom))}px`
      menu.style.left = `${Math.max(x + 10, Math.min(r.left, x + w - width - 10))}px`
      menu.style.top = `${up ? r.top - menu.offsetHeight - 6 : r.bottom + 6}px`
      menu.dataset.side = up ? 'top' : 'bottom'
    }
    const outside = (e: Event) => {
      if (!menu.contains(e.target as Node) && !button.contains(e.target as Node)) close()
    }
    const scroll = (e: Event) => {
      if (!(e.target instanceof Node) || !e.target.contains(button)) return
      // A pending scroll event can arrive just after the trigger receives focus.
      const r = button.getBoundingClientRect()
      const bounds = e.target instanceof Element ? e.target.getBoundingClientRect() : null
      if (r.bottom <= (bounds?.top ?? 0) || r.top >= (bounds?.bottom ?? innerHeight)) close()
      else position()
    }
    const dialog = button.closest('dialog')
    const resize = new ResizeObserver(position)
    resize.observe(button)
    resize.observe(menu)
    if (dialog) resize.observe(dialog)
    position()
    dialog?.addEventListener('close', close)
    document.addEventListener('pointerdown', outside, true)
    document.addEventListener('focusin', outside, true)
    document.addEventListener('scroll', scroll, true)
    window.addEventListener('resize', position)
    window.visualViewport?.addEventListener('resize', position)
    return () => {
      resize.disconnect()
      dialog?.removeEventListener('close', close)
      document.removeEventListener('pointerdown', outside, true)
      document.removeEventListener('focusin', outside, true)
      document.removeEventListener('scroll', scroll, true)
      window.removeEventListener('resize', position)
      window.visualViewport?.removeEventListener('resize', position)
    }
  }, [open, locked, above, items.length])
  useLayoutEffect(() => {
    const menu = popup.current, item = document.getElementById(`${id}-${current}`)
    if (!open || !menu || !item) return
    if (item.offsetTop < menu.scrollTop) menu.scrollTop = item.offsetTop
    else if (item.offsetTop + item.offsetHeight > menu.scrollTop + menu.clientHeight)
      menu.scrollTop = item.offsetTop + item.offsetHeight - menu.clientHeight
  }, [open, id, current])

  function onKeyDown(e: KeyboardEvent<HTMLButtonElement>) {
    if (e.key === 'Tab') { close(); return }
    if (e.ctrlKey || e.metaKey || e.nativeEvent.isComposing) return
    if (e.key === 'Escape' && open) close()
    else if (e.key === 'Enter' || e.key === ' ') open ? choose(items[current]) : show()
    else if (['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) {
      const direction = e.key === 'ArrowUp' || e.key === 'End' ? -1 : 1
      if (!open && e.key.startsWith('Arrow')) show()
      else {
        let next = e.key === 'Home' ? -1 : e.key === 'End' ? items.length : current
        do { next = (next + direction + items.length) % items.length } while (items[next].disabled)
        setIndex(next)
      }
    } else if (e.key.length === 1 && !e.altKey) {
      const now = Date.now()
      const text = (now - search.current.time < 600 ? search.current.text : '') + e.key.toLowerCase()
      search.current = { text, time: now }
      const match = items.findIndex(item => !item.disabled && item.label.toLowerCase().startsWith(text))
      if (match >= 0) setIndex(match)
    } else return
    e.preventDefault()
    e.stopPropagation()
  }

  const text = selected?.label ?? placeholder ?? label
  return <>
    <button type="button" ref={anchor} role="combobox" aria-label={label} aria-expanded={open}
      aria-controls={open ? id : undefined} aria-activedescendant={open ? `${id}-${current}` : undefined}
      aria-busy={selected?.running || undefined} data-running={selected?.running ? 'true' : undefined}
      className={`choice ${className}`} disabled={locked} title={title || `${label} · ${text}`}
      onClick={() => open ? close() : show()} onKeyDown={onKeyDown}>
      {(selected?.icon || icon) && <span className="choice-symbol">{selected?.icon || icon}</span>}
      <span className="choice-text">{prefix && <span>{prefix} · </span>}{text}</span>
      <IconChevron size={14} open={open} />
    </button>
    {open && createPortal(
      <div className="choice-popup" ref={popup} onMouseDown={e => e.preventDefault()} onClick={e => e.stopPropagation()}>
        <div className="choice-heading">{label}</div>
        <div role="listbox" id={id} aria-label={label}>
          {items.map((item, i) => <div key={item.value} id={`${id}-${i}`} role="option"
            aria-selected={item.value === value} aria-disabled={!!item.disabled}
            aria-busy={item.running || undefined} data-value={item.value} data-running={item.running ? 'true' : undefined}
            className={`choice-option${i === current ? ' focused' : ''}`} onClick={() => choose(item)}>
            {(item.icon || icon) && <span className="choice-symbol">{item.icon || icon}</span>}
            <div className="choice-copy"><div>{item.label}{item.badge && <small>{item.badge}</small>}</div>
              {item.hint && <span>{item.hint}</span>}
            </div>
            {item.value === value && <IconCheck size={16} />}
          </div>)}
        </div>
      </div>, anchor.current?.closest('dialog') ?? document.body)}
  </>
}
