// The one typed client for the pock-drive HTTP API (docs/api.md).
//
// - Cookie auth (same origin); every non-GET sends X-Drive-Request: 1 (CSRF).
// - 401 `unauthenticated` from the private API notifies the app to show sign-in.
// - 404 means "not found or no access": the server deliberately doesn't say which.
import type {
  IndexState,
  IndexedState,
  Access,
  ApiToken,
  AccessList,
  BaseRole,
  CopyLine,
  CopyProgress,
  CopyRequestState,
  CopyResult,
  Device,
  DeviceLink,
  Capabilities,
  CompletedPart,
  ArchiveCount,
  ArchiveSummary,
  ArchiveTier,
  Config,
  ConflictMode,
  CreatedToken,
  ServiceAccount,
  ServiceIn,
  DevUsers,
  DriveEvent,
  DriveNode,
  DuplicateKind,
  DuplicatesResult,
  FileDuplicates,
  Grant,
  Group,
  ItemRole,
  Items,
  Link,
  LinkMode,
  LinkPatch,
  LiveActivity,
  ManagedBy,
  ManagedFolder,
  ManagedTree,
  LiveScope,
  Me,
  NodeWithPath,
  Overview,
  Page,
  PathSegment,
  PrincipalType,
  Principals,
  PublicLinkInfo,
  ShareActivity,
  PublicNode,
  PassagesResult,
  SavedSearch,
  SavedSearchInput,
  SavedSearchResults,
  SearchResults,
  SimilarFiles,
  Stats,
  Tag,
  TagFacets,
  TagHint,
  TagMatch,
  TagNode,
  TagRule,
  TagSuggestion,
  TagValues,
  TagsApplied,
  TagsIn,
  TextChunk,
  PendingUpload,
  UploadInit,
  UploadPartUrl,
  User,
  Version,
  Places,
  GeocodeResult,
  GeoIn,
  ClientReleases,
} from './types'
import { governedMessage } from '../lib/governance'

export class ApiError extends Error {
  readonly status: number
  readonly code: string
  /** 423 `managed`: who manages the file that refused the change. */
  readonly managedBy?: ManagedBy
  /** 409 `similar_tag_exists`: the existing tags a strict request should use. */
  readonly hints?: TagHint[]
  /** 503 on a generated file still being made: seconds until it's worth asking again. */
  readonly retryAfter?: number
  /** 502 on a generated file that couldn't be made: the step that failed. */
  readonly step?: string
  /** The whole JSON error body, for routes that say more than a message (422 `problems`). */
  readonly body?: Record<string, unknown>

  constructor(
    status: number,
    code: string,
    message: string,
    managedBy?: ManagedBy,
    hints?: TagHint[],
    extra: { retryAfter?: number; step?: string; body?: Record<string, unknown> } = {},
  ) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.managedBy = managedBy
    this.hints = hints
    this.retryAfter = extra.retryAfter
    this.step = extra.step
    this.body = extra.body
  }

  get isNotFound() {
    return this.status === 404
  }
  get isConflict() {
    return (this.status === 409 && this.code !== 'archived') || this.code === 'name_conflict'
  }
  /** 409 `archived`: the original is in deep archive and has to be restored first. */
  get isArchived() {
    return this.code === 'archived'
  }
  get isUnauthenticated() {
    return this.status === 401 && this.code !== 'link_password_required'
  }
}

export function isApiError(e: unknown): e is ApiError {
  return e instanceof ApiError
}

/** Human message for any thrown error, with the 404 rule applied. */
export function errorMessage(e: unknown): string {
  if (isApiError(e)) {
    // Holds, retention, quotas and paused writes: plain words, naming the folder.
    const governed = governedMessage(e.code, e.message)
    if (governed) return governed
    if (e.status === 404) return 'This item doesn’t exist, or you don’t have access to it.'
    if (e.status === 403) return e.message || 'You don’t have permission to do that.'
    if (e.status === 429) return 'Too many requests. Wait a moment and try again.'
    return e.message || `Request failed (${e.status}).`
  }
  if (e instanceof Error) return e.message
  return 'Something went wrong.'
}

type Query = Record<string, string | number | boolean | null | undefined>

export interface SearchQuery {
  q?: string
  quick?: 1
  /** The box looking inside files: best 3, no reranker, no audit event. */
  lite?: 1
  /** Return matching folders separately (`folders`, `more_folders`). */
  group?: 'folders'
  type?: string
  modified_after?: string
  modified_before?: string
  owner?: string
  folder_id?: string
  limit?: number
  /** Include weak matches the relevance floor holds back. */
  all?: 1
  /** Tag filters (repeated `tag=`). */
  tag?: string[]
  /** Browse only (no `q`): the previous page's `next_cursor`. */
  cursor?: string
  /** Browse only: `tag:<name>`. */
  sort?: string
  order?: SortOrder
}

interface RequestOptions {
  query?: Query
  body?: unknown
  /** A binary body sent as-is (an image), instead of JSON. */
  raw?: Blob
  signal?: AbortSignal
  /** Public endpoints must not trigger the global sign-in prompt. */
  public?: boolean
}

let unauthenticatedHandler: (() => void) | null = null

/** Asked when a change is refused because automation manages the file
 * (423 `managed`): resolve true to send it again with force=true. */
