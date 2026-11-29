import { useInfiniteQuery, useQuery, type InfiniteData, type QueryClient } from '@tanstack/react-query'
import { api, isApiError, type SortKey, type SortOrder } from './client'
import type { DriveNode, Page } from './types'

export const keys = {
  config: ['config'] as const,
  me: ['me'] as const,
  node: (id: string, publication?: string) => (publication ? (['node', id, publication] as const) : (['node', id] as const)),
  children: (id: string, sort?: SortKey, order?: SortOrder, publication?: string) =>
    sort ? (publication ? (['children', id, sort, order, publication] as const) : (['children', id, sort, order] as const)) : (['children', id] as const),
  /** The frozen folder last browsed and the folders it listed (FolderPage keeps `?publication=` going into them). */
  publicationTrail: ['publication-trail'] as const,
  versions: (id: string) => ['versions', id] as const,
  archive: (id: string) => ['archive', id] as const,
  activity: (id: string, routine?: boolean) => (routine === undefined ? (['activity', id] as const) : (['activity', id, routine] as const)),
  access: (id: string) => ['access', id] as const,
  links: (id: string) => ['links', id] as const,
  shareActivity: (id: string | null, days: number, link: string | null) => ['share-activity', id ?? 'all', days, link] as const,
  shared: ['shared'] as const,
  recent: ['recent'] as const,
  trash: ['trash'] as const,
  search: (query: object) => ['search', query] as const,
  /** A browse paged by cursor (filters, no words); with no query, every one of them. */
  searchPages: (query?: object) => (query === undefined ? (['search', 'pages'] as const) : (['search', 'pages', query] as const)),
  /** The list of saved searches; the prefix of their results too. */
  savedSearches: ['saved-searches'] as const,
  /** A saved search's results; with no id, every saved search's (not the list itself). */
  savedResults: (id?: string, limit?: number) =>
    id === undefined ? (['saved-searches', 'results'] as const) : limit === undefined ? (['saved-searches', 'results', id] as const) : (['saved-searches', 'results', id, limit] as const),
  duplicates: (kind: string, folder: string | null) => ['duplicates', kind, folder] as const,
  duplicatesOf: (id: string) => ['duplicates-of', id] as const,
  similar: (id: string) => ['similar', id] as const,
  passages: (id: string, q: string) => ['passages', id, q] as const,
  tokens: ['tokens'] as const,
  pendingUploads: ['uploads', 'pending'] as const,
  adminUsers: (q?: string) => (q === undefined ? (['admin', 'users'] as const) : (['admin', 'users', q] as const)),
  adminAccess: ['admin', 'access'] as const,
  adminDevices: ['admin', 'devices'] as const,
  clientReleases: ['admin', 'client-releases'] as const,
  devices: ['devices'] as const,
  deviceLink: (code: string) => ['device-link', code] as const,
  adminGroups: ['admin', 'groups'] as const,
  adminServices: ['admin', 'services'] as const,
  adminManagedFolders: ['admin', 'managed-folders'] as const,
  adminServiceTokens: (id: string) => ['admin', 'services', id, 'tokens'] as const,
  adminMembers: (id: string) => ['admin', 'members', id] as const,
  adminEvents: ['admin', 'events'] as const,
  adminStats: ['admin', 'stats'] as const,
  adminOverview: (days: number) => ['admin', 'overview', days] as const,
  text: (id: string, v?: string) => ['text', id, v ?? null] as const,
  pins: ['pins'] as const,
  resolve: (path: string) => ['resolve', path] as const,
  places: (id: string, box?: string) => (box === undefined ? (['places', id] as const) : (['places', id, box] as const)),
  /** A node's effective tags; the bare prefix covers every node (a folder's tags reach everything below it). */
  nodeTags: (id?: string) => (id === undefined ? (['node-tags'] as const) : (['node-tags', id] as const)),
  tagSuggestions: (id?: string) => (id === undefined ? (['tag-suggestions'] as const) : (['tag-suggestions', id] as const)),
  /** The vocabulary: autocomplete, values, tree, facets. */
  tags: ['tags'] as const,
  tagSearch: (q: string, folder?: string) => ['tags', 'search', q, folder ?? null] as const,
  tagValues: (name: string, q: string, folder?: string) => ['tags', 'values', name, q, folder ?? null] as const,
  /** One level of the vocabulary tree ('' = the top level). */
  tagTree: (prefix: string) => ['tags', 'tree', prefix] as const,
  /** How many names sit below one (the rename preview). */
  tagsBelow: (name: string) => ['tags', 'below', name] as const,
  /** Namespace rules; under `tags` so an admin change refreshes them with the tree. */
  tagRules: ['tags', 'rules'] as const,
  /** Facets for one result set (the search params, tags included). */
  tagFacets: (params: object) => ['tags', 'facets', params] as const,
  liveActivity: (scope?: 'mine' | 'all') => (scope ? (['activity-live', scope] as const) : (['activity-live'] as const)),
}

