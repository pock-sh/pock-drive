import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent as ReactKeyboardEvent, type ReactNode, type RefObject } from 'react'
import { keepPreviousData, useQueries, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from 'react-router'
import { api, errorMessage } from '../api/client'
import { keys } from '../api/queries'
import type { TagNode, TagRule } from '../api/types'
import { ConfirmDialog, Dialog } from '../components/Dialog'
import { Icon } from '../components/Icon'
import { MenuButton, type MenuItem } from '../components/Menu'
import { toast } from '../components/Toast'
import { Badge, Button, EmptyState, ErrorState, Field, IconButton, Segmented, Select, Spinner, Switch, TextInput } from '../components/ui'
import { useDebounced } from '../lib/debounce'
import { countText, formatCount, plural } from '../lib/format'
import { useIsAdmin } from '../lib/session'
import { formatTag, goTrim, isTagError, parseTag, tagHref } from '../lib/tags'

// The Tags page: the
// vocabulary as a calm outline, top-level names as sections and a disclosure
// tree below, with a search that switches to flat matches. Admins rename,
// merge and delete names and values here, and edit the namespace rules.

/** Top-level names open as sections when there are no more than this many. */
const SECTIONS_OPEN = 8
/** Values shown when a property is opened. */
const TOP_VALUES = 5
/** Names asked for per level (the API's maximum); a full level means there may be more. */
const TREE_LIMIT = 500
/** The rename preview makes at most this many requests walking the names below. */
const BELOW_WALK = 40
/** The Rules section, for "see the rules" from a dialog. */
const RULES_ID = 'tag-rules'
/** Said wherever these dialogs act: the counts above are only what the admin can open. */
const STANDING_LINE = 'This changes the tag on every file, including files you can’t open. It can’t be undone automatically.'

/** What an admin action is about: a name (and everything below it) or one value of it. */
type Target = { name: string; value?: string; count: number; more?: boolean; hasChildren?: boolean; hasValues?: boolean }

type Action =
  | { kind: 'rename'; target: Target }
  | { kind: 'delete'; target: Target }
  | { kind: 'rule'; prefix: string; rule: TagRule | null; governing: TagRule | null }
  | { kind: 'delete-rule'; rule: TagRule }

type MenuFor = (t: Target, governing: TagRule | null) => MenuItem[]

function countLabel(n: number, more?: boolean) {
  return more ? `at least ${formatCount(n)} items` : plural(n, 'item')
}

/** The rule with the longest prefix covering `name`, as the server picks it. */
function governingRule(rules: readonly TagRule[], name: string): TagRule | null {
  let best: TagRule | null = null
  for (const r of rules) {
    if ((name === r.prefix || name.startsWith(`${r.prefix}.`)) && (!best || r.prefix.length > best.prefix.length)) best = r
  }
  return best
}

function ruleWho(r: TagRule): string {
  if (r.write === 'admins') return 'Only admins can write'
  if (r.write === 'service') return `Only ${r.service?.name ?? 'a service account'} and admins can write`
  return 'Anyone can write'
}

function ruleSummary(r: TagRule): string {
  return [ruleWho(r), r.single ? 'one value' : null].filter(Boolean).join(' · ')
}

/** A name typed into a field: parsed as the server will, and refused when it carries a value. */
function parseName(s: string): { name: string } | { error: string } {
  const r = parseTag(s)
  if (isTagError(r)) return r
  if (r.value !== undefined) return { error: 'A name has no value: leave out the colon.' }
  return { name: r.name }
}

/** One level of the tree, as many names as the API gives (every caller shares `keys.tagTree`). */
function fetchLevel(prefix: string, signal?: AbortSignal) {
  return api.tagTree(prefix, undefined, signal, TREE_LIMIT)
}

/** "a.b.c" → "a.b"; a top-level name → "". */
function parentOf(name: string): string {
  const i = name.lastIndexOf('.')
  return i < 0 ? '' : name.slice(0, i)
}

/** A level that came back full may have more names than it shows. */
function CappedRow({ items }: { items: readonly unknown[] }) {
  if (items.length < TREE_LIMIT) return null
  return (
    <li role="none" className="tp-note tp-capped">
      Showing the first {formatCount(TREE_LIMIT)}. Search to find the rest.
    </li>
  )
}

/** After an admin change every listing may hold old tags; refetch what is on screen. */
function useRefreshAll() {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ predicate: (q) => q.queryKey[0] !== 'me' && q.queryKey[0] !== 'config' })
}

