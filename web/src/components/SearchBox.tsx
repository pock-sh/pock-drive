// The top bar's search box. Before typing: what you opened recently (yours
// alone, with Pause and Clear) and your recent searches. Typing: matching
// Folders and Files by name, then what's Inside files once typing pauses,
// then "Search everything". The best name is pre-selected, so Enter opens
// it; ⇧Enter always searches everything. A combobox: focus stays in the
// box, ↑/↓ move a highlight announced through aria-activedescendant.
// Rows and their order: lib/searchRows.ts.
import { useEffect, useId, useMemo, useReducer, useRef, useState, useSyncExternalStore, type FocusEvent, type FormEvent, type KeyboardEvent, type RefObject } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useLocation, useNavigate, useSearchParams } from 'react-router'
import { api, coverUrl, previewThumbUrl, thumbnailUrl } from '../api/client'
import { keys, useNode } from '../api/queries'
import type { DriveNode, SearchHit } from '../api/types'
import { formatRelative } from '../lib/format'
import { useHereFolder } from '../lib/here'
import { useOnePopover } from '../lib/popovers'
import { usePins } from '../lib/pins'
import {
  COMBO_CLOSED,
  NO_FILTERS,
  addRecent,
  comboReducer,
  createLatestRequest,
  filtersFromParams,
  filtersToParams,
  highlightParts,
  hitPath,
  readRecent,
  removeRecent,
  searchApiQuery,
} from '../lib/search'
import { CONTENT_DELAY, CONTENT_MIN_CHARS, NAMES_DELAY, SECTION_LABEL, buildRows, pathLabel, type NodeRow, type Row } from '../lib/searchRows'
import { useSession } from '../lib/session'
import { useVisitActions, useVisits } from '../lib/visits'
import { FileIcon } from './FileIcon'
import { Icon } from './Icon'
import { Kbd, Spinner } from './ui'
import '../styles/search.css'

interface Live {
  /** What the results answer (query + scope); only the latest request ever lands here. */
  key: string
  items: SearchHit[]
  error: boolean
}

const keyOf = (q: string, folder: string | null) => `${folder ?? ''}\u0000${q}`
/** A row's identity, kept while rows arrive around it. */
const rowKey = (row: Row) => (row.kind === 'node' ? `${row.section}:${row.node.id}` : row.kind === 'query' ? `q:${row.q}` : 'all')
const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

/** A phone's search field is too narrow for the whole placeholder: it gets the short one. */
const NARROW = '(max-width: 600px)'
function useNarrow() {
  return useSyncExternalStore(
    (on) => {
      if (typeof window.matchMedia !== 'function') return () => {}
      const m = window.matchMedia(NARROW)
      m.addEventListener('change', on)
      return () => m.removeEventListener('change', on)
    },
    () => typeof window.matchMedia === 'function' && window.matchMedia(NARROW).matches,
  )
}

