import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Icon, type IconName } from './Icon'

export type MenuItem =
  | {
      label: string
      icon?: IconName
      onSelect: () => void
      disabled?: boolean
      danger?: boolean
      shortcut?: string
      hint?: string
    }
  | 'separator'

export interface MenuAnchor {
  x: number
  y: number
  /** For button menus: align the menu's right edge to x. */
  alignRight?: boolean
}

export function Menu({ anchor, items, onClose, label }: { anchor: MenuAnchor; items: MenuItem[]; onClose: () => void; label: string }) {
  const ref = useRef<HTMLDivElement>(null)
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null)
  const [active, setActive] = useState(() => items.findIndex((i) => i !== 'separator' && !i.disabled))
  const closeRef = useRef(onClose)
  closeRef.current = onClose

  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    const r = el.getBoundingClientRect()
    const vw = window.innerWidth
    const vh = window.innerHeight
    let left = anchor.alignRight ? anchor.x - r.width : anchor.x
    let top = anchor.y
    if (left + r.width > vw - 8) left = Math.max(8, vw - r.width - 8)
    if (left < 8) left = 8
    if (top + r.height > vh - 8) top = Math.max(8, anchor.y - r.height)
    setPos({ left, top })
    el.focus()
  }, [anchor.x, anchor.y, anchor.alignRight])

  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) closeRef.current()
    }
    const onBlur = () => closeRef.current()
    window.addEventListener('mousedown', onDown, true)
    window.addEventListener('blur', onBlur)
    window.addEventListener('resize', onBlur)
    return () => {
      window.removeEventListener('mousedown', onDown, true)
      window.removeEventListener('blur', onBlur)
      window.removeEventListener('resize', onBlur)
    }
  }, [])

  const enabled = items.map((i, idx) => (i !== 'separator' && !i.disabled ? idx : -1)).filter((i) => i >= 0)

  const step = (dir: 1 | -1) => {
    if (enabled.length === 0) return
    const cur = enabled.indexOf(active)
    const next = enabled[(cur + dir + enabled.length) % enabled.length]!
    setActive(next)
  }

  const choose = (idx: number) => {
    const item = items[idx]
    if (!item || item === 'separator' || item.disabled) return
    closeRef.current()
    // Let the menu unmount (and focus return) before running the action.
    queueMicrotask(item.onSelect)
  }

  return createPortal(
    <div
      ref={ref}
      className="menu"
      role="menu"
      aria-label={label}
      tabIndex={-1}
      style={{ left: pos?.left ?? anchor.x, top: pos?.top ?? anchor.y, visibility: pos ? 'visible' : 'hidden' }}
      aria-activedescendant={active >= 0 ? `menu-item-${active}` : undefined}
      onContextMenu={(e) => e.preventDefault()}
      onKeyDown={(e) => {
        e.stopPropagation()
        if (e.key === 'ArrowDown') {
          e.preventDefault()
          step(1)
        } else if (e.key === 'ArrowUp') {
          e.preventDefault()
          step(-1)
        } else if (e.key === 'Home') {
          e.preventDefault()
          setActive(enabled[0] ?? -1)
        } else if (e.key === 'End') {
          e.preventDefault()
          setActive(enabled[enabled.length - 1] ?? -1)
        } else if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault()
          choose(active)
        } else if (e.key === 'Escape' || e.key === 'Tab') {
          e.preventDefault()
          closeRef.current()
        }
      }}
    >
      {items.map((item, idx) =>
        item === 'separator' ? (
          <div key={`sep-${idx}`} className="menu-sep" role="separator" />
        ) : (
          <div
            key={item.label}
            id={`menu-item-${idx}`}
            role="menuitem"
            aria-disabled={item.disabled || undefined}
            className={`menu-item ${idx === active ? 'is-active' : ''} ${item.danger ? 'is-danger' : ''} ${item.disabled ? 'is-disabled' : ''}`}
            onMouseEnter={() => !item.disabled && setActive(idx)}
            onClick={() => choose(idx)}
            title={item.hint}
          >
            <span className="menu-icon">{item.icon && <Icon name={item.icon} size={16} />}</span>
            <span className="menu-label">{item.label}</span>
            {item.shortcut && <span className="menu-shortcut">{item.shortcut}</span>}
          </div>
        ),
      )}
    </div>,
    document.body,
  )
}

export function MenuButton({
  items,
  label,
  children,
  className = 'btn btn-secondary btn-m',
  disabled,
  tabIndex,
}: {
  items: MenuItem[]
  label: string
  children: ReactNode
  className?: string
  disabled?: boolean
  /** For a button inside a roving-focus widget (a tree row): -1 off the active row. */
  tabIndex?: number
}) {
  const btn = useRef<HTMLButtonElement>(null)
  const [anchor, setAnchor] = useState<MenuAnchor | null>(null)
  return (
    <>
      <button
        ref={btn}
        type="button"
        className={className}
        aria-haspopup="menu"
        aria-expanded={!!anchor}
        aria-label={label}
        disabled={disabled}
        tabIndex={tabIndex}
        onClick={() => {
          if (anchor) return setAnchor(null)
          const r = btn.current!.getBoundingClientRect()
          setAnchor({ x: r.right, y: r.bottom + 4, alignRight: true })
        }}
      >
        {children}
      </button>
      {anchor && (
        <Menu
          anchor={anchor}
          items={items}
          label={label}
          onClose={() => {
            setAnchor(null)
            btn.current?.focus()
          }}
        />
      )}
    </>
  )
}