export interface ManagedRefusal {
  message: string
  managedBy: ManagedBy
  /** The item that refused: the file, or a folder holding managed files. */
  item?: string
  /** A folder: how many managed files it holds. */
  managedFiles?: number
  /** A managed folder refused it (docs/api.md "Managed folders"). */
  tree?: ManagedTree
  /** What was refused: `added here`, `renamed`, `moved`, `moved to the trash`… */
  action?: string
  /** A folder holding managed folders: how many. */
  managedFolders?: number
  method: string
}
export type ManagedOverride = (refusal: ManagedRefusal) => Promise<boolean>
let managedOverride: ManagedOverride | null = null

export function onManagedRefusal(handler: ManagedOverride | null) {
  managedOverride = handler
}

export function onUnauthenticated(handler: (() => void) | null) {
  unauthenticatedHandler = handler
}

/** For requests made outside `request` (XHR uploads): a drive 401 means signed out. */
export function reportUnauthenticated() {
  unauthenticatedHandler?.()
}

export function buildUrl(path: string, query?: Query): string {
  if (!query) return path
  const qs = new URLSearchParams()
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null || v === '') continue
    qs.set(k, String(v))
  }
  const s = qs.toString()
  return s ? `${path}?${s}` : path
}

export async function request<T>(method: string, path: string, opts: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (method !== 'GET' && method !== 'HEAD') headers['X-Drive-Request'] = '1'
  let body: BodyInit | undefined
  if (opts.raw) {
    headers['Content-Type'] = opts.raw.type || 'application/octet-stream'
    body = opts.raw
  } else if (opts.body !== undefined) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify(opts.body)
  }
  let res: Response
  try {
    res = await fetch(buildUrl(path, opts.query), {
      method,
      headers,
      body,
      credentials: 'same-origin',
      signal: opts.signal,
    })
  } catch (e) {
    if ((e as Error)?.name === 'AbortError') throw e
    throw new ApiError(0, 'network', 'Can’t reach Pock Drive. Check your connection.')
  }
  if (res.status === 204) return undefined as T
  const text = await res.text()
  let data: unknown = undefined
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = undefined
    }
  }
  if (!res.ok) {
    const err = (data ?? {}) as {
      error?: string
      message?: string
      managed_by?: ManagedBy
      managed_tree?: ManagedTree
      action?: string
      item?: string
      managed_files?: number
      managed_folders?: number
      hints?: TagHint[]
      step?: string
    }
    const retryAfter = Number(res.headers?.get('Retry-After') ?? '')
    // A generated file that couldn't be made answers 502 {step, error}: `error` is then the words, not a code.
    const failedStep = typeof err.step === 'string' ? err.step : undefined
    const code = failedStep ? 'build_failed' : (err.error ?? httpCode(res.status))
    const apiErr = new ApiError(res.status, code, err.message ?? (failedStep ? err.error : undefined) ?? res.statusText, err.managed_by, err.hints, {
      retryAfter: retryAfter > 0 ? retryAfter : undefined,
      step: failedStep,
      body: data && typeof data === 'object' && !Array.isArray(data) ? (data as Record<string, unknown>) : undefined,
    })
    if (apiErr.isUnauthenticated && !opts.public) unauthenticatedHandler?.()
    // Automation manages the file, or a service the folder: ask (once)
    // whether to override, then send the same request again with force. A
    // managed folder says whether the caller may; if not, the refusal is the
    // answer.
    const mayForce = !err.managed_tree || err.managed_tree.can_force
    if (apiErr.code === 'managed' && apiErr.managedBy && mayForce && managedOverride && !opts.query?.force && !opts.public) {
      const refusal: ManagedRefusal = { message: apiErr.message, managedBy: apiErr.managedBy, item: err.item, managedFiles: err.managed_files, method }
      if (err.managed_tree) Object.assign(refusal, { tree: err.managed_tree, action: err.action, managedFolders: err.managed_folders })
      if (await managedOverride(refusal)) {
        return request<T>(method, path, { ...opts, query: { ...opts.query, force: true } })
      }
    }
    throw apiErr
  }
  return data as T
}

function httpCode(status: number): string {
  switch (status) {
    case 401:
      return 'unauthenticated'
    case 403:
      return 'forbidden'
    case 404:
      return 'not_found'
    case 409:
      return 'name_conflict'
    case 410:
      return 'link_expired'
    case 422:
      return 'invalid'
    case 429:
      return 'rate_limited'
    default:
      return 'error'
  }
}

const v1 = '/api/v1'
const enc = encodeURIComponent

/** Adds repeated `tag=` params (buildUrl keeps one value per key). */
export function withTagParams(url: string, tags?: readonly string[]): string {
  if (!tags?.length) return url
  const qs = new URLSearchParams(tags.map((t) => ['tag', t]))
  return `${url}${url.includes('?') ? '&' : '?'}${qs}`
}

export type SortKey = 'name' | 'updated' | 'size'
export type SortOrder = 'asc' | 'desc'

export interface UploadRequest {
  parent_id: string
  name: string
  size: number
  mime: string
  conflict?: ConflictMode
  /** Identity of the local file: the same one again resumes its unfinished upload. */
  fingerprint?: string
}

export interface EventFilters {
  type?: string
  actor_id?: string
  node_id?: string
  include_routine?: boolean
}

