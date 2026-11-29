import { useEffect, useId, useMemo, useRef, useState, type FocusEvent as ReactFocusEvent, type KeyboardEvent as ReactKeyboardEvent, type ReactNode } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api, type SearchQuery } from '../api/client'
import { keys } from '../api/queries'
import type { TagNode, TagValue, TagValues } from '../api/types'
import { countText } from '../lib/format'
import { filterForTag, filterGroup, filterValueText, isValueFilter, parseFilter, rangeFilter, rangeOf, type FilterRef } from '../lib/tags'
import { Icon } from './Icon'
import { PropName } from './Tags'
import { toast } from './Toast'
import { IconButton, Spinner } from './ui'

// Filtering by tags: a Filter button with the active count, the active filters
// as removable chips, and a side sheet of facets from GET /tags/facets. The
// filters themselves live in the caller's URL (`?tag=`): every change goes
// straight to `onChange`, so the list and the checkboxes move at once while
// the counts catch up in the background.

export interface TagFilterProps {
  /** The active filters, in URL order. */
  filters: string[]
  onChange: (next: string[]) => void
  /** The search params the listing uses (without `tag`): facets count over the same set. */
  facetsParams: SearchQuery
  /** Where the counts come from, for the empty note. */
  scope?: 'folder' | 'search'
  /** Chips only, no removing and no panel (a saved view that can't be refined here). */
  readOnly?: boolean
}

/** Properties after the first six start collapsed. */
const OPEN_GROUPS = 6
/** Values shown before "Show more". */
const FIRST_VALUES = 6
/** The facets carry a property's top 20 values; with 20 there may be more. */
const FACET_VALUES = 20
/** The server takes at most 20 filters a request. */
export const MAX_FILTERS = 20

type Parsed = { raw: string; ref: FilterRef | null }

/** The pieces of a filter bar, for a page to place: the button with its view controls, the chips above the list, the sheet beside it. */
export function useTagFilterBar(props: TagFilterProps) {
  const { filters, onChange, readOnly } = props
  const [open, setOpen] = useState(false)
  const panelId = useId()
  const buttonRef = useRef<HTMLButtonElement>(null)
  const parsed = useMemo<Parsed[]>(() => filters.map((raw) => ({ raw, ref: parseFilter(raw) })), [filters])
  const count = filters.length

  const close = () => {
    setOpen(false)
    buttonRef.current?.focus()
  }

  const button = readOnly ? null : (
    <button
      ref={buttonRef}
      type="button"
      className={`btn btn-secondary btn-m tf-button ${open ? 'is-open' : ''}`}
      aria-expanded={open}
      aria-controls={open ? panelId : undefined}
      onClick={() => setOpen((o) => !o)}
      title={open ? 'Hide filters' : 'Filter by tags'}
    >
      <Icon name="filter" size={17} />
      <span>Filter</span>
      {count > 0 && (
        <>
          <span className="tf-count" aria-hidden="true">
            {count}
          </span>
          <span className="sr-only"> ({count} active)</span>
        </>
      )}
    </button>
  )

  // The last chip going takes its button with it: focus the Filter button, not the page.
  const chips = count > 0 ? <FilterChips parsed={parsed} onChange={onChange} readOnly={readOnly} onEmptied={() => buttonRef.current?.focus()} /> : null
  const panel = open && !readOnly ? <FilterPanel {...props} id={panelId} parsed={parsed} onClose={close} /> : null
  return { button, chips, panel, open, setOpen, count }
}

// --- chips --------------------------------------------------------------------

/**
 * The active filters: positives of one group share a chip, their values
 * joined by "or" (the server ORs them); each negation is its own chip,
 * marked "not". Every value has its own remove button.
 */
