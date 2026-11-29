import { useMemo, useState, type ReactNode } from 'react'
import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { api } from '../api/client'
import { derivativeUrl } from '../api/governance'
import { keys, useNode } from '../api/queries'
import type { SearchHit } from '../api/types'
import { FileIcon } from '../components/FileIcon'
import { FolderResults } from '../components/FolderResults'
import { Icon } from '../components/Icon'
import { IndexDot } from '../components/IndexStatus'
import { SaveSearchButton, SavedSearchList } from '../components/SavedSearches'
import { Marked } from '../components/SearchBox'
import { FilterBar } from '../components/SearchFilters'
import { useTagFilterBar } from '../components/TagFilters'
import { GroupByButton, useRememberedView, type TagViewControls } from '../components/TagColumns'
import { TagTable, type ResultsLayout } from '../components/TagTable'
import { Badge, Button, EmptyState, ErrorState, MOD, Segmented, Spinner } from '../components/ui'
import { citeLabel, formatBytes, formatRelative, locatorFragment, mediaMatch, relevanceLevel, type MediaMatch } from '../lib/format'
import { SEARCH_TYPE_INFO, dateLabel, filtersFromParams, filtersToParams, hasFilters, hitPath, searchApiQuery, uniqueHits, type SearchFilters } from '../lib/search'
import { useSession } from '../lib/session'
import { filtersFromParams as tagFiltersFromParams, withFilters } from '../lib/tags'
import { propertyNames, sortByTag, tagSortKey } from '../lib/tagview'
import { usePref } from '../lib/theme'

/** "PDFs, Drawings · Last 7 days · Created by me": the heading of a search without words. */
function describe(f: SearchFilters) {
  const parts = [
    f.types.map((t) => SEARCH_TYPE_INFO[t].label).join(', '),
    f.after || f.before ? dateLabel(f.after, f.before) : '',
    f.owner === 'me' ? 'Created by me' : f.owner ? 'Created by someone' : '',
  ].filter(Boolean)
  return parts.join(' · ')
}

/** A browse (filters, no words) pages by cursor; this many a page. */
const BROWSE_PAGE = 50

const LAYOUTS = ['results', 'list', 'board'] as const
/** A search with words keeps the server's order: a tag column sorts what is loaded. */
export const RANKED_SORT_NOTE = 'Sorts the results loaded here: a search with words can’t be sorted by the server'

/** "Results" (hits and passages), "List" (a table with tag columns) and, while grouped, "Board". */
export function LayoutSwitch({ value, grouped, onChange }: { value: ResultsLayout; grouped: boolean; onChange: (v: ResultsLayout) => void }) {
  return (
    <Segmented
      label="Layout"
      value={value}
      onChange={onChange}
      options={[
        { value: 'results', label: 'Results', icon: 'search', title: 'Results with the passages that matched' },
        { value: 'list', label: 'List', icon: 'list', title: 'List with tag columns' },
        ...(grouped ? [{ value: 'board' as const, label: 'Board', icon: 'board' as const }] : []),
      ]}
    />
  )
}

/** The tag view's layout and controls for a results page; grouping moves "Results" to the list. */
export function useResultsLayout(groupBy: string) {
  const [pref, setPref] = usePref<ResultsLayout>('search-layout', 'results', LAYOUTS)
  const layout: ResultsLayout = pref === 'board' && !groupBy ? 'list' : pref
  return [layout, setPref] as const
}

/** Hits in a tag column's order (a ranked search sorts what it has loaded). */
export function sortHits(hits: SearchHit[], name: string, order: 'asc' | 'desc'): SearchHit[] {
  const byId = new Map(hits.map((h) => [h.node.id, h]))
  return sortByTag(
    hits.map((h) => h.node),
    name,
    order,
  ).map((n) => byId.get(n.id)!)
}

/** What "Group by" offers: properties on these hits, and what is already chosen. */
export function groupNamesFor(hits: SearchHit[], columns: string[], groupBy: string): string[] {
  const names = new Set([...propertyNames(hits.map((h) => h.node)), ...columns])
  if (groupBy) names.add(groupBy)
  return [...names].sort()
}

