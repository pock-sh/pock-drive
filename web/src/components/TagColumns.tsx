import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type RefObject } from 'react'
import { createPortal } from 'react-dom'
import type { DriveNode, Tag } from '../api/types'
import { formatCount } from '../lib/format'
import { GROUP_LIMIT, MAX_COLUMNS, groupByTag, propertyNames, readColumns, readGroupBy, valuesOf, writeColumns, writeGroupBy, type TagGroup } from '../lib/tagview'
import { Icon } from './Icon'
import { MenuButton, type MenuItem } from './Menu'
import { PropName } from './Tags'

// The controls and cells for tag columns and grouping. Pages own the
// choice (remembered per folder, or stored on a saved search); the list and
// the board only show it.

/** What a page hands the list for tag columns and grouping. */
export interface TagViewControls {
  columns: string[]
  onColumns: (next: string[]) => void
  /** '' when not grouped. */
  groupBy: string
  onGroupBy: (name: string) => void
  /** Sorting by a tag column. */
  sort?: TagSort
  /** Where the board looks up values nobody here has yet (its empty columns). */
  folderId?: string
}

export interface TagSort {
  /** The property sorted by; null when a built-in column sorts. */
  name: string | null
  order: 'asc' | 'desc'
  onChange: (name: string) => void
  /** Why a sort works the way it does (a ranked search sorts only what's loaded). */
  note?: string
}

/** Columns and group-by remembered per folder (or for search) in this browser. */
export function useRememberedView(scope: string) {
  const [columns, setColumns] = useState(() => readColumns(scope))
  const [groupBy, setGroupBy] = useState(() => readGroupBy(scope))
  const first = useRef(scope)
  useEffect(() => {
    if (first.current === scope) return
    first.current = scope
    setColumns(readColumns(scope))
    setGroupBy(readGroupBy(scope))
  }, [scope])
  return {
    columns,
    groupBy,
    setColumns: (next: string[]) => {
      setColumns(next)
      writeColumns(scope, next)
    },
    setGroupBy: (name: string) => {
      setGroupBy(name)
      writeGroupBy(scope, name)
    },
  }
}

/**
 * Grouping over a listing: pages are loaded on until GROUP_LIMIT nodes (the
 * spec's "Decisions" 1), and the sections are built from at most that many.
 * While grouped this is the only thing that loads pages: the list's own
 * end-of-list loading is off (its caller passes no `hasMore`), or scrolling
 * to the end would fetch pages nobody sees. After a failed page it stops
 * until Retry, so a refusal isn't asked again and again.
 */
export function useTagLayout(o: {
  nodes: DriveNode[]
  columns: string[]
  groupBy: string
  hasMore?: boolean
  loadingMore?: boolean
  /** The last page failed (`isFetchNextPageError`). */
  loadError?: boolean
  onLoadMore?: () => void
}) {
  const { nodes, groupBy, hasMore, loadingMore, loadError, onLoadMore } = o
  const grouped = !!groupBy
  const more = useRef(onLoadMore)
  more.current = onLoadMore
  useEffect(() => {
    if (grouped && hasMore && !loadingMore && !loadError && nodes.length < GROUP_LIMIT) more.current?.()
  }, [grouped, hasMore, loadingMore, loadError, nodes.length])
  const shown = useMemo(() => (grouped && nodes.length > GROUP_LIMIT ? nodes.slice(0, GROUP_LIMIT) : nodes), [grouped, nodes])
  const groups = useMemo(() => (grouped ? groupByTag(shown, groupBy).filter((g) => g.nodes.length > 0) : null), [grouped, shown, groupBy])
  const ordered = useMemo(() => (groups ? groups.flatMap((g) => g.nodes) : nodes), [groups, nodes])
  // The list's sections (stable, so the list doesn't re-measure on every render).
  const listGroups = useMemo(() => groups?.map((g) => ({ key: g.key, value: g.value, count: g.nodes.length })), [groups])
  // What the picker and the menu offer: properties on these nodes, plus what is already chosen.
  const available = useMemo(() => {
    const names = new Set(propertyNames(nodes))
    for (const c of o.columns) names.add(c)
    if (groupBy) names.add(groupBy)
    return [...names].sort()
  }, [nodes, o.columns, groupBy])
  const limited = grouped && (nodes.length > GROUP_LIMIT || (nodes.length >= GROUP_LIMIT && !!hasMore))
  const error = grouped && !!hasMore && !!loadError && nodes.length < GROUP_LIMIT
  const loading = grouped && !!hasMore && !error && nodes.length < GROUP_LIMIT
  const note = { loading, limited, error, onRetry: onLoadMore }
  return { groups, listGroups, nodes: ordered, shown, available, note }
}