function FilterChips({ parsed, onChange, readOnly, onEmptied }: { parsed: Parsed[]; onChange: (next: string[]) => void; readOnly?: boolean; onEmptied: () => void }) {
  const all = parsed.map((p) => p.raw)
  const set = (next: string[]) => {
    onChange(next)
    if (next.length === 0) onEmptied()
  }
  const remove = (raw: string) => set(all.filter((f) => f !== raw))
  const groups: { key: string; name: string; label: boolean; neg: boolean; items: Parsed[] }[] = []
  for (const p of parsed) {
    if (!p.ref) {
      groups.push({ key: `?${p.raw}`, name: '', label: false, neg: false, items: [p] })
      continue
    }
    const label = p.ref.op === 'under'
    const g = filterGroup(p.ref)
    const key = p.ref.neg ? `-${p.raw}` : g
    const at = p.ref.neg ? undefined : groups.find((x) => x.key === key)
    if (at) at.items.push(p)
    // A top-level label is its own group: no path to show.
    else groups.push({ key, name: label && g === p.ref.name ? '' : g, label, neg: p.ref.neg, items: [p] })
  }
  return (
    <div className="tf-chips-row">
      <ul className="tf-chips" aria-label="Active filters">
        {groups.map((g) => (
          <li key={g.key}>
            <span className={`tag-chip tf-chip ${g.neg ? 'is-not' : ''}`}>
              {g.neg && <span className="tf-not">not</span>}
              {g.name && (
                <>
                  <span className="tag-path">{g.name.split('.').join(' › ')}</span>
                  {g.label ? <span className="tag-path">›</span> : <span className="tag-sep" aria-hidden="true" />}
                </>
              )}
              {g.items.map((p, i) => (
                <span key={p.raw} className="tf-chip-val">
                  {i > 0 && <span className="tf-or">or</span>}
                  <span className={p.ref ? 'tag-val' : 'tag-val tf-bad'} title={p.ref ? p.raw : `${p.raw}: not a filter the server reads`}>
                    {p.ref ? filterValueText(p.ref) : p.raw}
                  </span>
                  {!readOnly && (
                    <button type="button" className="tag-x" aria-label={`Remove filter ${p.raw}`} title="Remove" onClick={() => remove(p.raw)}>
                      <Icon name="x" size={11} strokeWidth={2} />
                    </button>
                  )}
                </span>
              ))}
            </span>
          </li>
        ))}
      </ul>
      {!readOnly && (
        <button type="button" className="link-btn tf-clear" onClick={() => set([])}>
          Clear filters
        </button>
      )}
    </div>
  )
}

// --- the sheet ----------------------------------------------------------------