export function TagsPage() {
  const isAdmin = useIsAdmin()
  const [q, setQ] = useState('')
  const query = useDebounced(q.trim(), 150)
  const searching = q.trim() !== ''
  const rules = useQuery({ queryKey: keys.tagRules, queryFn: ({ signal }) => api.tagRules(signal), staleTime: 60_000 })
  const ruleList = useMemo(() => rules.data?.items ?? [], [rules.data])
  const [action, setAction] = useState<Action | null>(null)
  const matchesRef = useRef<HTMLUListElement>(null)

  const menu: MenuFor | null = isAdmin
    ? (t, governing) => [
        { label: 'Rename…', icon: 'pencil', onSelect: () => setAction({ kind: 'rename', target: t }) },
        { label: 'Delete…', icon: 'trash', danger: true, onSelect: () => setAction({ kind: 'delete', target: t }) },
        ...(t.value === undefined
          ? (['separator', { label: 'Rule…', icon: 'lock', onSelect: () => setAction({ kind: 'rule', prefix: t.name, rule: governing?.prefix === t.name ? governing : null, governing }) }] as MenuItem[])
          : []),
      ]
    : null

  return (
    <div className="tags-page">
      <header className="titleblock">
        <div className="titleblock-text">
          <h1 className="titleblock-name">Tags</h1>
          <div className="titleblock-meta">
            <span>The words the drive is described with. Counts are of items you can open; click a tag to see them.</span>
          </div>
        </div>
      </header>
      <div className="tp-body">
        <div className="tp-search">
          <Icon name="search" size={16} className="tp-search-icon" aria-hidden="true" />
          <input
            type="search"
            className="input"
            aria-label="Find a tag"
            placeholder="Find a tag or a value"
            autoComplete="off"
            spellCheck={false}
            value={q}
            onChange={(e) => setQ(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape' && q) {
                e.preventDefault()
                setQ('')
              } else if (e.key === 'ArrowDown' && searching) {
                const first = matchesRef.current?.querySelector<HTMLElement>('.tp-name')
                if (first) {
                  e.preventDefault()
                  first.focus()
                }
              }
            }}
          />
        </div>
        {searching ? <TagMatches q={query} rules={ruleList} menu={menu} listRef={matchesRef} /> : <TagTree menu={menu} />}
        <RulesSection
          rules={rules}
          isAdmin={isAdmin}
          onAdd={() => setAction({ kind: 'rule', prefix: '', rule: null, governing: null })}
          onEdit={(r) => setAction({ kind: 'rule', prefix: r.prefix, rule: r, governing: r })}
          onDelete={(r) => setAction({ kind: 'delete-rule', rule: r })}
        />
      </div>
      {action?.kind === 'rename' && <RenameDialog target={action.target} onClose={() => setAction(null)} />}
      {action?.kind === 'delete' && <DeleteDialog target={action.target} onClose={() => setAction(null)} />}
      {action?.kind === 'rule' && <RuleDialog prefix={action.prefix} rule={action.rule} governing={action.governing} onClose={() => setAction(null)} />}
      {action?.kind === 'delete-rule' && <DeleteRuleDialog rule={action.rule} onClose={() => setAction(null)} />}
    </div>
  )
}

/* ---------- The tree ---------- */