/** "Showing the first 1,000" when grouping stopped loading there; "Couldn’t load more · Retry" after a failed page. */
export function GroupLimitNote({ loading, limited, error, onRetry }: { loading?: boolean; limited?: boolean; error?: boolean; onRetry?: () => void }) {
  if (error) {
    return (
      <p className="tv-note is-error" role="alert">
        <Icon name="alert" size={14} aria-hidden="true" />
        <span>Couldn’t load more</span>
        <span aria-hidden="true">·</span>
        <button type="button" className="link-btn" onClick={onRetry}>
          Retry
        </button>
      </p>
    )
  }
  if (!loading && !limited) return null
  return (
    <p className="tv-note" role="status">
      <Icon name="info" size={14} aria-hidden="true" />
      {limited ? `Showing the first ${formatCount(GROUP_LIMIT)}. Add a filter to see the rest grouped.` : 'Loading everything to group it…'}
    </p>
  )
}

export function leafOf(name: string) {
  return name.slice(name.lastIndexOf('.') + 1)
}

/** A small chip for a value (not a link: it sits in rows and cards that select and drag). */
export function ValueChip({ tag, withName }: { tag: Pick<Tag, 'name' | 'value' | 'inherited_from'>; withName?: boolean }) {
  return (
    <span className={`tag-chip tv-chip ${tag.inherited_from ? 'is-quiet' : ''}`} title={chipTitle(tag)}>
      <span className="tag-chip-text">
        {tag.inherited_from && <Icon name="folder" size={10} strokeWidth={1.9} className="tag-from" aria-hidden="true" />}
        {withName && (
          <>
            <span className="tag-path">{leafOf(tag.name)}</span>
            <span className="tag-sep" aria-hidden="true" />
          </>
        )}
        <span className="tag-val">{tag.value}</span>
      </span>
    </span>
  )
}

function chipTitle(t: Pick<Tag, 'name' | 'value' | 'inherited_from'>) {
  const base = `${t.name}: ${t.value}`
  if (!t.inherited_from) return base
  return `${base}, from ${t.inherited_from.name ? t.inherited_from.name : 'a folder above'}`
}

/** One tag column's cell: the value, muted when it comes from a folder; several values as chips with "+n". */
export function TagCell({ node, name }: { node: DriveNode; name: string }) {
  const vals = valuesOf(node, name)
  if (vals.length === 0) return <span className="tv-none">—</span>
  const inherited = !!vals[0]!.inherited_from
  if (vals.length === 1) {
    const v = vals[0]!
    return (
      <span className={`tv-val ${inherited ? 'is-inherited' : ''}`} title={chipTitle(v)}>
        {v.value}
      </span>
    )
  }
  const extra = vals.length - 2
  return (
    <span className="tv-chips" title={vals.map((v) => v.value).join(', ')}>
      {vals.slice(0, 2).map((v) => (
        <ValueChip key={v.tag} tag={v} />
      ))}
      {extra > 0 && <span className="tv-more">+{extra}</span>}
    </span>
  )
}

/** A group's heading: the value as a chip (or "No value"), and how many are in it. */
export function GroupHeading({ group }: { group: Pick<TagGroup, 'value' | 'tag'> & { count: number } }) {
  return (
    <>
      {group.value === null ? (
        <span className="tv-novalue">No value</span>
      ) : (
        <span className="tag-chip tv-chip tv-group-chip">
          <span className="tag-chip-text">
            <span className="tag-val">{group.value}</span>
          </span>
        </span>
      )}
      <span className="tv-count">
        {formatCount(group.count)}
        <span className="sr-only">{group.count === 1 ? ' item' : ' items'}</span>
      </span>
    </>
  )
}

// --- group by -----------------------------------------------------------------------

export function GroupByButton({ available, value, onChange }: { available: string[]; value: string; onChange: (name: string) => void }) {
  const items: MenuItem[] = [
    { label: 'No grouping', icon: value ? undefined : 'check', onSelect: () => onChange('') },
    ...(available.length ? (['separator'] as MenuItem[]) : []),
    ...available.map((name) => ({ label: name, icon: name === value ? ('check' as const) : undefined, onSelect: () => onChange(name) })),
  ]
  const none = available.length === 0 && !value
  return (
    <span title={none ? 'No properties to group by here' : value ? `Grouped by ${value}` : 'Group by a property'}>
      <MenuButton items={items} label={value ? `Group by: ${value}` : 'Group by'} className={`btn btn-secondary btn-m tv-group-btn ${value ? 'is-on' : ''}`} disabled={none}>
        <Icon name="group" size={17} />
        <span>{value ? leafOf(value) : 'Group'}</span>
      </MenuButton>
    </span>
  )
}

// --- the column picker -----------------------------------------------------------------

/**
 * A small menu in the list's header: a find field and a checkbox per
 * property present in the listing. Ticked columns appear in the order they
 * were ticked.
 */