function FilterPanel({
  filters,
  onChange,
  facetsParams,
  scope = 'folder',
  id,
  parsed,
  onClose,
}: TagFilterProps & { id: string; parsed: Parsed[]; onClose: () => void }) {
  const [find, setFind] = useState('')
  const findRef = useRef<HTMLInputElement>(null)
  const params = useMemo(() => ({ ...facetsParams, tag: filters.length ? filters : undefined }), [facetsParams, filters])
  const res = useQuery({
    queryKey: keys.tagFacets(params),
    queryFn: ({ signal }) => api.tagFacets(params, signal),
    // Keep the old counts on screen while the new ones load: ticking a box never blanks the sheet.
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  })
  useEffect(() => findRef.current?.focus(), [])

  const ops = useMemo(() => filterOps(parsed, onChange), [parsed, onChange])
  const needle = find.trim().toLowerCase()
  const data = res.data
  const props = data?.properties ?? []
  const labels = data?.labels ?? []
  const empty = !!data && props.length === 0 && labels.length === 0
  const ranked = !!facetsParams.q

  const onKeyDown = (e: ReactKeyboardEvent) => {
    if (e.key !== 'Escape') return
    if (e.target === findRef.current && find) {
      setFind('')
    } else {
      onClose()
    }
    e.stopPropagation()
  }

  const shownProps = props.filter((p) => matchesProperty(p, needle))
  const tree = useMemo(() => labelTree(labels), [labels])
  const shownTree = tree.filter((t) => matchesLabel(t, needle))

  return (
    <aside id={id} className={`tf-sheet ${res.isPlaceholderData ? 'is-stale' : ''}`} role="region" aria-label="Tag filters" onKeyDown={onKeyDown}>
      <header className="tf-head">
        <h2 className="tf-title">Filter by tag</h2>
        {data && (
          <span className="tf-total" title={(data.total_capped ?? data.capped) ? 'Counted over part of the set' : undefined}>
            {countText(data.total, data.total_capped ?? data.capped)} {data.total === 1 ? 'item' : 'items'}
          </span>
        )}
        {res.isFetching && <Spinner size={13} />}
        <IconButton icon="x" label="Close filters" size={16} onClick={onClose} />
      </header>
      <div className="tf-find">
        <Icon name="search" size={15} aria-hidden="true" />
        <input ref={findRef} type="search" aria-label="Find a tag" placeholder="Find a tag" value={find} onChange={(e) => setFind(e.target.value)} />
      </div>
      <div className="tf-body">
        {data?.capped && (
          <p className="tf-note" role="note">
            <Icon name="info" size={14} />
            {ranked ? 'Counts cover the top 100 results' : 'Counts cover the 5,000 most recent files'}
          </p>
        )}
        {res.isPending ? (
          <div className="tf-loading">
            <Spinner size={18} label="Loading tags" />
          </div>
        ) : res.isError && !data ? (
          <p className="tf-empty">
            The tags didn’t load.{' '}
            <button type="button" className="link-btn" onClick={() => void res.refetch()}>
              Try again
            </button>
          </p>
        ) : empty ? (
          <p className="tf-empty">{scope === 'folder' ? 'No tags in this folder yet' : 'No tags on these results'}</p>
        ) : shownProps.length === 0 && shownTree.length === 0 ? (
          <p className="tf-empty">No tags match “{find.trim()}”</p>
        ) : (
          <>
            {shownTree.length > 0 && (
              <section className="tf-group" aria-label="Labels">
                <h3 className="tf-group-title">Labels</h3>
                <ul className="tf-tree">
                  {shownTree.map((t) => (
                    <LabelBranch key={t.node.name} branch={t} needle={needle} parsed={parsed} ops={ops} />
                  ))}
                </ul>
              </section>
            )}
            {shownProps.map((p, i) => (
              <PropertyGroup
                key={p.name}
                p={p}
                needle={needle}
                startOpen={i < OPEN_GROUPS || parsed.some((x) => x.ref?.name === p.name)}
                parsed={parsed}
                ops={ops}
                folderId={facetsParams.folder_id}
              />
            ))}
          </>
        )}
      </div>
    </aside>
  )
}

// --- what a click does ----------------------------------------------------------

type Ops = ReturnType<typeof filterOps>

/** Each change works on the URL's list: the same value is never there twice, and including undoes excluding. */
function filterOps(parsed: Parsed[], onChange: (next: string[]) => void) {
  const keep = (drop: (r: FilterRef) => boolean) => parsed.filter((p) => !p.ref || !drop(p.ref)).map((p) => p.raw)
  const send = (next: string[]) => {
    if (next.length > MAX_FILTERS && next.length > parsed.length) return void toast(`Up to ${MAX_FILTERS} filters at once. Remove one to add another.`)
    onChange(next)
  }
  return {
    value(name: string, value: string, mode: 'on' | 'off' | 'not') {
      const next = keep((r) => isValueFilter(r, name, value))
      const f = filterForTag(`${name}:${value}`)
      if (mode === 'on') next.push(f)
      if (mode === 'not') next.push(`-${f}`)
      send(next)
    },
    label(name: string, mode: 'on' | 'off' | 'not') {
      const next = keep((r) => r.op === 'under' && r.name === name)
      if (mode === 'on') next.push(name)
      if (mode === 'not') next.push(`-${name}`)
      send(next)
    },
    range(name: string, min: number | null, max: number | null) {
      const next = keep((r) => !r.neg && r.name === name && rangeOf(r) !== null)
      const f = rangeFilter(name, min, max)
      if (f) next.push(f)
      if (next.join('\n') !== parsed.map((p) => p.raw).join('\n')) send(next)
    },
  }
}

function stateOf(parsed: Parsed[], test: (r: FilterRef) => boolean): 'on' | 'not' | 'off' {
  for (const p of parsed) if (p.ref && test(p.ref)) return p.ref.neg ? 'not' : 'on'
  return 'off'
}

// --- one value row ----------------------------------------------------------------