export function SearchBox({ inputRef }: { inputRef: RefObject<HTMLInputElement | null> }) {
  const narrow = useNarrow()
  // Search by meaning only where the drive has an embedder (GET /config).
  const byMeaning = useQuery({ queryKey: keys.config, queryFn: api.config, staleTime: Infinity }).data?.embedder === true
  const navigate = useNavigate()
  const location = useLocation()
  const [params] = useSearchParams()
  const { me } = useSession()
  const uid = useId()
  const listId = `${uid}-list`
  const wrapRef = useRef<HTMLDivElement>(null)
  const onSearch = location.pathname === '/search'
  const [q, setQ] = useState(onSearch ? (params.get('q') ?? '') : '')
  const [combo, dispatch] = useReducer(comboReducer, COMBO_CLOSED)
  const [live, setLive] = useState<Live | null>(null)
  const [inside, setInside] = useState<Live | null>(null)
  const [meaningDown, setMeaningDown] = useState(false)
  const [recent, setRecent] = useState(() => readRecent(me.user.id))
  // Asked for when the box opens (and again then if a visit or a change made it out of date), never on mount.
  const visits = useVisits('all', 20, { enabled: combo.open })
  // "Clear history…" asks first; closing the box forgets the question.
  const [clearing, setClearing] = useState(false)
  if (clearing && !combo.open) setClearing(false)
  const pins = usePins()
  const visitActions = useVisitActions()

  useEffect(() => {
    if (onSearch) setQ(params.get('q') ?? '')
  }, [onSearch, params])

  // The folder you're in (or the results page's folder) can scope the search.
  // (Folder URLs are paths; the folder page says which folder it is.)
  const openFolder = useHereFolder()
  const pathFolder = openFolder ?? /^\/f\/([^/]+)/.exec(location.pathname)?.[1] ?? null
  const where = pathFolder ?? (onSearch ? params.get('folder') : null)
  const hereNode = useNode(where)
  // Search doesn't reach generated files: inside a generated folder there is no "here" to offer.
  const here = hereNode.data?.node.generated ? null : where
  const initialScope = onSearch && params.get('folder') ? 'here' : 'everywhere'
  const [scope, setScope] = useState<'here' | 'everywhere'>(initialScope)
  // A scope picked in one folder doesn't follow you into the next: moving resets it.
  const [scopeFor, setScopeFor] = useState(here)
  if (scopeFor !== here) {
    setScopeFor(here)
    setScope(initialScope)
  }
  const folderId = here && scope === 'here' ? here : null
  const hereName = hereNode.data?.node.name || 'this folder'

  const trimmed = q.trim()
  const key = keyOf(trimmed, folderId)
  const wantInside = trimmed.length >= CONTENT_MIN_CHARS

  const searcher = useMemo(
    () =>
      createLatestRequest<{ q: string; folder: string | null }, SearchHit[]>({
        delay: NAMES_DELAY,
        key: (x) => keyOf(x.q, x.folder),
        run: async (x, signal) => (await api.search(searchApiQuery(x.q, { ...NO_FILTERS, folder: x.folder }, { quick: true }), signal)).items,
        onResult: (x, items) => setLive({ key: keyOf(x.q, x.folder), items, error: false }),
        onError: (x) => setLive({ key: keyOf(x.q, x.folder), items: [], error: true }),
      }),
    [],
  )
  // Inside files: once typing pauses, a few ranked hits (no reranker, not recorded).
  const looker = useMemo(
    () =>
      createLatestRequest<{ q: string; folder: string | null }, SearchHit[]>({
        delay: CONTENT_DELAY,
        key: (x) => keyOf(x.q, x.folder),
        run: async (x, signal) => {
          const r = await api.search(searchApiQuery(x.q, { ...NO_FILTERS, folder: x.folder }, { lite: true }), signal)
          // The last answer says whether meaning search is working now.
          setMeaningDown(r.semantic === false)
          return r.items
        },
        onResult: (x, items) => setInside({ key: keyOf(x.q, x.folder), items, error: false }),
        onError: (x) => setInside({ key: keyOf(x.q, x.folder), items: [], error: true }),
      }),
    [],
  )
  useEffect(
    () => () => {
      searcher.cancel()
      looker.cancel()
    },
    [searcher, looker],
  )
  useEffect(() => {
    if (!combo.open || !trimmed) return searcher.cancel()
    searcher.update({ q: trimmed, folder: folderId })
  }, [combo.open, trimmed, folderId, searcher])
  useEffect(() => {
    if (!combo.open || !wantInside) return looker.cancel()
    looker.update({ q: trimmed, folder: folderId })
  }, [combo.open, trimmed, wantInside, folderId, looker])

  const fresh = live?.key === key
  const insideFresh = inside?.key === key
  const visitList = visits.data?.items ?? []
  const paused = visits.data?.paused ?? false
  const { rows, preselect } = buildRows({
    q: trimmed,
    names: trimmed && live ? live.items : null,
    fresh,
    content: insideFresh ? inside.items : null,
    // Scoped to a folder, your own items show only from the server's answer.
    visits: folderId ? [] : visitList,
    pins: folderId ? [] : (pins.data ?? []),
    searches: recent,
  })
  const nodeRows = rows.filter((r): r is NodeRow => r.kind === 'node')
  const showPanel = combo.open && (!!trimmed || rows.length > 0 || !!here || paused)
  const optId = (i: number) => `${uid}-opt-${i}`

  const close = () => dispatch({ type: 'close' })
  // One top-bar popover at a time: opening this closes the bell, and the bell closes this.
  useOnePopover('search', showPanel, close)
  const leave = () => {
    close()
    inputRef.current?.blur()
  }

  /** The full search: words in names, contents and meaning, with the results page's filters kept. */
  const searchAll = (text = trimmed) => {
    if (!text) return
    setRecent(addRecent(me.user.id, text))
    const keep = onSearch ? filtersFromParams(params) : NO_FILTERS
    navigate(`/search?${filtersToParams(text, { ...keep, folder: folderId })}`)
    leave()
  }

  const hrefOf = (row: NodeRow, reveal = false) => hitPath({ node: row.node, location: row.location }, me.root_id, { open: reveal ? 'select' : 'preview' })

  /** Which result was opened, for judging ranking later (docs/search.md, click log). */
  const logOpen = (row: NodeRow, i: number) => {
    if (!trimmed) return
    const section = row.pinned && row.section !== 'content' ? 'pinned' : row.section
    api.searchOpened({ q: trimmed, node_id: row.node.id, rank: i + 1, section, surface: 'box' }).catch(() => {})
  }

  const activate = (row: Row, i: number, how: { newTab?: boolean; reveal?: boolean } = {}) => {
    if (row.kind === 'all') return searchAll()
    if (row.kind === 'query') {
      setQ(row.q)
      return searchAll(row.q)
    }
    logOpen(row, i)
    if (trimmed) setRecent(addRecent(me.user.id, trimmed))
    const href = hrefOf(row, how.reveal)
    if (how.newTab) {
      window.open(href, '_blank', 'noopener')
      return
    }
    navigate(href)
    setQ('')
    leave()
  }

  // The highlight follows the row the person chose, not its position: groups
  // arriving later (contents, your history) must not move it onto another item.
  // The reducer's index counts only for the render right after an arrow or a hover.
  const anchor = useRef<{ state: typeof combo; key: string | null }>({ state: COMBO_CLOSED, key: null })
  let active = -1
  if (combo.open && !combo.moved) active = preselect
  else if (combo.open && anchor.current.state === combo && anchor.current.key !== null) {
    const key = anchor.current.key
    active = rows.findIndex((r) => rowKey(r) === key)
  } else if (combo.open) {
    active = combo.active < rows.length ? combo.active : -1
    anchor.current = { state: combo, key: active >= 0 ? rowKey(rows[active]!) : null }
  }
  /** Moves start from the row highlighted now. */
  const move = (delta: 1 | -1, count: number) => {
    dispatch({ type: 'hover', index: active })
    dispatch({ type: 'move', delta, count })
  }

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    const count = rows.length
    switch (e.key) {
      case 'ArrowDown':
      case 'ArrowUp':
        e.preventDefault()
        if (!combo.open) dispatch({ type: 'move', delta: e.key === 'ArrowDown' ? 1 : -1, count, from: preselect })
        else move(e.key === 'ArrowDown' ? 1 : -1, count)
        break
      case 'Enter': {
        e.preventDefault()
        if (e.shiftKey) return searchAll()
        const row = active >= 0 ? rows[active] : undefined
        if (row) activate(row, active, { newTab: e.metaKey || e.ctrlKey, reveal: e.altKey })
        else searchAll()
        break
      }
      case 'Escape':
        // Close, then clear, then leave the box.
        e.preventDefault()
        if (combo.open && showPanel) close()
        else if (q) setQ('')
        else {
          leave()
          ;(document.querySelector('[data-primary-list]') as HTMLElement | null)?.focus()
        }
        break
      case 'Delete': {
        const row = active >= 0 ? rows[active] : undefined
        if (row?.kind === 'query') {
          e.preventDefault()
          setRecent(removeRecent(me.user.id, row.q))
          move(-1, count - 1)
        } else if (row?.kind === 'node' && row.section === 'recent') {
          e.preventDefault()
          void visitActions.remove([row.node])
        }
        break
      }
    }
  }

  const onBlur = (e: FocusEvent) => {
    // Moving to the chips or the history controls keeps it open.
    if (!wrapRef.current?.contains(e.relatedTarget as Node | null)) close()
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    searchAll()
  }

  const pre = preselect >= 0 ? rows[preselect] : undefined
  const folders = nodeRows.filter((r) => r.section === 'folders').length
  const files = nodeRows.filter((r) => r.section === 'files').length
  const contents = nodeRows.filter((r) => r.section === 'content').length
  const lookingInside = !!trimmed && wantInside && !insideFresh
  const status = !trimmed
    ? ''
    : !fresh
      ? 'Searching…'
      : live?.error
        ? 'Couldn’t search names.'
        : [
            folders || files ? `${folders ? `${folders} ${folders === 1 ? 'folder' : 'folders'}` : ''}${folders && files ? ', ' : ''}${files ? `${files} ${files === 1 ? 'file' : 'files'}` : ''}.` : 'No names match.',
            contents ? `${contents} inside files.` : '',
            pre?.kind === 'node' ? `Enter opens ${pre.node.name}.` : '',
          ]
            .filter(Boolean)
            .join(' ')

  // Rows in runs of one section, each run a labelled group.
  const groups: { section: NodeRow['section'] | null; start: number; rows: Row[] }[] = []
  rows.forEach((row, i) => {
    const section = row.kind === 'node' ? row.section : null
    const last = groups[groups.length - 1]
    if (last && last.section === section) last.rows.push(row)
    else groups.push({ section, start: i, rows: [row] })
  })

  const renderRow = (row: Row, i: number) => (
    <div
      key={rowKey(row)}
      id={optId(i)}
      role="option"
      aria-selected={i === active}
      className={`sq-row sq-${row.kind === 'node' ? 'hit' : row.kind === 'query' ? 'recent' : 'all'} ${i === active ? 'is-active' : ''} ${row.kind === 'node' && row.section !== 'recent' && row.section !== 'content' && !fresh ? 'is-stale' : ''}`}
      onMouseMove={() => i !== active && dispatch({ type: 'hover', index: i })}
      onClick={(e) => activate(row, i, { newTab: e.metaKey || e.ctrlKey })}
    >
      {row.kind === 'node' ? (
        <NodeRowView row={row} q={trimmed} />
      ) : row.kind === 'query' ? (
        <>
          <Icon name="clock" size={16} />
          <span className="sq-name" dir="auto">
            {row.q}
          </span>
          {/* A pointer shortcut only: an option holds nothing interactive (Delete removes the highlighted one). */}
          <span
            className="sq-remove"
            aria-hidden="true"
            data-remove={row.q}
            title="Remove from recent searches"
            onMouseDown={(e) => e.preventDefault()}
            onClick={(e) => {
              e.stopPropagation()
              setRecent(removeRecent(me.user.id, row.q))
            }}
          >
            <Icon name="x" size={13} />
          </span>
        </>
      ) : (
        <>
          <Icon name="search" size={16} />
          <span className="sq-name">
            Search everything for “<strong>{trimmed}</strong>”{folderId ? ` in ${hereName}` : ''}
          </span>
          <span className="sq-enter" aria-hidden="true">
            {preselect >= 0 ? '⇧↵' : '↵'}
          </span>
        </>
      )}
    </div>
  )

  return (
    <div className="search-wrap" ref={wrapRef} onBlur={onBlur}>
      <form className="search" role="search" onSubmit={submit}>
        <Icon name="search" size={17} />
        <input
          ref={inputRef}
          type="search"
          role="combobox"
          aria-expanded={showPanel}
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={showPanel && active >= 0 ? optId(active) : undefined}
          aria-label="Search the drive"
          aria-describedby={`${uid}-hint`}
          autoComplete="off"
          spellCheck={false}
          value={q}
          onChange={(e) => {
            setQ(e.target.value)
            dispatch({ type: 'typed' })
          }}
          onFocus={() => dispatch({ type: 'open' })}
          onClick={() => dispatch({ type: 'open' })}
          onKeyDown={onKeyDown}
          placeholder={narrow ? 'Search the drive' : 'Search folders, files, contents…'}
        />
        <span id={`${uid}-hint`} className="sr-only">
          Enter opens the highlighted result; Shift+Enter searches everything. Delete removes a highlighted recent search or recently opened item.
        </span>
        {trimmed && combo.open && !fresh && <Spinner size={13} />}
        <Kbd>/</Kbd>
      </form>
      {showPanel && (
        /* Clicks inside never take focus from the box (the history buttons excepted). */
        <div className="sq sq-v2" onMouseDown={(e) => e.preventDefault()}>
          {here && (
            <div className="sq-scope" role="group" aria-label="Search in">
              <button type="button" className={`sq-chip ${scope === 'here' ? 'is-on' : ''}`} aria-pressed={scope === 'here'} onClick={() => setScope('here')}>
                <Icon name="folder" size={13} />
                In {hereName}
              </button>
              <button type="button" className={`sq-chip ${scope === 'everywhere' ? 'is-on' : ''}`} aria-pressed={scope === 'everywhere'} onClick={() => setScope('everywhere')}>
                <Icon name="drive" size={13} />
                Everywhere
              </button>
            </div>
          )}
          {!trimmed && visits.data && (visitList.length > 0 || paused) && (
            <div className="sq-tools" role="group" aria-label="Recently opened settings">
              {clearing ? (
                <>
                  {/* Clearing can't be undone (the server keeps no copy), so it asks once, in place, as the Recent page does. */}
                  <span className="sq-tools-note sq-tools-ask">Clear everything you opened? It can’t be undone.</span>
                  <button
                    type="button"
                    className="sq-tool"
                    onClick={() => {
                      setClearing(false)
                      void visitActions.clear()
                    }}
                  >
                    Clear
                  </button>
                  <button type="button" className="sq-tool" onClick={() => setClearing(false)}>
                    Keep
                  </button>
                </>
              ) : (
                <>
                  <span className="sq-tools-note">{paused ? 'Not remembering what you open' : 'Only you see this'}</span>
                  <button type="button" className="sq-tool" onClick={() => void visitActions.setPaused(!paused)}>
                    <Icon name={paused ? 'play' : 'pause'} size={12} />
                    {paused ? 'Resume' : 'Pause'}
                  </button>
                  {visitList.length > 0 && (
                    <button type="button" className="sq-tool" onClick={() => setClearing(true)}>
                      <Icon name="x" size={12} />
                      Clear history…
                    </button>
                  )}
                </>
              )}
            </div>
          )}
          <div className="sq-list" role="listbox" id={listId} aria-label={trimmed ? `Results for ${trimmed}` : 'Recently opened and recent searches'}>
            {groups.map((g) =>
              g.section ? (
                <div key={`${g.section}:${g.start}`} role="group" aria-labelledby={`${uid}-h-${g.section}`} className={`sq-group sq-group-${g.section}`}>
                  <div role="presentation" id={`${uid}-h-${g.section}`} className="sq-head">
                    {SECTION_LABEL[g.section]}
                  </div>
                  {g.rows.map((row, k) => renderRow(row, g.start + k))}
                </div>
              ) : (
                <div key={`x:${g.start}`} role="group" aria-labelledby={g.rows[0]?.kind === 'query' ? `${uid}-h-q` : undefined} className={g.rows[0]?.kind === 'query' ? 'sq-group' : 'sq-group sq-group-all'}>
                  {g.rows[0]?.kind === 'query' && (
                    <div role="presentation" id={`${uid}-h-q`} className="sq-head">
                      Recent searches
                    </div>
                  )}
                  {g.rows.map((row, k) => renderRow(row, g.start + k))}
                </div>
              ),
            )}
          </div>
          {lookingInside && fresh && (
            <p className="sq-pending">
              <Spinner size={12} /> Looking inside files…
            </p>
          )}
          {trimmed && insideFresh && inside.error && <p className="sq-empty">Couldn’t look inside files just now. Search everything to try again.</p>}
          {trimmed && fresh && live?.error && <p className="sq-empty">Couldn’t search names just now.</p>}
          {trimmed && fresh && !live?.error && nodeRows.length === 0 && (!wantInside || insideFresh) && (
            <p className="sq-empty">
              Nothing named “{trimmed}”. Press Enter to search inside files{byMeaning && !meaningDown ? ' and by meaning' : ''}.
            </p>
          )}
          {!trimmed && rows.length === 0 && <p className="sq-empty">{paused ? 'Type to search folders and files by name.' : 'Folders and files you open show here. Type to search by name, and inside files once you pause.'}</p>}
          {trimmed && (
            <div className="sq-foot" aria-hidden="true">
              <span>
                <Kbd>↵</Kbd> open
              </span>
              <span>
                <Kbd>⇧↵</Kbd> all results
              </span>
              <span>
                <Kbd>{isMac ? '⌘↵' : 'Ctrl↵'}</Kbd> new tab
              </span>
              <span>
                <Kbd>{isMac ? '⌥↵' : 'Alt↵'}</Kbd> show in folder
              </span>
              <span>
                <Kbd>esc</Kbd> close
              </span>
            </div>
          )}
        </div>
      )}
      {/* Always mounted, so the first change is announced too. */}
      <span className="sr-only" role="status" aria-live="polite">
        {showPanel ? status : ''}
      </span>
    </div>
  )
}

