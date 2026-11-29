import { useEffect, useId, useRef, useState, type DragEvent, type KeyboardEvent } from 'react'
import { NavLink } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { api, coverUrl, previewThumbUrl } from '../api/client'
import { keys } from '../api/queries'
import type { DriveNode, NodeWithPath } from '../api/types'
import { useNodeActions } from '../lib/actions'
import { collectDrop, dragHasFiles } from '../lib/dnd'
import { dropEffectFor, dropMode, endNodeDrag, isNodeDrag, judgeNodeDrop, nodeDrag, type DropMode, type DropVerdict } from '../lib/dragmove'
import { nudgeId, pinnable, pinParentName, pinPlace, reorderIds, sharedNames, usePinActions, usePinList, type PinnedNode } from '../lib/pins'
import { useUploader } from '../lib/uploads'
import { Icon } from './Icon'
import { Menu, type MenuAnchor } from './Menu'
import { toast } from './Toast'
import '../styles/pins.css'

/** Reordering within the section; never mistaken for files or a move. */
export const PIN_DRAG_TYPE = 'application/x-pock-pin'

const hasType = (e: DragEvent, t: string) => Array.from(e.dataTransfer?.types ?? []).includes(t)

type Over =
  | { kind: 'reorder'; before: boolean }
  | { kind: 'move' | 'files'; verdict: DropVerdict }

/**
 * "Pinned" in the sidebar: the person's own folder shortcuts. With none yet
 * it says how to pin (and takes a folder dropped on it); nothing at all where
 * the server has no pins.
 */
export function PinnedNav() {
  const pins = usePinList()
  const { reorder, unpin, pin, dropHidden } = usePinActions()
  const headId = useId()
  const listRef = useRef<HTMLUListElement>(null)
  const headRef = useRef<HTMLHeadingElement>(null)
  const dragging = useRef<string | null>(null)
  const [announce, setAnnounce] = useState('')
  const [menu, setMenu] = useState<{ anchor: MenuAnchor; node: PinnedNode } | null>(null)
  const overflow = useOverflowFade(listRef, pins.data?.items.length ?? 0)
  const data = pins.data
  if (!data) return null
  const { items, hidden } = data
  const ids = items.map((n) => n.id)
  const twins = sharedNames(items)

  // Reordering moves the DOM node, which can drop focus: put it back.
  const refocus = (id: string) =>
    requestAnimationFrame(() => {
      const li = [...(listRef.current?.querySelectorAll<HTMLElement>('[data-pin-id]') ?? [])].find((el) => el.dataset.pinId === id)
      li?.querySelector('a')?.focus()
    })

  const nudge = (n: DriveNode, delta: -1 | 1) => {
    const next = nudgeId(ids, n.id, delta)
    if (next.join() === ids.join()) return
    void reorder(next)
    setAnnounce(`${n.name} moved to position ${next.indexOf(n.id) + 1} of ${next.length}`)
    refocus(n.id)
  }

  // Unpinning removes the row focus was on: move focus to its neighbour first (or, for the last pin, to the section).
  const unpinHere = (n: DriveNode) => {
    const i = ids.indexOf(n.id)
    const neighbour = ids[i + 1] ?? ids[i - 1]
    const li = [...(listRef.current?.querySelectorAll<HTMLElement>('[data-pin-id]') ?? [])].find((el) => el.dataset.pinId === neighbour)
    const link = li?.querySelector<HTMLElement>('a')
    if (link) link.focus()
    else headRef.current?.focus()
    void unpin(n)
  }

  return (
    <section className="pins" aria-labelledby={headId}>
      <h2 className="nav-label" id={headId} ref={headRef} tabIndex={-1}>
        Pinned
      </h2>
      {items.length === 0 && hidden === 0 ? (
        <EmptyPins onPin={(list) => list.forEach((n) => void pin(n))} />
      ) : (
        <ul className={`pins-list ${overflow ? 'is-overflowing' : ''}`} ref={listRef}>
          {items.map((n) => (
            <PinnedItem
              key={n.id}
              node={n}
              parent={twins.has(n.name.toLocaleLowerCase()) ? pinParentName(n) : null}
              onNudge={(d) => nudge(n, d)}
              onMenu={(anchor) => setMenu({ anchor, node: n })}
              onUnpin={() => unpinHere(n)}
              dragging={dragging}
              onReorder={(draggedId, beforeId) => {
                const next = reorderIds(ids, draggedId, beforeId)
                if (next.join() !== ids.join()) void reorder(next)
              }}
            />
          ))}
        </ul>
      )}
      {hidden > 0 && <HiddenPins count={hidden} onRemove={() => void dropHidden()} />}
      <span className="sr-only" role="status">
        {announce}
      </span>
      {menu && (
        <Menu
          anchor={menu.anchor}
          label={`Actions for ${menu.node.name}`}
          onClose={() => setMenu(null)}
          items={[
            { label: 'Move up', icon: 'chevron-up', onSelect: () => nudge(menu.node, -1), disabled: ids[0] === menu.node.id, shortcut: 'Alt ↑' },
            { label: 'Move down', icon: 'chevron-down', onSelect: () => nudge(menu.node, 1), disabled: ids[ids.length - 1] === menu.node.id, shortcut: 'Alt ↓' },
            'separator',
            { label: 'Unpin from sidebar', icon: 'pin-filled', onSelect: () => unpinHere(menu.node), shortcut: 'Shift P' },
          ]}
        />
      )}
    </section>
  )
}