export const PAGE_LIMIT = 500

/** Don't retry what retrying won't fix. */
export function shouldRetry(count: number, err: unknown) {
  if (isApiError(err) && err.status >= 400 && err.status < 500 && err.status !== 429) return false
  return count < 2
}

export function useNode(id: string | null | undefined, publication?: string) {
  return useQuery({ queryKey: keys.node(id ?? '', publication), queryFn: () => (publication ? api.node(id!, publication) : api.node(id!)), enabled: !!id })
}

export function useChildren(id: string | null | undefined, sort: SortKey, order: SortOrder, publication?: string) {
  return useInfiniteQuery({
    queryKey: keys.children(id ?? '', sort, order, publication),
    queryFn: ({ pageParam, signal }) => api.children(id!, { sort, order, cursor: pageParam, limit: PAGE_LIMIT, ...(publication ? { publication } : {}) }, signal),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled: !!id,
    // No timer here: re-listing a big folder every few seconds while its
    // files are indexed cost megabytes a tick. Index dots are kept current by
    // useIndexWatch (lib/indexWatch), new and changed files by the live stream.
  })
}

export function usePaged(key: readonly unknown[], fetchPage: (cursor: string | null) => Promise<Page<DriveNode>>) {
  return useInfiniteQuery({
    queryKey: key,
    queryFn: ({ pageParam }) => fetchPage(pageParam),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
  })
}

export function flatten<T>(data: InfiniteData<Page<T>> | undefined): T[] {
  if (!data) return []
  if (data.pages.length === 1) return data.pages[0]!.items
  return data.pages.flatMap((p) => p.items)
}

type NodePages = InfiniteData<Page<DriveNode>>

function mapPages(data: NodePages | undefined, fn: (items: DriveNode[]) => DriveNode[]): NodePages | undefined {
  if (!data) return data
  return { ...data, pages: data.pages.map((p) => ({ ...p, items: fn(p.items) })) }
}

const LIST_ROOTS = [['children'], ['shared'], ['recent'], ['trash']] as const

/** Optimistically patch a node wherever it's listed. */
export function patchNodeInCaches(qc: QueryClient, id: string, patch: Partial<DriveNode>) {
  for (const root of LIST_ROOTS) {
    qc.setQueriesData<NodePages>({ queryKey: root }, (d) => mapPages(d, (items) => items.map((n) => (n.id === id ? { ...n, ...patch } : n))))
  }
  qc.setQueryData(keys.node(id), (d: { node: DriveNode } | undefined) => (d ? { ...d, node: { ...d.node, ...patch } } : d))
}

/** Patch a node in search's paged results (a filtered folder's flat
 *  listing comes from there): its index state, as useIndexWatch learns it. */
export function patchNodeInSearchPages(qc: QueryClient, id: string, patch: Partial<DriveNode>) {
  type HitPages = InfiniteData<Page<{ node: DriveNode }>>
  qc.setQueriesData<HitPages>({ queryKey: keys.searchPages() }, (d) =>
    d && { ...d, pages: d.pages.map((p) => ({ ...p, items: p.items.map((h) => (h.node?.id === id ? { ...h, node: { ...h.node, ...patch } } : h)) })) },
  )
}

/** Optimistically drop nodes from listings (trash, move-away, purge). */
export function removeNodesFromCaches(qc: QueryClient, ids: ReadonlySet<string>, roots: readonly (readonly string[])[] = LIST_ROOTS) {
  for (const root of roots) {
    qc.setQueriesData<NodePages>({ queryKey: root }, (d) => mapPages(d, (items) => items.filter((n) => !ids.has(n.id))))
  }
}

/** Snapshot list caches so a failed optimistic update can roll back. */
export function snapshotLists(qc: QueryClient) {
  const snap = LIST_ROOTS.flatMap((root) => qc.getQueriesData({ queryKey: root }))
  return () => {
    for (const [key, data] of snap) qc.setQueryData(key, data)
  }
}