function NodeRowView({ row, q }: { row: NodeRow; q: string }) {
  const n = row.node
  const place = pathLabel(row.path) || (n.parent_id ? '' : 'Drive')
  return (
    <>
      <HitIcon node={n} />
      <span className="sq-text">
        <span className="sq-name" title={n.name}>
          {/* One text box: the highlight pieces flow as text and the whole name ends in "…". Its own
              direction, so a right-to-left name reads right but starts where the others do. */}
          <span className="sq-name-text" dir="auto">
            <Marked text={n.name} q={q} />
          </span>
          {row.pinned && (
            <span className="sq-badge" title="Pinned">
              <Icon name="pin" size={12} />
              <span className="sr-only">, pinned</span>
            </span>
          )}
          {row.recent && row.section !== 'recent' && (
            <span className="sq-badge" title="You opened this recently">
              <Icon name="clock" size={12} />
              <span className="sr-only">, opened recently</span>
            </span>
          )}
        </span>
        {row.snippet && (
          <span className="sq-snip">
            <Marked text={isMarkdown(n) ? plainMarkdown(row.snippet.text) : row.snippet.text} q={q} />
          </span>
        )}
        <span className="sq-meta">
          {place}
          {place && n.kind === 'file' ? ' · ' : ''}
          {n.kind === 'file' ? formatRelative(n.updated_at, undefined, { past: true }) : ''}
        </span>
      </span>
    </>
  )
}