export const api = {
  // Session
  config: () => request<Config>('GET', `${v1}/config`, { public: true }),
  me: () => request<Me>('GET', `${v1}/me`),
  devUsers: async (): Promise<User[]> => {
    const r = await request<DevUsers>('GET', `${v1}/dev/users`, { public: true })
    if (Array.isArray(r)) return r
    if ('items' in r) return r.items
    return r.users
  },
  localLogin: (identifier: string, password: string) => request<unknown>('POST', '/auth/login', { body: { identifier, password }, public: true }),
  changePassword: (current_password: string, new_password: string) => request<void>('POST', `${v1}/me/password`, { body: { current_password, new_password } }),
  devLogin: (user_id: string) => request<unknown>('POST', `${v1}/dev/login`, { body: { user_id }, public: true }),
  logout: () => request<void>('POST', `${v1}/logout`),

  // Nodes
  /** `publication`: a frozen folder the node is reached from, whose frozen results it shows (404 if not reachable). */
  node: (id: string, publication?: string) => request<NodeWithPath>('GET', `${v1}/nodes/${enc(id)}`, publication ? { query: { publication } } : undefined),
  children: (id: string, q: { sort?: SortKey; order?: SortOrder; cursor?: string | null; limit?: number; publication?: string }, signal?: AbortSignal) =>
    request<Page<DriveNode>>('GET', `${v1}/nodes/${enc(id)}/children`, { query: q, signal }),
  createFolder: (parentId: string, name: string, conflict?: ConflictMode) =>
    request<DriveNode>('POST', `${v1}/nodes/${enc(parentId)}/folders`, {
      body: conflict ? { name, conflict } : { name },
      query: conflict ? { conflict } : undefined,
    }),
  updateNode: (id: string, patch: { name?: string; parent_id?: string; restricted?: boolean; managed?: boolean; managed_tree?: boolean; managed_tree_message?: string }) =>
    request<DriveNode>('PATCH', `${v1}/nodes/${enc(id)}`, { body: patch }),
  trashNode: (id: string) => request<void>('DELETE', `${v1}/nodes/${enc(id)}`),
  restoreNode: (id: string) => request<DriveNode>('POST', `${v1}/nodes/${enc(id)}/restore`),
  trash: (cursor?: string | null) => request<Page<DriveNode>>('GET', `${v1}/trash`, { query: { cursor } }),
  /** Seals a folder: nothing below it can change (docs/api.md § Sealed folders). Admins, and managers with manage_transforms. */
  seal: (id: string) => request<void>('POST', `${v1}/nodes/${enc(id)}/seal`),
  /** Removes this folder's own seal. Admins, signed in (cookie session) only. */
  unseal: (id: string) => request<void>('DELETE', `${v1}/nodes/${enc(id)}/seal`),
  purge: (id: string) => request<void>('DELETE', `${v1}/trash/${enc(id)}`),
  versions: (id: string) => request<Items<Version>>('GET', `${v1}/nodes/${enc(id)}/versions`),
  /** Makes a new current version with the old version's bytes. Needs write. */
  restoreVersion: (id: string, versionId: string) => request<DriveNode>('POST', `${v1}/nodes/${enc(id)}/versions/${enc(versionId)}/restore`),
  /** The signed object URL itself (?redirect=0), for iframes and fetches. */
  signedContentUrl: async (id: string, opts: { version?: string; disposition?: 'inline' | 'attachment' } = {}, signal?: AbortSignal) =>
    (await request<{ url: string }>('GET', `${v1}/nodes/${enc(id)}/content`, { query: { version: opts.version, disposition: opts.disposition, redirect: 0 }, signal })).url,
  text: (id: string, version?: string) => request<{ chunks: TextChunk[] }>('GET', `${v1}/nodes/${enc(id)}/text`, { query: { version } }),
  activity: (id: string, q: { cursor?: string | null; include_routine?: boolean }) =>
    request<Page<DriveEvent>>('GET', `${v1}/nodes/${enc(id)}/activity`, { query: q }),
  shared: (cursor?: string | null) => request<Page<DriveNode>>('GET', `${v1}/shared`, { query: { cursor } }),
  recent: (cursor?: string | null) => request<Page<DriveNode>>('GET', `${v1}/recent`, { query: { cursor } }),
  resolve: (q: { uri?: string; path?: string }) => request<DriveNode>('GET', `${v1}/resolve`, { query: q }),
  /** Index states of files still being read (at most 500 ids), for polling those rows only. */
  indexStates: (ids: string[], signal?: AbortSignal) =>
    request<{ items: { id: string; index_state: IndexState; indexed: IndexedState }[] }>('POST', `${v1}/index-states`, { body: { ids }, signal }),
  /** Has a file uploaded with deferred or no processing processed now (editors; docs/api.md "Deferred processing"). */
  processNow: (id: string) => request<{ id: string; index_state: IndexState; indexed: IndexedState }>('POST', `${v1}/nodes/${id}/process`),

  // Uploads
  initUpload: (body: UploadRequest) =>
    request<UploadInit>('POST', `${v1}/uploads`, { body, query: body.conflict ? { conflict: body.conflict } : undefined }),
  completeUpload: (uploadId: string, parts?: CompletedPart[]) =>
    request<DriveNode>('POST', `${v1}/uploads/${enc(uploadId)}/complete`, { body: parts ? { parts } : {} }),
  /** Which files are already in their folder (at most 1,000), in order. */
  checkUploads: (files: { parent_id: string; name: string; size: number; fingerprint?: string; sha256?: string }[]) =>
    request<{ items: { state: 'present' | 'different' | 'absent'; id?: string; same_size?: boolean }[] }>('POST', `${v1}/uploads/check`, { body: { files } }),
  abortUpload: (uploadId: string) => request<void>('DELETE', `${v1}/uploads/${enc(uploadId)}`),
  uploadPartUrls: async (uploadId: string, numbers: number[]) =>
    (await request<{ parts: UploadPartUrl[] }>('POST', `${v1}/uploads/${enc(uploadId)}/parts`, { body: { numbers } })).parts,
  pendingUploads: async () => (await request<Page<PendingUpload>>('GET', `${v1}/uploads`)).items,

  // Access
  access: (id: string) => request<Access>('GET', `${v1}/nodes/${enc(id)}/access`),
  /** `expires_at` left out keeps the grant's expiry; null clears it. */
  grant: (id: string, body: { principal_type: PrincipalType; principal_id?: string; role: ItemRole; expires_at?: string | null }) =>
    request<Grant>('POST', `${v1}/nodes/${enc(id)}/grants`, { body }),
  revokeGrant: (grantId: string) => request<void>('DELETE', `${v1}/grants/${enc(grantId)}`),
  principals: (q: string, signal?: AbortSignal) => request<Principals>('GET', `${v1}/principals`, { query: { q }, signal }),

  // Links
  links: (id: string) => request<Items<Link>>('GET', `${v1}/nodes/${enc(id)}/links`),
  createLink: (id: string, body: { mode: LinkMode; password?: string; expires_at?: string; max_uses?: number; slug?: string; message?: string; label?: string; notify_me?: boolean; notify_also?: string[] }) =>
    request<Link>('POST', `${v1}/nodes/${enc(id)}/links`, { body }),
  updateLink: (linkId: string, body: LinkPatch) => request<Link>('PATCH', `${v1}/links/${enc(linkId)}`, { body }),
  revokeLink: (linkId: string) => request<void>('DELETE', `${v1}/links/${enc(linkId)}`),
  shareActivity: (id: string, q: { days: number; link_id?: string | null }, signal?: AbortSignal) =>
    request<ShareActivity>('GET', `${v1}/nodes/${enc(id)}/share-activity`, { query: { days: q.days, link_id: q.link_id ?? undefined }, signal }),
  adminShareActivity: (q: { days: number; link_id?: string | null }, signal?: AbortSignal) =>
    request<ShareActivity>('GET', `${v1}/admin/share-activity`, { query: { days: q.days, link_id: q.link_id ?? undefined }, signal }),

  // Search
  /** Words and/or filters (see lib/search searchApiQuery); `quick` is the live box: filenames only, best 8. */
  search: (query: SearchQuery, signal?: AbortSignal) => {
    const { tag, ...rest } = query
    return request<SearchResults>('GET', withTagParams(buildUrl(`${v1}/search`, { ...rest }), tag), { signal })
  },
  /** The click log: which result of a search was opened. */
  searchOpened: (body: { q: string; node_id: string; rank: number; section: string; surface: 'box' | 'page' }) => request<void>('POST', `${v1}/search/opened`, { body }),

  // Saved searches (smart folders), duplicates, similar files, passages
  savedSearches: (signal?: AbortSignal) => request<Items<SavedSearch>>('GET', `${v1}/saved-searches`, { signal }),
  savedSearch: (id: string) => request<SavedSearch>('GET', `${v1}/saved-searches/${enc(id)}`),
  createSavedSearch: (body: SavedSearchInput & { name: string }) => request<SavedSearch>('POST', `${v1}/saved-searches`, { body }),
  updateSavedSearch: (id: string, body: SavedSearchInput) => request<SavedSearch>('PATCH', `${v1}/saved-searches/${enc(id)}`, { body }),
  deleteSavedSearch: (id: string) => request<void>('DELETE', `${v1}/saved-searches/${enc(id)}`),
  savedSearchResults: (id: string, limit?: number, signal?: AbortSignal, cursor?: string | null, sort?: { sort: string; order: SortOrder }) =>
    request<SavedSearchResults>('GET', `${v1}/saved-searches/${enc(id)}/results`, { query: { limit, cursor, ...sort }, signal }),
  pinSavedSearch: (id: string) => request<void>('PUT', `${v1}/saved-searches/${enc(id)}/pin`),
  unpinSavedSearch: (id: string) => request<void>('DELETE', `${v1}/saved-searches/${enc(id)}/pin`),
  duplicates: (q: { kind: DuplicateKind; folder_id?: string | null; cursor?: string | null; limit?: number }, signal?: AbortSignal) =>
    request<DuplicatesResult>('GET', `${v1}/duplicates`, { query: q, signal }),
  duplicatesOf: (id: string, signal?: AbortSignal) => request<FileDuplicates>('GET', `${v1}/nodes/${enc(id)}/duplicates`, { signal }),
  similar: (id: string, k?: number, signal?: AbortSignal) => request<SimilarFiles>('GET', `${v1}/nodes/${enc(id)}/similar`, { query: { k }, signal }),
  passages: (id: string, q: string, k?: number, signal?: AbortSignal) =>
    request<PassagesResult>('GET', `${v1}/nodes/${enc(id)}/passages`, { query: { q, k }, signal }),

  // Drive app devices
  deviceLink: (code: string, signal?: AbortSignal) => request<DeviceLink>('GET', `${v1}/device-links/${enc(code)}`, { signal }),
  approveDeviceLink: (code: string, read_only: boolean) => request<DeviceLink>('POST', `${v1}/device-links/${enc(code)}/approve`, { body: { read_only } }),
  denyDeviceLink: (code: string) => request<DeviceLink>('POST', `${v1}/device-links/${enc(code)}/deny`),
  devices: (signal?: AbortSignal) => request<Items<Device>>('GET', `${v1}/devices`, { signal }),
  unlinkDevice: (id: string) => request<void>('DELETE', `${v1}/devices/${enc(id)}`),
  adminDevices: (signal?: AbortSignal) => request<Items<Device>>('GET', `${v1}/admin/devices`, { signal }),
  clientReleases: (signal?: AbortSignal) => request<ClientReleases>('GET', `${v1}/client-releases`, { signal }),

  // Admin
  adminUsers: (q?: string, cursor?: string | null) => request<Page<User>>('GET', `${v1}/admin/users`, { query: { q, cursor } }),
  adminUpdateUser: (id: string, patch: { base_role?: BaseRole; capabilities?: Partial<Capabilities> }) =>
    request<User>('PATCH', `${v1}/admin/users/${enc(id)}`, { body: patch }),
  adminInvite: (body: { username?: string; email: string; name: string; password?: string; base_role: BaseRole; expires_at?: string; reason?: string }) =>
    request<User>('POST', `${v1}/admin/invites`, { body }),
  adminSetPassword: (id: string, password: string) =>
    request<void>('POST', `${v1}/admin/users/${enc(id)}/password`, { body: { password } }),
  adminRevokeUser: (id: string, reason: string) => request<User>('POST', `${v1}/admin/users/${enc(id)}/revoke`, { body: { reason } }),
  adminAccess: (signal?: AbortSignal) => request<AccessList>('GET', `${v1}/admin/access`, { signal }),
  adminServices: (signal?: AbortSignal) => request<Items<ServiceAccount>>('GET', `${v1}/admin/services`, { signal }),
  /** Every managed folder (docs/api.md "Managed folders"). */
  adminManagedFolders: (signal?: AbortSignal) => request<Items<ManagedFolder>>('GET', `${v1}/admin/managed-folders`, { signal }),
  /** An admin stops a service managing a folder (an override: force). */
  releaseManagedFolder: (id: string) => request<DriveNode>('PATCH', `${v1}/nodes/${enc(id)}`, { body: { managed_tree: false }, query: { force: true } }),
  adminCreateService: (body: ServiceIn) => request<ServiceAccount>('POST', `${v1}/admin/services`, { body }),
  adminUpdateService: (id: string, body: ServiceIn) => request<ServiceAccount>('PATCH', `${v1}/admin/services/${enc(id)}`, { body }),
  adminServiceTokens: (id: string) => request<Items<ApiToken>>('GET', `${v1}/admin/services/${enc(id)}/tokens`),
  adminCreateServiceToken: (id: string, body: { name: string; read_only: boolean; root_node_id?: string; expires_at?: string }) =>
    request<CreatedToken>('POST', `${v1}/admin/services/${enc(id)}/tokens`, { body }),
  adminRevokeServiceToken: (id: string, tokenId: string) => request<void>('DELETE', `${v1}/admin/services/${enc(id)}/tokens/${enc(tokenId)}`),
  adminGroups: () => request<Items<Group>>('GET', `${v1}/admin/groups`),
  adminCreateGroup: (name: string) => request<Group>('POST', `${v1}/admin/groups`, { body: { name } }),
  adminRenameGroup: (id: string, name: string) => request<Group>('PATCH', `${v1}/admin/groups/${enc(id)}`, { body: { name } }),
  adminDeleteGroup: (id: string) => request<void>('DELETE', `${v1}/admin/groups/${enc(id)}`),
  adminGroupMembers: (id: string) => request<Items<User>>('GET', `${v1}/admin/groups/${enc(id)}/members`),
  adminAddMember: (id: string, user_id: string) => request<void>('POST', `${v1}/admin/groups/${enc(id)}/members`, { body: { user_id } }),
  adminRemoveMember: (id: string, userId: string) =>
    request<void>('DELETE', `${v1}/admin/groups/${enc(id)}/members/${enc(userId)}`),
  adminEvents: (f: EventFilters & { cursor?: string | null }) => request<Page<DriveEvent>>('GET', `${v1}/admin/events`, { query: { ...f } }),
  adminStats: () => request<Stats>('GET', `${v1}/admin/stats`),
  adminOverview: (days: number, signal?: AbortSignal) => request<Overview>('GET', `${v1}/admin/overview`, { query: { days }, signal }),

  // Tokens
  tokens: () => request<Items<ApiToken>>('GET', `${v1}/tokens`),
  createToken: (body: { name: string; read_only: boolean; root_node_id?: string; expires_at?: string }) =>
    request<CreatedToken>('POST', `${v1}/tokens`, { body }),
  revokeToken: (id: string) => request<void>('DELETE', `${v1}/tokens/${enc(id)}`),

  // Pinned folders (per person, in their order)
  pins: (signal?: AbortSignal) =>
    request<Items<DriveNode & { path?: PathSegment[]; location?: PathSegment | null }> & { hidden?: number }>('GET', `${v1}/pins`, { signal }),
  pin: (id: string) => request<void>('PUT', `${v1}/pins/${enc(id)}`),
  unpin: (id: string) => request<void>('DELETE', `${v1}/pins/${enc(id)}`),
  reorderPins: (ids: string[]) => request<void>('PUT', `${v1}/pins`, { body: { ids } }),
  dropHiddenPins: () => request<{ removed: number }>('DELETE', `${v1}/pins?hidden=1`),

  // Folder covers (needs can.write on the folder)
  setCover: (id: string, image: Blob) => request<DriveNode>('PUT', `${v1}/nodes/${enc(id)}/cover`, { raw: image }),
  setCoverFrom: (id: string, fileId: string) => request<DriveNode>('PUT', `${v1}/nodes/${enc(id)}/cover`, { body: { from_id: fileId } }),
  removeCover: (id: string) => request<void>('DELETE', `${v1}/nodes/${enc(id)}/cover`),
  setAutoThumbnail: (id: string, enabled: boolean) => request<DriveNode>('PUT', `${v1}/nodes/${enc(id)}/auto-thumbnail`, { body: { enabled } }),

  // Locations (needs can.write); places are what's located under a folder.
  setGeo: (id: string, at: GeoIn) => request<DriveNode>('PUT', `${v1}/nodes/${enc(id)}/geo`, { body: at }),
  clearGeo: (id: string) => request<DriveNode>('DELETE', `${v1}/nodes/${enc(id)}/geo`),
  places: (folderId: string, bbox?: [number, number, number, number]) =>
    request<Places>('GET', buildUrl(`${v1}/nodes/${enc(folderId)}/places`, { bbox: bbox?.map((v) => v.toFixed(5)).join(',') })),
  geocode: (q: string) => request<Items<GeocodeResult>>('GET', buildUrl(`${v1}/geocode`, { q })),

  // Shortcuts: need upload on the parent and the caller's own read on the target.
  createShortcut: (parentId: string, targetId: string, conflict: ConflictMode = 'rename') =>
    request<DriveNode>('POST', `${v1}/nodes/${enc(parentId)}/shortcuts`, { body: { target_id: targetId, conflict } }),
  /** Point a shortcut at another item, in place (same id, name and folder). */
  retargetShortcut: (id: string, targetId: string) => request<DriveNode>('PUT', `${v1}/nodes/${enc(id)}/target`, { body: { target_id: targetId } }),
  /** Copy a file, shortcut or folder (with its contents) into a folder; the server copies the bytes. See streamCopy. */
  copyNode: (id: string, parentId: string, opts: CopyOptions = {}) => streamCopy(id, parentId, opts),
  /** What became of the copy sent with this idempotency key (asked after Stop); never starts one. */
  copyRequestState: (key: string) => request<CopyRequestState>('GET', `${v1}/copy-requests/${enc(key)}`),

  // Tags. Writes go through
  // /tags/apply for one node or many: all of them, or none.
  getTags: async (id: string, signal?: AbortSignal) => (await request<{ tags: Tag[] }>('GET', `${v1}/nodes/${enc(id)}/tags`, { signal })).tags,
  applyTags: (ids: string[], body: TagsIn) => request<TagsApplied>('POST', `${v1}/tags/apply`, { body: { ids, ...body } }),
  /** The vocabulary one level below `prefix` ('' = top level), with counts; `limit` defaults to 100, max 500. */
  tagTree: (prefix: string, folderId?: string, signal?: AbortSignal, limit?: number) =>
    request<Items<TagNode>>('GET', `${v1}/tags`, { query: { prefix, folder_id: folderId, limit }, signal }),
  /** Autocomplete: names and values in use that look like `q`. */
  tagSearch: async (q: string, folderId?: string, signal?: AbortSignal) =>
    (await request<{ matches: TagMatch[] }>('GET', `${v1}/tags`, { query: { q, folder_id: folderId }, signal })).matches ?? [],
  tagValues: (name: string, q?: string, folderId?: string, signal?: AbortSignal) =>
    request<TagValues>('GET', `${v1}/tags/values`, { query: { name, q, folder_id: folderId }, signal }),
  /** Facets for what a search with the same params would return; `tag` repeats. */
  tagFacets: (params: SearchQuery & { tag?: string[] }, signal?: AbortSignal) => {
    const { tag, ...rest } = params
    return request<TagFacets>('GET', withTagParams(buildUrl(`${v1}/tags/facets`, { ...rest }), tag), { signal })
  },
  tagSuggestions: (id: string, signal?: AbortSignal) => request<Items<TagSuggestion>>('GET', `${v1}/nodes/${enc(id)}/tag-suggestions`, { signal }),
  tagRules: (signal?: AbortSignal) => request<Items<TagRule>>('GET', `${v1}/tag-rules`, { signal }),
  putTagRule: (r: Pick<TagRule, 'prefix' | 'write' | 'single' | 'description'> & { service_id?: string | null }) =>
    request<TagRule>('PUT', `${v1}/admin/tag-rules`, { body: r }),
  deleteTagRule: (prefix: string) => request<void>('DELETE', `${v1}/admin/tag-rules`, { query: { prefix } }),
  /** A name and everything below it (`{from, to}`), or one value of a property. Merges into existing tags. */
  renameTag: (body: { from: string; to: string } | { name: string; from_value: string; to_value: string }) =>
    request<{ changed: number }>('POST', `${v1}/admin/tags/rename`, { body }),
  /** A name and everything below it, or one value of it. */
  deleteTag: (body: { name: string; value?: string }) => request<{ changed: number }>('POST', `${v1}/admin/tags/delete`, { body }),

  // Archive tiers: where a file's versions (or a folder's files) are, and the
  // manual actions. Only present when GET /config says `archive: true`.
  archiveSummary: (id: string, signal?: AbortSignal) => request<ArchiveSummary>('GET', `${v1}/nodes/${enc(id)}/archive`, { signal }),
  archiveNow: (id: string, tier: ArchiveTier) => request<ArchiveCount>('POST', `${v1}/nodes/${enc(id)}/archive`, { body: { tier } }),
  /** `days` 1-30 (default 7); `version` picks one version of a file. */
  restoreArchived: (id: string, body: { days?: number; speed?: 'standard' | 'bulk'; version?: string }) =>
    request<ArchiveCount>('POST', `${v1}/nodes/${enc(id)}/archive/restore`, { body }),
  moveToStandard: (id: string, version?: string) => request<DriveNode>('DELETE', `${v1}/nodes/${enc(id)}/archive`, { query: { version } }),

  // Generated files (transforms): start the builds of an item's outputs, or of
  // one generated folder or file with `path` (202, doesn't wait); retry a run
  // that failed (clears its back-off). Progress arrives on the stream.
  buildGenerated: (itemId: string, path?: string) => request<unknown>('POST', `${v1}/transforms/items/${enc(itemId)}/build`, { query: { path } }),
  retryTransformRun: (runId: string) => request<unknown>('POST', `${v1}/transforms/runs/${enc(runId)}/retry`),

  // Running tasks; scope=all is admins only.
  liveActivity: (scope: LiveScope, signal?: AbortSignal) => request<LiveActivity>('GET', `${v1}/activity/live`, { query: { scope }, signal }),
}