export function SearchPage() {
  const navigate = useNavigate()
  const { me } = useSession()
  const [params, setParams] = useSearchParams()
  const q = (params.get('q') ?? '').trim()
  const filters = filtersFromParams(params)
  const tagKey = params.getAll('tag').join('\n')
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const tags = useMemo(() => tagFiltersFromParams(params), [tagKey])
  const [limit, setLimit] = useState(30)
  // Weak matches are held back unless asked for (per query).
  const [allFor, setAllFor] = useState<string | null>(null)
  const all = allFor !== null && allFor === q
  const enabled = q.length > 0 || hasFilters(filters) || tags.length > 0
  const ranked = q.length > 0
  const remembered = useRememberedView('search')
  const [layout, setLayout] = useResultsLayout(remembered.groupBy)
  const [tagSort, setTagSort] = useState<{ name: string; order: 'asc' | 'desc' } | null>(null)
  // The results list shows matching folders as their own group; tables and a tag sort keep them inline.
  const groupFolders = ranked && layout === 'results' && !tagSort
  const base = searchApiQuery(q, filters, { limit: ranked ? limit : BROWSE_PAGE, all, groupFolders })
  const tagged = tags.length ? { ...base, tag: tags } : base
  // A browse sorts on the server; a ranked search sorts what came back, below.
  const query = tagSort && !ranked ? { ...tagged, sort: tagSortKey(tagSort.name), order: tagSort.order } : tagged
  const rankedRes = useQuery({
    queryKey: keys.search(query),
    queryFn: ({ signal }) => api.search(query, signal),
    enabled: enabled && ranked,
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  })
  // Without words the server browses, newest first, a page at a time.
  const browseRes = useInfiniteQuery({
    queryKey: keys.searchPages(query),
    queryFn: ({ pageParam, signal }) => api.search({ ...query, cursor: pageParam ?? undefined }, signal),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled: enabled && !ranked,
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  })
  const res = ranked ? rankedRes : browseRes
  const folderNode = useNode(filters.folder)
  const folderName = folderNode.data?.node.name || 'this folder'
  // Each change is a history entry, so back/forward walk through filters.
  const setFilters = (f: SearchFilters) => {
    setLimit(30)
    setParams(withFilters(filtersToParams(q, f), tags))
  }
  const setTags = (next: string[]) => {
    setLimit(30)
    setParams(withFilters(params, next))
  }
  const tagBar = useTagFilterBar({ filters: tags, onChange: setTags, facetsParams: searchApiQuery(q, filters), scope: 'search' })

  const bar = (
    <>
      <FilterBar filters={filters} onChange={setFilters} folderName={folderName} />
      {tagBar.chips && <div className="tf-active tf-active-search">{tagBar.chips}</div>}
    </>
  )
  const page = (body: ReactNode) => (
    <div className={`tf-layout ${tagBar.panel ? 'has-aside' : ''}`}>
      {body}
      {tagBar.panel}
    </div>
  )
  const tagView: TagViewControls = {
    columns: remembered.columns,
    onColumns: (next) => {
      remembered.setColumns(next)
      if (tagSort && !next.includes(tagSort.name)) setTagSort(null)
    },
    groupBy: remembered.groupBy,
    onGroupBy: (name) => {
      remembered.setGroupBy(name)
      if (name && layout === 'results') setLayout('list')
    },
    sort: {
      name: tagSort?.name ?? null,
      order: tagSort?.order ?? 'asc',
      onChange: (name) => setTagSort(tagSort?.name === name ? { name, order: tagSort.order === 'asc' ? 'desc' : 'asc' } : { name, order: 'asc' }),
      note: ranked ? RANKED_SORT_NOTE : undefined,
    },
    folderId: filters.folder ?? undefined,
  }

  if (!enabled) {
    return page(
      <div className="search-page">
        <header className="titleblock">
          <div className="titleblock-text">
            <h1 className="titleblock-name">Search</h1>
          </div>
          <div className="titleblock-actions">{tagBar.button}</div>
        </header>
        {bar}
        <div className="page-center">
          <EmptyState icon="search" title="Search the drive">
            Search finds files by name and by what’s inside them: words in PDFs and drawings, slides, transcripts. Or pick a filter to browse, like all drawings changed in the last week.
            Press / or {MOD === '⌘' ? '⌘K' : 'Ctrl+K'} from anywhere.
          </EmptyState>
          <SavedSearchList />
        </div>
      </div>,
    )
  }

  const loaded = ranked ? (rankedRes.data?.items ?? []) : uniqueHits(browseRes.data?.pages)
  const items = ranked && tagSort ? sortHits(loaded, tagSort.name, tagSort.order) : loaded
  const groupNames = groupNamesFor(loaded, remembered.columns, remembered.groupBy)
  const folders = (groupFolders && rankedRes.data?.folders) || []
  const moreFolders = groupFolders ? (rankedRes.data?.more_folders ?? 0) : 0
  const total = items.length + folders.length
  const hidden = ranked ? (rankedRes.data?.hidden ?? 0) : 0
  const semantic = ranked ? rankedRes.data?.semantic : true
  const capped = !ranked && !!browseRes.data?.pages.some((p) => p.capped)
  const countLabel = ranked
    ? `${total}${items.length >= limit || moreFolders > 0 ? '+' : ''} results`
    : `${items.length}${browseRes.hasNextPage ? '+' : ''} results`
  const showWeak = (
    <Button variant="ghost" onClick={() => setAllFor(q)} busy={res.isFetching}>
      Show {hidden === 1 ? 'the weaker match' : `${hidden} weaker matches`}
    </Button>
  )
  const asTable = layout !== 'results'
  return page(
    <div className={`search-page ${asTable ? 'is-table' : ''}`}>
      <header className="titleblock">
        <div className="titleblock-text">
          <h1 className="titleblock-name">{q ? `Results for “${q}”` : describe(filters) || 'Filtered'}</h1>
          <div className="titleblock-meta">
            {res.data && <span>{total === 1 && !moreFolders ? '1 result' : countLabel}</span>}
            {tagSort ? <span>Sorted by {tagSort.name}{tagSort.order === 'desc' ? ', descending' : ''}</span> : !q && res.data && <span>Newest first</span>}
            {res.isFetching && <Spinner size={13} />}
          </div>
        </div>
        <div className="titleblock-actions">
          {tagBar.button}
          <GroupByButton available={groupNames} value={remembered.groupBy} onChange={tagView.onGroupBy} />
          <LayoutSwitch value={layout} grouped={!!remembered.groupBy} onChange={setLayout} />
          <SaveSearchButton q={q} filters={filters} tags={tags} columns={remembered.columns} groupBy={remembered.groupBy} />
        </div>
      </header>
      {bar}
      {q && res.data && !semantic && (
        <p className="search-note" role="note">
          <Icon name="info" size={15} /> Keyword only: meaning-based search is unavailable right now, so results match exact words.
        </p>
      )}
      {res.isPending ? (
        <div className="page-center">
          <Spinner size={20} label="Searching" />
        </div>
      ) : res.isError ? (
        <ErrorState error={res.error} onRetry={() => void res.refetch()} />
      ) : total === 0 && q && hidden > 0 ? (
        <div className="page-center">
          <EmptyState icon="search" title="No close matches" action={showWeak}>
            Nothing in the drive closely matches “{q}”. Try other words for the same thing, or loosen the filters.
          </EmptyState>
        </div>
      ) : total === 0 ? (
        <div className="page-center">
          <EmptyState icon="search" title="No matches">
            {q ? 'Try fewer or different words, or loosen the filters. ' : 'Nothing matches these filters. '}
            Files that were just uploaded can take a minute to become searchable.
          </EmptyState>
        </div>
      ) : asTable ? (
        <TagTable
          hits={items}
          layout={layout === 'board' ? 'board' : 'list'}
          view={tagView}
          label={q ? `Results for ${q}` : 'Results'}
          hasMore={ranked ? items.length >= limit && limit < 100 : browseRes.hasNextPage}
          loadingMore={ranked ? res.isFetching : browseRes.isFetchingNextPage}
          loadError={!ranked && browseRes.isFetchNextPageError}
          onLoadMore={ranked ? () => setLimit(100) : () => void browseRes.fetchNextPage()}
          onOpen={(hit) => navigate(hitPath(hit, me.root_id, { open: 'select' }))}
        />
      ) : (
        <>
          <FolderResults folders={folders} more={moreFolders} q={q} onMore={() => setFilters({ ...filters, types: ['folder'] })} />
          {folders.length > 0 && items.length > 0 && <h2 className="folder-results-h">Files</h2>}
          <ol className={`results ${res.isPlaceholderData ? 'is-stale' : ''}`}>
            {items.map((hit, i) => (
              <Result key={hit.node.id} hit={hit} q={q} rank={ranked ? folders.length + i + 1 : undefined} />
            ))}
          </ol>
          {!ranked ? (
            browseRes.hasNextPage ? (
              <div className="results-more">
                <Button onClick={() => void browseRes.fetchNextPage()} busy={browseRes.isFetchingNextPage}>
                  Load more
                </Button>
              </div>
            ) : (
              capped && (
                <div className="results-more results-weak">
                  <span>Results stop at the 20,000 newest matches. Add a filter to narrow them.</span>
                </div>
              )
            )
          ) : items.length >= limit && limit < 100 ? (
            <div className="results-more">
              <Button onClick={() => setLimit(100)} busy={res.isFetching}>
                Show more results
              </Button>
            </div>
          ) : (
            q &&
            hidden > 0 &&
            !all && (
              <div className="results-more results-weak">
                <span>Less related results are hidden.</span>
                {showWeak}
              </div>
            )
          )}
        </>
      )}
    </div>,
  )
}