function TagTree({ menu }: { menu: MenuFor | null }) {
  const navigate = useNavigate()
  const root = useQuery({ queryKey: keys.tagTree(''), queryFn: ({ signal }) => fetchLevel('', signal), staleTime: 30_000 })
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set())
  const [valuesOpen, setValuesOpen] = useState<ReadonlySet<string>>(() => new Set())
  const [active, setActive] = useState<string | null>(null)
  const seeded = useRef(false)
  const rows = useRef(new Map<string, HTMLLIElement>())
  const baseId = useId()

  // A handful of namespaces read best open, as sections; a long list stays closed.
  useEffect(() => {
    if (seeded.current || !root.data) return
    seeded.current = true
    const top = root.data.items
    if (top.length <= SECTIONS_OPEN) setExpanded(new Set(top.filter((n) => n.has_children).map((n) => n.name)))
  }, [root.data])

  const open = useMemo(() => [...expanded], [expanded])
  const levels = useQueries({
    queries: open.map((p) => ({
      queryKey: keys.tagTree(p),
      queryFn: ({ signal }: { signal: AbortSignal }) => fetchLevel(p, signal),
      staleTime: 30_000,
    })),
  })
  const level = new Map(open.map((p, i) => [p, levels[i]!]))
  const childrenOf = (p: string) => (p === '' ? root.data?.items : level.get(p)?.data?.items)

  // The rows arrows walk: every name whose parents are all open.
  const visible: { node: TagNode; parent: string | null }[] = []
  const walk = (items: TagNode[] | undefined, parent: string | null) => {
    for (const n of items ?? []) {
      visible.push({ node: n, parent })
      if (expanded.has(n.name)) walk(childrenOf(n.name), n.name)
    }
  }
  walk(root.data?.items, null)
  const current = active && visible.some((v) => v.node.name === active) ? active : (visible[0]?.node.name ?? null)

  const focusRow = (name: string) => {
    setActive(name)
    rows.current.get(name)?.focus()
  }
  const setOpen = (name: string, on: boolean) => {
    setExpanded((prev) => {
      const next = new Set(prev)
      if (on) next.add(name)
      else next.delete(name)
      return next
    })
    // Focus inside a branch that closes goes to the branch.
    if (!on && active?.startsWith(`${name}.`)) focusRow(name)
  }
  const toggleValues = (name: string) =>
    setValuesOpen((prev) => {
      const next = new Set(prev)
      if (next.has(name)) next.delete(name)
      else next.add(name)
      return next
    })

  const onKeyDown = (e: ReactKeyboardEvent<HTMLUListElement>) => {
    const el = e.target as HTMLElement
    // Keys on a row's own buttons are theirs.
    if (el.getAttribute('role') !== 'treeitem') return
    const name = el.dataset.name ?? ''
    const i = visible.findIndex((v) => v.node.name === name)
    if (i < 0) return
    const { node, parent } = visible[i]!
    switch (e.key) {
      case 'ArrowDown':
        if (visible[i + 1]) focusRow(visible[i + 1]!.node.name)
        break
      case 'ArrowUp':
        if (i > 0) focusRow(visible[i - 1]!.node.name)
        break
      case 'Home':
        focusRow(visible[0]!.node.name)
        break
      case 'End':
        focusRow(visible[visible.length - 1]!.node.name)
        break
      case 'ArrowRight':
        if (!node.has_children) break
        if (!expanded.has(name)) setOpen(name, true)
        else {
          const first = childrenOf(name)?.[0]
          if (first) focusRow(first.name)
        }
        break
      case 'ArrowLeft':
        if (node.has_children && expanded.has(name)) setOpen(name, false)
        else if (parent) focusRow(parent)
        break
      case 'Enter':
        navigate(tagHref(name))
        break
      default:
        return
    }
    e.preventDefault()
  }

  if (root.isPending) {
    return (
      <div className="tp-state">
        <Spinner size={18} label="Loading tags" />
      </div>
    )
  }
  if (root.isError) return <ErrorState error={root.error} onRetry={() => void root.refetch()} title="Tags didn’t load" />
  if (root.data.items.length === 0) {
    return (
      <div className="tp-state">
        <EmptyState icon="tag" title="No tags yet">
          Add one from any file’s details panel.
        </EmptyState>
      </div>
    )
  }

  const renderLevel = (items: TagNode[], depth: number): ReactNode =>
    items.map((n, i) => {
      const isOpen = expanded.has(n.name)
      const showValues = n.has_values && valuesOpen.has(n.name)
      const tab = n.name === current ? 0 : -1
      const ownRule = n.rule && n.rule.prefix === n.name ? n.rule : null
      const kids = level.get(n.name)
      const valuesId = `${baseId}-v-${n.name}`
      return (
        <li
          key={n.name}
          ref={(el) => {
            if (el) rows.current.set(n.name, el)
            else rows.current.delete(n.name)
          }}
          role="treeitem"
          data-name={n.name}
          aria-label={`${n.name}, ${countLabel(n.count, n.more)}${ownRule ? `, ${ruleSummary(ownRule)}` : ''}`}
          aria-level={depth}
          aria-setsize={items.length}
          aria-posinset={i + 1}
          aria-expanded={n.has_children ? isOpen : undefined}
          tabIndex={tab}
          className={`tp-item${depth === 1 ? ' is-section' : ''}`}
        >
          <div className="tp-row">
            {n.has_children ? (
              <button type="button" className={`tp-twisty${isOpen ? ' is-open' : ''}`} tabIndex={-1} aria-label={`${isOpen ? 'Collapse' : 'Expand'} ${n.name}`} onClick={() => setOpen(n.name, !isOpen)}>
                <Icon name="chevron-right" size={14} strokeWidth={2} />
              </button>
            ) : (
              <span className="tp-twisty" aria-hidden="true" />
            )}
            <Link className="tp-name" to={tagHref(n.name)} title={n.name} tabIndex={-1}>
              {n.segment}
            </Link>
            {n.has_values && (
              <button
                type="button"
                className={`tp-values-btn${showValues ? ' is-open' : ''}`}
                tabIndex={tab}
                aria-expanded={showValues}
                aria-controls={showValues ? valuesId : undefined}
                aria-label={`${showValues ? 'Hide' : 'Show'} values of ${n.name}`}
                onClick={() => toggleValues(n.name)}
              >
                values
                <Icon name="chevron-down" size={11} strokeWidth={2.2} />
              </button>
            )}
            {ownRule && <RuleMark rule={ownRule} />}
            <span className="tp-fill" />
            <Count n={n.count} more={n.more} />
            {menu && (
              <RowMenu
                label={`Actions for ${n.name}`}
                tabIndex={tab}
                items={menu({ name: n.name, count: n.count, more: n.more, hasChildren: n.has_children, hasValues: n.has_values }, n.rule ?? null)}
              />
            )}
          </div>
          {showValues && <ValuesPreview name={n.name} id={valuesId} />}
          {n.has_children && isOpen && (
            <ul role="group" className="tp-group">
              {kids?.isError ? (
                <li role="none" className="tp-note">
                  These didn’t load.{' '}
                  <button type="button" className="link-btn" onClick={() => void kids.refetch()}>
                    Try again
                  </button>
                </li>
              ) : !kids?.data ? (
                <li role="none" className="tp-note">
                  <Spinner size={13} /> Loading…
                </li>
              ) : (
                <>
                  {renderLevel(kids.data.items, depth + 1)}
                  <CappedRow items={kids.data.items} />
                </>
              )}
            </ul>
          )}
        </li>
      )
    })

  return (
    <ul
      role="tree"
      aria-label="Tags"
      className="tp-tree"
      onKeyDown={onKeyDown}
      onFocus={(e) => {
        const row = (e.target as HTMLElement).closest<HTMLElement>('[role="treeitem"]')
        if (row?.dataset.name) setActive(row.dataset.name)
      }}
    >
      {renderLevel(root.data.items, 1)}
      <CappedRow items={root.data.items} />
    </ul>
  )
}

function Count({ n, more }: { n: number; more?: boolean }) {
  return (
    <span className="tp-count" title={more ? `At least ${formatCount(n)} items` : plural(n, 'item')}>
      {countText(n, more)}
    </span>
  )
}

function RowMenu({ label, items, tabIndex }: { label: string; items: MenuItem[]; tabIndex?: number }) {
  return (
    <MenuButton items={items} label={label} className="icon-btn tp-menu" tabIndex={tabIndex}>
      <Icon name="more" size={17} />
    </MenuButton>
  )
}