export interface CopyOptions {
  conflict?: 'fail' | 'rename'
  /** One per user action: a retry with it gets the first copy back instead of a second one. */
  idempotencyKey?: string
  onProgress?: (p: CopyProgress) => void
  signal?: AbortSignal
}

/**
 * POST /nodes/{id}/copy, streamed: the server copies the bytes inside this
 * request and sends JSON lines (start, progress at least every 15 s, then
 * done or error). Refusals found before copying throw an ApiError as
 * `request` does; one found on commit comes as the error line and throws
 * the same way. Aborting the request undoes the copy on the server while
 * its bytes are copying; once they are, the copy commits anyway (ask
 * api.copyRequestState with the key what became of it). An abort that
 * comes after the done line still returns the result.
 */
export async function streamCopy(id: string, parentId: string, opts: CopyOptions = {}): Promise<CopyResult> {
  const lost = () => new ApiError(0, 'network', 'The connection dropped while copying. Nothing was copied unless the copy shows up in the folder.')
  const headers: Record<string, string> = { Accept: 'application/x-ndjson', 'Content-Type': 'application/json', 'X-Drive-Request': '1' }
  if (opts.idempotencyKey) headers['Idempotency-Key'] = opts.idempotencyKey
  let res: Response
  try {
    res = await fetch(`${v1}/nodes/${enc(id)}/copy`, {
      method: 'POST',
      headers,
      body: JSON.stringify({ parent_id: parentId, conflict: opts.conflict ?? 'rename' }),
      credentials: 'same-origin',
      signal: opts.signal,
    })
  } catch (e) {
    if ((e as Error)?.name === 'AbortError') throw e
    throw new ApiError(0, 'network', 'Can’t reach Pock Drive. Check your connection.')
  }
  const failWith = (status: number, err: { error?: string; message?: string }, statusText = '') => {
    const apiErr = new ApiError(status, err.error ?? httpCode(status), err.message ?? statusText)
    if (apiErr.isUnauthenticated) unauthenticatedHandler?.()
    return apiErr
  }
  if (!res.ok) {
    let err: { error?: string; message?: string } = {}
    try {
      err = JSON.parse(await res.text()) as typeof err
    } catch {
      // not JSON: the status speaks for itself
    }
    throw failWith(res.status, err, res.statusText)
  }
  // A plain JSON answer (a proxy that dropped Accept): the result itself.
  if (!(res.headers.get('Content-Type') ?? '').includes('ndjson')) return (await res.json()) as CopyResult
  const reader = res.body?.getReader()
  if (!reader) throw lost()
  const decoder = new TextDecoder()
  let buf = ''
  const got: { result?: CopyResult; failure?: ApiError } = {}
  const take = (text: string) => {
    if (!text.trim()) return
    const line = JSON.parse(text) as CopyLine
    if (line.type === 'progress') opts.onProgress?.({ files: line.files, bytes: line.bytes })
    else if (line.type === 'start') opts.onProgress?.({ files: 0, bytes: 0, totalFiles: line.files, totalBytes: line.bytes })
    else if (line.type === 'done') got.result = line.result
    else if (line.type === 'error') got.failure = failWith(line.status, line)
  }
  for (;;) {
    let chunk: ReadableStreamReadResult<Uint8Array>
    try {
      chunk = await reader.read()
    } catch (e) {
      if (got.result) return got.result // stopped after it was made
      if ((e as Error)?.name === 'AbortError') throw e
      throw lost()
    }
    if (chunk.done) break
    buf += decoder.decode(chunk.value, { stream: true })
    for (let i = buf.indexOf('\n'); i >= 0; i = buf.indexOf('\n')) {
      take(buf.slice(0, i))
      buf = buf.slice(i + 1)
    }
  }
  take(buf + decoder.decode())
  if (got.failure) throw got.failure
  if (!got.result) throw lost()
  return got.result
}

