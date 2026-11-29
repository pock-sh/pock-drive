import { Fragment, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { keepPreviousData, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { api, errorMessage } from '../api/client'
import { keys } from '../api/queries'
import type { DriveNode, Tag, TagHint, TagsIn, TagSource } from '../api/types'
import { useDebounced } from '../lib/debounce'
import { countText, formatDateTime, plural } from '../lib/format'
import { clipBounds, placeList, type Placement } from '../lib/placement'
import { formatTag, goTrim, groupByNamespace, isTagError, parseTag, tagHref, type TagRef } from '../lib/tags'
import { Dialog } from './Dialog'
import { Icon } from './Icon'
import { toast } from './Toast'
import { Button } from './ui'

// Tags on files and folders: compact chips where the namespace is quiet and the leaf (or the
// value) is what you read; an add-a-tag field that works like a command
// field; and a dialog that tags a whole selection at once.

const SOURCE_LABEL: Record<TagSource, string> = {
  person: 'Person',
  model: 'AI model',
  integration: 'Integration',
  auto: 'Automatic',
}

type ChipTag = TagRef & Partial<Pick<Tag, 'tag' | 'source' | 'set_by' | 'at' | 'inherited_from'>>

function fromLabel(t: ChipTag): string | null {
  if (!t.inherited_from) return null
  return t.inherited_from.name ? `From ${t.inherited_from.name}` : 'From a folder above'
}

/** "From CBUS · Set by Ada · Person · 11 Nov 2026, 09:00" */
export function tagTitle(t: ChipTag): string {
  const parts = [
    fromLabel(t),
    t.set_by?.name ? `Set by ${t.set_by.name}` : null,
    t.source ? (SOURCE_LABEL[t.source] ?? t.source) : null,
    t.at ? formatDateTime(t.at) : null,
  ]
  return parts.filter(Boolean).join(' · ')
}

function refOf(tag: string): TagRef {
  const r = parseTag(tag)
  return isTagError(r) ? { name: tag } : r
}

/**
 * The words of a tag: the path muted, the leaf (a label) or the value (a
 * property) strong. `bare` leaves out the top-level namespace where a group
 * heading already says it.
 */
function TagText({ tag, bare }: { tag: TagRef; bare?: boolean }) {
  const segs = tag.name.split('.')
  const prop = tag.value !== undefined && tag.value !== ''
  // Under a "status" heading, status:review reads as just "review".
  const shown = bare && (segs.length > 1 || prop) ? segs.slice(1) : segs
  const path = prop ? shown : shown.slice(0, -1)
  return (
    <>
      {path.length > 0 && (
        <span className="tag-path">
          {path.join(' › ')}
          {!prop && ' ›'}
        </span>
      )}
      {prop ? (
        <>
          {path.length > 0 && (
            <>
              <span className="tag-sep" aria-hidden="true" />
              <span className="sr-only">:</span>
            </>
          )}
          <span className="tag-val">{tag.value}</span>
        </>
      ) : (
        <span className="tag-leaf">{shown[shown.length - 1]}</span>
      )}
    </>
  )
}

/** A property's name, "model › width": the path quiet, the last segment in `leafClassName`. */
export function PropName({ name, leafClassName = 'tv-leaf' }: { name: string; leafClassName?: string }) {
  const segs = name.split('.')
  return (
    <>
      {segs.length > 1 && <span className="tag-path">{segs.slice(0, -1).join(' › ')} ›</span>}
      <span className={leafClassName}>{segs[segs.length - 1]}</span>
    </>
  )
}

/** One tag. Clicking it opens the drive filtered by it; inherited ones are quieter and can't be removed here. */
export function TagChip({ tag, onRemove, muted, bare, folderId }: { tag: ChipTag; onRemove?: () => void; muted?: boolean; bare?: boolean; folderId?: string }) {
  const canonical = tag.tag ?? formatTag(tag)
  const from = fromLabel(tag)
  const quiet = muted || !!tag.inherited_from
  return (
    <span className={`tag-chip${quiet ? ' is-quiet' : ''}`} title={tagTitle(tag) || undefined}>
      <Link className="tag-chip-link" to={tagHref(canonical, folderId)} aria-label={from ? `${canonical}, ${from.toLowerCase()}` : canonical}>
        {tag.inherited_from && <Icon name="folder" size={11} strokeWidth={1.9} className="tag-from" aria-hidden="true" />}
        <TagText tag={tag} bare={bare} />
      </Link>
      {onRemove && (
        <button type="button" className="tag-x" aria-label={`Remove tag ${canonical}`} title="Remove" onClick={onRemove}>
          <Icon name="x" size={11} strokeWidth={2} />
        </button>
      )}
    </span>
  )
}

type Option = { tag: string; count?: number; more?: boolean; isNew?: boolean }

const HINT_REASON: Record<string, string> = {
  similar_name: 'A tag with a name like this is already in use.',
  similar_value: 'A value like this is already in use.',
  label_or_property: 'This is already in use the other way round (as a label or with a value).',
}

/** "Did you mean …?" for each new tag the server thinks resembles one in use; one click swaps. */
function DidYouMean({ hints, onSwap, onDismiss }: { hints: TagHint[]; onSwap: (from: string, to: string) => void; onDismiss?: () => void }) {
  return (
    <div className="tag-hints">
      {hints.map((h) => (
        <div key={h.tag} className="tag-hint" title={HINT_REASON[h.reason]}>
          <Icon name="info" size={14} />
          <span>Did you mean</span>
          {h.did_you_mean.map((alt, i) => (
            <span key={alt} className="tag-hint-alt">
              {i > 0 && <span className="tag-hint-or">or</span>}
              <button type="button" className="tag-hint-swap" onClick={() => onSwap(h.tag, alt)} aria-label={`Use ${alt} instead of ${h.tag}`}>
                {alt}
              </button>
            </span>
          ))}
          <span>?</span>
          {onDismiss && (
            <button type="button" className="tag-hint-keep" onClick={onDismiss}>
              Keep “{h.tag}”
            </button>
          )}
        </div>
      ))}
    </div>
  )
}

/**
 * The add-a-tag field. While typing a name it lists names in use with their
 * counts; after a colon, that name's values. Arrows move, Enter adds, Tab
 * completes, Escape closes. `hints` (from the server's answer to the last
 * add) show as "Did you mean …?" under it.
 */
export function TagInput({
  onAdd,
  folderId,
  exclude,
  hints,
  onSwap,
  onDismissHints,
  label = 'Add a tag',
  autoFocus,
  onFocus,
}: {
  onAdd: (tag: string) => void | Promise<unknown>
  folderId?: string
  /** Tags already there: not offered again. */
  exclude?: readonly string[]
  hints?: TagHint[]
  onSwap?: (from: string, to: string) => void
  onDismissHints?: () => void
  label?: string
  autoFocus?: boolean
  /** The field took focus: someone is about to add a tag. */
  onFocus?: () => void
}) {
  const uid = useId()
  const listId = `${uid}-list`
  const [text, setText] = useState('')
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(0)
  const [error, setError] = useState<string | null>(null)
  const [pending, setPending] = useState(false)
  const typed = useDebounced(text, 150)
  // What the field says right now, for writes that finish after more typing.
  const live = useRef(text)
  live.current = text

  const colon = typed.indexOf(':')
  const valueName = colon >= 0 ? typed.slice(0, colon).trim().toLowerCase() : ''
  const valueQ = colon >= 0 ? typed.slice(colon + 1).trim() : ''
  const nameQ = colon < 0 ? typed.trim().toLowerCase() : ''
  const valueNameOk = colon >= 0 && !isTagError(parseTag(valueName))

  const names = useQuery({
    queryKey: keys.tagSearch(nameQ, folderId),
    queryFn: ({ signal }) => api.tagSearch(nameQ, folderId, signal),
    enabled: nameQ.length > 0,
    staleTime: 30_000,
    placeholderData: keepPreviousData,
  })
  const values = useQuery({
    queryKey: keys.tagValues(valueName, valueQ, folderId),
    queryFn: ({ signal }) => api.tagValues(valueName, valueQ || undefined, folderId, signal),
    enabled: valueNameOk,
    staleTime: 30_000,
    placeholderData: keepPreviousData,
  })

  // Server rows only answer what the field says now: never the previous
  // term's (debounce not caught up, or placeholder data), or Enter would
  // add a stale row instead of what was typed.
  const fresh = goTrim(typed) === goTrim(text)
  const options = useMemo<Option[]>(() => {
    if (!goTrim(text)) return []
    const have = new Set((exclude ?? []).map((t) => t.toLowerCase()))
    const found: Option[] = !fresh
      ? []
      : colon >= 0
        ? valueNameOk && !values.isPlaceholderData
          ? (values.data?.values ?? []).map((v) => ({ tag: `${valueName}:${v.value}`, count: v.count, more: v.more }))
          : []
        : nameQ && !names.isPlaceholderData
          ? (names.data ?? []).map((m) => ({ tag: m.tag, count: m.count, more: m.more }))
          : []
    const out = found.filter((o) => !have.has(o.tag.toLowerCase()))
    const parsed = parseTag(text)
    if (!isTagError(parsed)) {
      const t = formatTag(parsed)
      if (!have.has(t.toLowerCase()) && !out.some((o) => o.tag.toLowerCase() === t.toLowerCase())) out.push({ tag: t, isNew: true })
    }
    return out
  }, [text, exclude, fresh, colon, valueNameOk, values.data, values.isPlaceholderData, valueName, nameQ, names.data, names.isPlaceholderData])

  // The lookup for what is typed hasn't answered yet (the debounce, or the
  // request). Until it does the list holds a quiet "Looking…" row where the
  // names in use will go, so "New tag" sits at the bottom from the start
  // instead of showing first and being pushed down when they arrive.
  const lookup = colon >= 0 ? (valueNameOk ? values : null) : names
  const waiting = !!goTrim(text) && (!fresh || (lookup !== null && !lookup.isError && (lookup.isPending || lookup.isPlaceholderData)))

  // A new set of rows starts at the top.
  useEffect(() => setActive(0), [options.length])

  const shown = open && options.length > 0
  const optId = (i: number) => `${uid}-opt-${i}`
  const fieldRef = useRef<HTMLDivElement>(null)
  const listRef = useRef<HTMLUListElement>(null)

  // Keep the active row in view by scrolling the list only: scrollIntoView
  // would also scroll the details panel, just far enough for that one row.
  useEffect(() => {
    const list = listRef.current
    const opt = shown ? document.getElementById(optId(active)) : null
    if (!list || !opt) return
    const top = opt.offsetTop
    const bottom = top + opt.offsetHeight
    if (top < list.scrollTop) list.scrollTop = top - 4
    else if (bottom > list.scrollTop + list.clientHeight) list.scrollTop = bottom - list.clientHeight + 4
    // optId only depends on uid
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [shown, active])

  // Where the list goes (lib/placement.ts). Each time it opens or its rows
  // change it is laid out below the field, measured, then placed: below,
  // flipped above, or below with the scroll container moved to make room.
  // Both steps run before paint, so nothing jumps.
  const [place, setPlace] = useState<Placement | null>(null)
  const rowsKey = `${waiting ? '…\n' : ''}${options.map((o) => (o.isNew ? '+' : '') + o.tag).join('\n')}`
  useLayoutEffect(() => setPlace(null), [shown, rowsKey])
  useLayoutEffect(() => {
    const field = fieldRef.current
    const list = listRef.current
    if (!shown || place || !field || !list) return
    const { box, scroller } = clipBounds(field)
    const f = field.getBoundingClientRect()
    const p = placeList({ top: f.top, bottom: f.bottom }, box, list.scrollHeight + 2, { gap: 6 })
    setPlace(p)
    const el = scroller ?? document.scrollingElement
    if (p.scroll && el && typeof el.scrollBy === 'function') el.scrollBy({ top: p.scroll })
  }, [shown, place, rowsKey])
  useEffect(() => {
    if (!shown) return
    const again = () => setPlace(null)
    window.addEventListener('resize', again)
    return () => window.removeEventListener('resize', again)
  }, [shown])

  // The text stays until the write lands; a refusal (a namespace rule, say)
  // keeps it and says why under the field.
  const choose = async (tag: string) => {
    const at = live.current
    setOpen(false)
    setError(null)
    setPending(true)
    try {
      await onAdd(tag)
      setText((cur) => (cur === at ? '' : cur))
    } catch (e) {
      setError(errorMessage(e))
    } finally {
      setPending(false)
    }
  }

  const onKeyDown = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    switch (e.key) {
      case 'ArrowDown':
        e.preventDefault()
        if (!shown) {
          setOpen(true)
          setActive(0)
        } else setActive((a) => Math.min(options.length - 1, a + 1))
        break
      case 'ArrowUp':
        e.preventDefault()
        setActive((a) => Math.max(0, a - 1))
        break
      case 'Enter': {
        // An IME is still composing: Enter picks the characters, not a tag.
        if (e.nativeEvent.isComposing) return
        e.preventDefault()
        if (pending) return
        const o = shown ? options[active] : undefined
        if (o) return void choose(o.tag)
        if (!goTrim(text)) return
        const parsed = parseTag(text)
        if (isTagError(parsed)) setError(parsed.error.charAt(0).toUpperCase() + parsed.error.slice(1) + '.')
        else void choose(formatTag(parsed))
        break
      }
      case 'Tab': {
        const o = shown ? options[active] : undefined
        if (o && !o.isNew && o.tag !== text) {
          e.preventDefault()
          setText(o.tag)
        }
        break
      }
      case 'Escape':
        // Close the list first; a dialog around us only closes on the next Escape.
        if (shown) {
          e.preventDefault()
          e.stopPropagation()
          setOpen(false)
        } else if (text) {
          e.preventDefault()
          e.stopPropagation()
          setText('')
          setError(null)
        }
        break
    }
  }

  return (
    <div className="tag-input">
      <div className="tag-field" ref={fieldRef}>
        <Icon name="tag" size={14} aria-hidden="true" />
        <input
          className="input"
          role="combobox"
          aria-label={label}
          aria-expanded={shown}
          aria-controls={shown ? listId : undefined}
          aria-autocomplete="list"
          aria-activedescendant={shown && options[active] ? optId(active) : undefined}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? `${uid}-err` : undefined}
          placeholder="Add a tag, or name:value"
          autoComplete="off"
          spellCheck={false}
          autoFocus={autoFocus}
          data-autofocus={autoFocus || undefined}
          value={text}
          onChange={(e) => {
            setText(e.target.value)
            setActive(0)
            setOpen(true)
            setError(null)
          }}
          onKeyDown={onKeyDown}
          onBlur={() => setOpen(false)}
          onFocus={() => {
            if (text) setOpen(true)
            onFocus?.()
          }}
        />
      </div>
      {shown && (
        <ul
          ref={listRef}
          className={`tag-opts${place?.side === 'above' ? ' is-above' : ''}`}
          style={place ? { maxHeight: place.maxHeight } : undefined}
          role="listbox"
          id={listId}
          aria-label={colon >= 0 ? `Values of ${valueName}` : 'Tags in use'}
          aria-busy={waiting || undefined}
        >
          {options.map((o, i) => (
            <Fragment key={`${o.isNew ? 'new:' : ''}${o.tag}`}>
              {o.isNew && waiting && (
                <li className="tag-opt-wait" role="presentation" aria-hidden="true">
                  {colon >= 0 ? 'Looking for values in use…' : 'Looking for tags in use…'}
                </li>
              )}
              <li
                id={optId(i)}
                role="option"
                aria-selected={i === active}
                className={`tag-opt${i === active ? ' is-active' : ''}${o.isNew ? ' is-new' : ''}`}
                onMouseDown={(e) => e.preventDefault()}
                onMouseEnter={() => setActive(i)}
                onClick={() => void choose(o.tag)}
              >
                <Icon name={o.isNew ? 'plus' : 'tag'} size={13} aria-hidden="true" />
                {o.isNew && <span className="tag-opt-new">New tag</span>}
                <span className="tag-opt-text">
                  <TagText tag={refOf(o.tag)} />
                </span>
                {o.count !== undefined && <span className="tag-opt-n">{countText(o.count, o.more)}</span>}
              </li>
            </Fragment>
          ))}
        </ul>
      )}
      {/* Always mounted, so what appears in it is announced. */}
      <div className="tag-input-status" role="status">
        {error && (
          <p className="tag-input-error" id={`${uid}-err`}>
            {error}
          </p>
        )}
        {hints && hints.length > 0 && onSwap && <DidYouMean hints={hints} onSwap={onSwap} onDismiss={onDismissHints} />}
      </div>
    </div>
  )
}

const NO_TAGS: Tag[] = []

/** Listings show at most this many tags a node (core's maxTagsShown); at the cap there may be more. */
export const LISTED_TAGS_CAP = 100

/**
 * After a tag write: the vocabulary and every listing that filters or sorts
 * by tags (search, a filtered folder, saved views' results), so they are
 * fresh even when the live stream is down. A tagged folder's own listing
 * too: everything in it inherits the change, and so does every node's tags.
 */
export function refreshTagged(qc: QueryClient, nodes: readonly Pick<DriveNode, 'id' | 'kind'>[] = []) {
  void qc.invalidateQueries({ queryKey: keys.tags })
  void qc.invalidateQueries({ queryKey: ['search'] })
  void qc.invalidateQueries({ queryKey: keys.savedResults() })
  const folders = nodes.filter((n) => n.kind === 'folder')
  for (const f of folders) void qc.invalidateQueries({ queryKey: keys.children(f.id) })
  if (folders.length) void qc.invalidateQueries({ queryKey: keys.nodeTags() })
}

/** Tags a node can carry: not shortcuts (the server refuses them). */
export function taggable(n: Pick<DriveNode, 'id' | 'kind'>): boolean {
  return n.kind !== 'shortcut' && Boolean(n.id)
}

/**
 * The details panel's Tags: chips under a small heading per top-level
 * namespace, A–Z, own before inherited (plain one-word labels last, under
 * "Other" when there are other groups), the add field and a Suggested row
 * for people who can edit. The stream refetches on tag events.
 *
 * A node's `tags` field, when present, is its tags (`[]` included), unless
 * it holds the listing cap of 100 and there may be more. Listings and
 * GET /nodes/{id} leave the field out when there are none, so for a node
 * from one of them (`fromListing`, said by the caller) absence means none
 * and selecting it costs no request: its tags start as the listing's and
 * follow it when it comes back. A node got any other way (a shortcut's
 * original, say) without the field is asked about. Suggestions (a
 * similarity search on the server) wait until the add field is focused.
 */
export function TagsSection({ node, fromListing = false }: { node: DriveNode; fromListing?: boolean }) {
  const qc = useQueryClient()
  const hid = useId()
  const canWrite = node.can.write && !node.trashed_at && taggable(node)
  const [hints, setHints] = useState<TagHint[]>([])
  const [adding, setAdding] = useState(false)
  const capped = (node.tags?.length ?? 0) >= LISTED_TAGS_CAP
  // What the node object says is the whole answer: no request needed.
  const known = !capped && (node.tags !== undefined || fromListing)
  const listed = known ? (node.tags ?? NO_TAGS) : null
  const q = useQuery({
    queryKey: keys.nodeTags(node.id),
    queryFn: ({ signal }) => api.getTags(node.id, signal),
    initialData: listed ?? undefined,
    // At the cap, show the listing's while the whole set loads.
    placeholderData: capped ? node.tags : undefined,
    staleTime: 30_000,
    // When the node says it all, asked for only when a write or a tag event
    // (a folder above, say) says they changed; selecting it again costs nothing.
    refetchOnMount: known ? (query) => query.state.isInvalidated : true,
    refetchOnWindowFocus: false,
  })
  // What the listing says, on selection and whenever it comes back changed.
  useEffect(() => {
    if (listed && qc.getQueryData(keys.nodeTags(node.id)) !== listed) qc.setQueryData(keys.nodeTags(node.id), listed)
  }, [qc, node.id, listed])
  const sugg = useQuery({
    queryKey: keys.tagSuggestions(node.id),
    queryFn: ({ signal }) => api.tagSuggestions(node.id, signal),
    enabled: canWrite && adding,
    staleTime: 60_000,
  })
  const tags = useMemo(() => q.data ?? [], [q.data])
  const groups = useMemo(() => groupByNamespace(tags), [tags])
  const have = useMemo(() => tags.map((t) => t.tag), [tags])
  const suggested = (sugg.data?.items ?? []).filter((s) => !have.some((t) => t.toLowerCase() === s.tag.toLowerCase()))

  /** Toasts a refusal and throws it on, for the field to show too. */
  const write = async (body: TagsIn): Promise<TagHint[]> => {
    try {
      const r = await api.applyTags([node.id], body)
      const mine = r.items.find((i) => i.id === node.id)
      if (mine) qc.setQueryData(keys.nodeTags(node.id), mine.tags)
      void qc.invalidateQueries({ queryKey: keys.tagSuggestions(node.id) })
      void qc.invalidateQueries({ queryKey: keys.node(node.id) })
      if (node.parent_id) void qc.invalidateQueries({ queryKey: keys.children(node.parent_id) })
      refreshTagged(qc, [node])
      return r.hints ?? []
    } catch (e) {
      toast(`Couldn’t change the tags. ${errorMessage(e)}`, { tone: 'danger' })
      throw e
    }
  }
  const quietly = (p: Promise<unknown>) => void p.catch(() => undefined)
  const add = async (tag: string) => setHints(await write({ add: [tag] }))
  const swap = async (from: string, to: string) => setHints(await write({ add: [to], remove: [from] }))

  if (!canWrite && tags.length === 0) return null
  return (
    <section className="tags-panel" aria-labelledby={hid}>
      <h3 className="tags-h" id={hid}>
        Tags
      </h3>
      {groups.map(([ns, list]) => (
        <div className="tag-group" key={ns || '-'}>
          {(ns || groups.length > 1) && <h4 className="tag-group-h">{ns || 'Other'}</h4>}
          <ul className="tag-chips" aria-label={ns ? `Tags under ${ns}` : 'Other tags'}>
            {list.map((t) => (
              <li key={`${t.tag}|${t.inherited_from ? (t.inherited_from.id ?? '?') : ''}`}>
                <TagChip tag={t} bare={!!ns} onRemove={canWrite && !t.inherited_from ? () => quietly(write({ remove: [t.tag] })) : undefined} />
              </li>
            ))}
          </ul>
        </div>
      ))}
      {canWrite && <TagInput onAdd={add} exclude={have} hints={hints} onSwap={(f, t) => quietly(swap(f, t))} onDismissHints={() => setHints([])} onFocus={() => setAdding(true)} />}
      {canWrite && suggested.length > 0 && (
        <div className="tag-suggested">
          <span className="tag-suggested-h">Suggested</span>
          <ul className="tag-chips" aria-label="Suggested tags">
            {suggested.map((s) => (
              <li key={s.tag}>
                <button
                  type="button"
                  className="tag-suggest"
                  aria-label={`Add suggested tag ${s.tag}`}
                  title={s.from === 'folder' ? `On ${s.support} of ${s.of} items in this folder` : `On ${s.support} of ${s.of} similar files`}
                  onClick={() => quietly(add(s.tag))}
                >
                  <Icon name="plus" size={11} strokeWidth={2} aria-hidden="true" />
                  <TagText tag={refOf(s.tag)} />
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  )
}

/**
 * The next state of an existing tag's box in the bulk dialog. On some items
 * only: mixed (leave as is) → on all → off all → mixed. On all of them:
 * ticked (leave) → off all → ticked.
 */
export function cycleChange(m: ReadonlyMap<string, 'all' | 'none'>, tag: string, some: boolean): Map<string, 'all' | 'none'> {
  const next = new Map(m)
  const c = m.get(tag)
  if (!c) next.set(tag, some ? 'all' : 'none')
  else if (c === 'all') next.set(tag, 'none')
  else next.delete(tag)
  return next
}

/** The server's limit for one bulk tagging request. */
export const MAX_APPLY = 500

/**
 * Tags a selection: tags to add to all of them, and the tags they already
 * have (own, not inherited), each with a box: ticked when all of them carry
 * it, mixed when only some do. One request; all or nothing.
 */
export function TagDialog({ ids, nodes, onClose }: { ids: string[]; nodes?: DriveNode[]; onClose: () => void }) {
  const qc = useQueryClient()
  const [adding, setAdding] = useState<string[]>([])
  // Existing tags the person has changed: put on all, or taken off all.
  // Absent means leave as is.
  const [changes, setChanges] = useState<Map<string, 'all' | 'none'>>(() => new Map())
  const [hints, setHints] = useState<TagHint[]>([])
  const [busy, setBusy] = useState(false)

  // Own tags across the selection, with how many items carry each.
  const existing = useMemo(() => {
    const counts = new Map<string, number>()
    for (const n of nodes ?? []) {
      for (const t of n.tags ?? []) if (!t.inherited_from) counts.set(t.tag, (counts.get(t.tag) ?? 0) + 1)
    }
    return [...counts.entries()].sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
  }, [nodes])

  const tooMany = ids.length > MAX_APPLY

  const changed = () => {
    void qc.invalidateQueries({ queryKey: keys.nodeTags() })
    void qc.invalidateQueries({ queryKey: keys.tagSuggestions() })
    for (const id of ids) void qc.invalidateQueries({ queryKey: keys.node(id) })
    for (const p of new Set((nodes ?? []).map((n) => n.parent_id))) if (p) void qc.invalidateQueries({ queryKey: keys.children(p) })
    refreshTagged(qc, nodes)
    // Without the nodes their kinds are unknown: any of them may be a folder.
    if (!nodes) void qc.invalidateQueries({ queryKey: ['children'] })
  }

  const send = async (body: TagsIn): Promise<TagHint[] | null> => {
    setBusy(true)
    try {
      const r = await api.applyTags(ids, body)
      changed()
      return r.hints ?? []
    } catch (e) {
      toast(`Couldn’t tag ${plural(ids.length, 'item')}. ${errorMessage(e)}`, { tone: 'danger' })
      return null
    } finally {
      setBusy(false)
    }
  }

  const apply = async () => {
    if (tooMany) return
    const body: TagsIn = {}
    const onAll = [...changes].filter(([t, c]) => c === 'all' && !adding.some((a) => a.toLowerCase() === t.toLowerCase())).map(([t]) => t)
    const offAll = [...changes].filter(([, c]) => c === 'none').map(([t]) => t)
    if (adding.length || onAll.length) body.add = [...adding, ...onAll]
    if (offAll.length) body.remove = offAll
    const h = await send(body)
    if (h === null) return
    if (h.length) {
      // Applied; leave the dialog up so the near-misses can be swapped.
      setAdding([])
      setChanges(new Map())
      setHints(h)
      return
    }
    toast(`Tags changed on ${plural(ids.length, 'item')}.`)
    onClose()
  }

  const swap = async (from: string, to: string) => {
    const h = await send({ add: [to], remove: [from] })
    if (h !== null) setHints((prev) => [...prev.filter((x) => x.tag !== from), ...h])
  }

  const done = hints.length > 0 && adding.length === 0 && changes.size === 0
  return (
    <Dialog
      open
      onClose={onClose}
      title={`Tag ${plural(ids.length, 'item')}`}
      description="Tags you add go on all of them. Tick a tag to put it on all of them, untick it to take it off all of them."
      className="tag-dialog"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            {done ? 'Close' : 'Cancel'}
          </Button>
          {!done && (
            <Button variant="primary" onClick={() => void apply()} busy={busy} disabled={tooMany || (adding.length === 0 && changes.size === 0)}>
              Apply
            </Button>
          )}
        </>
      }
    >
      <div className="tag-dialog-body">
        {tooMany && (
          <p className="form-error" role="alert">
            Tags can be changed on up to {MAX_APPLY.toLocaleString()} items at once, and {ids.length.toLocaleString()} are selected. Select fewer and try again.
          </p>
        )}
        <div className="tag-dialog-sec">
          <TagInput
            autoFocus
            onAdd={(t) => setAdding((a) => (a.some((x) => x.toLowerCase() === t.toLowerCase()) ? a : [...a, t]))}
            exclude={adding}
            hints={hints}
            onSwap={(f, t) => void swap(f, t)}
            onDismissHints={() => setHints([])}
          />
          {adding.length > 0 && (
            <ul className="tag-chips" aria-label="Tags to add">
              {adding.map((t) => (
                <li key={t}>
                  <span className="tag-chip is-new">
                    <span className="tag-chip-text">
                      <Icon name="plus" size={11} strokeWidth={2} aria-hidden="true" />
                      <TagText tag={refOf(t)} />
                    </span>
                    <button type="button" className="tag-x" aria-label={`Don’t add ${t}`} title="Don’t add" onClick={() => setAdding((a) => a.filter((x) => x !== t))}>
                      <Icon name="x" size={11} strokeWidth={2} />
                    </button>
                  </span>
                </li>
              ))}
            </ul>
          )}
        </div>
        {existing.length > 0 && (
          <div className="tag-dialog-sec">
            <h3 className="tag-dialog-h">On these items</h3>
            <ul className="tag-have-list">
              {existing.map(([t, n]) => {
                const some = n < ids.length
                const c = changes.get(t)
                const on = c ? c === 'all' : !some
                const mixed = !c && some
                return (
                  <li key={t}>
                    <label className={`tag-have${c === 'none' ? ' is-off' : ''}`}>
                      <input
                        type="checkbox"
                        checked={on}
                        // A native mixed box: the DOM property draws it, aria says it.
                        ref={(el) => {
                          if (el) el.indeterminate = mixed
                        }}
                        aria-checked={mixed ? 'mixed' : on}
                        aria-label={`${t} (on ${n} of ${ids.length})`}
                        onChange={() => setChanges((m) => cycleChange(m, t, some))}
                      />
                      <span className="tag-have-text">
                        <TagText tag={refOf(t)} />
                      </span>
                      <span className="tag-have-n">
                        {n} of {ids.length}
                      </span>
                    </label>
                  </li>
                )
              })}
            </ul>
          </div>
        )}
      </div>
    </Dialog>
  )
}
