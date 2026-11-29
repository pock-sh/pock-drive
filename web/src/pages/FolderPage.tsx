import { useCallback, useEffect, useMemo, useState } from 'react'
import { Navigate, useLocation, useNavigate, useParams, useSearchParams } from 'react-router'
import { keepPreviousData, useInfiniteQuery, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, isApiError, type SearchQuery, type SortKey, type SortOrder } from '../api/client'
import { flatten, keys, useChildren, useNode } from '../api/queries'
import type { DriveNode } from '../api/types'
import { NodeBrowser } from '../components/NodeBrowser'
import { GeneratedFolderNote } from '../components/Generated'
import { ManagedFolderBanner } from '../components/ManagedFolder'
import { PathBar } from '../components/PathBar'
import { SaveSearchButton } from '../components/SavedSearches'
import { useTagFilterBar } from '../components/TagFilters'
import { useRememberedView, type TagViewControls } from '../components/TagColumns'
import { Icon } from '../components/Icon'
import { Badge, Button, EmptyState, ErrorState, Skeleton, Spinner } from '../components/ui'
import { ROLE_LABEL, formatCount, formatDate, formatDateTime } from '../lib/format'
import { useSetHereFolder } from '../lib/here'
import { useIndexWatch } from '../lib/indexWatch'
import { childUrl, driveCrumbs, driveFolderUrl, editText, joinPath, locationTarget } from '../lib/paths'
import { useSession } from '../lib/session'
import { shownKind } from '../lib/shortcuts'
import { NO_FILTERS, uniqueHits } from '../lib/search'
import { filtersFromParams, withFilters } from '../lib/tags'
import { GROUP_LIMIT, sortByTag, tagSortKey } from '../lib/tagview'
import { usePref } from '../lib/theme'
import { useRecordVisit } from '../lib/visits'


const SORTS = ['name', 'updated', 'size'] as const
const ORDERS = ['asc', 'desc'] as const
/** A filtered folder pages through search's browse, up to its limit of 200 a page. */
const BROWSE_PAGE = 100

/**
 * How a tag column sorts here: a filtered folder asks search (`server`); a
 * plain folder loads its remaining pages up to 1,000 children and sorts them
 * itself (`client`); past 1,000 it asks search's browse for everything below
 * it in that order (`browse`), when the folder can be browsed.
 */
type FolderTagSort = { name: string; order: SortOrder; via: 'server' | 'client' | 'browse' }

/**
 * A folder with tag filters lists everything below it that matches (search's
 * browse path, newest first or by a tag, paged by cursor), not just its own children.
 */
function useFilteredListing(folderId: string | undefined, filters: string[], sort: { name: string; order: SortOrder } | null, enabled: boolean) {
  const sortName = sort?.name
  const sortOrder = sort?.order
  const query: SearchQuery = useMemo(
    () => ({ folder_id: folderId, tag: filters, limit: BROWSE_PAGE, ...(sortName ? { sort: tagSortKey(sortName), order: sortOrder } : {}) }),
    [folderId, filters, sortName, sortOrder],
  )
  const res = useInfiniteQuery({
    queryKey: keys.searchPages(query),
    queryFn: ({ pageParam, signal }) => api.search({ ...query, cursor: pageParam ?? undefined }, signal),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled,
    // The old matches stay on screen while a new filter's load.
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  })
  const nodes = useMemo(() => uniqueHits(res.data?.pages).map((h) => h.node), [res.data])
  return { res, nodes, capped: !!res.data?.pages.some((p) => p.capped) }
}

/** The frozen folder last browsed and the folders its listing leads into. */
type PublicationTrail = { pub: string; ids: string[] }

/** The folders a listing opens: its folders, and the folders its shortcuts lead to. */
function folderIds(nodes: DriveNode[]): string[] {
  return nodes.flatMap((n) => (n.kind === 'folder' ? [n.id] : n.kind === 'shortcut' && n.target?.kind === 'folder' ? [n.target.id] : []))
}