/** Stable download URL, streamed through the API: an interrupted download
 *  resumes (Range + If-Range) however long it takes. Use it for every
 *  "Download" button; contentUrl is for inline previews. */
export function downloadUrl(id: string, opts: { version?: string; publication?: string } = {}) {
  return buildUrl(`${v1}/nodes/${enc(id)}/download`, { version: opts.version, publication: opts.publication })
}

/** Same-origin URL that 302s to a short-lived signed S3 URL. */
export function contentUrl(id: string, opts: { version?: string; disposition?: 'inline' | 'attachment'; publication?: string } = {}) {
  return buildUrl(`${v1}/nodes/${enc(id)}/content`, { version: opts.version, disposition: opts.disposition, publication: opts.publication })
}

/** A folder as one zip (exact length and resumable once the worker has
 *  checksummed its files). Navigate to it (an <a download>), never fetch it. */
export function zipUrl(id: string) {
  return `${v1}/nodes/${enc(id)}/zip`
}

/** Several items (files and/or folders) in one zip; the server adds ".zip". */
export function multiZipUrl(ids: readonly string[], name?: string) {
  // Commas stay literal: the server splits `ids` on them.
  const qs = ids.map(enc).join(',')
  const n = name?.trim().replace(/\.zip$/i, '')
  return `${v1}/zip?ids=${qs}${n ? `&name=${enc(n)}` : ''}`
}

