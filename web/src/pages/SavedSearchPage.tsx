import { useMemo, useState } from 'react'
import { keepPreviousData, useInfiniteQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useParams } from 'react-router'
import { api, errorMessage, type SearchQuery } from '../api/client'
import { keys } from '../api/queries'
import type { SavedSearch, SearchHit } from '../api/types'
import { ConfirmDialog } from '../components/Dialog'
import { Icon } from '../components/Icon'
import { useSavedPin } from '../components/SavedSearches'
import { useTagFilterBar } from '../components/TagFilters'
import { GroupByButton, type TagViewControls } from '../components/TagColumns'
import { TagTable, type ResultsLayout } from '../components/TagTable'
import { toast } from '../components/Toast'
import { Button, EmptyState, ErrorState, Spinner } from '../components/ui'
import { describeSaved, searchUrlFor } from '../lib/discover'
import { hitPath, uniqueHits } from '../lib/search'
import { useSession } from '../lib/session'
import { tagSortKey } from '../lib/tagview'
import { LayoutSwitch, RANKED_SORT_NOTE, Result, groupNamesFor, sortHits, useResultsLayout } from './SearchPage'

/** A browse (no words) pages by cursor; this many a page. */
const BROWSE_PAGE = 50

/** The saved definition as /search params, for refining it here and for its facets. "Me" stays "me": the server reads it as whoever asks. */
export function savedQuery(s: SavedSearch, now: number): SearchQuery {
  return {
    q: s.q || undefined,
    type: s.type.length ? s.type.join(',') : undefined,
    modified_after: s.modified_within_days ? new Date(now - s.modified_within_days * 86_400_000).toISOString() : undefined,
    owner: s.owner ?? undefined,
    folder_id: s.folder?.id ?? undefined,
  }
}

const same = (a: readonly string[], b: readonly string[]) => a.length === b.length && a.every((x, i) => x === b[i])

/** Columns and grouping changed here and not saved (absent: as saved). */
type ViewChange = { columns?: string[]; group_by?: string }

/** A smart folder: a saved search, run now as whoever opens it. */
export function SavedSearchPage() {
  const { id = '' } = useParams()
  // Remount per view: unsaved filters, columns and sorting belong to one view,
  // and "Update view" must never write one view's refinements into the next.
  return <SavedView key={id} id={id} />
}