function FacetRow({
  label,
  text,
  count,
  more,
  state,
  onSet,
  quiet,
  quietTitle,
  hint,
  nested,
  children,
}: {
  label: ReactNode
  /** The value in words, for the exclude button's name. */
  text: string
  count?: number
  more?: boolean
  state: 'on' | 'not' | 'off'
  onSet: (mode: 'on' | 'off' | 'not') => void
  /** A count from the vocabulary, not this result set. */
  quiet?: boolean
  quietTitle?: string
  /** A quiet note after the label ("2 selected" on a closed branch). */
  hint?: string
  /** A branch's children: inside this item, so the list is a real tree. */
  nested?: ReactNode
  children?: ReactNode
}) {
  const countId = useId()
  return (
    <li className={`tf-row ${state === 'not' ? 'is-not' : ''}`}>
      <div className="tf-row-main">
        {children}
        <label className="tf-check">
          <input type="checkbox" checked={state === 'on'} onChange={(e) => onSet(e.target.checked ? 'on' : 'off')} aria-describedby={count !== undefined ? countId : undefined} />
          <span className="tf-label">{label}</span>
          {hint && <span className="tf-hint">{hint}</span>}
        </label>
        <button
          type="button"
          className="tf-exclude"
          aria-pressed={state === 'not'}
          aria-label={state === 'not' ? `Stop excluding ${text}` : `Exclude ${text}`}
          title={state === 'not' ? 'Excluded: click to stop excluding' : 'Exclude: hide items with this'}
          onClick={() => onSet(state === 'not' ? 'off' : 'not')}
        >
          <Icon name="minus-circle" size={14} />
        </button>
        {count !== undefined && (
          <span id={countId} className={`tf-n ${quiet ? 'is-quiet' : ''}`} title={quietTitle}>
            {countText(count, more)}
            <span className="sr-only"> items</span>
          </span>
        )}
      </div>
      {nested}
    </li>
  )
}

// --- properties ---------------------------------------------------------------------

function matchesProperty(p: TagValues, needle: string) {
  return !needle || p.name.includes(needle) || (!p.numeric && p.values.some((v) => v.value.toLowerCase().includes(needle)))
}

function PropertyGroup({
  p,
  needle,
  startOpen,
  parsed,
  ops,
  folderId,
}: {
  p: TagValues
  needle: string
  startOpen: boolean
  parsed: Parsed[]
  ops: Ops
  folderId?: string
}) {
  const [open, setOpen] = useState(startOpen)
  const bodyId = useId()
  // Searching opens every group it found something in.
  const shown = open || !!needle
  return (
    <section className="tf-group">
      <h3 className="tf-group-head">
        <button type="button" className="tf-disclose" aria-expanded={shown} aria-controls={bodyId} onClick={() => setOpen(!shown)} title={p.name}>
          <Icon name="chevron-right" size={14} className="tf-chev" />
          <span className="tf-group-name">
            <PropName name={p.name} leafClassName="tf-name" />
          </span>
          {p.count !== undefined && <span className="tf-n">{countText(p.count)}</span>}
        </button>
      </h3>
      {shown && (
        <div id={bodyId} className="tf-group-body">
          {p.numeric ? <RangeInputs p={p} parsed={parsed} ops={ops} /> : <ValueList p={p} needle={needle} parsed={parsed} ops={ops} folderId={folderId} />}
        </div>
      )}
    </section>
  )
}

