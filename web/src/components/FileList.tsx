import {
  createContext,
  forwardRef,
  memo,
  useContext,
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type DragEvent as ReactDragEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from 'react'
import { defaultRangeExtractor, useVirtualizer, type Range } from '@tanstack/react-virtual'
import { coverUrl, previewThumbUrl, thumbnailUrl, type SortKey, type SortOrder } from '../api/client'
import type { DriveNode, PreviewRef } from '../api/types'
import { beginNodeDrag, dragSet, endNodeDrag } from '../lib/dragmove'
import { formatBytes, formatDate, formatDateTime, formatRelative, plural, splitName, validateName } from '../lib/format'
import { hasMod } from '../lib/keys'
import { MARQUEE_THRESHOLD, autoScrollSpeed, hitTest, marqueeSelect, rectFrom, startsMarquee, type ListGeometry, type Point, type Rect } from '../lib/marquee'
import { clearSelection, clickSelect, moveFocus, selectAll, type Selection } from '../lib/selection'
import { isBroken, resolveNode } from '../lib/shortcuts'
import { STATE_LABEL, generatedSize, rowStateText } from '../lib/generated'
import { FileIcon, ShortcutBadge } from './FileIcon'
import { IndexDot } from './IndexStatus'
import { ArchiveBadge } from './Archive'
import { GeneratedBar, GeneratedRowInfo, GeneratedStateText } from './Generated'
import { ManagedTag } from './Managed'
import { ManagedFolderMark } from './ManagedFolder'
import { Icon } from './Icon'
import { GroupHeading, TagCell, leafOf, type TagSort } from './TagColumns'
import { numericColumns } from '../lib/tagview'
import { dropRefusal } from '../lib/dnd'

export type Column = 'modified' | 'modifiedBy' | 'size' | 'trashed'
export type ViewMode = 'list' | 'grid'

export interface FileListHandle {
  focus(): void
  scrollToId(id: string): void
  rowRect(id: string): DOMRect | null
}

export interface FileListProps {
  nodes: DriveNode[]
  view: ViewMode
  selection: Selection
  onSelectionChange: (s: Selection) => void
  columns: Column[]
  sort?: { key: SortKey; order: SortOrder; onChange: (key: SortKey) => void }
  renamingId?: string | null
  onRename?: (node: DriveNode, name: string) => void
  onRenameCancel?: () => void
  onOpen: (node: DriveNode) => void
  /** Without it the browser's own menu shows (a list with no actions of its own). */
  onContextMenu?: (pos: { x: number; y: number }, node: DriveNode | null) => void
  /** Keys the list doesn't handle itself (Enter, Delete, F2, Space…). */
  onKey?: (e: ReactKeyboardEvent, focused: DriveNode | null) => void
  onEndReached?: () => void
  hasMore?: boolean
  loadingMore?: boolean
  label: string
  dropTargetId?: string | null
  /** A folder under a move drag that won't take it (shown as refused). */
  refusedId?: string | null
  /** Rows can be dragged onto folders to move them. */
  canDrag?: boolean
  /** Rendered instead of rows when there are no nodes. */
  empty?: ReactNode
  /** Where a file's thumbnail comes from (default: the drive's thumbnail endpoint). */
  thumbnailFor?: (node: DriveNode) => string
  /** Tag property names shown as columns after the built-in ones. */
  tagColumns?: string[]
  /** Sorting by a tag column (the built-in sort steps aside while it's on). */
  tagSort?: TagSort
  /** The column picker, at the end of the header. */
  columnPicker?: ReactNode
  /**
   * Sections (list view): consecutive runs of `nodes`, each under a sticky
   * heading. `nodes` must already be in group order.
   */
  groups?: ListGroup[]
}

export interface ListGroup {
  key: string
  value: string | null
  count: number
}

const ThumbSource = createContext<(node: DriveNode) => string>(thumbnailUrl)

interface MarqueeDrag {
  start: Point
  client: Point
  base: Selection
  additive: boolean
  active: boolean
  hitKey: string
  raf: number
  cleanup: () => void
}

const ROW_H = 40
const HEAD_H = 32
const GROUP_H = 38
const TAG_W = '140px'
const TAG_NUM_W = '96px'
const CARD_MIN = 168
const CARD_H = 206
const GAP = 14

const COL_LABEL: Record<Column, string> = { modified: 'Modified', modifiedBy: 'Modified by', size: 'Size', trashed: 'Trashed' }
const COL_WIDTH: Record<Column, string> = { modified: '136px', modifiedBy: '168px', size: '92px', trashed: '136px' }
const COL_SORT: Partial<Record<Column, SortKey>> = { modified: 'updated', size: 'size' }

export const FileList = forwardRef<FileListHandle, FileListProps>(function FileList(props, ref) {
  const { nodes, view, selection, columns, sort, label, empty } = props
  const scrollRef = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)
  const [kbd, setKbd] = useState(false)
  // Grouped by a property with several values, a node is listed once per value:
  // the copies are one node for selection, which works on the unique ids.
  const ids = useMemo(() => uniqueIds(nodes), [nodes])
  // Where each node is first listed.
  const index = useMemo(() => {
    const m = new Map<string, number>()
    nodes.forEach((n, i) => m.has(n.id) || m.set(n.id, i))
    return m
  }, [nodes])

  // Latest props for stable row callbacks (rows are memoized).
  const latest = useRef(props)
  latest.current = props

  useLayoutEffect(() => {
    const el = scrollRef.current
    if (!el) return
    setWidth(el.clientWidth)
    const ro = new ResizeObserver(() => setWidth(el.clientWidth))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  const cols = view === 'grid' ? Math.max(1, Math.floor((Math.max(0, width - 2 * 20) + GAP) / (CARD_MIN + GAP))) : 1
  const tagColumns = props.tagColumns ?? NONE
  const numeric = useMemo(() => numericColumns(nodes, tagColumns), [tagColumns, nodes])
  // Grouped (list only): a heading row before each run of nodes.
  const groups = view === 'list' ? props.groups : undefined
  const sections = useMemo(() => (groups ? sectionRows(groups) : null), [groups])
  const sectionsRef = useRef(sections)
  sectionsRef.current = sections
  const stuck = useRef(-1)
  const rowCount = view === 'grid' ? Math.ceil(nodes.length / cols) : sections ? sections.items.length : nodes.length
  const rowSize = view === 'grid' ? CARD_H + GAP : ROW_H

  const virtualizer = useVirtualizer({
    count: rowCount,
    getScrollElement: () => scrollRef.current,
    estimateSize: (i) => (sectionsRef.current?.items[i]?.kind === 'group' ? GROUP_H : rowSize),
    overscan: view === 'grid' ? 3 : 14,
    paddingStart: view === 'grid' ? 16 : 0,
    paddingEnd: 24,
    // The sticky header sits above the rows inside the same scroller.
    scrollMargin: view === 'list' ? HEAD_H : 0,
    scrollPaddingStart: view === 'list' ? HEAD_H + (sections ? GROUP_H : 0) : 0,
    // The heading of the section at the top stays rendered, to stick there.
    rangeExtractor: useCallback((range: Range) => {
      const s = sectionsRef.current
      if (!s) return defaultRangeExtractor(range)
      let active = -1
      for (const h of s.heads) {
        if (h > range.startIndex) break
        active = h
      }
      stuck.current = active
      const out = defaultRangeExtractor(range)
      return active >= 0 && !out.includes(active) ? [active, ...out] : out
    }, []),
  })

  useEffect(() => {
    virtualizer.measure()
  }, [rowSize, cols, sections, virtualizer])

  const scrollToIndex = useCallback(
    (i: number) => {
      if (i < 0) return
      virtualizer.scrollToIndex(view === 'grid' ? Math.floor(i / cols) : (sections?.rowOf[i] ?? i), { align: 'auto' })
    },
    [virtualizer, view, cols, sections],
  )

  useImperativeHandle(
    ref,
    () => ({
      focus: () => scrollRef.current?.focus({ preventScroll: true }),
      scrollToId: (id) => {
        const i = index.get(id)
        if (i !== undefined) scrollToIndex(i)
      },
      rowRect: (id) => document.getElementById(rowDomId(id))?.getBoundingClientRect() ?? null,
    }),
    [index, scrollToIndex],
  )

  // Infinite loading: ask for more when the viewport nears the end.
  const vItems = virtualizer.getVirtualItems()
  const lastIndex = vItems.length ? vItems[vItems.length - 1]!.index : -1
  useEffect(() => {
    const p = latest.current
    if (p.hasMore && !p.loadingMore && lastIndex >= rowCount - (view === 'grid' ? 6 : 60)) p.onEndReached?.()
  }, [lastIndex, rowCount, view, props.hasMore, props.loadingMore])

  // --- marquee (rubber-band) selection -------------------------------------
  // Hits come from the layout maths, so rows scrolled out of the DOM count too.
  const [band, setBand] = useState<Rect | null>(null)
  const marquee = useRef<MarqueeDrag | null>(null)
  const suppressClick = useRef(false)
  const geometry: ListGeometry =
    view === 'list'
      ? { view: 'list', top: HEAD_H, rowH: ROW_H, inset: 12, width }
      : { view: 'grid', top: 16, cols, width, padX: 20, gap: GAP, cardH: CARD_H }
  const geom = useRef({ geometry, contentH: 0 })
  geom.current = { geometry, contentH: (view === 'list' ? HEAD_H : 0) + virtualizer.getTotalSize() }

  const toContent = (el: HTMLElement, p: Point): Point => {
    const r = el.getBoundingClientRect()
    return { x: p.x - r.left - el.clientLeft + el.scrollLeft, y: p.y - r.top - el.clientTop + el.scrollTop }
  }

  const updateMarquee = () => {
    const m = marquee.current
    const el = scrollRef.current
    if (!m?.active || !el) return
    const cur = toContent(el, m.client)
    const { geometry: g, contentH } = geom.current
    // Clamp the drawn band to the content, or it would grow the scroll area under itself.
    const raw = rectFrom(m.start, cur)
    const rect = {
      left: Math.max(0, raw.left),
      top: Math.max(0, raw.top),
      right: Math.min(el.clientWidth, raw.right),
      bottom: Math.min(Math.max(contentH, el.clientHeight), raw.bottom),
    }
    setBand(rect)
    const p = latest.current
    const hits = hitTest(rect, g, p.nodes.length)
    const key = hits.join(',')
    if (key === m.hitKey) return
    m.hitKey = key
    p.onSelectionChange(marqueeSelect(m.base, uniqueIds(p.nodes), hits, m.additive))
  }

  const endMarquee = (cancel: boolean) => {
    const m = marquee.current
    if (!m) return
    marquee.current = null
    m.cleanup()
    cancelAnimationFrame(m.raf)
    if (m.active) {
      setBand(null)
      if (cancel) latest.current.onSelectionChange(m.base)
      // The click that ends a drag mustn't then clear the selection.
      suppressClick.current = true
      setTimeout(() => (suppressClick.current = false), 0)
    }
  }

  const tick = () => {
    const m = marquee.current
    const el = scrollRef.current
    if (!m?.active || !el) return
    const r = el.getBoundingClientRect()
    const speed = autoScrollSpeed(m.client.y, r.top + (geom.current.geometry.view === 'list' ? HEAD_H : 0), r.top + el.clientHeight)
    if (speed !== 0) {
      const before = el.scrollTop
      el.scrollTop = before + speed
      if (el.scrollTop !== before) updateMarquee()
    }
    m.raf = requestAnimationFrame(tick)
  }

  const startMarquee = (e: ReactPointerEvent<HTMLDivElement>) => {
    const el = scrollRef.current
    if (!el || e.button !== 0 || e.pointerType === 'touch') return
    const target = e.target as Element
    // Sections break the even rows the band's hit test counts on.
    if (!startsMarquee(target) || target.closest('.fl-head') || sectionsRef.current) return
    // Not on the scrollbar.
    const r = el.getBoundingClientRect()
    if (e.clientX - r.left >= el.clientLeft + el.clientWidth || e.clientY - r.top >= el.clientTop + el.clientHeight) return
    endMarquee(false)
    const client = { x: e.clientX, y: e.clientY }
    const onMove = (ev: PointerEvent) => {
      const m = marquee.current
      if (!m) return
      m.client = { x: ev.clientX, y: ev.clientY }
      if (!m.active) {
        const start = m.start
        const now = toContent(el, m.client)
        if (Math.hypot(now.x - start.x, now.y - start.y) < MARQUEE_THRESHOLD) return
        m.active = true
        setKbd(false)
        window.getSelection()?.removeAllRanges()
        el.focus({ preventScroll: true })
        m.raf = requestAnimationFrame(tick)
      }
      updateMarquee()
    }
    const onUp = () => endMarquee(false)
    const onKey = (ev: KeyboardEvent) => {
      if (ev.key !== 'Escape' || !marquee.current?.active) return
      ev.preventDefault()
      ev.stopPropagation()
      endMarquee(true)
    }
    const noSelect = (ev: Event) => ev.preventDefault()
    const onScroll = () => updateMarquee()
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
    window.addEventListener('keydown', onKey, true)
    document.addEventListener('selectstart', noSelect)
    el.addEventListener('scroll', onScroll)
    marquee.current = {
      start: toContent(el, client),
      client,
      base: latest.current.selection,
      additive: e.shiftKey || hasMod(e),
      active: false,
      hitKey: '',
      raf: 0,
      cleanup: () => {
        window.removeEventListener('pointermove', onMove)
        window.removeEventListener('pointerup', onUp)
        window.removeEventListener('pointercancel', onUp)
        window.removeEventListener('keydown', onKey, true)
        document.removeEventListener('selectstart', noSelect)
        el.removeEventListener('scroll', onScroll)
      },
    }
  }
  useEffect(() => () => endMarquee(false), []) // eslint-disable-line react-hooks/exhaustive-deps

  const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.target !== e.currentTarget) return // inline rename input etc.
    const p = latest.current
    setKbd(true)
    const mod = { shift: e.shiftKey, toggle: hasMod(e) }
    const focused = selection.focus ? (nodes[index.get(selection.focus) ?? -1] ?? null) : null
    const pageRows = Math.max(1, Math.floor((scrollRef.current?.clientHeight ?? 400) / rowSize) - 1)
    let next: Selection | null = null
    switch (e.key) {
      case 'ArrowDown':
        if (hasMod(e)) break // cmd+↓ = open, handled by parent
        next = moveFocus(selection, ids, view === 'grid' ? cols : 1, mod)
        break
      case 'ArrowUp':
        if (hasMod(e)) break // cmd+↑ = parent folder
        next = moveFocus(selection, ids, view === 'grid' ? -cols : -1, mod)
        break
      case 'ArrowRight':
        if (view === 'grid') next = moveFocus(selection, ids, 1, mod)
        break
      case 'ArrowLeft':
        if (view === 'grid') next = moveFocus(selection, ids, -1, mod)
        break
      case 'Home':
        next = moveFocus(selection, ids, 0, { ...mod, to: 'start' })
        break
      case 'End':
        next = moveFocus(selection, ids, 0, { ...mod, to: 'end' })
        break
      case 'PageDown':
        next = moveFocus(selection, ids, pageRows * cols, mod)
        break
      case 'PageUp':
        next = moveFocus(selection, ids, -pageRows * cols, mod)
        break
      case 'a':
      case 'A':
        if (hasMod(e) && !e.altKey) next = selectAll(ids, selection)
        break
      case 'Escape':
        if (selection.selected.size > 0) next = clearSelection(selection)
        break
    }
    if (next) {
      e.preventDefault()
      p.onSelectionChange(next)
      if (next.focus && next.focus !== selection.focus) scrollToIndex(index.get(next.focus) ?? -1)
      return
    }
    p.onKey?.(e, focused)
  }

  // Stable handlers shared by all rows.
  const handlers = useMemo<RowHandlers>(
    () => ({
      click(e, node) {
        const p = latest.current
        setKbd(false)
        if (pointerType.current === 'touch' && !e.shiftKey && !e.metaKey && !e.ctrlKey) {
          p.onSelectionChange(clickSelect(p.selection, uniqueIds(p.nodes), node.id))
          p.onOpen(node)
          return
        }
        p.onSelectionChange(clickSelect(p.selection, uniqueIds(p.nodes), node.id, { shift: e.shiftKey, toggle: hasMod(e) }))
      },
      doubleClick(node) {
        latest.current.onOpen(node)
      },
      contextMenu(e, node) {
        const p = latest.current
        if (!p.onContextMenu) return
        e.preventDefault()
        e.stopPropagation()
        if (!p.selection.selected.has(node.id)) {
          p.onSelectionChange(clickSelect(p.selection, uniqueIds(p.nodes), node.id))
        }
        p.onContextMenu({ x: e.clientX, y: e.clientY }, node)
      },
      rename(node, name) {
        latest.current.onRename?.(node, name)
        scrollRef.current?.focus({ preventScroll: true })
      },
      renameCancel() {
        latest.current.onRenameCancel?.()
        scrollRef.current?.focus({ preventScroll: true })
      },
      dragStart(e, node) {
        const p = latest.current
        if (!p.canDrag || p.renamingId) {
          e.preventDefault()
          return
        }
        // Like Finder: dragging an unselected item selects (and drags) just it.
        let sel = p.selection
        if (!sel.selected.has(node.id)) {
          sel = clickSelect(sel, uniqueIds(p.nodes), node.id)
          p.onSelectionChange(sel)
        }
        beginNodeDrag(e.dataTransfer, dragSet(sel, uniqueNodes(p.nodes), node.id))
      },
      dragEnd() {
        endNodeDrag()
      },
    }),
    [],
  )
  const pointerType = useRef<string>('mouse')

  const template = [
    'minmax(0, 1fr)',
    ...columns.map((c) => COL_WIDTH[c]),
    ...tagColumns.map((c) => (numeric.has(c) ? TAG_NUM_W : TAG_W)),
  ].join(' ')
  // Many tag columns scroll sideways rather than crush the name.
  const minWidth = tagColumns.length ? 300 + [...columns.map((c) => COL_WIDTH[c]), ...tagColumns.map((c) => (numeric.has(c) ? TAG_NUM_W : TAG_W))].reduce((s, w) => s + parseInt(w) + 16, 0) + 80 : undefined
  const tagSort = props.tagSort
  // While a tag column sorts, the built-in columns show no sort arrow.
  const builtIn = sort && tagSort?.name ? { ...sort, key: '' as SortKey } : sort
  const activeId = selection.focus && index.has(selection.focus) ? rowDomId(selection.focus) : undefined
  const now = useMinuteClock()

  return (
    <ThumbSource.Provider value={props.thumbnailFor ?? thumbnailUrl}>
    <div
      ref={scrollRef}
      className={`fl fl-${view}${view === 'list' && props.columnPicker ? ' has-pick' : ''}`}
      role="grid"
      aria-label={label}
      aria-multiselectable="true"
      aria-rowcount={view === 'list' ? rowCount + 1 : rowCount}
      aria-colcount={view === 'list' ? columns.length + tagColumns.length + 1 : cols}
      aria-activedescendant={activeId}
      tabIndex={0}
      data-primary-list=""
      data-kbd={kbd ? '' : undefined}
      style={{ '--fl-cols': template } as CSSProperties}
      onKeyDown={onKeyDown}
      onPointerDown={(e) => {
        pointerType.current = e.pointerType
        startMarquee(e)
      }}
      onMouseDown={() => setKbd(false)}
      onClick={(e) => {
        if (suppressClick.current) {
          suppressClick.current = false
          return
        }
        if (!(e.target as HTMLElement).closest('[data-row]')) props.onSelectionChange(clearSelection(selection))
      }}
      onContextMenu={(e) => {
        if (!props.onContextMenu || (e.target as HTMLElement).closest('[data-row]')) return
        e.preventDefault()
        props.onSelectionChange(clearSelection(selection))
        props.onContextMenu({ x: e.clientX, y: e.clientY }, null)
      }}
    >
      {view === 'list' && (
        <div className="fl-head" role="row" aria-rowindex={1} style={{ minWidth }}>
          <HeaderCell label="Name" sortKey="name" sort={builtIn} first />
          {columns.map((c) => (
            <HeaderCell key={c} label={COL_LABEL[c]} sortKey={COL_SORT[c]} sort={builtIn} align={c === 'size' ? 'end' : 'start'} />
          ))}
          {tagColumns.map((c) => (
            <TagHeaderCell key={`tag:${c}`} name={c} sort={tagSort} align={numeric.has(c) ? 'end' : 'start'} />
          ))}
        </div>
      )}
      {/* Pinned to the header's right end in view (see .fl-pick-dock); it takes no column of its own. */}
      {view === 'list' && props.columnPicker && (
        <div className="fl-pick-dock">
          <div className="fl-pick">{props.columnPicker}</div>
        </div>
      )}
      {nodes.length === 0 && empty ? (
        <div className="fl-empty" role="row">
          <div role="gridcell">{empty}</div>
        </div>
      ) : (
        <div className="fl-body" style={{ height: virtualizer.getTotalSize(), minWidth }}>
          {vItems.map((vi) => {
            if (view === 'list') {
              const item = sections?.items[vi.index]
              if (item?.kind === 'group') {
                const g = groups![item.g]!
                const sticky = stuck.current === vi.index
                return (
                  <div
                    key={`group:${g.key}`}
                    role="row"
                    aria-rowindex={vi.index + 2}
                    className={`fl-group ${sticky ? 'is-stuck' : ''}`}
                    style={sticky ? { position: 'sticky', top: HEAD_H } : { transform: `translateY(${vi.start - HEAD_H}px)` }}
                  >
                    <div role="gridcell" aria-colspan={columns.length + tagColumns.length + 1} className="fl-group-cell">
                      <GroupHeading group={{ value: g.value, count: g.count }} />
                    </div>
                  </div>
                )
              }
              const at = item ? item.i : vi.index
              const n = nodes[at]!
              // A second listing of the same node (another of its values) needs its own key and DOM id.
              const copy = index.get(n.id) !== at
              return (
                <ListRow
                  key={copy ? `${n.id}\u0000${at}` : n.id}
                  domId={copy ? `${rowDomId(n.id)}-${at}` : undefined}
                  node={n}
                  rowIndex={vi.index + 2}
                  top={vi.start - HEAD_H}
                  columns={columns}
                  tagColumns={tagColumns}
                  numeric={numeric}
                  selected={selection.selected.has(n.id)}
                  focused={selection.focus === n.id}
                  renaming={props.renamingId === n.id}
                  dropTarget={props.dropTargetId === n.id}
                  refused={props.refusedId === n.id}
                  draggable={!!props.canDrag}
                  handlers={handlers}
                  now={now}
                />
              )
            }
            const start = vi.index * cols
            const rowNodes = nodes.slice(start, start + cols)
            return (
              <div
                key={vi.key}
                role="row"
                aria-rowindex={vi.index + 1}
                className="fl-grid-row"
                style={{ transform: `translateY(${vi.start}px)`, gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))` }}
              >
                {rowNodes.map((n) => (
                  <GridCard
                    key={n.id}
                    node={n}
                    selected={selection.selected.has(n.id)}
                    focused={selection.focus === n.id}
                    renaming={props.renamingId === n.id}
                    dropTarget={props.dropTargetId === n.id}
                    refused={props.refusedId === n.id}
                    draggable={!!props.canDrag}
                    handlers={handlers}
                  />
                ))}
              </div>
            )
          })}
        </div>
      )}
      {props.loadingMore && <div className="fl-more">Loading more…</div>}
      {band && (
        <div
          className="marquee"
          aria-hidden="true"
          style={{ transform: `translate(${band.left}px, ${band.top}px)`, width: band.right - band.left, height: band.bottom - band.top }}
        />
      )}
      {band && (
        <span className="sr-only" role="status">
          {plural(selection.selected.size, 'item')} selected
        </span>
      )}
    </div>
    </ThumbSource.Provider>
  )
})

/**
 * "Modified 5 min ago" needs a clock, but a fresh Date on every render would
 * defeat the rows' memo (every visible row re-rendered on each scroll frame).
 * A minute's resolution is all relative times show.
 */
function useMinuteClock() {
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    const t = setInterval(() => setNow(new Date()), 60_000)
    return () => clearInterval(t)
  }, [])
  return now
}

const NONE: string[] = []

function uniqueIds(nodes: readonly DriveNode[]): string[] {
  return [...new Set(nodes.map((n) => n.id))]
}

function uniqueNodes(nodes: readonly DriveNode[]): DriveNode[] {
  const seen = new Set<string>()
  return nodes.filter((n) => !seen.has(n.id) && !!seen.add(n.id))
}

type SectionItem = { kind: 'group'; g: number } | { kind: 'node'; i: number }

/** The list's rows when grouped: each group's heading, then its nodes. */
function sectionRows(groups: readonly ListGroup[]) {
  const items: SectionItem[] = []
  const rowOf: number[] = []
  const heads: number[] = []
  let i = 0
  groups.forEach((g, gi) => {
    heads.push(items.length)
    items.push({ kind: 'group', g: gi })
    for (let k = 0; k < g.count; k++, i++) {
      rowOf[i] = items.length
      items.push({ kind: 'node', i })
    }
  })
  return { items, rowOf, heads }
}

/** A tag column's header: its last name segment, sorting by the property on click. */
function TagHeaderCell({ name, sort, align }: { name: string; sort?: TagSort; align: 'start' | 'end' }) {
  const active = !!sort && sort.name === name
  const ariaSort = active ? (sort.order === 'asc' ? 'ascending' : 'descending') : undefined
  const title = [name, sort?.note].filter(Boolean).join(' · ')
  return (
    <div role="columnheader" aria-sort={ariaSort} className={`fl-th fl-th-tag ${align === 'end' ? 'is-end' : ''}`} title={title}>
      {sort ? (
        <button type="button" className={`fl-sort ${active ? 'is-active' : ''}`} onClick={() => sort.onChange(name)} tabIndex={-1} aria-label={`Sort by ${name}`}>
          <span className="fl-th-text">{leafOf(name)}</span>
          {active && <Icon name={sort.order === 'asc' ? 'chevron-up' : 'chevron-down'} size={13} strokeWidth={2} />}
        </button>
      ) : (
        <span className="fl-th-text">{leafOf(name)}</span>
      )}
    </div>
  )
}

export function rowDomId(id: string) {
  return `row-${id}`
}

function HeaderCell({
  label,
  sortKey,
  sort,
  align = 'start',
  first,
}: {
  label: string
  sortKey?: SortKey
  sort?: FileListProps['sort']
  align?: 'start' | 'end'
  first?: boolean
}) {
  const active = sort && sortKey && sort.key === sortKey
  const ariaSort = active ? (sort.order === 'asc' ? 'ascending' : 'descending') : undefined
  return (
    <div role="columnheader" aria-sort={ariaSort} className={`fl-th ${align === 'end' ? 'is-end' : ''} ${first ? 'is-first' : ''}`}>
      {sort && sortKey ? (
        <button type="button" className={`fl-sort ${active ? 'is-active' : ''}`} onClick={() => sort.onChange(sortKey)} tabIndex={-1}>
          <span>{label}</span>
          {active && <Icon name={sort.order === 'asc' ? 'chevron-up' : 'chevron-down'} size={13} strokeWidth={2} />}
        </button>
      ) : (
        <span>{label}</span>
      )}
    </div>
  )
}

interface RowHandlers {
  click(e: ReactMouseEvent, node: DriveNode): void
  doubleClick(node: DriveNode): void
  contextMenu(e: ReactMouseEvent, node: DriveNode): void
  rename(node: DriveNode, name: string): void
  renameCancel(): void
  dragStart(e: ReactDragEvent, node: DriveNode): void
  dragEnd(): void
}

/** Shared by list rows and grid cards: selection, drop-target and drag state. */
function rowProps(
  n: DriveNode,
  s: { selected: boolean; focused: boolean; dropTarget: boolean; refused: boolean; draggable: boolean; renaming: boolean; domId?: string },
  handlers: RowHandlers,
  base: string,
) {
  const broken = isBroken(n)
  return {
    id: s.domId ?? rowDomId(n.id),
    title: broken ? BROKEN_TIP : undefined,
    'aria-selected': s.selected,
    'data-row': '',
    'data-folder-id': n.kind === 'folder' && n.can.upload && !n.generated ? n.id : undefined,
    'data-folder-name': n.kind === 'folder' ? n.name : undefined,
    // Every folder can be hovered during a move, so refusals show too. Shortcuts never take drops,
    // and generated folders aren't a place to put anything: they aren't a target at all.
    'data-drop-folder': n.kind === 'folder' && !n.generated ? n.id : undefined,
    // Files dropped on a sealed or generated folder say why they can't go in.
    'data-drop-refusal': n.kind === 'folder' ? (dropRefusal(n) ?? undefined) : undefined,
    'data-shortcut': n.kind === 'shortcut' ? (broken ? 'broken' : '') : undefined,
    className: `${base} ${s.selected ? 'is-selected' : ''} ${s.focused ? 'is-focused' : ''} ${s.dropTarget ? 'is-drop' : ''} ${s.refused ? 'is-refused' : ''} ${broken ? 'is-broken' : ''}`,
    draggable: s.draggable && !s.renaming ? true : undefined,
    onClick: (e: ReactMouseEvent) => handlers.click(e, n),
    onDoubleClick: () => handlers.doubleClick(n),
    onContextMenu: (e: ReactMouseEvent) => handlers.contextMenu(e, n),
    onDragStart: s.draggable ? (e: ReactDragEvent) => handlers.dragStart(e, n) : undefined,
    onDragEnd: s.draggable ? () => handlers.dragEnd() : undefined,
  }
}

const BROKEN_TIP = 'Original is unavailable'

/** What a size cell says: a shortcut shows its file's size; folders and broken shortcuts have none. */
function sizeText(n: DriveNode) {
  if (n.generated) return generatedSize(n)
  const t = resolveNode(n)
  return !t || t.kind !== 'file' ? '—' : formatBytes(t.size)
}

/** The card caption under the name. */
function cardMeta(n: DriveNode) {
  if (n.generated) return n.kind === 'folder' ? 'Generated folder' : generatedSize(n)
  if (n.kind !== 'shortcut') return n.kind === 'folder' ? 'Folder' : formatBytes(n.size)
  const t = n.target
  if (!t) return 'Original unavailable'
  return t.kind === 'folder' ? 'Shortcut to folder' : `Shortcut · ${formatBytes(t.size)}`
}

function cardLabel(n: DriveNode) {
  if (n.generated) return `${n.name}, generated${n.generated.state === 'built' ? '' : `, ${STATE_LABEL[n.generated.state].toLowerCase()}`}`
  if (n.kind !== 'shortcut') return n.name
  return `${n.name}${shortcutNote(n)}`
}

function shortcutNote(n: DriveNode) {
  return isBroken(n) ? `, shortcut, ${BROKEN_TIP.toLowerCase()}` : ', shortcut'
}

/** Screen readers hear what the badge shows. */
function ShortcutNote({ node }: { node: DriveNode }) {
  if (node.kind !== 'shortcut') return null
  return <span className="sr-only">{shortcutNote(node)}</span>
}

/** The list row's icon: a small cover for folders that have one, else the type icon; shortcuts show their original's. */
function RowIcon({ node: n }: { node: DriveNode }) {
  const shown = resolveNode(n)
  const badge = n.kind === 'shortcut' ? (shown ? 'shortcut' : 'broken') : undefined
  const [failed, setFailed] = useState<string | null>(null)
  if (shown?.kind === 'folder' && shown.cover_id && failed !== shown.cover_id) {
    return (
      <span className="fl-cover">
        <img src={coverUrl(shown)} alt="" loading="lazy" decoding="async" draggable={false} onError={() => setFailed(shown.cover_id!)} />
        {badge && <ShortcutBadge size={9} />}
      </span>
    )
  }
  // A folder's thumbnail.png stands in for a cover.
  const standIn = shown?.kind === 'folder' ? shown.thumbnail_from : undefined
  if (standIn && failed !== standIn.version_id) {
    return (
      <span className="fl-cover">
        <img src={previewThumbUrl(standIn)} alt="" loading="lazy" decoding="async" draggable={false} onError={() => setFailed(standIn.version_id)} />
        {badge && <ShortcutBadge size={9} />}
      </span>
    )
  }
  const s = shown ?? n
  return <FileIcon kind={s.kind} mime={s.mime ?? ''} name={s.name} restricted={s.restricted} badge={badge} generated={!!n.generated} />
}

/**
 * A card's picture. Folders: their cover, else the mosaic of what's inside,
 * else the icon. Files: the thumbnail, else the icon. A shortcut shows its
 * original's picture with an arrow badge; a broken one, a dimmed icon.
 */
export function CardMedia({ node: n }: { node: DriveNode }) {
  const shown = resolveNode(n)
  const thumbSrc = useContext(ThumbSource)
  const [thumbFailed, setThumbFailed] = useState(false)
  const [coverFailed, setCoverFailed] = useState<string | null>(null)
  const badge = n.kind === 'shortcut' ? <ShortcutBadge broken={!shown} size={13} /> : null
  if (!shown) {
    return (
      <div className="card-media">
        <FileIcon kind={n.kind} mime={n.mime ?? ''} name={n.name} size={44} />
        {badge}
      </div>
    )
  }
  if (shown.kind === 'folder') {
    if (shown.cover_id && coverFailed !== shown.cover_id) {
      return (
        <div className="card-media has-cover">
          <img src={coverUrl(shown)} alt="" loading="lazy" decoding="async" draggable={false} onError={() => setCoverFailed(shown.cover_id!)} />
          {badge}
        </div>
      )
    }
    const standIn = shown.thumbnail_from
    if (standIn && coverFailed !== standIn.version_id) {
      return (
        <div className="card-media has-cover">
          <img src={previewThumbUrl(standIn)} alt="" loading="lazy" decoding="async" draggable={false} onError={() => setCoverFailed(standIn.version_id)} />
          {badge}
        </div>
      )
    }
    const preview = shown.preview ?? []
    if (preview.length > 0) return <FolderMosaic key={preview.map((p) => p.version_id).join()} preview={preview} restricted={shown.restricted} extra={badge} />
  }
  // A file without a preview of its own shows its folder's thumbnail.png.
  const standIn = shown.kind === 'file' && !shown.thumbnail ? shown.thumbnail_from : undefined
  const showThumb = shown.kind === 'file' && (shown.thumbnail || !!standIn) && !thumbFailed
  const g = n.generated
  return (
    <div className={`card-media ${showThumb ? 'has-thumb' : ''}`}>
      {showThumb ? (
        <img src={standIn ? previewThumbUrl(standIn) : thumbSrc(shown)} alt="" loading="lazy" decoding="async" draggable={false} onError={() => setThumbFailed(true)} />
      ) : (
        <FileIcon kind={shown.kind} mime={shown.mime ?? ''} name={shown.name} size={44} restricted={shown.restricted} generated={!!g} />
      )}
      {badge}
      {g && shown.kind === 'file' && <GeneratedBar g={g} className="card-gen-bar" />}
    </div>
  )
}

const ListRow = memo(function ListRow({
  node: n,
  domId,
  rowIndex,
  top,
  columns,
  tagColumns,
  numeric,
  selected,
  focused,
  renaming,
  dropTarget,
  refused,
  draggable,
  handlers,
  now,
}: {
  node: DriveNode
  /** A second listing of the node (grouped by one of its other values). */
  domId?: string
  rowIndex: number
  top: number
  columns: Column[]
  tagColumns: string[]
  numeric: ReadonlySet<string>
  selected: boolean
  focused: boolean
  renaming: boolean
  dropTarget: boolean
  refused: boolean
  draggable: boolean
  handlers: RowHandlers
  now: Date
}) {
  const by = n.updated_by?.name ?? n.created_by?.name ?? '—'
  return (
    <div
      role="row"
      aria-rowindex={rowIndex}
      {...rowProps(n, { selected, focused, dropTarget, refused, draggable, renaming, domId }, handlers, 'fl-row')}
      style={{ transform: `translateY(${top}px)` }}
    >
      <div role="gridcell" className={n.generated ? 'fl-cell fl-name has-gen' : 'fl-cell fl-name'}>
        <RowIcon node={n} />
        {renaming ? <RenameInput node={n} handlers={handlers} /> : <span className="fl-name-text">{n.name}</span>}
        {n.sealed && n.kind === 'folder' && <SealedMark />}
        {n.frozen_at && n.kind === 'folder' && <FrozenMark at={n.frozen_at} />}
        <ShortcutNote node={n} />
        {n.kind === 'file' && n.current_version && n.current_version.number > 1 && <span className="fl-ver" title={`Version ${n.current_version.number}`}>v{n.current_version.number}</span>}
        {n.managed && <ManagedTag managed={n.managed} />}
        {n.managed_tree?.root && n.kind === 'folder' && <ManagedFolderMark tree={n.managed_tree} />}
        <ArchiveBadge archive={n.archive} />
        <IndexDot node={n} />
        {n.generated && <GeneratedRowInfo g={n.generated} file={n.kind === 'file'} />}
      </div>
      {columns.map((c) => {
        switch (c) {
          case 'modified':
            return (
              <div key={c} role="gridcell" className="fl-cell fl-muted" title={formatDateTime(n.updated_at)}>
                {formatRelative(n.updated_at, now, { past: true })}
              </div>
            )
          case 'trashed':
            return (
              <div key={c} role="gridcell" className="fl-cell fl-muted" title={formatDateTime(n.trashed_at)}>
                {formatRelative(n.trashed_at, now, { past: true })}
              </div>
            )
          case 'modifiedBy':
            return (
              <div key={c} role="gridcell" className="fl-cell fl-muted fl-by">
                {by}
              </div>
            )
          case 'size':
            return (
              <div key={c} role="gridcell" className="fl-cell fl-muted fl-size">
                {sizeText(n)}
              </div>
            )
        }
      })}
      {tagColumns.map((c) => (
        <div key={`tag:${c}`} role="gridcell" className={`fl-cell fl-tag ${numeric.has(c) ? 'is-num' : ''}`}>
          <TagCell node={n} name={c} />
        </div>
      ))}
    </div>
  )
})

const GridCard = memo(function GridCard({
  node: n,
  selected,
  focused,
  renaming,
  dropTarget,
  refused,
  draggable,
  handlers,
}: {
  node: DriveNode
  selected: boolean
  focused: boolean
  renaming: boolean
  dropTarget: boolean
  refused: boolean
  draggable: boolean
  handlers: RowHandlers
}) {
  return (
    <div role="gridcell" aria-label={cardLabel(n)} {...rowProps(n, { selected, focused, dropTarget, refused, draggable, renaming }, handlers, 'card')}>
      <CardMedia node={n} />
      <div className="card-text">
        {renaming ? <RenameInput node={n} handlers={handlers} /> : <span className="card-name">{n.name}</span>}
        <span className="card-meta">
          {n.sealed && n.kind === 'folder' && <SealedMark />}
          {n.frozen_at && n.kind === 'folder' && <FrozenMark at={n.frozen_at} />}
          {n.generated && n.kind === 'file' && rowStateText(n.generated) ? <GeneratedStateText g={n.generated} /> : cardMeta(n)}
          {n.managed && <ManagedTag managed={n.managed} />}
        {n.managed_tree?.root && n.kind === 'folder' && <ManagedFolderMark tree={n.managed_tree} />}
          <ArchiveBadge archive={n.archive} />
          <IndexDot node={n} />
        </span>
      </div>
    </div>
  )
})

/**
 * A folder tile showing what's inside: 1 thumbnail fills it, 2 split it,
 * 3 are one big and two small, 4 a 2×2 grid. Thumbnails that fail drop out;
 * none left falls back to the folder icon.
 */
export function FolderMosaic({ preview, restricted, extra }: { preview: readonly PreviewRef[]; restricted?: boolean; extra?: ReactNode }) {
  const [failed, setFailed] = useState<ReadonlySet<string>>(() => new Set())
  const tiles = preview.filter((p) => !failed.has(p.id)).slice(0, 4)
  if (tiles.length === 0) {
    return (
      <div className="card-media">
        <FileIcon kind="folder" mime="" name="" size={44} restricted={restricted} />
        {extra}
      </div>
    )
  }
  return (
    <div className={`card-media mosaic mosaic-${tiles.length}`} data-tiles={tiles.length}>
      {tiles.map((p) => (
        <img
          key={p.id}
          src={previewThumbUrl(p)}
          alt=""
          loading="lazy"
          decoding="async"
          draggable={false}
          onError={() => setFailed((s) => new Set(s).add(p.id))}
        />
      ))}
      <span className="mosaic-badge" aria-hidden="true">
        <Icon name={restricted ? 'lock' : 'folder'} size={13} strokeWidth={1.8} />
      </span>
      {extra}
    </div>
  )
}

function RenameInput({ node, handlers }: { node: DriveNode; handlers: RowHandlers }) {
  const ref = useRef<HTMLInputElement>(null)
  const [value, setValue] = useState(node.name)
  const [error, setError] = useState<string | null>(null)
  const done = useRef(false)

  useLayoutEffect(() => {
    const el = ref.current
    if (!el) return
    el.focus()
    // Select the name without the extension, like Finder.
    const base = node.kind === 'file' ? splitName(node.name)[0].length : node.name.length
    el.setSelectionRange(0, base)
  }, [node.kind, node.name])

  const commit = () => {
    if (done.current) return
    const v = value.trim()
    if (v === node.name || !v) {
      done.current = true
      handlers.renameCancel()
      return
    }
    const err = (false && Boolean(node.id) ? ((_s: string) => null) : validateName)(v)
    if (err) {
      setError(err)
      return
    }
    done.current = true
    handlers.rename(node, v)
  }

  return (
    <span className="rename">
      <input
        ref={ref}
        className="rename-input"
        value={value}
        aria-label={`Rename ${node.name}`}
        aria-invalid={!!error}
        onChange={(e) => {
          setValue(e.target.value)
          setError(null)
        }}
        onClick={(e) => e.stopPropagation()}
        onDoubleClick={(e) => e.stopPropagation()}
        onKeyDown={(e) => {
          e.stopPropagation()
          if (e.key === 'Enter') {
            e.preventDefault()
            commit()
          } else if (e.key === 'Escape') {
            e.preventDefault()
            done.current = true
            handlers.renameCancel()
          }
        }}
        onBlur={commit}
      />
      {error && (
        <span className="rename-error" role="alert">
          {error}
        </span>
      )}
    </span>
  )
}

function SealedMark() {
  return <span className="muted" title="Sealed folder" aria-label="Sealed folder"><Icon name="lock" size={13} /></span>
}

/** A folder with a transform freeze: its generated files stay as they were then. */
function FrozenMark({ at }: { at: string }) {
  const label = `Frozen ${formatDate(at)}`
  return <span className="muted" title={label} aria-label={label}><Icon name="clock" size={13} /></span>
}