function SavedView({ id }: { id: string }) {
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [limit, setLimit] = useState(BROWSE_PAGE)
  const [deleting, setDeleting] = useState(false)
  // Filters changed here and not saved (null: the view as saved).
  const [refined, setRefined] = useState<string[] | null>(null)
  const [viewChange, setViewChange] = useState<ViewChange | null>(null)
  // `server`: a browse sorts on the server; a ranked view (words) sorts what it has loaded.
  const [tagSort, setTagSort] = useState<{ name: string; order: 'asc' | 'desc'; server: boolean } | null>(null)
  const [now] = useState(() => Date.now())
  const { me } = useSession()
  const serverSort = tagSort?.server ? { sort: tagSortKey(tagSort.name), order: tagSort.order } : undefined
  const res = useInfiniteQuery({
    queryKey: serverSort ? [...keys.savedResults(id, limit), serverSort] : keys.savedResults(id, limit),
    queryFn: ({ pageParam, signal }) => api.savedSearchResults(id, limit, signal, pageParam, serverSort),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  })
  const s = res.data?.pages[0]?.search
  const ranked = !!s?.q
  const base = useMemo(() => (s ? savedQuery(s, now) : null), [s, now])
  // A refinement runs as a plain search with the same definition and the new filters.
  const refinedQuery = useMemo(
    () => (base && refined ? { ...base, tag: refined.length ? refined : undefined, limit: base.q ? 100 : BROWSE_PAGE, ...serverSort } : null),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [base, refined, serverSort?.sort, serverSort?.order],
  )
  const refinedRes = useInfiniteQuery({
    queryKey: keys.searchPages(refinedQuery ?? {}),
    queryFn: ({ pageParam, signal }) => api.search({ ...refinedQuery!, cursor: pageParam ?? undefined }, signal),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled: !!refinedQuery,
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  })
  const pin = useSavedPin()
  const remove = useMutation({
    mutationFn: () => api.deleteSavedSearch(id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.savedSearches })
      toast('Saved search deleted.')
      navigate('/search', { replace: true })
    },
    onError: (e) => toast(errorMessage(e), { tone: 'danger' }),
  })
  const update = useMutation({
    mutationFn: (body: { tags?: string[] } & ViewChange) => api.updateSavedSearch(id, body),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: keys.savedSearches })
      setRefined(null)
      setViewChange(null)
      toast('View updated.')
    },
    onError: (e) => toast(errorMessage(e), { tone: 'danger' }),
  })

  const savedTags = s?.tags ?? []
  const filters = refined ?? savedTags
  // A view scoped to a folder the person can't open can't be re-run as a plain search here.
  const refinable = !!s && (!s.folder || !!s.folder.id)
  const tagBar = useTagFilterBar({
    filters,
    onChange: (next) => setRefined(same(next, savedTags) ? null : next),
    facetsParams: base ?? {},
    scope: 'search',
    readOnly: !refinable,
  })
  const savedColumns = s?.columns ?? []
  const savedGroup = s?.group_by ?? ''
  const columns = viewChange?.columns ?? savedColumns
  const groupBy = viewChange?.group_by ?? savedGroup
  const [pref, setPref] = useResultsLayout(groupBy)
  // A view saved with columns or a grouping opens as the list that shows
  // them; picking a layout here then wins.
  const [picked, setPicked] = useState<ResultsLayout | null>(null)
  const shaped = savedColumns.length > 0 || !!savedGroup
  const layout: ResultsLayout = picked === 'board' && !groupBy ? 'list' : (picked ?? (shaped && pref === 'results' ? 'list' : pref))
  const setLayout = (l: ResultsLayout) => {
    setPicked(l)
    setPref(l)
  }
  // A change that puts the view back as saved is no change.
  const changeView = (patch: ViewChange) => {
    const next = { ...viewChange, ...patch }
    if (next.columns && same(next.columns, savedColumns)) delete next.columns
    if (next.group_by !== undefined && next.group_by === savedGroup) delete next.group_by
    setViewChange(Object.keys(next).length ? next : null)
  }
  const tagView: TagViewControls = {
    columns,
    onColumns: (next) => {
      changeView({ columns: next })
      if (tagSort && !next.includes(tagSort.name)) setTagSort(null)
    },
    groupBy,
    onGroupBy: (name) => {
      changeView({ group_by: name })
      if (name && layout === 'results') setLayout('list')
    },
    sort: {
      name: tagSort?.name ?? null,
      order: tagSort?.order ?? 'asc',
      onChange: (name) => setTagSort(tagSort?.name === name ? { ...tagSort, order: tagSort.order === 'asc' ? 'desc' : 'asc' } : { name, order: 'asc', server: !ranked }),
      note: ranked ? RANKED_SORT_NOTE : undefined,
    },
    folderId: s?.folder?.id ?? undefined,
  }

  if (res.isPending) {
    return (
      <div className="page-center">
        <Spinner size={20} label="Searching" />
      </div>
    )
  }
  if (res.isError || !s) {
    return (
      <div className="page-center">
        <ErrorState error={res.error} onRetry={() => void res.refetch()} title="This saved search didn’t load" />
      </div>
    )
  }
  const shown = refined ? refinedRes : res
  const loaded: SearchHit[] = uniqueHits(shown.data?.pages)
  const items = ranked && tagSort ? sortHits(loaded, tagSort.name, tagSort.order) : loaded
  const asTable = layout !== 'results'
  const changed = !!refined || !!viewChange
  const first = shown.data?.pages[0]
  const count = `${items.length}${shown.hasNextPage || (ranked && !refined && items.length >= limit) ? '+' : ''}`
  return (
    <div className={`tf-layout ${tagBar.panel ? 'has-aside' : ''}`}>
      <div className={`search-page ${asTable ? 'is-table' : ''}`}>
        <header className="titleblock">
          <div className="titleblock-text">
            <h1 className="titleblock-name">{s.name}</h1>
            <div className="titleblock-meta">
              <span>{describeSaved(s)}</span>
              <span>{items.length === 1 ? '1 result' : `${count} results`}</span>
              {tagSort ? <span>Sorted by {tagSort.name}{tagSort.order === 'desc' ? ', descending' : ''}</span> : !s.q && <span>Newest first</span>}
              {!s.mine && <span className="muted">Shared by {s.created_by.name}</span>}
              {shown.isFetching && <Spinner size={13} />}
            </div>
          </div>
          <div className="titleblock-actions">
            {tagBar.button}
            <GroupByButton available={groupNamesFor(loaded, columns, groupBy)} value={groupBy} onChange={tagView.onGroupBy} />
            <LayoutSwitch value={layout} grouped={!!groupBy} onChange={setLayout} />
            <Link className="btn btn-ghost btn-s" to={searchUrlFor(s)} title="Open in search to change the words or filters">
              <Icon name="search" size={15} />
              <span>Refine</span>
            </Link>
            <Button size="s" variant="ghost" icon="pin" busy={pin.isPending} onClick={() => pin.mutate({ s, pin: !s.pinned })} aria-pressed={s.pinned}>
              {s.pinned ? 'Unpin' : 'Pin to sidebar'}
            </Button>
            {s.mine && (
              <Button size="s" variant="danger-ghost" icon="trash" onClick={() => setDeleting(true)}>
                Delete
              </Button>
            )}
          </div>
        </header>
        {(tagBar.chips || changed) && (
          <div className="tf-active tf-active-search">
            {tagBar.chips}
            {changed && (
              <p className="tf-scope" role="status">
                <Icon name="info" size={14} aria-hidden="true" />
                <span>
                  {refined
                    ? s.mine
                      ? 'These filters aren’t saved yet.'
                      : 'These filters are only for you, now; the view stays as it was saved.'
                    : s.mine
                      ? 'These columns and grouping aren’t saved yet.'
                      : 'These columns and grouping are only for you, now; the view stays as it was saved.'}
                </span>
                <button
                  type="button"
                  className="link-btn"
                  onClick={() => {
                    setRefined(null)
                    setViewChange(null)
                  }}
                >
                  Reset
                </button>
                {s.mine && (
                  <span className="tf-scope-save">
                    <Button size="s" variant="primary" busy={update.isPending} onClick={() => update.mutate({ ...(refined ? { tags: refined } : {}), ...viewChange })}>
                      Update view
                    </Button>
                  </span>
                )}
              </p>
            )}
          </div>
        )}
        {s.q && first && !first.semantic && (
          <p className="search-note" role="note">
            <Icon name="info" size={15} /> Keyword only: meaning-based search is unavailable right now, so results match exact words.
          </p>
        )}
        {shown.isPending ? (
          <div className="page-center">
            <Spinner size={20} label="Searching" />
          </div>
        ) : shown.isError ? (
          <ErrorState error={shown.error} onRetry={() => void shown.refetch()} />
        ) : items.length === 0 ? (
          <div className="page-center">
            <EmptyState icon="search" title="Nothing matches right now">
              {refined ? 'Nothing matches these filters. Remove one to widen the view.' : 'This search runs again each time you open it, so new files that match show up here.'}
            </EmptyState>
          </div>
        ) : asTable ? (
          <TagTable
            hits={items}
            layout={layout === 'board' ? 'board' : 'list'}
            view={tagView}
            label={s.name}
            hasMore={shown.hasNextPage || (ranked && !refined && items.length >= limit && limit < 100)}
            loadingMore={shown.isFetchingNextPage || (ranked && res.isFetching)}
            loadError={shown.isFetchNextPageError}
            onLoadMore={shown.hasNextPage ? () => void shown.fetchNextPage() : () => setLimit(100)}
            onOpen={(hit) => navigate(hitPath(hit, me.root_id, { open: 'select' }))}
          />
        ) : (
          <>
            <ol className={`results ${shown.isPlaceholderData ? 'is-stale' : ''}`}>
              {items.map((hit) => (
                <Result key={hit.node.id} hit={hit} q={s.q} />
              ))}
            </ol>
            {shown.hasNextPage ? (
              <div className="results-more">
                <Button onClick={() => void shown.fetchNextPage()} busy={shown.isFetchingNextPage}>
                  Load more
                </Button>
              </div>
            ) : (
              ranked &&
              !refined &&
              items.length >= limit &&
              limit < 100 && (
                <div className="results-more">
                  <Button onClick={() => setLimit(100)} busy={res.isFetching}>
                    Show more results
                  </Button>
                </div>
              )
            )}
          </>
        )}
        <ConfirmDialog
          open={deleting}
          onClose={() => setDeleting(false)}
          title={`Delete “${s.name}”?`}
          confirmLabel="Delete"
          danger
          busy={remove.isPending}
          onConfirm={() => remove.mutate()}
        >
          <p>The search goes for everyone it’s shared with. No files are touched.</p>
        </ConfirmDialog>
      </div>
      {tagBar.panel}
    </div>
  )
}