/** The lock (or a note) where a rule is set, with its description. */
function RuleMark({ rule }: { rule: TagRule }) {
  const restricted = rule.write !== 'anyone'
  if (!restricted && !rule.single && !rule.description) return null
  const summary = ruleSummary(rule)
  return (
    <span className="tp-rule" title={rule.description ? `${summary}. ${rule.description}` : summary}>
      <Icon name={restricted ? 'lock' : 'info'} size={12.5} strokeWidth={1.9} aria-hidden="true" />
      {rule.description && <span className="tp-rule-text">{rule.description}</span>}
    </span>
  )
}

/** A property's most used values, as chips that open the drive filtered by each. */
function ValuesPreview({ name, id }: { name: string; id: string }) {
  const q = useQuery({ queryKey: keys.tagValues(name, ''), queryFn: ({ signal }) => api.tagValues(name, undefined, undefined, signal), staleTime: 30_000 })
  if (q.isPending) {
    return (
      <div className="tp-values" id={id}>
        <Spinner size={13} label={`Loading values of ${name}`} />
      </div>
    )
  }
  if (q.isError) {
    return (
      <div className="tp-values tp-note" id={id}>
        {errorMessage(q.error)}
      </div>
    )
  }
  const { values, capped, numeric, min, max } = q.data
  const top = values.slice(0, TOP_VALUES)
  const rest = values.length - top.length
  return (
    <div className="tp-values" id={id}>
      {top.length === 0 ? (
        <span className="tp-more">No values you can see.</span>
      ) : (
        <ul className="tag-chips" aria-label={`Values of ${name}`}>
          {top.map((v) => {
            const tag = formatTag({ name, value: v.value })
            return (
              <li key={v.value}>
                <span className="tag-chip">
                  <Link className="tag-chip-link" to={tagHref(tag)} title={tag} aria-label={`${v.value}, ${countLabel(v.count, v.more)}`}>
                    <span className="tag-val">{v.value}</span>
                    <span className="tp-chip-count">{countText(v.count, v.more)}</span>
                  </Link>
                </span>
              </li>
            )
          })}
        </ul>
      )}
      {(rest > 0 || capped) && <span className="tp-more">{rest > 0 ? `and ${formatCount(rest)}${capped ? '+' : ''} more` : 'and more'}</span>}
      {numeric && min !== undefined && max !== undefined && min !== max && (
        <span className="tp-more">
          from {min} to {max}
        </span>
      )}
    </div>
  )
}

/* ---------- Search ---------- */

function TagMatches({ q, rules, menu, listRef }: { q: string; rules: readonly TagRule[]; menu: MenuFor | null; listRef: RefObject<HTMLUListElement | null> }) {
  const res = useQuery({
    queryKey: keys.tagSearch(q),
    queryFn: ({ signal }) => api.tagSearch(q, undefined, signal),
    enabled: q !== '',
    placeholderData: keepPreviousData,
  })
  if (!q || res.isPending) {
    return (
      <div className="tp-state">
        <Spinner size={18} label="Looking for tags" />
      </div>
    )
  }
  if (res.isError) return <ErrorState error={res.error} onRetry={() => void res.refetch()} />
  if (res.data.length === 0) return <p className="tp-none">No tags match “{q}”.</p>

  // Up and down move between matches; the field above is one step up from the first.
  const onKeyDown = (e: ReactKeyboardEvent<HTMLUListElement>) => {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
    const links = [...(listRef.current?.querySelectorAll<HTMLElement>('.tp-name') ?? [])]
    const i = links.indexOf(e.target as HTMLElement)
    if (i < 0) return
    e.preventDefault()
    if (e.key === 'ArrowDown') links[i + 1]?.focus()
    else if (i > 0) links[i - 1]!.focus()
    else document.querySelector<HTMLInputElement>('.tp-search input')?.focus()
  }

  return (
    <ul className="tp-matches" aria-label="Matching tags" ref={listRef} onKeyDown={onKeyDown}>
      {res.data.map((m) => {
        const ref = parseTag(m.tag)
        const name = isTagError(ref) ? m.tag : ref.name
        const value = isTagError(ref) ? undefined : ref.value
        const governing = governingRule(rules, name)
        return (
          <li key={m.tag} className="tp-row tp-match">
            <Link className="tp-name" to={tagHref(m.tag)} title={m.tag}>
              <span className="tp-match-name">{name}</span>
              {value !== undefined && (
                <>
                  <span className="tag-sep" aria-hidden="true" />
                  <span className="sr-only">:</span>
                  <span className="tp-match-val">{value}</span>
                </>
              )}
            </Link>
            {governing && <RuleMark rule={governing} />}
            <span className="tp-fill" />
            <Count n={m.count} more={m.more} />
            {menu && <RowMenu label={`Actions for ${m.tag}`} items={menu({ name, value, count: m.count, more: m.more }, governing)} />}
          </li>
        )
      })}
    </ul>
  )
}

/* ---------- Rules ---------- */

