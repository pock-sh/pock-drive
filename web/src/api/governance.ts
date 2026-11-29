// Governance (docs/api.md "Governance") and AEC derivatives ("Previews and
// file metadata"). Admin-only calls live under /api/v1/admin.
import { ApiError, buildUrl, request } from './client'
import type { Device, Grant, Group, Link, PersonRef, User } from './types'
import { retryAfterSeconds, type PageAnswer } from '../lib/aec'
import type { GuardSettingsLike, SettingsPatchLike } from '../lib/governance'

const admin = '/api/v1/admin'
const enc = encodeURIComponent

// ---- Shapes ----

export interface NodeRef {
  id: string
  name: string
  /** "/Matter/Contracts" */
  path: string
}

export interface Hold {
  id: string
  node: NodeRef
  reason: string
  created_by: PersonRef | null
  created_at: string
  released_at: string | null
  released_by: PersonRef | null
  release_reason: string | null
}

/** How the worker indexes files: light = pictures get thumbnails only (render frames). */
export type IndexingMode = 'full' | 'light'

export interface FolderPolicy {
  node: NodeRef
  retention_days: number | null
  /** The longest period here or above. */
  effective_retention_days: number | null
  quota_bytes: number | null
  /** What the quota counts: every version, the trash and uploads in flight. */
  used_bytes: number
  /** Set on this folder; null inherits. */
  indexing: IndexingMode | null
  /** What applies here: the nearest set at or above, else 'full'. */
  effective_indexing: IndexingMode
  /** Active holds at or above the folder. */
  holds: Hold[]
  updated_by: PersonRef | null
  updated_at: string | null
}

export type AutoPause = GuardSettingsLike['auto_pause']

export interface Settings {
  trash_purge_days: number
  guard: GuardSettingsLike
  /** Site defaults for archive tiers; present only when the feature is on. */
  archive?: { archive_after_days: number; deep_archive_after_days: number }
}

/** Which folder a value comes from: null = the drive's default; no id or name = a folder the caller can't read. */
export type ArchiveSource = { id?: string | null; name?: string } | null

/** A folder's archive setting: null = inherit, 0 = never. */
export interface ArchivePolicy {
  node: NodeRef
  archive_after_days: number | null
  deep_archive_after_days: number | null
  effective_archive_after_days: number
  effective_deep_archive_after_days: number
  archive_from: ArchiveSource
  deep_archive_from: ArchiveSource
}

export interface IncidentCounts {
  trashed: number
  purged: number
  overwritten: number
  renamed: number
  suspicious: number
}

export interface IncidentSample {
  node_id: string | null
  name: string
  type: string
  why: string
  at: string
}

export type IncidentStatus = 'open' | 'resolved'

export interface Incident {
  id: string
  actor: { id: string; name: string; email?: string }
  rules: string[]
  status: IncidentStatus
  window_start: string
  window_end: string
  counts: IncidentCounts
  samples: IncidentSample[] | null
  /** The guard paused them for this incident. */
  paused: boolean
  /** They are paused right now. */
  actor_paused: boolean
  created_at: string
  updated_at: string
  resolved_at: string | null
  resolved_by: PersonRef | null
  resolution: string | null
}

export interface BulkItem {
  node_id: string
  name: string
  path: string
  at: string
  detail?: string
  error?: string
}

export interface BulkSet {
  count: number
  items: BulkItem[] | null
}

export interface BulkRestoreReport {
  dry_run: boolean
  actor_id: string
  from: string
  to: string
  trash: BulkSet
  versions: BulkSet
  renames: BulkSet
  purged: number
  created: number
  failed: BulkItem[] | null
  remaining: number
}

export interface BulkRestoreRequest {
  incident_id?: string
  actor_id?: string
  from?: string
  to?: string
  restore_trash?: boolean
  rollback_versions?: boolean
  revert_renames?: boolean
  dry_run?: boolean
}

export type Via = 'direct' | 'group' | 'all_staff'

/** A grant a person holds, as the access review shows it. */
export interface HeldGrant extends Grant {
  node: NodeRef
  via: Via
  last_access_at: string | null
}

export interface CreatedLink extends Link {
  node: NodeRef
}

export interface StaleGrant extends HeldGrant {
  user: { id: string; name: string; email?: string }
  last_seen_at: string | null
}

export interface PersonSummary {
  user: User
  direct_grants: number
  group_grants: number
  active_links: number
  devices: number
  next_expiry: string | null
}

export interface ReviewToken {
  id: string
  name: string
  prefix: string
  read_only: boolean
  root_node_id: string | null
  expires_at: string | null
  last_used_at: string | null
  created_at: string
}