export function ColumnPicker({ available, chosen, onChange }: { available: string[]; chosen: string[]; onChange: (next: string[]) => void }) {
  const btn = useRef<HTMLButtonElement>(null)
  const [at, setAt] = useState<{ right: number; top: number } | null>(null)
  const open = !!at
  const id = useId()
  const toggle = () => {
    if (at) return setAt(null)
    const r = btn.current!.getBoundingClientRect()
    setAt({ right: Math.max(8, window.innerWidth - r.right), top: r.bottom + 4 })
  }
  const close = () => {
    setAt(null)
    btn.current?.focus()
  }
  return (
    <>
      <button
        ref={btn}
        type="button"
        className={`tv-colbtn ${chosen.length ? 'is-on' : ''}`}
        aria-label={chosen.length ? `Columns (${chosen.length} tag ${chosen.length === 1 ? 'column' : 'columns'})` : 'Columns'}
        title="Tag columns"
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={(e) => {
          e.stopPropagation()
          toggle()
        }}
        onPointerDown={(e) => e.stopPropagation()}
      >
        <Icon name="columns" size={15} />
      </button>
      {at && <PickerSheet id={id} at={at} available={available} chosen={chosen} onChange={onChange} onClose={close} anchor={btn} />}
    </>
  )
}

function PickerSheet({
  id,
  at,
  available,
  chosen,
  onChange,
  onClose,
  anchor,
}: {
  id: string
  at: { right: number; top: number }
  available: string[]
  chosen: string[]
  onChange: (next: string[]) => void
  onClose: () => void
  anchor: RefObject<HTMLButtonElement | null>
}) {
  const ref = useRef<HTMLDivElement>(null)
  const find = useRef<HTMLInputElement>(null)
  const [q, setQ] = useState('')
  const [top, setTop] = useState(at.top)
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  useLayoutEffect(() => {
    find.current?.focus()
    const el = ref.current
    if (el && at.top + el.offsetHeight > window.innerHeight - 8) setTop(Math.max(8, window.innerHeight - el.offsetHeight - 8))
  }, [at.top])
  useEffect(() => {
    const onDown = (e: MouseEvent) => {
      const t = e.target as Node
      if (ref.current?.contains(t) || anchor.current?.contains(t)) return
      closeRef.current()
    }
    window.addEventListener('mousedown', onDown, true)
    return () => window.removeEventListener('mousedown', onDown, true)
  }, [anchor])
  const needle = q.trim().toLowerCase()
  const shown = needle ? available.filter((n) => n.includes(needle)) : available
  const full = chosen.length >= MAX_COLUMNS
  const onKey = (e: ReactKeyboardEvent) => {
    e.stopPropagation()
    if (e.key !== 'Escape') return
    e.preventDefault()
    if (q && e.target === find.current) setQ('')
    else closeRef.current()
  }
  return createPortal(
    <div
      ref={ref}
      id={id}
      className="tv-picker"
      role="dialog"
      aria-label="Tag columns"
      style={{ right: at.right, top }}
      onKeyDown={onKey}
      // A portal still bubbles through React: the list under it mustn't see these as clicks on it.
      onClick={(e) => e.stopPropagation()}
      onPointerDown={(e) => e.stopPropagation()}
      onMouseDown={(e) => e.stopPropagation()}
      onContextMenu={(e) => e.stopPropagation()}
    >
      <div className="tv-picker-head">
        <span>Tag columns</span>
        {chosen.length > 0 && (
          <button type="button" className="link-btn" onClick={() => onChange([])}>
            Clear
          </button>
        )}
      </div>
      <div className="tv-picker-find">
        <Icon name="search" size={14} aria-hidden="true" />
        <input ref={find} type="search" aria-label="Find a property" placeholder="Find a property" value={q} onChange={(e) => setQ(e.target.value)} />
      </div>
      {available.length === 0 ? (
        <p className="tv-picker-empty">No properties on these items yet. Tag them with a value (like status:draft) to show it here.</p>
      ) : shown.length === 0 ? (
        <p className="tv-picker-empty">No property matches “{q.trim()}”</p>
      ) : (
        <ul className="tv-picker-list">
          {shown.map((name) => {
            const on = chosen.includes(name)
            return (
              <li key={name}>
                <label className={`tv-picker-row ${!on && full ? 'is-disabled' : ''}`} title={!on && full ? `Up to ${MAX_COLUMNS} columns` : name}>
                  <input type="checkbox" checked={on} disabled={!on && full} onChange={() => onChange(on ? chosen.filter((c) => c !== name) : [...chosen, name])} />
                  <span className="tv-picker-name">
                    <PropName name={name} />
                  </span>
                </label>
              </li>
            )
          })}
        </ul>
      )}
      {full && <p className="tv-picker-foot">Up to {MAX_COLUMNS} columns. Untick one to add another.</p>}
    </div>,
    document.body,
  )
}