function RulesSection({
  rules,
  isAdmin,
  onAdd,
  onEdit,
  onDelete,
}: {
  rules: { isPending: boolean; isError: boolean; error: unknown; data?: { items: TagRule[] } }
  isAdmin: boolean
  onAdd: () => void
  onEdit: (r: TagRule) => void
  onDelete: (r: TagRule) => void
}) {
  const headingId = useId()
  if (rules.isPending) return null
  const items = rules.data?.items ?? []
  if (!isAdmin && items.length === 0) return null
  return (
    <section className="tp-rules" id={RULES_ID} aria-labelledby={headingId}>
      <div className="tp-rules-head">
        <div>
          <h2 id={headingId} className="tp-rules-title">
            Rules
          </h2>
          <p className="tp-rules-hint">A rule decides who may write the tags under a name. Without one, anyone who can edit a file can tag it.</p>
        </div>
        {isAdmin && (
          <Button size="s" icon="plus" onClick={onAdd}>
            Add rule
          </Button>
        )}
      </div>
      {rules.isError ? (
        <p className="tp-note">{errorMessage(rules.error)}</p>
      ) : items.length === 0 ? (
        <p className="tp-note">No rules yet.</p>
      ) : (
        <ul className="tp-rule-list">
          {items.map((r) => (
            <li key={r.prefix} className="tp-rule-row">
              <Icon name={r.write === 'anyone' ? 'tag' : 'lock'} size={15} className="tp-rule-icon" aria-hidden="true" />
              <div className="tp-rule-main">
                <div className="tp-rule-line">
                  <Link className="tp-rule-prefix" to={tagHref(r.prefix)}>
                    {r.prefix}
                  </Link>
                  <span className="tp-rule-who">{ruleWho(r)}</span>
                  {r.single && <Badge>One value</Badge>}
                </div>
                {r.description && <p className="tp-rule-desc">{r.description}</p>}
              </div>
              {isAdmin && (
                <div className="tp-rule-actions">
                  <IconButton icon="pencil" size={16} label={`Edit rule for ${r.prefix}`} onClick={() => onEdit(r)} />
                  <IconButton icon="trash" size={16} label={`Delete rule for ${r.prefix}`} onClick={() => onDelete(r)} />
                </div>
              )}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}

/* ---------- Admin dialogs ---------- */

/**
 * How many names sit below `name`: the tree walked level by level, each
 * level's requests at once, at most BELOW_WALK requests in all. `partial`
 * when the walk stopped early or a level came back full.
 */
async function countBelow(name: string, signal?: AbortSignal): Promise<{ n: number; partial: boolean }> {
  let n = 0
  let partial = false
  let frontier = [name]
  let asked = 0
  while (frontier.length > 0) {
    const room = BELOW_WALK - asked
    if (room <= 0) {
      partial = true
      break
    }
    if (frontier.length > room) partial = true
    const batch = frontier.slice(0, room)
    asked += batch.length
    const levels = await Promise.all(batch.map((p) => fetchLevel(p, signal)))
    frontier = []
    for (const { items } of levels) {
      if (items.length >= TREE_LIMIT) partial = true
      for (const it of items) {
        n++
        if (it.has_children) frontier.push(it.name)
      }
    }
  }
  return { n, partial }
}

type Below = { counting: boolean; data?: { n: number; partial: boolean } }

function useBelow(t: Target, on: boolean): Below {
  const enabled = on && t.hasChildren !== false
  const q = useQuery({
    queryKey: keys.tagsBelow(t.name),
    queryFn: ({ signal }) => countBelow(t.name, signal),
    enabled,
    staleTime: 30_000,
  })
  // A number being refetched may be old: say it is being counted instead.
  return enabled ? { counting: q.isPending || q.isFetching, data: q.isFetching ? undefined : q.data } : { counting: false }
}

function belowText(b: Below): string {
  if (b.counting) return ' and the names below it (counting…)'
  if (!b.data || b.data.n === 0) return ''
  return ` and ${formatCount(b.data.n)}${b.data.partial ? '+' : ''} ${b.data.n === 1 && !b.data.partial ? 'tag' : 'tags'} below it`
}

/** A property's values for the value forms of rename and delete. */
function useTargetValues(t: Target) {
  return useQuery({
    queryKey: keys.tagValues(t.name, ''),
    queryFn: ({ signal }) => api.tagValues(t.name, undefined, undefined, signal),
    enabled: t.hasValues !== false || t.value !== undefined,
    staleTime: 30_000,
  })
}

type Mode = 'name' | 'value'

function ModePicker({ label, mode, onChange }: { label: string; mode: Mode; onChange: (m: Mode) => void }) {
  return (
    <Segmented
      label={label}
      value={mode}
      onChange={onChange}
      options={[
        { value: 'name', label: 'The name', title: 'The name and everything below it' },
        { value: 'value', label: 'One value', title: 'One value of this property' },
      ]}
    />
  )
}

function ValuePicker({ id, value, values, onChange }: { id: string; value: string; values: { value: string; count: number; more?: boolean }[]; onChange: (v: string) => void }) {
  const list = values.some((v) => v.value === value) || !value ? values : [{ value, count: 0 }, ...values]
  return (
    <Field label="Value" htmlFor={id}>
      <Select id={id} value={value} onChange={(e) => onChange(e.target.value)}>
        {list.map((v) => (
          <option key={v.value} value={v.value}>
            {v.value} ({countText(v.count, v.more)})
          </option>
        ))}
      </Select>
    </Field>
  )
}

function Warn({ children }: { children: ReactNode }) {
  return (
    <p className="tp-warn">
      <Icon name="alert" size={15} aria-hidden="true" />
      <span>{children}</span>
    </p>
  )
}

function Checking({ children }: { children: ReactNode }) {
  return (
    <p className="tp-note tp-checking" role="status">
      <Spinner size={12} />
      <span>{children}</span>
    </p>
  )
}

/** Closes the dialog and brings the Rules section into view. */
function showRules(close: () => void) {
  close()
  setTimeout(() => document.getElementById(RULES_ID)?.scrollIntoView({ block: 'start', behavior: 'smooth' }), 0)
}

function RenameDialog({ target, onClose }: { target: Target; onClose: () => void }) {
  const refresh = useRefreshAll()
  const formId = useId()
  const vals = useTargetValues(target)
  const values = vals.data?.values ?? []
  const fixedValue = target.value !== undefined
  const [mode, setMode] = useState<Mode>(fixedValue ? 'value' : 'name')
  const [toName, setToName] = useState(target.name)
  const [fromValue, setFromValue] = useState(target.value ?? '')
  const [toValue, setToValue] = useState(target.value ?? '')
  const [mergeOk, setMergeOk] = useState(false)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<string | null>(null)
  const below = useBelow(target, mode === 'name')
  const rules = useQuery({ queryKey: keys.tagRules, queryFn: ({ signal }) => api.tagRules(signal), staleTime: 60_000 })

  // Pick the most used value once the list is in.
  useEffect(() => {
    if (!fromValue && values[0]) {
      setFromValue(values[0].value)
      setToValue(values[0].value)
    }
  }, [fromValue, values])

  // The name form.
  const parsed = parseName(toName)
  const to = 'name' in parsed ? parsed.name : ''
  const nameError =
    toName.trim() === target.name
      ? null
      : 'error' in parsed
        ? parsed.error
        : to === target.name
          ? null
          : to.startsWith(`${target.name}.`)
            ? 'A tag can’t be renamed to something below itself.'
            : null
  const nameReady = mode === 'name' && !!to && to !== target.name && !nameError
  // The merge checks are exact lookups for the text as it stands; until they
  // answer for that text, the dialog can't say whether this merges.
  const checkTo = useDebounced(nameReady ? to : '', 200)
  const sourceHasBelow = target.hasChildren !== false
  const level = useQuery({
    queryKey: keys.tagTree(parentOf(checkTo)),
    queryFn: ({ signal }) => fetchLevel(parentOf(checkTo), signal),
    enabled: checkTo !== '',
    staleTime: 15_000,
  })
  const under = useQuery({
    queryKey: keys.tagTree(checkTo),
    queryFn: ({ signal }) => fetchLevel(checkTo, signal),
    enabled: checkTo !== '' && sourceHasBelow,
    staleTime: 15_000,
  })
  const nameChecking = nameReady && (checkTo !== to || level.isPending || (sourceHasBelow && under.isPending))
  const nameChecked = nameReady && !nameChecking
  const targetExists = nameChecked && !!level.data?.items.some((n) => n.name === to)
  // A failed lookup, or a full level without the name, can't rule a merge out.
  const targetUnsure = nameChecked && !targetExists && (level.isError || (level.data?.items.length ?? 0) >= TREE_LIMIT)
  const namesUnder = nameChecked && sourceHasBelow && (under.isError || (under.data?.items.length ?? 0) > 0)
  const nameMerges = targetExists || targetUnsure || namesUnder
  const rulesKept = mode === 'name' ? (rules.data?.items ?? []).filter((r) => r.prefix === target.name || r.prefix.startsWith(`${target.name}.`)) : []

  // The value form.
  const newValue = goTrim(toValue)
  const valueParsed = newValue ? parseTag(`${target.name}:${toValue}`) : null
  const valueError = valueParsed && isTagError(valueParsed) ? valueParsed.error : null
  const sameLower = newValue.toLowerCase() === fromValue.toLowerCase()
  const valueReady = mode === 'value' && !!fromValue && !!newValue && newValue !== fromValue && !valueError
  // A spelling change can't merge; anything else is looked up by the new value itself, not the top list.
  const checkValue = useDebounced(valueReady && !sameLower ? newValue : '', 200)
  const valueLookup = useQuery({
    queryKey: keys.tagValues(target.name, checkValue),
    queryFn: ({ signal }) => api.tagValues(target.name, checkValue, undefined, signal),
    enabled: checkValue !== '',
    staleTime: 15_000,
  })
  const valueChecking = valueReady && !sameLower && (checkValue !== newValue || valueLookup.isPending)
  const valueChecked = valueReady && !sameLower && !valueChecking
  const valueExists = valueChecked && !!valueLookup.data?.values.some((v) => v.value.toLowerCase() === newValue.toLowerCase())
  const valueUnsure = valueChecked && valueLookup.isError
  const valueMerges = valueExists || valueUnsure
  const spellingOnly = valueReady && sameLower

  const checking = mode === 'name' ? nameChecking : valueChecking
  const merges = mode === 'name' ? nameMerges : valueMerges
  const mergeTarget = mode === 'name' ? to : `“${newValue}”`
  // A merge needs saying yes to; a new target asks again.
  useEffect(() => setMergeOk(false), [mode, to, newValue])
  const ready = (mode === 'name' ? nameReady : valueReady) && !checking && (!merges || mergeOk)

  const submit = async () => {
    if (!ready) return
    setBusy(true)
    setFailure(null)
    try {
      const r = await api.renameTag(mode === 'name' ? { from: target.name, to } : { name: target.name, from_value: fromValue, to_value: newValue })
      toast(r.changed === 0 ? 'Nothing carried it' : `Renamed · ${plural(r.changed, 'tag')} changed`)
      void refresh()
      onClose()
    } catch (e) {
      setFailure(errorMessage(e))
      setBusy(false)
    }
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title={`Rename ${fixedValue ? formatTag(target) : target.name}`}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form={formId} busy={busy} disabled={!ready}>
            Rename
          </Button>
        </>
      }
    >
      <form
        id={formId}
        className="tp-form"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        {!fixedValue && values.length > 0 && <ModePicker label="What to rename" mode={mode} onChange={setMode} />}
        {mode === 'name' ? (
          <>
            <Field label="New name" htmlFor={`${formId}-name`} error={nameError}>
              <TextInput
                id={`${formId}-name`}
                value={toName}
                autoFocus
                data-autofocus
                spellCheck={false}
                autoCapitalize="off"
                autoComplete="off"
                onChange={(e) => setToName(e.target.value)}
              />
            </Field>
            {nameReady && (
              <p className="tp-preview" data-testid="rename-preview">
                <span className="tp-code">{target.name}</span>
                {belowText(below)}
                <span className="tp-arrow"> → </span>
                <span className="tp-code">{to}</span>
              </p>
            )}
            {nameChecking && <Checking>Checking whether {to} is in use…</Checking>}
            {targetExists && <Warn>{to} is already in use, so {target.name} merges into the existing tag. Items that carry both keep one.</Warn>}
            {targetUnsure && <Warn>Couldn’t confirm whether {to} is in use. If it is, {target.name} merges into it.</Warn>}
            {namesUnder && <Warn>Names that already exist under {to} will be merged.</Warn>}
            {rulesKept.length > 0 && (
              <p className="tp-note">
                Rules for {rulesKept.map((r) => r.prefix).join(', ')} are not moved.{' '}
                <button type="button" className="link-btn" onClick={() => showRules(onClose)}>
                  See the rules
                </button>
              </p>
            )}
          </>
        ) : (
          <>
            {!fixedValue && (
              <ValuePicker
                id={`${formId}-from`}
                value={fromValue}
                values={values}
                onChange={(v) => {
                  setFromValue(v)
                  setToValue(v)
                }}
              />
            )}
            <Field label="New value" htmlFor={`${formId}-value`} error={valueError}>
              <TextInput id={`${formId}-value`} value={toValue} spellCheck={false} autoComplete="off" onChange={(e) => setToValue(e.target.value)} />
            </Field>
            {valueReady && (
              <p className="tp-preview">
                <span className="tp-code">{formatTag({ name: target.name, value: fromValue })}</span>
                <span className="tp-arrow"> → </span>
                <span className="tp-code">{formatTag({ name: target.name, value: newValue })}</span>
              </p>
            )}
            {valueChecking && <Checking>Checking whether “{newValue}” is in use…</Checking>}
            {valueExists && <Warn>“{newValue}” is already a value, so “{fromValue}” merges into the existing value. Items that carry both keep one.</Warn>}
            {valueUnsure && <Warn>Couldn’t confirm whether “{newValue}” is in use. If it is, “{fromValue}” merges into it.</Warn>}
            {spellingOnly && <p className="tp-note">Only the spelling changes; the same items keep it.</p>}
          </>
        )}
        {merges && !checking && (
          <label className="tp-confirm">
            <input type="checkbox" checked={mergeOk} onChange={(e) => setMergeOk(e.target.checked)} />
            <span>Merge into {mergeTarget}</span>
          </label>
        )}
        <p className="tp-note">{STANDING_LINE}</p>
        {failure && (
          <p className="form-error" role="alert">
            {failure}
          </p>
        )}
      </form>
    </Dialog>
  )
}

function DeleteDialog({ target, onClose }: { target: Target; onClose: () => void }) {
  const refresh = useRefreshAll()
  const pickId = useId()
  const vals = useTargetValues(target)
  const values = vals.data?.values ?? []
  const fixedValue = target.value !== undefined
  const [mode, setMode] = useState<Mode>(fixedValue ? 'value' : 'name')
  const [value, setValue] = useState(target.value ?? '')
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<string | null>(null)
  const below = useBelow(target, mode === 'name')

  useEffect(() => {
    if (!value && values[0]) setValue(values[0].value)
  }, [value, values])

  const picked = values.find((v) => v.value === value)
  // Counts are of items the admin can open: a floor, never the whole.
  const count = mode === 'name' || fixedValue ? target.count : picked ? picked.count : null
  const label = mode === 'name' ? target.name : formatTag({ name: target.name, value })

  const confirm = async () => {
    if (mode === 'value' && !value) return
    setBusy(true)
    setFailure(null)
    try {
      const r = await api.deleteTag(mode === 'name' ? { name: target.name } : { name: target.name, value })
      toast(r.changed === 0 ? 'Nothing carried it' : `Deleted · ${plural(r.changed, 'tag')} removed`)
      void refresh()
      onClose()
    } catch (e) {
      setFailure(errorMessage(e))
      setBusy(false)
    }
  }

  return (
    <ConfirmDialog
      open
      onClose={onClose}
      onConfirm={() => void confirm()}
      title={`Delete ${fixedValue ? formatTag(target) : target.name}?`}
      confirmLabel={mode === 'name' ? 'Delete tag' : 'Delete value'}
      danger
      busy={busy}
      confirmDisabled={mode === 'value' && !value}
    >
      <div className="tp-form">
        {!fixedValue && values.length > 0 && <ModePicker label="What to delete" mode={mode} onChange={setMode} />}
        {mode === 'value' && !fixedValue && <ValuePicker id={pickId} value={value} values={values} onChange={setValue} />}
        <p>
          Removes <span className="tp-code">{label}</span>
          {mode === 'name' ? belowText(below) : ''} from every item.
        </p>
        {count !== null && (
          <p>
            At least {formatCount(count)} {count === 1 ? 'item carries' : 'items carry'} it now, on the item itself or through a folder.
          </p>
        )}
        <p className="tp-note">{STANDING_LINE}</p>
        {failure && (
          <p className="form-error" role="alert">
            {failure}
          </p>
        )}
      </div>
    </ConfirmDialog>
  )
}

const WHO_HINT: Record<TagRule['write'], string> = {
  anyone: 'Anyone who can edit a file.',
  admins: 'Only admins.',
  service: 'Only that service account’s tokens, and admins.',
}

function RuleDialog({ prefix, rule, governing, onClose }: { prefix: string; rule: TagRule | null; governing: TagRule | null; onClose: () => void }) {
  const refresh = useRefreshAll()
  const formId = useId()
  const [p, setP] = useState(rule?.prefix ?? prefix)
  const [write, setWrite] = useState<TagRule['write']>(rule?.write ?? 'admins')
  const [service, setService] = useState(rule?.service_id ?? '')
  const [single, setSingle] = useState(rule?.single ?? false)
  const [description, setDescription] = useState(rule?.description ?? '')
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<string | null>(null)
  const services = useQuery({ queryKey: keys.adminServices, queryFn: ({ signal }) => api.adminServices(signal), enabled: write === 'service', staleTime: 60_000 })

  const parsed = parseName(p)
  const prefixError = p.trim() && 'error' in parsed ? parsed.error : null
  const ready = 'name' in parsed && (write !== 'service' || !!service)

  const submit = async () => {
    if (!('name' in parsed) || !ready) return
    setBusy(true)
    setFailure(null)
    try {
      await api.putTagRule({ prefix: parsed.name, write, service_id: write === 'service' ? service : null, single, description: description.trim() })
      toast(`Rule saved for ${parsed.name}`)
      void refresh()
      onClose()
    } catch (e) {
      setFailure(errorMessage(e))
      setBusy(false)
    }
  }

  return (
    <Dialog
      open
      onClose={onClose}
      title={rule ? `Rule for ${rule.prefix}` : 'New rule'}
      description="A rule covers a name and everything below it. It also stops others adding items to a folder that carries such a tag."
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form={formId} busy={busy} disabled={!ready}>
            Save rule
          </Button>
        </>
      }
    >
      <form
        id={formId}
        className="tp-form"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        <Field label="Applies to" htmlFor={`${formId}-prefix`} error={prefixError} hint={rule ? 'To cover another name, add a new rule.' : 'A name such as model.constructor.'}>
          <TextInput
            id={`${formId}-prefix`}
            value={p}
            readOnly={!!rule}
            autoFocus={!rule}
            data-autofocus={!rule || undefined}
            spellCheck={false}
            autoCapitalize="off"
            autoComplete="off"
            placeholder="asset.pipeline"
            onChange={(e) => setP(e.target.value)}
          />
        </Field>
        {!rule && governing && (
          <p className="tp-note">
            Today {prefix} follows the rule on {governing.prefix}: {ruleWho(governing).toLowerCase()}.
          </p>
        )}
        <div className="field">
          <span className="field-label">Who can write</span>
          <Segmented
            label="Who can write"
            value={write}
            onChange={setWrite}
            options={[
              { value: 'anyone', label: 'Anyone' },
              { value: 'admins', label: 'Admins' },
              { value: 'service', label: 'A service account' },
            ]}
          />
          <span className="field-hint">{WHO_HINT[write]}</span>
        </div>
        {write === 'service' && (
          <Field label="Service account" htmlFor={`${formId}-svc`} error={services.isError ? errorMessage(services.error) : null}>
            <Select id={`${formId}-svc`} value={service} onChange={(e) => setService(e.target.value)}>
              <option value="" disabled>
                {services.isPending ? 'Loading…' : 'Choose a service account'}
              </option>
              {/* Keep a rule's service listed even if it is no longer in the list. */}
              {rule?.service_id && rule.service && !services.data?.items.some((s) => s.id === rule.service_id) && (
                <option value={rule.service_id}>{rule.service.name}</option>
              )}
              {services.data?.items.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </Select>
          </Field>
        )}
        <Switch checked={single} onChange={setSingle} label="One value only" description="Adding a value replaces the one already there." />
        <Field label="Description" htmlFor={`${formId}-desc`} hint="Shown next to the lock on the Tags page.">
          <TextInput
            id={`${formId}-desc`}
            value={description}
            maxLength={500}
            placeholder="Why the rule is there"
            onChange={(e) => setDescription(e.target.value)}
          />
        </Field>
        {failure && (
          <p className="form-error" role="alert">
            {failure}
          </p>
        )}
      </form>
    </Dialog>
  )
}

function DeleteRuleDialog({ rule, onClose }: { rule: TagRule; onClose: () => void }) {
  const refresh = useRefreshAll()
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<string | null>(null)
  return (
    <ConfirmDialog
      open
      onClose={onClose}
      title={`Delete the rule on ${rule.prefix}?`}
      confirmLabel="Delete rule"
      danger
      busy={busy}
      onConfirm={() => {
        setBusy(true)
        api
          .deleteTagRule(rule.prefix)
          .then(() => {
            toast(`Rule on ${rule.prefix} deleted`)
            void refresh()
            onClose()
          })
          .catch((e: unknown) => {
            setFailure(errorMessage(e))
            setBusy(false)
          })
      }}
    >
      <p>The tags stay. Writing them falls back to the rule above, or to anyone who can edit a file.</p>
      {failure && (
        <p className="form-error" role="alert">
          {failure}
        </p>
      )}
    </ConfirmDialog>
  )
}