export interface PersonAccess {
  user: User
  groups: Group[] | null
  grants: HeldGrant[] | null
  links: CreatedLink[] | null
  devices: Device[] | null
  tokens: ReviewToken[] | null
}

export interface Expiring {
  grants: HeldGrant[] | null
  links: CreatedLink[] | null
}

export interface ReviewRequest {
  note: string
  items: { type: 'grant' | 'link'; id: string; action: 'confirm' | 'revoke'; expires_at?: string | null }[]
}

export interface ReviewResult {
  confirmed: number
  revoked: number
  missing: string[] | null
}

export interface ProjectStorage {
  id: string
  name: string
  current_bytes: number
  versions_bytes: number
  trash_bytes: number
  files: number
  trashed_files: number
  added_bytes_30d: number
  added_files_30d: number
  quota_bytes: number | null
}

export interface StorageReport {
  projects: ProjectStorage[] | null
  totals: {
    current_bytes: number
    versions_bytes: number
    trash_bytes: number
    derivative_bytes: number
    files: number
    added_bytes_30d: number
    /** Bytes marked per tier; present only when archive tiers are on. */
    tiers?: { standard_bytes: number; archive_bytes: number; deep_bytes: number }
  }
  cost: {
    currency: string
    storage_per_gb_month: number
    egress_per_gb: number
    stored_gb: number
    storage_monthly: number
    egress_gb_30d: number
    downloads_30d: number
    egress_monthly: number
    total_monthly: number
  }
  at: string
}

// ---- Derivatives ----

export type DerivativeKind = 'thumbnail' | 'preview' | 'poster' | 'metadata' | 'model' | `page-${number}` | `frame-${number}`

export interface FileMetadata {
  format?: string
  preview?: 'ready' | 'none'
  note?: string
  page_count?: number
  page_thumbnails?: number
  [k: string]: unknown
}

export interface Derivatives {
  version_id: string
  items: { kind: string; mime: string; size: number }[] | null
  /** PDF pages with a page-N image so far. */
  pages: number[] | null
  /** Video shots (start second) with a frame-S still. */
  frames?: number[] | null
  metadata: FileMetadata | null
}

/** A derivative image, as a same-origin URL that redirects to the signed object. */
export function derivativeUrl(nodeId: string, kind: DerivativeKind, version?: string | null) {
  return buildUrl(`/api/v1/nodes/${enc(nodeId)}/derivatives/${kind}`, { version })
}

/** A derivative's signed object URL itself (for fetches that send no cookies, like the 3D viewer's). */
export async function signedDerivativeUrl(nodeId: string, kind: DerivativeKind, version?: string | null, signal?: AbortSignal): Promise<string> {
  const res = await fetch(buildUrl(`/api/v1/nodes/${enc(nodeId)}/derivatives/${kind}`, { version, redirect: 0 }), {
    headers: { Accept: 'application/json' },
    credentials: 'same-origin',
    signal,
  })
  const data = (await res.json().catch(() => ({}))) as { url?: string; error?: string; message?: string }
  if (!res.ok || !data.url) throw new ApiError(res.status, data.error ?? 'error', data.message ?? res.statusText)
  return data.url
}

/** Ask for one PDF page image. 202 means the worker is drawing its block: ask again after Retry-After. */
export async function askPage(nodeId: string, page: number, version?: string | null, signal?: AbortSignal): Promise<PageAnswer> {
  const res = await fetch(buildUrl(`/api/v1/nodes/${enc(nodeId)}/derivatives/page-${page}`, { version, redirect: 0 }), {
    headers: { Accept: 'application/json' },
    credentials: 'same-origin',
    signal,
  })
  if (res.status === 202) return { status: 'pending', retryAfter: retryAfterSeconds(res.headers.get('Retry-After')) }
  if (res.status === 404) return { status: 'missing' }
  const data = (await res.json().catch(() => ({}))) as { url?: string; error?: string; message?: string }
  if (!res.ok || !data.url) throw new ApiError(res.status, data.error ?? 'error', data.message ?? res.statusText)
  return { status: 'ready', url: data.url }
}

// ---- Calls ----