/** The address with `?publication=` set (or removed), keeping everything else. */
function withPublication(search: string, pub: string | null): string {
  const q = new URLSearchParams(search)
  if (pub) q.set('publication', pub)
  else q.delete('publication')
  const qs = q.toString()
  return qs ? `?${qs}` : ''
}

/** "/" (the root) and the permalink "/f/<id>", which moves on to the folder's path URL. */
export function FolderPage() {
  const { me } = useSession()
  const params = useParams()
  const id = params.id ?? me.root_id
  // Remount per folder: selection, rename and dialogs belong to one folder.
  return <Folder key={id} id={id} rootId={me.root_id} />
}

/** "/drive/Projects/435%20Bourke": the folder at that path; a file's path ("…/plan.pdf#page=3") previews it there. */
export function DrivePathPage() {
  const { me } = useSession()
  const location = useLocation()
  const navigate = useNavigate()
  const segments = locationTarget(location.pathname)?.segments ?? []
  const path = joinPath(segments)
  const q = useQuery({
    queryKey: keys.resolve(path),
    queryFn: () => api.resolve({ path }),
    enabled: segments.length > 0,
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  })

  if (segments.length === 0) return <Navigate to={`/${location.search}`} replace />
  if (q.data) {
    if (q.data.kind === 'folder') return <Folder key={q.data.id} id={q.data.id} rootId={me.root_id} />
    // A file's path: its folder, with the file previewed (keyed by the folder, so stepping stays put).
    const asFile = shownKind(q.data) !== 'folder'
    if (asFile && q.data.parent_id) return <Folder key={q.data.parent_id} id={q.data.parent_id} rootId={me.root_id} file={q.data} />
    return <Navigate to={`/n/${q.data.id}`} replace />
  }
  if (q.isError) {
    if (isApiError(q.error) && q.error.status === 404) {
      return (
        <div className="page-center">
          <EmptyState icon="lock" title="This folder isn’t available" action={<Button onClick={() => navigate('/')}>Go to Drive</Button>}>
            Nothing is at {path}, or you don’t have access to it. It may have been renamed or moved.
          </EmptyState>
        </div>
      )
    }
    return (
      <div className="page-center">
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      </div>
    )
  }
  return (
    <div className="page-center">
      <Spinner size={22} label="Opening" />
    </div>
  )
}