/** Fade the bottom edge while the list scrolls past it, so a cut-off list doesn't look finished. */
function useOverflowFade(ref: { current: HTMLElement | null }, count: number) {
  const [on, setOn] = useState(false)
  useEffect(() => {
    const el = ref.current
    if (!el) return
    const check = () => setOn(el.scrollHeight - el.scrollTop - el.clientHeight > 1)
    check()
    el.addEventListener('scroll', check, { passive: true })
    const ro = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(check)
    ro?.observe(el)
    return () => {
      el.removeEventListener('scroll', check)
      ro?.disconnect()
    }
  }, [ref, count])
  return on
}

/** No pins yet: how to make one. A folder dragged here is pinned. */
function EmptyPins({ onPin }: { onPin: (nodes: DriveNode[]) => void }) {
  const [over, setOver] = useState<boolean | null>(null)
  const pinnableDrag = () => {
    const items = nodeDrag.get()
    return !!items?.length && items.every((n) => pinnable(n))
  }
  const onOver = (e: DragEvent) => {
    if (!isNodeDrag(e)) return
    const ok = pinnableDrag()
    e.preventDefault()
    e.stopPropagation()
    e.dataTransfer.dropEffect = ok ? 'link' : 'none'
    setOver(ok)
  }
  return (
    <p
      className={`pins-empty ${over === true ? 'is-drop' : over === false ? 'is-refused' : ''}`}
      onDragEnter={onOver}
      onDragOver={onOver}
      onDragLeave={() => setOver(null)}
      onDrop={(e) => {
        if (!isNodeDrag(e)) return
        e.preventDefault()
        e.stopPropagation()
        setOver(null)
        const items = nodeDrag.get()
        endNodeDrag()
        if (items?.length && items.every((n) => pinnable(n))) onPin([...items])
        else toast('Only folders can be pinned.', { tone: 'danger' })
      }}
    >
      {over === false ? 'Only folders can be pinned' : over ? 'Drop to pin' : 'Right-click a folder › Pin to sidebar, or drag one here.'}
    </p>
  )
}

/** "2 pinned folders are unavailable · Remove", with a second step: removing them can't be undone. */
function HiddenPins({ count, onRemove }: { count: number; onRemove: () => void }) {
  const [confirming, setConfirming] = useState(false)
  const what = count === 1 ? '1 pinned folder is unavailable' : `${count} pinned folders are unavailable`
  const them = count === 1 ? 'it' : 'them'
  return (
    <div className="pins-hidden" role="group" aria-label="Unavailable pins">
      <span title="In the trash, or no longer shared with you. They come back if that changes.">{what}</span>
      {confirming ? (
        <>
          <span className="pins-hidden-q"> Remove {them} for good?</span>
          <button type="button" className="link-btn" onClick={onRemove} aria-label={`Yes, remove ${count === 1 ? '1 unavailable pin' : `${count} unavailable pins`}`}>
            Remove
          </button>
          <button type="button" className="link-btn" onClick={() => setConfirming(false)}>
            Keep
          </button>
        </>
      ) : (
        <button
          type="button"
          className="link-btn"
          onClick={() => setConfirming(true)}
          aria-label={`Remove ${count === 1 ? '1 unavailable pin' : `${count} unavailable pins`}…`}
        >
          Remove
        </button>
      )}
    </div>
  )
}