/** One search hit: the item, where it is, and the passages that matched (also used by saved searches). */
export function Result({ hit, q, rank }: { hit: SearchHit; q: string; rank?: number }) {
  const navigate = useNavigate()
  const { me } = useSession()
  const n = hit.node
  const open = (at?: string) => {
    // The click log (docs/search.md): only for a ranked search's results page.
    if (rank && q) api.searchOpened({ q, node_id: n.id, rank, section: 'results', surface: 'page' }).catch(() => {})
    navigate(hitPath(hit, me.root_id, { open: 'select', at }))
  }
  const loc = hit.location
  return (
    <li className="result">
      <div className="result-row">
        <button type="button" className="result-main" onClick={() => open()}>
          <FileIcon kind={n.kind} mime={n.mime} name={n.name} size={22} restricted={n.restricted} />
          <span className="result-text">
            <span className="result-name">
              <Marked text={n.name} q={q} />
              <IndexDot node={n} />
            </span>
            <span className="result-meta">
              {n.kind === 'file' ? `${formatBytes(n.size)}, ` : ''}modified {formatRelative(n.updated_at, undefined, { past: true })}
              {n.updated_by?.name ? ` by ${n.updated_by.name}` : ''}
            </span>
          </span>
          <Relevance hit={hit} />
        </button>
        {loc && (
          <Link className="result-loc" to={loc.id === me.root_id ? '/' : `/f/${loc.id}`} title={`Open ${loc.name || 'Drive'}`}>
            <Icon name="folder" size={14} />
            <span>{loc.id === me.root_id ? 'Drive' : loc.name}</span>
          </Link>
        )}
      </div>
      {hit.snippets.length > 0 && (
        <ul className="snippets">
          {hit.snippets.slice(0, 3).map((s, i) => {
            const media = mediaMatch(s)
            if (media) {
              return (
                <li key={i} className="snippet">
                  <MediaSnippet nodeId={n.id} m={media} onOpen={() => open(media.fragment || undefined)} />
                </li>
              )
            }
            const chip = citeLabel(s.locator)
            const frag = locatorFragment(s.locator)
            return (
              <li key={i} className="snippet">
                {chip && (
                  <button type="button" className="locator" onClick={() => open(frag || undefined)} title={`Open at ${chip.toLowerCase()}`}>
                    {chip}
                  </button>
                )}
                <p>
                  <Marked text={s.text} q={q} />
                </p>
              </li>
            )
          })}
        </ul>
      )}
    </li>
  )
}