export const govApi = {
  derivatives: (nodeId: string, version?: string | null, signal?: AbortSignal) =>
    request<Derivatives>('GET', `/api/v1/nodes/${enc(nodeId)}/derivatives`, { query: { version }, signal }),

  holds: (activeOnly: boolean, signal?: AbortSignal) => request<{ items: Hold[] | null }>('GET', `${admin}/holds`, { query: { active: activeOnly ? 1 : undefined }, signal }),
  placeHold: (node_id: string, reason: string) => request<Hold>('POST', `${admin}/holds`, { body: { node_id, reason } }),
  releaseHold: (id: string, reason: string) => request<Hold>('POST', `${admin}/holds/${enc(id)}/release`, { body: { reason } }),

  policies: (signal?: AbortSignal) => request<{ items: FolderPolicy[] | null }>('GET', `${admin}/policies`, { signal }),
  folderPolicy: (id: string, signal?: AbortSignal) => request<FolderPolicy>('GET', `${admin}/folders/${enc(id)}/policy`, { signal }),
  setRetention: (id: string, days: number | null) => request<FolderPolicy>('PUT', `${admin}/folders/${enc(id)}/retention`, { body: { days } }),
  setQuota: (id: string, bytes: number | null) => request<FolderPolicy>('PUT', `${admin}/folders/${enc(id)}/quota`, { body: { bytes } }),
  setIndexing: (id: string, mode: IndexingMode | null) => request<FolderPolicy>('PUT', `${admin}/folders/${enc(id)}/indexing`, { body: { mode } }),

  archivePolicy: (id: string, signal?: AbortSignal) => request<ArchivePolicy>('GET', `/api/v1/nodes/${enc(id)}/archive-policy`, { signal }),
  setArchivePolicy: (id: string, body: { archive_after_days: number | null; deep_archive_after_days: number | null }) =>
    request<ArchivePolicy>('PUT', `/api/v1/nodes/${enc(id)}/archive-policy`, { body }),

  settings: (signal?: AbortSignal) => request<Settings>('GET', `${admin}/settings`, { signal }),
  updateSettings: (patch: SettingsPatchLike) => request<Settings>('PATCH', `${admin}/settings`, { body: patch }),

  incidents: (status: IncidentStatus | null, signal?: AbortSignal) => request<{ items: Incident[] | null }>('GET', `${admin}/incidents`, { query: { status }, signal }),
  incident: (id: string, signal?: AbortSignal) => request<Incident>('GET', `${admin}/incidents/${enc(id)}`, { signal }),
  resolveIncident: (id: string, note: string, resume_writes: boolean) => request<Incident>('POST', `${admin}/incidents/${enc(id)}/resolve`, { body: { note, resume_writes } }),
  bulkRestore: (body: BulkRestoreRequest) => request<BulkRestoreReport>('POST', `${admin}/bulk-restore`, { body }),

  pauseUser: (id: string, reason: string) => request<User>('POST', `${admin}/users/${enc(id)}/pause`, { body: { reason } }),
  resumeUser: (id: string, reason?: string) => request<User>('POST', `${admin}/users/${enc(id)}/resume`, { body: reason ? { reason } : {} }),

  reviewPeople: (signal?: AbortSignal) => request<{ items: PersonSummary[] | null }>('GET', `${admin}/access-review/people`, { signal }),
  personAccess: (id: string, signal?: AbortSignal) => request<PersonAccess>('GET', `${admin}/access-review/people/${enc(id)}`, { signal }),
  staleGrants: (days: number, signal?: AbortSignal) => request<{ items: StaleGrant[] | null }>('GET', `${admin}/access-review/stale`, { query: { days }, signal }),
  expiring: (days: number, signal?: AbortSignal) => request<Expiring>('GET', `${admin}/access-review/expiring`, { query: { days }, signal }),
  review: (body: ReviewRequest) => request<ReviewResult>('POST', `${admin}/access-review`, { body }),

  storage: (signal?: AbortSignal) => request<StorageReport>('GET', `${admin}/storage`, { signal }),
}

export const govKeys = {
  all: ['gov'] as const,
  derivatives: (nodeId: string, version?: string | null) => ['derivatives', nodeId, version ?? null] as const,
  holds: (activeOnly?: boolean) => (activeOnly === undefined ? (['gov', 'holds'] as const) : (['gov', 'holds', activeOnly] as const)),
  policies: ['gov', 'policies'] as const,
  archivePolicy: (id: string) => ['gov', 'archive-policy', id] as const,
  folderPolicy: (id?: string) => (id === undefined ? (['gov', 'policy'] as const) : (['gov', 'policy', id] as const)),
  settings: ['gov', 'settings'] as const,
  incidents: (status?: IncidentStatus | 'all') => (status === undefined ? (['gov', 'incidents'] as const) : (['gov', 'incidents', status] as const)),
  incident: (id: string) => ['gov', 'incidents', 'one', id] as const,
  reviewPeople: ['gov', 'review', 'people'] as const,
  personAccess: (id: string) => ['gov', 'review', 'person', id] as const,
  stale: (days: number) => ['gov', 'review', 'stale', days] as const,
  expiring: (days: number) => ['gov', 'review', 'expiring', days] as const,
  storage: ['gov', 'storage'] as const,
}