export function thumbnailUrl(node: Pick<DriveNode, 'id' | 'current_version'>) {
  return buildUrl(`${v1}/nodes/${enc(node.id)}/thumbnail`, { v: node.current_version?.id })
}

/** A folder's custom cover (302 to a signed URL); `c` busts the cache when it changes. */
export function coverUrl(node: { id: string; cover_id?: string | null }) {
  return buildUrl(`${v1}/nodes/${enc(node.id)}/cover`, { c: node.cover_id })
}

/** One tile of a folder's preview mosaic. */
export function previewThumbUrl(p: { id: string; version_id: string }) {
  return buildUrl(`${v1}/nodes/${enc(p.id)}/thumbnail`, { v: p.version_id })
}

export const STREAM_URL = `${v1}/stream`

// Public share links — never trigger the sign-in prompt.
const pub = (token: string) => `/api/public/links/${enc(token)}`

export const publicApi = {
  info: (token: string) => request<PublicLinkInfo>('GET', pub(token), { public: true }),
  unlock: (token: string, password: string) => request<unknown>('POST', `${pub(token)}/unlock`, { body: { password }, public: true }),
  children: async (token: string, folderId?: string | null): Promise<PublicNode[]> => {
    const r = await request<Page<PublicNode> | PublicNode[]>('GET', `${pub(token)}/children`, {
      query: { folder_id: folderId },
      public: true,
    })
    return Array.isArray(r) ? r : r.items
  },
  initUpload: (token: string, body: { name: string; size: number; mime: string; fingerprint?: string; session_id?: string; uploader_name?: string }) =>
    request<UploadInit & { session_id?: string }>('POST', `${pub(token)}/uploads`, { body, public: true }),
  /** The visitor's batch is done (notifications on; best effort). */
  finishUploadSession: (token: string, sessionId: string, files: number) =>
    request<void>('POST', `${pub(token)}/sessions/${enc(sessionId)}/finish`, { body: { files }, public: true }),
  uploadPartUrls: async (token: string, uploadId: string, numbers: number[]) =>
    (await request<{ parts: UploadPartUrl[] }>('POST', `${pub(token)}/uploads/${enc(uploadId)}/parts`, { body: { numbers }, public: true }))
      .parts,
  abortUpload: (token: string, uploadId: string) =>
    request<void>('DELETE', `${pub(token)}/uploads/${enc(uploadId)}`, { public: true }),
  downloadUrl: (token: string, nodeId?: string) => buildUrl(`${pub(token)}/download`, { node_id: nodeId }),
  completeUpload: (token: string, uploadId: string, parts?: CompletedPart[]) =>
    request<{ name: string; size: number }>('POST', `${pub(token)}/uploads/${enc(uploadId)}/complete`, {
      body: parts ? { parts } : {},
      public: true,
    }),
  contentUrl: (token: string, opts: { nodeId?: string; disposition?: 'inline' | 'attachment' } = {}) =>
    buildUrl(`${pub(token)}/content`, { node_id: opts.nodeId, disposition: opts.disposition }),
  thumbnailUrl: (token: string, nodeId?: string) => buildUrl(`${pub(token)}/thumbnail`, { node_id: nodeId }),
  /** The link's own item as a JPEG still (a video's poster frame); the link card's image. */
  cardUrl: (token: string) => `${pub(token)}/card.jpg`,
  signedContentUrl: async (token: string, opts: { nodeId?: string; disposition?: 'inline' | 'attachment' } = {}, signal?: AbortSignal) =>
    (
      await request<{ url: string }>('GET', `${pub(token)}/content`, {
        query: { node_id: opts.nodeId, disposition: opts.disposition, redirect: 0 },
        public: true,
        signal,
      })
    ).url,
  /** Download-mode folder links only; `folderId` when inside a subfolder. */
  zipUrl: (token: string, folderId?: string | null) => buildUrl(`${pub(token)}/zip`, { folder_id: folderId }),
}