function ValueList({ p, needle, parsed, ops, folderId }: { p: TagValues; needle: string; parsed: Parsed[]; ops: Ops; folderId?: string }) {
  const [all, setAll] = useState(false)
  const maybeMore = p.values.length >= FACET_VALUES
  // "Show more" past the facets' top 20 asks for every value; those counts are the folder's, not this set's.
  const extra = useQuery({
    queryKey: keys.tagValues(p.name, '', folderId),
    queryFn: ({ signal }) => api.tagValues(p.name, undefined, folderId, signal),
    enabled: all && maybeMore,
    staleTime: 60_000,
  })
  const nameMatch = !needle || p.name.includes(needle)
  const seen = new Set(p.values.map((v) => v.value.toLowerCase()))
  const rows: { v: TagValue; quiet?: boolean }[] = p.values.map((v) => ({ v }))
  for (const v of extra.data?.values ?? []) {
    if (!seen.has(v.value.toLowerCase())) {
      seen.add(v.value.toLowerCase())
      rows.push({ v, quiet: true })
    }
  }
  // An active value the set no longer has stays listed, so it can be unticked here.
  for (const x of parsed) {
    if (x.ref?.op === 'eq' && x.ref.name === p.name && x.ref.value && !seen.has(x.ref.value.toLowerCase())) {
      seen.add(x.ref.value.toLowerCase())
      rows.push({ v: { value: x.ref.value, count: 0 } })
    }
  }
  const matching = nameMatch ? rows : rows.filter((r) => r.v.value.toLowerCase().includes(needle))
  const active = (v: string) => stateOf(parsed, (r) => isValueFilter(r, p.name, v)) !== 'off'
  const visible = all || needle ? matching : matching.filter((r, i) => i < FIRST_VALUES || active(r.v.value))
  const hiddenCount = matching.length - visible.length
  return (
    <>
      <ul className="tf-values">
        {visible.map(({ v, quiet }) => (
          <FacetRow
            key={v.value}
            label={v.value}
            text={v.value}
            count={v.count}
            more={v.more}
            quiet={quiet}
            quietTitle={quiet ? `Counted across the whole ${folderId ? 'folder' : 'drive'}, not only these results` : undefined}
            state={stateOf(parsed, (r) => isValueFilter(r, p.name, v.value))}
            onSet={(mode) => ops.value(p.name, v.value, mode)}
          />
        ))}
      </ul>
      {!needle && (hiddenCount > 0 || (maybeMore && !all)) && (
        <button type="button" className="link-btn tf-more" onClick={() => setAll(true)}>
          Show more{hiddenCount > 0 && !maybeMore ? ` (${hiddenCount})` : ''}
        </button>
      )}
      {all && extra.isFetching && <Spinner size={13} label="Loading values" />}
    </>
  )
}

/**
 * Min and max for a numeric property; the range the set spans is the
 * placeholder. Applies on Enter or when focus leaves both fields, and only
 * when the text changed: just visiting a field must not rewrite `>10` as
 * `>=10`, and tabbing from min to max is one change, not two.
 *
 * A strict bound (`>10`, `<20`) has no range form, and two filters of one
 * name would OR on the server. So when only the other bound was edited, the
 * filter stays as it is and a note asks for both bounds to be edited.
 */
function RangeInputs({ p, parsed, ops }: { p: TagValues; parsed: Parsed[]; ops: Ops }) {
  const current = parsed.find((x) => x.ref && !x.ref.neg && x.ref.name === p.name && rangeOf(x.ref))
  const bounds = current?.ref ? rangeOf(current.ref) : null
  const key = current?.raw ?? ''
  const [min, setMin] = useState(bounds?.min?.toString() ?? '')
  const [max, setMax] = useState(bounds?.max?.toString() ?? '')
  // The text the fields had when they last matched the URL.
  const synced = useRef({ min, max })
  const box = useRef<HTMLDivElement>(null)
  const [both, setBoth] = useState(false)
  const strictMin = current?.ref?.op === 'gt'
  const strictMax = current?.ref?.op === 'lt'
  // A chip removed or a link followed: the fields follow the URL.
  useEffect(() => {
    const next = { min: bounds?.min?.toString() ?? '', max: bounds?.max?.toString() ?? '' }
    synced.current = next
    setMin(next.min)
    setMax(next.max)
    setBoth(false)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key])
  const read = (s: string) => {
    const t = s.trim()
    if (!t) return null
    const n = Number(t)
    return Number.isFinite(n) ? n : undefined
  }
  const apply = () => {
    const minChanged = min !== synced.current.min
    const maxChanged = max !== synced.current.max
    if (!minChanged && !maxChanged) return
    if ((strictMin && !minChanged) || (strictMax && !maxChanged)) return setBoth(true)
    setBoth(false)
    const a = read(min)
    const b = read(max)
    if (a === undefined || b === undefined) return
    synced.current = { min, max }
    ops.range(p.name, a, b)
  }
  const onKey = (e: ReactKeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'Enter') {
      e.preventDefault()
      apply()
    }
  }
  const onBlur = (e: ReactFocusEvent<HTMLInputElement>) => {
    if (box.current?.contains(e.relatedTarget as Node | null)) return
    apply()
  }
  return (
    <div className="tf-range" ref={box}>
      <input
        type="number"
        inputMode="decimal"
        aria-label={`Minimum ${p.name}`}
        placeholder={p.min !== undefined ? String(p.min) : 'Min'}
        value={min}
        onChange={(e) => setMin(e.target.value)}
        onKeyDown={onKey}
        onBlur={onBlur}
      />
      <span className="tf-range-to" aria-hidden="true">
        to
      </span>
      <input
        type="number"
        inputMode="decimal"
        aria-label={`Maximum ${p.name}`}
        placeholder={p.max !== undefined ? String(p.max) : 'Max'}
        value={max}
        onChange={(e) => setMax(e.target.value)}
        onKeyDown={onKey}
        onBlur={onBlur}
      />
      {both && (
        <p className="tf-range-note" role="note">
          Edit both bounds to change this range
        </p>
      )}
    </div>
  )
}