/** A video shot or sound window that matched: the shot's still and when, opening the player there. */
function MediaSnippet({ nodeId, m, onOpen }: { nodeId: string; m: MediaMatch; onOpen: () => void }) {
  const [noStill, setNoStill] = useState(false)
  return (
    <button type="button" className="media-match" onClick={onOpen} title={m.at ? `Play from ${m.at}` : 'Play'}>
      {m.frame !== null && !noStill ? (
        <img className="media-match-still" src={derivativeUrl(nodeId, `frame-${m.frame}`)} alt="" loading="lazy" decoding="async" draggable={false} onError={() => setNoStill(true)} />
      ) : (
        <span className="media-match-icon" aria-hidden="true">
          <Icon name={m.kind === 'video' ? 'play' : 'music'} size={14} />
        </span>
      )}
      <span>{m.label}</span>
    </button>
  )
}

const MATCH_HOW: Record<SearchHit['match'], string> = {
  keyword: 'by its words',
  semantic: 'by meaning',
  both: 'by its words and meaning',
  filter: '',
}

/** How closely a hit matches: three bars and a word, with how it matched on hover. */
function Relevance({ hit }: { hit: SearchHit }) {
  const r = relevanceLevel(hit.relevance)
  if (!r) {
    return hit.match === 'semantic' || hit.match === 'both' ? (
      <Badge tone="accent" title="Matched by meaning, not only exact words">
        {hit.match === 'both' ? 'Words and meaning' : 'Meaning'}
      </Badge>
    ) : null
  }
  const bars = r.level === 'strong' ? 3 : r.level === 'good' ? 2 : 1
  return (
    <span className={`relevance relevance-${r.level}`} title={`${r.label} (${Math.round((hit.relevance ?? 0) * 100)}%), found ${MATCH_HOW[hit.match]}`}>
      <span className="relevance-bars" aria-hidden="true">
        {[1, 2, 3].map((i) => (
          <i key={i} className={i <= bars ? 'on' : undefined} />
        ))}
      </span>
      {r.label}
    </span>
  )
}