/** The pin's picture: the folder's cover, else its thumbnail.png stand-in, else the folder (or lock) icon. */
export function PinIcon({ node: n }: { node: PinnedNode }) {
  const [failed, setFailed] = useState<string | null>(null)
  const src =
    n.cover_id && failed !== n.cover_id
      ? { key: n.cover_id, url: coverUrl(n) }
      : n.thumbnail_from && failed !== n.thumbnail_from.version_id
        ? { key: n.thumbnail_from.version_id, url: previewThumbUrl(n.thumbnail_from) }
        : null
  if (src) {
    return (
      <span className="pin-cover">
        <img src={src.url} alt="" width={18} height={18} loading="lazy" decoding="async" draggable={false} onError={() => setFailed(src.key)} />
      </span>
    )
  }
  return <Icon name={n.restricted ? 'lock' : 'folder'} size={17} />
}

function PinnedItem({
  node: n,
  parent,
  onNudge,
  onMenu,
  onUnpin,
  onReorder,
  dragging,
}: {
  node: PinnedNode
  /** Shown after the name when another pin has the same name. */
  parent: string | null
  onNudge: (delta: -1 | 1) => void
  onMenu: (anchor: MenuAnchor) => void
  onUnpin: () => void
  onReorder: (draggedId: string, beforeId: string | null) => void
  dragging: { current: string | null }
}) {
  const qc = useQueryClient()
  const actions = useNodeActions()
  const { upload } = useUploader()
  const [over, setOver] = useState<Over | null>(null)
  const ref = useRef<HTMLLIElement>(null)

  // A move ended elsewhere (dropped on the list, Esc): no stale highlight here.
  useEffect(() => nodeDrag.subscribe(() => !nodeDrag.get() && setOver((o) => (o?.kind === 'move' ? null : o))), [])

  /** Move, or with Alt held, make shortcuts here. */
  const moveVerdict = (dmode: DropMode): DropVerdict | null => {
    const items = nodeDrag.get()
    if (!items) return null
    const cached = qc.getQueryData<NodeWithPath>(keys.node(n.id))
    // The cycle check needs the pinned folder's path; the pin carries it (else fetch it once). The server checks anyway.
    if (!cached && !n.path) void qc.prefetchQuery({ queryKey: keys.node(n.id), queryFn: () => api.node(n.id) })
    const path = cached?.path ?? n.path
    const ancestors = path?.flatMap((s) => (s.id ? [s.id] : [])) ?? (n.parent_id ? [n.parent_id] : [])
    return judgeNodeDrop(items, { id: n.id, name: n.name, can: n.can, ancestors }, dmode)
  }

  const onOver = (e: DragEvent) => {
    let next: Over | null = null
    if (hasType(e, PIN_DRAG_TYPE)) {
      const r = ref.current!.getBoundingClientRect()
      next = dragging.current && dragging.current !== n.id ? { kind: 'reorder', before: e.clientY < r.top + r.height / 2 } : null
      e.dataTransfer.dropEffect = next ? 'move' : 'none'
    } else if (isNodeDrag(e)) {
      const dmode = dropMode(e)
      const verdict = moveVerdict(dmode)
      next = verdict && { kind: 'move', verdict }
      e.dataTransfer.dropEffect = verdict ? dropEffectFor(dmode, verdict) : 'none'
    } else if (dragHasFiles(e)) {
      const verdict: DropVerdict = n.can.upload ? { ok: true, label: `Upload to ${n.name}` } : { ok: false, reason: `You can’t upload to ${n.name}` }
      next = { kind: 'files', verdict }
      e.dataTransfer.dropEffect = verdict.ok ? 'copy' : 'none'
    } else return
    e.preventDefault()
    // Keep the main list's upload overlay out of it.
    e.stopPropagation()
    setOver((o) => (JSON.stringify(o) === JSON.stringify(next) ? o : next))
  }

  const onDrop = (e: DragEvent) => {
    const o = over
    setOver(null)
    e.preventDefault()
    e.stopPropagation()
    if (hasType(e, PIN_DRAG_TYPE)) {
      const id = dragging.current
      dragging.current = null
      if (!id || id === n.id || o?.kind !== 'reorder') return
      const after = ref.current?.nextElementSibling as HTMLElement | null
      onReorder(id, o.before ? n.id : (after?.dataset.pinId ?? null))
    } else if (isNodeDrag(e)) {
      const items = nodeDrag.get()
      const dmode = dropMode(e)
      const verdict = moveVerdict(dmode)
      endNodeDrag()
      if (!items || !verdict?.ok) return
      if (dmode === 'shortcut') void actions.shortcut([...items], { id: n.id, name: n.name })
      else void actions.move([...items], { id: n.id, name: n.name })
    } else if (dragHasFiles(e) && n.can.upload) {
      // Must read the DataTransfer synchronously, inside the event.
      void collectDrop(e.dataTransfer).then((r) => upload({ id: n.id, name: n.name }, r))
    }
  }

  const menuAt = () => {
    const r = ref.current!.getBoundingClientRect()
    onMenu({ x: r.left + 24, y: r.bottom })
  }

  const onKeyDown = (e: KeyboardEvent) => {
    if ((e.key === 'F10' && e.shiftKey) || e.key === 'ContextMenu') {
      e.preventDefault()
      menuAt()
      return
    }
    if (e.key === 'P' && e.shiftKey && !e.altKey && !e.metaKey && !e.ctrlKey) {
      e.preventDefault()
      onUnpin()
      return
    }
    if (!e.altKey || (e.key !== 'ArrowUp' && e.key !== 'ArrowDown')) return
    e.preventDefault()
    onNudge(e.key === 'ArrowUp' ? -1 : 1)
  }

  const state = over?.kind === 'reorder' ? (over.before ? 'is-before' : 'is-after') : over ? (over.verdict.ok ? 'is-drop' : 'is-refused') : ''
  const hint = over && over.kind !== 'reorder' ? (over.verdict.ok ? over.verdict.label : over.verdict.reason) : null

  return (
    <li
      ref={ref}
      data-pin-id={n.id}
      className={`pin ${state}`}
      onDragEnter={onOver}
      onDragOver={onOver}
      onDragLeave={(e) => {
        if (!ref.current?.contains(e.relatedTarget as Node | null)) setOver(null)
      }}
      onDrop={onDrop}
    >
      <NavLink
        to={`/f/${n.id}`}
        className={({ isActive }) => `nav-item ${isActive ? 'is-active' : ''}`}
        title={pinPlace(n)}
        aria-keyshortcuts="Alt+ArrowUp Alt+ArrowDown Shift+P"
        draggable
        onDragStart={(e) => {
          dragging.current = n.id
          e.dataTransfer.effectAllowed = 'move'
          e.dataTransfer.setData(PIN_DRAG_TYPE, n.id)
        }}
        onDragEnd={() => {
          dragging.current = null
          setOver(null)
        }}
        onKeyDown={onKeyDown}
        onContextMenu={(e) => {
          e.preventDefault()
          onMenu({ x: e.clientX, y: e.clientY })
        }}
      >
        <PinIcon node={n} />
        <span>
          <bdi>{n.name}</bdi>
          {parent && (
            <span className="pin-parent">
              <span aria-hidden="true"> · </span>
              <span className="sr-only">, in </span>
              {parent}
            </span>
          )}
        </span>
      </NavLink>
      {/* Touch has no right-click: the menu (move, unpin) is a button too. */}
      <button type="button" className="pin-more" aria-label={`Actions for ${n.name}`} aria-haspopup="menu" onClick={menuAt} tabIndex={-1}>
        {/* The dots are strokes: a heavier one reads at this size. */}
        <Icon name="more" size={16} strokeWidth={3} />
      </button>
      {hint && (
        <span className="pin-hint" aria-hidden="true">
          {hint}
        </span>
      )}
    </li>
  )
}