function Folder({ id, rootId, file }: { id: string; rootId: string; file?: DriveNode }) {
  const isRoot = id === rootId
  const navigate = useNavigate()
  const location = useLocation()
  const qc = useQueryClient()
  const [search, setSearch] = useSearchParams()
  const [sortKey, setSortKey] = usePref<SortKey>('sort', 'name', SORTS)
  const [sortOrder, setSortOrder] = usePref<SortOrder>('order', 'asc', ORDERS)
  const tagParams = search.getAll('tag').join('\n')
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const filters = useMemo(() => filtersFromParams(search), [tagParams])
  const filtered = filters.length > 0
  const remembered = useRememberedView(id)
  const [sortState, setTagSort] = useState<FolderTagSort | null>(null)
  // A server sort belongs to the filtered view, the others to the plain folder.
  const tagSort = sortState && (sortState.via === 'server') === filtered ? sortState : null
  const sortBrowse = tagSort?.via === 'browse'
  const flat = filtered || sortBrowse
  // Inside a frozen folder (a publication), folders open by id, which loses the
  // path through it: `?publication=` keeps its frozen results. Opening a folder
  // the publication listed (a shortcut's target among them) straight from that
  // listing carries it on; the trail is gone once the listing is left, so a
  // folder opened from search or a bookmark shows its own results.
  const asked = search.get('publication')
  const [adopted, setAdopted] = useState(() => {
    if (asked) return null
    const trail = qc.getQueryData<PublicationTrail>(keys.publicationTrail)
    return trail?.ids.includes(id) ? trail.pub : null
  })
  const publication = asked ?? adopted ?? undefined
  const node = useNode(id, publication)
  // A publication whose frozen copy is gone (failed or deleted freeze, or no
  // longer readable): drop it and say so quietly; the results are live.
  const [lostPublication, setLostPublication] = useState(false)
  const publicationState = node.data?.node.id === id ? node.data.node.publication_state : undefined
  useEffect(() => {
    if (publicationState !== 'gone') return
    setLostPublication(true)
    setAdopted(null)
    if (asked) navigate(`${location.pathname}${withPublication(location.search, null)}${location.hash}`, { replace: true })
  }, [publicationState, asked, navigate, location.pathname, location.search, location.hash])
  const children = useChildren(flat ? null : id, sortKey, sortOrder, publication)
  // Filtered at the root: no folder_id, so people who can't open the root still see what they can.
  // Sorting the plain root needs the folder: search won't browse with nothing to go on.
  const browse = useFilteredListing(filtered && isRoot ? undefined : id, filters, tagSort?.via === 'client' ? null : tagSort, flat)
  const listed = useMemo(() => {
    if (flat) return browse.nodes
    const rows = flatten(children.data)
    return tagSort?.via === 'client' ? sortByTag(rows, tagSort.name, tagSort.order) : rows
  }, [flat, browse.nodes, children.data, tagSort])
  // Flat (filtered) listings too: indexing never reaches the live stream.
  const indexing = useIndexWatch(listed)
  const nodes = listed
  const listing = flat ? browse.res : children
  // Sorting a plain folder by a tag: its other pages first, up to 1,000 children.
  const sortLoading = tagSort?.via === 'client' && !!children.hasNextPage && listed.length < GROUP_LIMIT && !children.isFetchNextPageError
  const sortCapped = tagSort?.via === 'client' && !!children.hasNextPage && listed.length >= GROUP_LIMIT
  // Search's browse needs a folder the person can read; at a root they can't open, sort what is loaded.
  const canBrowse = !!node.data?.node.can.read
  // Grouping loads pages itself (through the browser); only one of them asks.
  const grouping = !!remembered.groupBy
  useEffect(() => {
    if (sortLoading && !grouping && !children.isFetchingNextPage) void children.fetchNextPage({ cancelRefetch: false })
  }, [sortLoading, grouping, children])
  useEffect(() => {
    if (sortCapped && canBrowse && tagSort) setTagSort({ ...tagSort, via: 'browse' })
  }, [sortCapped, canBrowse, tagSort])
  useSetHereFolder(isRoot ? null : id)
  useRecordVisit(isRoot ? null : id)
  const setFilters = (next: string[]) => setSearch(withFilters(search, next))
  const facetsParams = useMemo(() => ({ folder_id: isRoot ? undefined : id }), [isRoot, id])
  const filterBar = useTagFilterBar({ filters, onChange: setFilters, facetsParams, scope: 'folder' })

  // The URL follows the folder's path: permalinks move on to it, renames and moves update it.
  // With a file previewed, the path is the folder's plus the file's name.
  const data = node.data
  const folderUrl = data && data.node.id === id ? driveFolderUrl(data.path, data.node, rootId) : null
  useEffect(() => {
    if (!data || data.node.id !== id) return
    // A publication carried on from the folder before goes into the address.
    const qs = adopted && !asked ? withPublication(location.search, adopted) : location.search
    if (!folderUrl) {
      // A folder above is hidden: the permalink is the only address.
      if (qs !== location.search) navigate(`${location.pathname}${qs}${location.hash}`, { replace: true })
      return
    }
    const want = locationTarget(folderUrl)
    const here = locationTarget(location.pathname)
    const hereFolder = here && file ? here.segments.slice(0, -1) : here?.segments
    // Seeded either way: closing a file's preview goes back to the folder's path without a reload.
    if (want && want.segments.length > 0) qc.setQueryData(keys.resolve(joinPath(want.segments)), data.node)
    const same = !!here && !!want && hereFolder?.join('/') === want.segments.join('/')
    if (same && qs === location.search) return
    navigate(`${file ? childUrl(folderUrl, file.name) : folderUrl}${qs}${location.hash}`, { replace: true })
  }, [data, id, rootId, folderUrl, file, location.pathname, location.search, location.hash, navigate, qc, adopted, asked])

  // Remember which folders this publication leads into while its listing is
  // shown; leaving it, or anywhere else, forgets them.
  const listedFolder = node.data?.node
  // A publication still freezing is kept too, so its frozen results appear once it is ready.
  const inPublication =
    listedFolder?.publication?.id ?? (listedFolder?.publication_state === 'building' ? publication : undefined) ?? (listedFolder?.frozen_at ? id : undefined)
  const childData = children.data
  useEffect(() => {
    if (!listedFolder || !inPublication) return void qc.removeQueries({ queryKey: keys.publicationTrail, exact: true })
    qc.setQueryData<PublicationTrail>(keys.publicationTrail, { pub: inPublication, ids: folderIds(flatten(childData)) })
    return () => qc.removeQueries({ queryKey: keys.publicationTrail, exact: true })
  }, [listedFolder, inPublication, childData, qc])

  // A listed file's own address; resolving it is seeded so opening it doesn't reload the folder.
  const urlFor = useCallback(
    (n: DriveNode) => {
      if (!folderUrl || n.parent_id !== id || shownKind(n) === 'folder') return null
      const url = childUrl(folderUrl, n.name)
      qc.setQueryData(keys.resolve(joinPath(locationTarget(url)?.segments ?? [])), n)
      return url
    },
    [folderUrl, id, qc],
  )
  const filePaths = useMemo(() => ({ previewId: file?.id ?? null, urlFor, folderUrl: folderUrl ?? `/f/${id}` }), [file?.id, urlFor, folderUrl, id])

  const onSort = (k: SortKey) => {
    // From a tag column back to a built-in one: that column, as it was.
    if (tagSort) {
      setTagSort(null)
      if (k === sortKey) return
    }
    if (k === sortKey) setSortOrder(sortOrder === 'asc' ? 'desc' : 'asc')
    else {
      setSortKey(k)
      setSortOrder(k === 'name' ? 'asc' : 'desc')
    }
  }

  const onTagSort = (name: string) => {
    if (tagSort?.name === name) return setTagSort({ ...tagSort, order: tagSort.order === 'asc' ? 'desc' : 'asc' })
    // A plain folder sorts here once its pages are in (see sortLoading), else search's browse does.
    const via = filtered ? 'server' : sortBrowse ? 'browse' : 'client'
    setTagSort({ name, order: 'asc', via })
  }
  const tagView: TagViewControls = {
    columns: remembered.columns,
    onColumns: (next) => {
      remembered.setColumns(next)
      if (tagSort && !next.includes(tagSort.name)) setTagSort(null)
    },
    groupBy: remembered.groupBy,
    onGroupBy: remembered.setGroupBy,
    sort: { name: tagSort?.name ?? null, order: tagSort?.order ?? 'asc', onChange: onTagSort },
    folderId: isRoot ? undefined : id,
  }

  if (node.isError) {
    if (isApiError(node.error) && node.error.status === 404) {
      return (
        <div className="page-center">
          <EmptyState icon="lock" title="This folder isn’t available" action={<Button onClick={() => navigate('/')}>Go to Drive</Button>}>
            It doesn’t exist, or you don’t have access to it. If someone sent you this link, ask them to share the folder with you.
          </EmptyState>
        </div>
      )
    }
    return (
      <div className="page-center">
        <ErrorState error={node.error} onRetry={() => void node.refetch()} />
      </div>
    )
  }

  const folder = node.data?.node
  const path = node.data?.path ?? []
  const title = folder ? (isRoot || !folder.parent_id ? 'Drive' : folder.name) : <Skeleton width={220} height={26} />
  const crumbs = driveCrumbs(path, folder && !isRoot && folder.parent_id ? folder : null, rootId)
  const pathText = editText({ segments: crumbs.slice(1).map((c) => c.label) })

  // Said once: the publication this folder was opened in (by name, so an
  // address carrying ?publication= never changes what is shown silently),
  // or the frozen folder itself.
  const pub = folder?.publication && folder.publication.id !== folder.id ? folder.publication : undefined
  const frozenAt = pub?.frozen_at ?? folder?.frozen_at ?? folder?.publication?.frozen_at
  const frozen = !folder ? null : pub ? (
    <Badge icon="clock" title={`Generated files here are the ones frozen in ${pub.name ?? 'the publication'} on ${formatDateTime(pub.frozen_at)}`}>
      {`Frozen copy from ${pub.name ?? 'the publication'}`}
    </Badge>
  ) : frozenAt || folder.frozen ? (
    <Badge icon="clock" title={frozenAt ? `Generated files here stay as they were on ${formatDateTime(frozenAt)}` : 'Generated files here stay as they were when the folder was frozen'}>
      {frozenAt ? `Frozen ${formatDate(frozenAt)}` : 'Frozen'}
    </Badge>
  ) : folder.publication_state === 'building' ? (
    <Badge icon="clock" title="The publication is being frozen; until it is ready, generated files here are the current ones">
      Freezing…
    </Badge>
  ) : lostPublication ? (
    <span className="muted">The frozen copy is no longer available; showing current results</span>
  ) : null

  const count = listed.length
  const folderName = isRoot ? 'Drive' : !folder ? 'this folder' : folder.parent_id ? folder.name : 'Drive'
  const meta = folder && (
    <>
      <span>
        {listing.isPending
          ? 'Loading…'
          : `${formatCount(count)}${listing.hasNextPage ? '+' : ''} ${filtered ? 'matching ' : ''}${count === 1 ? 'item' : 'items'}`}
      </span>
      {tagSort ? (
        <span>
          Sorted by {tagSort.name}
          {tagSort.order === 'desc' ? ', descending' : ''}
          {sortLoading ? ' · loading the rest…' : sortCapped && !canBrowse ? ` · Sorted within the first ${formatCount(GROUP_LIMIT)}` : ''}
        </span>
      ) : (
        filtered && <span>Newest first</span>
      )}
      {folder.sealed && <Badge icon="lock">Sealed</Badge>}
      {folder.managed_tree && (
        <Badge icon="bot" title={`Only ${folder.managed_tree.managed_by.name} adds, renames, moves or removes items here`}>
          {folder.managed_tree.yours ? 'Managed by your service' : `Managed by ${folder.managed_tree.managed_by.name}`}
        </Badge>
      )}
      {folder.restricted && (
        <Badge tone="warn" icon="lock" title="Access from parent folders stops here">
          Restricted
        </Badge>
      )}
      {folder.generated ? (
        <GeneratedFolderNote g={folder.generated} />
      ) : (
        folder.role !== 'manager' && <span className="muted">You’re a {ROLE_LABEL[folder.role].toLowerCase()} here</span>
      )}
      {frozen}
      {indexing.pending > 0 && <span className="muted">{formatCount(indexing.pending)} {indexing.pending === 1 ? 'file' : 'files'} being indexed</span>}
    </>
  )

  const sel = search.get('sel')
  const at = search.get('at')
  const parentHref = crumbs.length > 1 ? crumbs[crumbs.length - 2]?.href : undefined

  return (
    <NodeBrowser
      mode="folder"
      folder={folder ? { ...folder, name: isRoot || !folder.parent_id ? 'Drive' : folder.name } : undefined}
      path={path}
      nodes={nodes}
      loading={listing.isPending}
      error={listing.isError ? listing.error : null}
      onRetry={() => void listing.refetch()}
      // While a sort loads the folder's pages, the list doesn't page as well.
      hasMore={listing.hasNextPage && !(sortLoading && !grouping)}
      loadingMore={listing.isFetchingNextPage}
      loadMoreError={listing.isFetchNextPageError}
      onLoadMore={() => void listing.fetchNextPage()}
      // A flat listing comes from search, which sorts only by tag columns.
      sort={flat ? undefined : { key: sortKey, order: sortOrder, onChange: onSort }}
      tagView={folder?.generated ? undefined : tagView}
      columns={['modified', 'modifiedBy', 'size']}
      title={title}
      crumbs={folder ? <PathBar crumbs={crumbs} editValue={pathText} /> : undefined}
      meta={meta}
      label={folder ? `Contents of ${isRoot ? 'Drive' : folder.name}` : 'Folder contents'}
      empty={filtered ? <FilteredEmpty onClear={() => setFilters([])} /> : <FolderEmpty folder={folder} />}
      initialSelect={sel}
      initialFragment={at}
      filePaths={filePaths}
      onUp={folder?.parent_id && parentHref ? () => navigate(parentHref) : undefined}
      // Tags and search don't reach generated files: nothing to filter by.
      toolbarExtra={folder?.generated ? undefined : filterBar.button}
      listHeader={
        filtered ? (
          <div className="tf-active tf-active-folder">
            {filterBar.chips}
            <p className="tf-scope">
              <Icon name="filter" size={14} aria-hidden="true" />
              <span>
                Showing everything in <strong>{folderName}</strong> matching the filters
                {browse.capped && ', from its 20,000 newest matches'}
              </span>
              <span aria-hidden="true">·</span>
              <button type="button" className="link-btn" onClick={() => setFilters([])}>
                Clear
              </button>
              <span className="tf-scope-save">
                <SaveSearchButton
                  q=""
                  filters={{ ...NO_FILTERS, folder: isRoot ? null : id }}
                  tags={filters}
                  columns={remembered.columns}
                  groupBy={remembered.groupBy}
                  label="Save as view"
                />
              </span>
            </p>
          </div>
        ) : sortBrowse && tagSort ? (
          <div className="tf-active tf-active-folder">
            <p className="tf-scope">
              <Icon name="list" size={14} aria-hidden="true" />
              <span>
                Sorted by <strong>{tagSort.name}</strong> across everything in <strong>{folderName}</strong>, folders inside it included
                {browse.capped && ', from its 20,000 newest items'}
              </span>
              <span aria-hidden="true">·</span>
              <button type="button" className="link-btn" onClick={() => setTagSort(null)}>
                Back to this folder
              </button>
            </p>
          </div>
        ) : folder?.managed_tree ? (
          <ManagedFolderBanner folder={folder} />
        ) : undefined
      }
      aside={filterBar.panel}
    />
  )
}

function FilteredEmpty({ onClear }: { onClear: () => void }) {
  return (
    <EmptyState icon="search" title="Nothing here matches these filters" action={<Button onClick={onClear}>Clear filters</Button>}>
      Nothing in this folder or the folders inside it has these tags. Remove a filter to widen the view.
    </EmptyState>
  )
}

function FolderEmpty({ folder }: { folder?: DriveNode }) {
  if (folder?.generated) {
    return <EmptyState icon="generated" title="Nothing is made here">Its rule found nothing in the item’s sources to make files from.</EmptyState>
  }
  if (folder?.can.upload) {
    return (
      <EmptyState icon="upload" title="This folder is empty">
        Drag files or folders here, or use Upload. Everything you add is searchable by its contents.
      </EmptyState>
    )
  }
  return <EmptyState icon="folder" title="Nothing here yet">When people add files to this folder, they’ll appear here.</EmptyState>
}