// --- the label tree -------------------------------------------------------------------

type Branch = { node: TagNode; kids: TagNode[] }

/** The facets' labels (two levels, flat) as a tree: each top-level name with the names one below it. */
export function labelTree(labels: TagNode[]): Branch[] {
  const top = new Map<string, Branch>()
  for (const l of labels) if (!l.name.includes('.')) top.set(l.name, { node: l, kids: [] })
  for (const l of labels) {
    const i = l.name.indexOf('.')
    if (i < 0) continue
    const parent = l.name.slice(0, i)
    let b = top.get(parent)
    if (!b) {
      b = { node: { name: parent, segment: parent, count: 0, has_children: true, has_values: false }, kids: [] }
      top.set(parent, b)
    }
    b.kids.push(l)
  }
  return [...top.values()]
}

function matchesLabel(b: Branch, needle: string) {
  return !needle || b.node.name.includes(needle) || b.kids.some((k) => k.name.includes(needle))
}

function LabelBranch({ branch, needle, parsed, ops }: { branch: Branch; needle: string; parsed: Parsed[]; ops: Ops }) {
  const { node, kids } = branch
  const states = kids.map((k) => stateOf(parsed, (r) => r.op === 'under' && r.name === k.name))
  // "n selected" counts what is ticked; an excluded label isn't selected.
  const selectedBelow = states.filter((st) => st === 'on').length
  // Opens on its own when something under it is active (ticked or excluded); it can still be closed.
  const [open, setOpen] = useState(states.some((st) => st !== 'off'))
  const listId = useId()
  const shown = kids.length > 0 && (open || (!!needle && !node.name.includes(needle)))
  const kidsShown = needle && !node.name.includes(needle) ? kids.filter((k) => k.name.includes(needle)) : kids
  return (
    <FacetRow
      label={node.segment}
      text={node.name}
      count={node.count || undefined}
      more={node.more}
      state={stateOf(parsed, (r) => r.op === 'under' && r.name === node.name)}
      onSet={(mode) => ops.label(node.name, mode)}
      hint={!shown && selectedBelow > 0 ? `${selectedBelow} selected` : undefined}
      nested={
        shown ? (
          <ul id={listId} className="tf-tree tf-branch" aria-label={`Labels under ${node.name}`}>
            {kidsShown.map((k) => (
              <FacetRow
                key={k.name}
                label={k.segment}
                text={k.name}
                count={k.count}
                more={k.more}
                state={stateOf(parsed, (r) => r.op === 'under' && r.name === k.name)}
                onSet={(mode) => ops.label(k.name, mode)}
              >
                <span className="tf-twisty" aria-hidden="true" />
              </FacetRow>
            ))}
          </ul>
        ) : undefined
      }
    >
      {kids.length > 0 ? (
        <button
          type="button"
          className="tf-disclose tf-twisty"
          aria-expanded={shown}
          aria-controls={shown ? listId : undefined}
          aria-label={`${shown ? 'Hide' : 'Show'} labels under ${node.name}`}
          onClick={() => setOpen(!shown)}
        >
          <Icon name="chevron-right" size={13} className="tf-chev" />
        </button>
      ) : (
        <span className="tf-twisty" aria-hidden="true" />
      )}
    </FacetRow>
  )
}