/** Thumbnail or cover when there is one (falling back to the icon), else the type icon. */
function HitIcon({ node: n }: { node: DriveNode }) {
  const [failed, setFailed] = useState(false)
  const src = failed
    ? null
    : n.kind === 'file' && n.thumbnail
      ? thumbnailUrl(n)
      : n.kind === 'folder' && n.cover_id
        ? coverUrl(n)
        : n.thumbnail_from
          ? previewThumbUrl(n.thumbnail_from)
          : null
  if (src) return <img className="sq-thumb" src={src} alt="" loading="lazy" decoding="async" onError={() => setFailed(true)} />
  // In a box the thumbnail's size, so names line up whichever a row has.
  return (
    <span className="sq-ico">
      <FileIcon kind={n.kind} mime={n.mime} name={n.name} size={20} restricted={n.restricted} />
    </span>
  )
}

function isMarkdown(n: Pick<DriveNode, 'name' | 'mime'>) {
  return /\.(md|markdown|mdx)$/i.test(n.name) || (n.mime ?? '').startsWith('text/markdown')
}

/** A snippet of a Markdown file as words: no **, #, `, table pipes or link targets. */
export function plainMarkdown(text: string): string {
  return text
    .replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1')
    // Snippets come with their lines run together: markers can sit mid-text.
    .replace(/^\s*>\s+/, '')
    .replace(/(^|\s)#{1,6}\s+/g, '$1')
    .replace(/(^|\s)([-*+]|\d+[.)])\s+(?=\S)/g, '$1· ')
    .replace(/\*\*|__|~~|`+/g, '')
    .replace(/(^|\s)[*_]([^*_\s][^*_]*?)[*_](?=\s|[.,;:!?]|$)/g, '$1$2')
    .replace(/\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?/g, ' ')
    .replace(/\s*\|\s*/g, ' · ')
    .replace(/\s+/g, ' ')
    .replace(/·(\s*·)+/g, '·')
    .replace(/^(\s*·\s*)+|(\s*·\s*)+$/g, '')
    .trim()
}

export function Marked({ text, q }: { text: string; q: string }) {
  const parts = useMemo(() => joinMarks(highlightParts(text, q)), [text, q])
  return <>{parts.map((p, i) => (i % 2 === 1 ? <mark key={i}>{p}</mark> : p ? <span key={i}>{p}</span> : null))}</>
}

/**
 * Highlight parts alternate text, mark, text…: marks with only spaces between
 * become one ("Avengers Tower" reads as one match, not two with a gap).
 */
export function joinMarks(parts: string[]): string[] {
  const out = [...parts]
  for (let i = 1; i + 2 < out.length; ) {
    if (/^\s+$/.test(out[i + 1]!) && out[i + 2]) {
      out.splice(i, 3, out[i]! + out[i + 1]! + out[i + 2]!)
    } else {
      i += 2
    }
  }
  return out
}
