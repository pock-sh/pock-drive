// Types mirror drive/docs/api.md (v1 contract). Fields the contract leaves
// unspecified are marked optional and commented.

export type BaseRole = 'admin' | 'member' | 'guest'
export type ItemRole = 'viewer' | 'contributor' | 'editor' | 'manager'
export type NodeKind = 'folder' | 'file' | 'shortcut'
export type IndexedState = 'pending' | 'text' | 'semantic' | 'none'
/** How far search has got with a file's current version (files only). */
export type IndexState =
  | 'pending'
  | 'deferred'
  | 'indexed'
  | 'name_only'
  | 'skipped'
  | 'failed'
  /** Uploaded as processing "deferred": queued behind everything else (docs/api.md "Deferred processing"). */
  | 'low_priority'
  /** Uploaded as processing "none": nothing queued until someone opens it. */
  | 'not_processed'
/** How soon the drive does an upload's background work (docs/api.md "Deferred processing"). */
export type Processing = 'normal' | 'deferred' | 'none'
export type ConflictMode = 'fail' | 'rename' | 'new_version'
export type LinkMode = 'view' | 'download' | 'upload'
export type Channel = 'web' | 'api' | 'mcp' | 'link' | 'mount' | 'system'

export interface Capabilities {
  public_links: boolean
  upload_links: boolean
  api_access: boolean
  webhooks: boolean
  mount: boolean
  manage_transforms: boolean
  /** May upload with processing "deferred" or "none" (docs/api.md "Deferred processing"). Older APIs omit it. */
  defer_processing?: boolean
}

export type CapabilityKey = keyof Capabilities

/** A service account's capabilities: a person's, plus what only services may do. */
export interface ServiceCapabilities extends Capabilities {
  /** May ask what a person can read among folders it can read (POST /api/v1/services/access-check). */
  access_check?: boolean
  /** With edit access to a database, may also register its statements, migrate it and edit rows (docs/databases.md). */
  manage_databases?: boolean
  /** May claim a folder it can edit, so only it changes the folder's structure (docs/api.md "Managed folders"). */
  managed_folders?: boolean
  /** May upload and publish desktop client releases (docs/api.md, Client releases). */
  publish_client_releases?: boolean
}

export type ServiceCapabilityKey = keyof ServiceCapabilities

export interface Brand {
  name: string
  url?: string
  mcp_name: string
}

export interface User {
  id: string
  username?: string
  email: string
  name: string
  is_staff: boolean
  base_role: BaseRole
  capabilities: Capabilities
  last_seen_at: string | null
  /** Set when an admin removed the person's access. */
  disabled_at?: string | null
  /** Set while their changes are paused (by the guard or an admin): they can still read. */
  writes_paused_at?: string | null
  /** "service": a service account (the render farm, a bot), not a person. It has no email. */
  kind?: 'person' | 'service'
  description?: string
  /** A service trusted to change many files at once: the mass-change guard leaves it alone. */
  guard_exempt?: boolean
}

/** A service account as the admin page lists it. */
export interface ServiceAccount extends User {
  kind: 'service'
  capabilities: ServiceCapabilities
  created_at: string
  created_by: PersonRef | null
  /** Live tokens. */
  tokens: number
  /** Folders shared with it (not ones it made itself). */
  folders: number
  last_used_at: string | null
}

export interface ServiceIn {
  name?: string
  description?: string
  capabilities?: ServiceCapabilities
  guard_exempt?: boolean
  disabled?: boolean
}

/** One person's drive grant as central access control records it. */
export interface AccessGrant {
  email: string
  name: string
  role: BaseRole
  permissions: string[]
  enabled: boolean
  expires_at: string | null
  updated_at: string | null
}

export interface AccessList {
  /** False in dev mode: roles are local and there are no items. */
  central: boolean
  manage_url: string
  items: AccessGrant[]
}

export interface PersonRef {
  id: string
  name: string
}

export interface Version {
  id: string
  number: number
  size: number
  mime: string
  sha256: string | null
  created_at: string
  /** Not in the contract's Node.current_version, but likely on /versions. */
  created_by?: PersonRef | null
  /** Where this version's stored copy is, when it is not in standard storage. */
  archive?: ArchiveInfo
}

export type ArchiveTier = 'archive' | 'deep'
export type ArchiveState = 'archiving' | 'archived' | 'restoring' | 'restored'

/** A file's storage tier (docs: archive tiers). Absent while it is in standard storage. */
export interface ArchiveInfo {
  tier: ArchiveTier
  state: ArchiveState
  since: string
  /** Restored copies only: when the original goes back to being unreadable. */
  restore_expires_at: string | null
}

export interface ArchiveCount {
  files: number
  bytes: number
}

/** GET /nodes/{id}/archive: where a file's versions, or everything under a folder, are. */
export interface ArchiveSummary {
  standard: ArchiveCount
  archive: ArchiveCount
  deep: ArchiveCount
  restoring: ArchiveCount
  restored: ArchiveCount
}

export interface NodeCan {
  read: boolean
  upload: boolean
  write: boolean
  delete: boolean
  share: boolean
  manage: boolean
}

export type GeneratedState = 'built' | 'not_built' | 'building' | 'failed'

/** A run in progress: the running step (1-based), the total, its operation id, and a percentage when the provider reports one. */
export interface GeneratedProgress {
  run_id: string
  step: number
  steps: number
  label: string
  percent?: number
}

/** A generated folder or file: made on demand from an item's sources, never a stored node. */
export interface Generated {
  item_id: string
  binding_id: string
  /** Relative to the item; starts with the binding's folder name. */
  path: string
  /** Empty or absent for folders and for open outputs not built yet. */
  result_key?: string
  built: boolean
  /** False: `size` is an estimate (the last build's, or the inputs'). */
  size_exact: boolean
  state: GeneratedState
  /** State `building` only. */
  progress?: GeneratedProgress
  /** State `failed`: the operation id of the step that failed, and what it said. */
  error_step?: string
  error?: string
  /**
   * State `not_built` after a failure's back-off: the step that failed last
   * time, what it said (redacted as `error` is) and when. Opening tries again.
   */
  last_error_step?: string
  last_error?: string
  last_failed_at?: string
  /** The last run, so a failed one can be retried (`progress.run_id` stands in when absent). */
  run_id?: string
  can_retry?: boolean
  /**
   * The rule takes your writes here (docs/transforms.md § Write-backs):
   * `capture` keeps what you send for processing, `signal` records that you
   * tried. Absent: generated items are read-only to you, as always.
   */
  write_back?: 'signal' | 'capture'
  /** The name of the transform that makes it (not the rule: rules have no name), and the rule's labels. */
  binding_name?: string
  labels?: Record<string, string>
  built_at?: string
  build_ms?: number
  /** The source files it is made from that the reader can see. */
  sources?: { id: string; name: string }[]
}

/** SSE `transform.run` on /api/v1/stream: a run or step of one generated file changed. */
export interface TransformRunEvent {
  item_id: string
  binding_id: string
  path: string
  state: GeneratedState
  run_id?: string
  error?: string
  size?: number
  progress?: GeneratedProgress
  error_step?: string
}

/** The frozen folder a node was asked for in (`?publication=`); pass it on while browsing. */
export interface PublicationRef {
  id: string
  /** The frozen folder's name. */
  name?: string
  /** When its capture completed. */
  frozen_at: string
}

/** POST /nodes/{id}/copy: the new top item and what was made (it included). */
export interface CopyResult {
  node: DriveNode
  folders: number
  files: number
  shortcuts: number
  bytes: number
}

/**
 * GET /copy-requests/{key}: what became of the copy sent with that
 * Idempotency-Key ("none": never seen, undone, or its server stopped).
 */
export interface CopyRequestState {
  state: 'done' | 'running' | 'none'
  result: CopyResult | null
}

/** How far a copy has got; the totals come with its first line. */
export interface CopyProgress {
  files: number
  bytes: number
  totalFiles?: number
  totalBytes?: number
}

/** The lines of a streamed copy inside the drive (Accept: application/x-ndjson). */
export type CopyLine =
  | { type: 'start'; items: number; files: number; bytes: number }
  | { type: 'progress'; files: number; bytes: number }
  | { type: 'done'; result: CopyResult }
  | { type: 'error'; status: number; error: string; message: string }

export interface DriveNode {
  sealed?: boolean
  /** A folder sealed itself: when, and by whom. */
  sealed_at?: string
  sealed_by?: PersonRef
  /** Below a sealed folder: the nearest one, when you can open it (absent otherwise). */
  sealed_via?: { id: string; name: string }
  /** A folder with a ready transform freeze (when its capture completed): its generated files stay as they were then. */
  frozen_at?: string
  /** A generated item served from a freeze. */
  frozen?: boolean
  /** Asked for with `?publication=`: that publication, to keep passing. */
  publication?: PublicationRef
  /** Asked for with `?publication=` but shown live: its freeze isn't ready yet ("building"), or no frozen copy is available ("gone"). */
  publication_state?: 'building' | 'gone'
  /** Generated folders and files (transforms): read-only, made on demand. */
  generated?: Generated
  id: string
  parent_id: string | null
  kind: NodeKind
  name: string
  size: number
  mime: string
  restricted: boolean
  created_at: string
  updated_at: string
  created_by: PersonRef | null
  /** Not in the contract; shown in the "Modified by" column when present. */
  updated_by?: PersonRef | null
  current_version: Version | null
  role: ItemRole
  can: NodeCan
  uri: string
  thumbnail: boolean
  indexed: IndexedState
  /** Files only. */
  index_state?: IndexState
  /** GET /nodes/{id} on indexed files: passages of text it holds. */
  index_passages?: number
  trashed_at: string | null
  /** Folders in children listings: up to 4 files inside with a thumbnail, newest first. */
  preview?: PreviewRef[]
  /** Folders: the custom cover, null when none. Changes with each new cover (cache buster). */
  cover_id?: string | null
  /** Folders: whether a thumbnail.png inside stands in for the cover and for its files' missing previews. */
  auto_thumbnail?: boolean
  /** The thumbnail.png standing in: a folder's cover when it has no custom one, a file's thumbnail when it has none of its own. */
  thumbnail_from?: PreviewRef
  /** Shortcuts: what they point at, as the caller sees it. Absent when broken
   *  (trashed, deleted, or not readable by the caller — deliberately the same). */
  target?: DriveNode | null
  /** Shortcuts: null once the target was deleted forever. */
  target_id?: string | null
  /** Where a file or folder is: set by hand, or read from the file. Never on public links. */
  geo?: Geo
  /** An integration keeps this file up to date: only it may replace, rename,
   * move or trash it (others need a confirmed override). Never on public links. */
  managed?: ManagedBy
  /** A service owns the structure of this folder, or of one above: only it
   * adds, renames, moves or removes items. Never on public links. */
  managed_tree?: ManagedTree
  /** Effective tags, own first (at most 100). Never on public links. */
  tags?: Tag[]
  /** Files: the current version's tier, when it is not in standard storage. */
  archive?: ArchiveInfo
}

/** How a tag got there: by hand, by an AI model, by an integration, or automatically. */
export type TagSource = 'person' | 'model' | 'integration' | 'auto'

/** One tag on a node. */
export interface Tag {
  /** Canonical: `name` or `name:value`. */
  tag: string
  name: string
  /** Properties only; kept as typed. */
  value?: string
  /** The value as a number, when it is one. */
  num?: number
  source: TagSource
  set_by?: PersonRef
  at: string
  /** Absent: the node's own. `{}`: from a folder above the caller can't open. `{id, name}`: from that folder. */
  inherited_from?: { id?: string; name?: string }
}

export interface TagsIn {
  add?: string[]
  remove?: string[]
  /** Replaces every value of that name on the node. */
  set?: string[]
  /** Refuse (409 `similar_tag_exists`) instead of writing a tag that looks like an existing one. */
  strict?: boolean
}

/** A new tag that resembles one already in use. */
export interface TagHint {
  tag: string
  did_you_mean: string[]
  reason: 'similar_name' | 'similar_value' | 'label_or_property' | (string & {})
}

export interface TagsOut {
  tags: Tag[]
  hints: TagHint[]
}

/** POST /tags/apply: each node's tags afterwards. */
export interface TagsApplied {
  items: { id: string; tags: Tag[] }[]
  hints: TagHint[]
}

/** One level of the vocabulary under a prefix. */
export interface TagNode {
  name: string
  segment: string
  count: number
  /** `count` is a cap: there are at least that many ("1,000+"). */
  more?: boolean
  has_children: boolean
  has_values: boolean
  rule?: TagRule
}

export interface TagValue {
  value: string
  count: number
  /** `count` is a cap: there are at least that many. */
  more?: boolean
}

/** A property's values, most used first; `min`/`max` when every value is a number. */
export interface TagValues {
  name: string
  /** Nodes with any value. */
  count?: number
  values: TagValue[]
  numeric: boolean
  min?: number
  max?: number
  /** Only the most used values were counted; there are more. */
  capped?: boolean
}

/** Autocomplete: a name or name:value in use, with how many readable items carry it. */
export interface TagMatch {
  tag: string
  count: number
  /** `count` is a cap: there are at least that many. */
  more?: boolean
}

export interface TagFacets {
  properties: TagValues[]
  labels: TagNode[]
  total: number
  capped: boolean
  /** The filtered set `total` counts was cut short (absent from older servers). */
  total_capped?: boolean
}

export interface TagSuggestion {
  tag: string
  /** How many of the evidence files carry it, out of `of`. */
  support: number
  of: number
  from: 'similar' | 'folder'
}

/** Who may write tags under a prefix, and whether a name holds one value. */
export interface TagRule {
  prefix: string
  write: 'anyone' | 'admins' | 'service'
  service_id: string | null
  service?: PersonRef | null
  single: boolean
  description: string
  updated_at?: string
}

/** Who manages a managed file (docs/api.md "Managed files"). */
export interface ManagedBy {
  /** 'service': any token of that service account; 'token': one person's API token. */
  kind: 'service' | 'token'
  /** The service's name, or the token's. */
  name: string
  /** The service account, or the person whose token it is. */
  owner: { id: string; name: string }
  token_id?: string
  since: string
  /** The caller is the manager. */
  yours: boolean
}

/** A folder whose structure a service owns (docs/api.md "Managed folders"). */
export interface ManagedTree {
  /** The managed folder; absent when the caller can't open it. */
  folder?: { id: string; name: string }
  /** This node is the managed folder itself. */
  root: boolean
  managed_by: ManagedBy
  /** The service's note on where things go instead. */
  message?: string
  /** The caller is the service. */
  yours: boolean
  /** The caller can manage the folder, so may override after confirming. */
  can_force: boolean
}

/** Admin › Services: one managed folder (GET /api/v1/admin/managed-folders). */
export interface ManagedFolder {
  id: string
  name: string
  path: string
  managed_by: ManagedBy
  since: string
  message?: string
  trashed: boolean
}

/** WGS 84 degrees. `source`: 'manual' (someone set it) or what the file said it from. */
export interface Geo {
  lat: number
  lon: number
  alt?: number
  label?: string
  source: 'manual' | 'photo' | 'video' | 'ifc' | 'usd' | 'file'
  updated_at: string
  /** Placing a 3D model (hand-set only): degrees clockwise from north. */
  heading?: number
  /** Multiplies the model's own size (wrong units). */
  scale?: number
  /** Which of the model's points is at lat/lon: the middle of its base (default) or its 0,0,0. */
  anchor?: 'center' | 'origin'
  /** The current version has a GLB copy the map can draw, this many bytes. */
  model_size?: number
  /** That GLB is the file itself (a .glb), not the worker's copy. */
  model_file?: boolean
}

/** PUT /nodes/{id}/geo: replaces the hand-set location, placement included. */
export interface GeoIn {
  lat: number
  lon: number
  label?: string
  alt?: number | null
  heading?: number | null
  scale?: number | null
  anchor?: 'center' | 'origin' | ''
}

/** GET /nodes/{folder}/places: located things under a folder, newest first. */
export interface Places {
  items: { node: DriveNode; geo: Geo }[]
  /** More matched than were returned: zoom in. */
  truncated: boolean
}

export interface GeocodeResult {
  label: string
  lat: number
  lon: number
  /** south, west, north, east */
  bbox?: [number, number, number, number]
}

export interface PreviewRef {
  id: string
  version_id: string
}

export interface PathSegment {
  id: string | null
  name: string
}

export interface NodeWithPath {
  node: DriveNode
  path: PathSegment[]
}

export interface Page<T> {
  items: T[]
  next_cursor: string | null
}

export interface Items<T> {
  items: T[]
}

export type ActorKind = 'user' | 'service' | 'link' | 'system' | 'admin_override'

export interface DriveEvent {
  id: string
  seq: number
  type: string
  routine: boolean
  actor: { kind: ActorKind; id: string | null; name: string | null }
  channel: Channel
  node_id: string | null
  node_name: string | null
  data: Record<string, unknown>
  client: { ip: string; user_agent: string }
  at: string
}

export interface Config {
  auth_mode: 'local' | 'dev' | 'oidc'
  oidc?: boolean
  brand?: Brand
  public_base_url: string
  embedder: boolean
  /** Present (true) only when archive tiers are on; absent means show no archive UI. */
  archive?: boolean
  /** Absent from older APIs. */
  map?: { style: string; style_dark: string; address_search: boolean }
  /** Present only when databases are on (docs/databases.md). */
  databases?: { max_bytes: number }
  /** Databases are switched on but refused to start, and why: "disabled: sandbox unavailable: landlock". */
  databases_off?: string
  /** Scripts are on (DRIVE_SCRIPTS; docs/guide-scripts.md). */
  scripts?: boolean
  /** File viewers the operator switched off (DRIVE_VIEWERS_DISABLED), by id: docs/viewers.md. */
  viewers_disabled?: string[]
  /** Present (true) only when notifications are on (docs/guide-notifications.md). */
  notifications?: boolean
}

export interface Me {
  user: User
  root_id: string
  brand?: Brand
}

/** Shape of GET /api/v1/dev/users is not pinned down; accept a page or a bare list. */
export type DevUsers = User[] | Items<User> | { users: User[] }

export type PrincipalType = 'user' | 'group' | 'all_staff'

export interface Grant {
  id: string
  node_id: string
  principal_type: PrincipalType
  role: ItemRole
  principal: {
    id: string
    name: string
    email?: string
    base_role?: BaseRole
    member_count?: number
    kind?: 'service'
    /** A script's identity: the script, and (for managers) what it was approved to do. Its grant comes from the script being attached here. */
    script?: { id: string; name: string; rights?: string[] }
  } | null
  created_by: PersonRef
  created_at: string
  /** The grant stops granting at this moment; null: no end. */
  expires_at?: string | null
  /** Last confirmed in an access review. */
  reviewed_at?: string | null
}

export interface InheritedGrant extends Grant {
  from: { id: string; name: string }
}

export interface Link {
  id: string
  node_id: string
  mode: LinkMode
  url?: string
  has_password: boolean
  expires_at: string | null
  max_uses: number | null
  uses: number
  created_by: PersonRef
  created_at: string
  revoked_at: string | null
  /** The readable address (/s/<slug>), when one is set; `url` then uses it. */
  slug: string | null
  /** The random-token address, which keeps working next to a slug. */
  token_url?: string
  /** Formatted text shown at the top of the link's page (cleaned HTML). */
  message?: string | null
  /** Who the link is for; notifications name the link by it. */
  label?: string | null
  /** Upload links with notifications on: whether you're told about its uploads. */
  notify_me?: boolean
  node_name?: string
  node_kind?: NodeKind
  node_path?: string
}

export interface LinkPatch {
  mode?: LinkMode
  /** "" clears it. */
  slug?: string
  /** "" removes the password. */
  password?: string
  expires_at?: string
  clear_expiry?: boolean
  max_uses?: number
  clear_max_uses?: boolean
  /** HTML from the message editor; "" removes the message. */
  message?: string
  /** Who the link is for; "" removes it. */
  label?: string
}

// ---- Sharing activity (GET /nodes/{id}/share-activity, /admin/share-activity) ----

export interface GeoPlace {
  country: string
  country_name: string
  region?: string
  city?: string
  lat: number
  lon: number
}

export interface ShareClient {
  browser: string
  version?: string
  os: string
  device: 'desktop' | 'mobile' | 'tablet' | 'bot' | 'other'
}

export interface LinkActivity extends Link {
  opens: number
  visitors: number
  previews: number
  downloads: number
  uploads: number
  failed_passwords: number
  last_at: string | null
}

export interface ActivityTotals {
  opens: number
  visitors: number
  previews: number
  downloads: number
  uploads: number
  failed_passwords: number
  countries: number
  last_at: string | null
  last_place: GeoPlace | null
  last_client: ShareClient | null
}

export interface ActivityDay {
  day: string
  opens: number
  previews: number
  downloads: number
  visitors: number
}

export interface ActivityPlace extends GeoPlace {
  opens: number
  previews: number
  downloads: number
  visitors: number
}

export interface ActivityCount {
  key: string
  label: string
  count: number
}

export interface ActivityFile {
  node_id: string
  name: string
  previews: number
  downloads: number
  visitors: number
}

export type ActivityKind = 'open' | 'preview' | 'download' | 'upload' | 'failed_password'

export interface ActivityEvent {
  at: string
  kind: ActivityKind
  link_id: string
  node_id: string | null
  node_name?: string
  zip?: boolean
  ip: string
  visitor: string
  place: GeoPlace | null
  client: ShareClient
  /** A signed-in member's visit: listed, never counted. */
  member?: { id: string; name: string }
}

export interface ShareActivity {
  since: string
  days: number
  links: LinkActivity[]
  totals: ActivityTotals
  daily: ActivityDay[]
  places: ActivityPlace[]
  countries: ActivityCount[]
  files: ActivityFile[]
  browsers: ActivityCount[]
  systems: ActivityCount[]
  devices: ActivityCount[]
  events: ActivityEvent[]
  truncated: boolean
  geo: boolean
}

export interface Access {
  effective_role: ItemRole
  restricted: boolean
  direct: Grant[]
  inherited: InheritedGrant[]
  links?: Link[]
}

export interface Group {
  id: string
  name: string
  member_count: number
}

export interface Principals {
  users: User[]
  groups: Group[]
}

export interface UploadPartUrl {
  number: number
  url: string
}

/** A start (or resume) of an upload. For multipart, `parts` holds signed URLs
 *  for the first missing parts only; ask for more with partUrls. `uploaded`
 *  lists parts storage already holds when `resumed`. */
export interface UploadInit {
  upload_id: string
  node_id?: string
  version_id?: string
  method: 'single' | 'multipart'
  url?: string
  headers?: Record<string, string>
  part_size?: number
  part_count?: number
  parts?: UploadPartUrl[]
  uploaded?: { number: number; etag: string; size?: number }[]
  resumed?: boolean
  name?: string
  expires_at?: string
}

export interface CompletedPart {
  number: number
  etag: string
}

/** An unfinished upload (GET /uploads), resumable by choosing the file again. */
export interface PendingUpload {
  upload_id: string
  node_id?: string
  parent_id?: string
  name: string
  size: number
  mime: string
  method: 'single' | 'multipart'
  part_size?: number
  part_count?: number
  uploaded?: { number: number; etag: string; size?: number }[]
  uploaded_bytes: number
  fingerprint?: string
  created_at: string
  expires_at: string
}

export interface SearchSnippet {
  /** An excerpt of the passage; empty for a video shot or an audio window. */
  text: string
  /** 'video' / 'audio': a shot or sound window, its time (and still) in the locator. */
  modality?: 'text' | 'video' | 'audio'
  locator: Record<string, unknown> | null
}

export interface SearchHit {
  node: DriveNode
  /** Relative to the best hit of this search (1 = the best). */
  score: number
  /** Absolute 0-1: how closely it answers the words (0 when browsing or in the live box). */
  relevance?: number
  /** 'filter': no words, the item just matches the filters (newest first). */
  match: 'semantic' | 'keyword' | 'both' | 'filter'
  snippets: SearchSnippet[]
  /** The folder it's in; absent when the caller can't open that folder. */
  location?: { id: string; name: string }
  /** How the name matched (exact, prefix, words rank above contents); absent when it didn't. */
  name_match?: 'exact' | 'prefix' | 'words' | 'contains' | 'partial' | 'typo' | 'tag'
  /** The folders above it from the top; one the caller can't open reads "…" with no id. */
  path?: PathSegment[]
}

export interface SearchResults {
  /** group=folders: the matching folders (left out of items), and how many more matched. */
  folders?: (SearchHit & { pinned?: boolean })[]
  more_folders?: number
  semantic: boolean
  /** Order and relevance came from the reranker. */
  reranked?: boolean
  /** Weak matches held back (shown with all=1). */
  hidden?: number
  items: SearchHit[]
  /** A browse (no words) pages: the cursor for the next page, null on the last. Ranked results carry none. */
  next_cursor?: string | null
  /** A browse looked at only the newest 20,000 matches, and pages end there. */
  capped?: boolean
}

// ---- Discovery (M6/M7): saved searches, duplicates, similar files, passages ----

/** A search kept under a name (a smart folder). Running it searches as whoever opens it. */
export interface SavedSearch {
  id: string
  name: string
  q: string
  type: string[]
  /** "Modified in the last N days", so it stays live; null = any time. */
  modified_within_days: number | null
  /** 'me' (whoever runs it), a user id, or null. */
  owner: string | null
  owner_user?: PersonRef
  /** null = everywhere; id null when the caller can't open it. */
  folder: { id: string | null; name: string } | null
  /** Tag filters (canonical), applied for whoever runs it. */
  tags?: string[]
  /** Tag names shown as columns. */
  columns?: string[]
  /** A tag name to group or board by; '' none. */
  group_by?: string
  pinned: boolean
  mine: boolean
  created_by: PersonRef
  shared_with?: { principal_type: PrincipalType; principal_id: string | null; principal?: { id: string; name: string; email?: string } }[]
  created_at: string
  updated_at: string
}

export interface SavedSearchInput {
  name?: string
  q?: string
  type?: string[]
  modified_within_days?: number
  owner?: string
  folder_id?: string
  tags?: string[]
  columns?: string[]
  /** '' clears it. */
  group_by?: string
  pinned?: boolean
}

export interface SavedSearchResults extends SearchResults {
  search: SavedSearch
}

export interface DuplicateItem {
  node: DriveNode
  location?: { id: string; name: string }
  /** Near matches of one file: similarity to it (0-1). */
  similarity?: number
}

export interface DuplicateGroup {
  sha256?: string
  size?: number
  reclaimable?: number
  /** Near: the weakest link joining the set. */
  similarity?: number
  items: DuplicateItem[]
}

export type DuplicateKind = 'exact' | 'near'

export interface DuplicatesResult {
  kind: DuplicateKind
  min_similarity?: number
  groups: DuplicateGroup[]
  total_groups: number
  total_files: number
  total_reclaimable: number
  next_cursor: string | null
}

export interface FileDuplicates {
  exact: DuplicateItem[]
  reclaimable: number
  near: DuplicateItem[]
  semantic: boolean
  min_similarity: number
}

export interface SimilarItem {
  node: DriveNode
  location?: { id: string; name: string }
  /** From the top: "/Drive/Projects/CBUS/Spec.pdf"; folders the caller can't open read "…". */
  path: string
  similarity: number
}

export interface SimilarFiles {
  semantic: boolean
  min_similarity: number
  items: SimilarItem[]
}

export interface Passage {
  node_id: string
  name: string
  path: string
  version_id: string
  version: number
  page?: number
  locator: Record<string, unknown>
  text: string
  score: number
  /** Absolute 0-1 relevance. */
  relevance?: number
  match: 'semantic' | 'keyword' | 'both'
  link: string
}

export interface PassagesResult {
  semantic: boolean
  reranked?: boolean
  scope: { id: string; name: string }
  passages: Passage[]
}

export interface ChangeEvent {
  type: string
  node_id: string | null
  parent_id: string | null
  seq: number
  /** `archive.restored`: the user who asked for the restore. */
  for?: string
}

export interface Stats {
  storage_bytes: number
  files: number
  folders: number
  users: number
  guests: number
  active_links: number
  jobs_queued: number
  embed_backlog: number
  /** Low-priority jobs waiting (part of jobs_queued), and the folders whose
   *  deferred work waits for their uploads to finish. Older APIs omit them. */
  jobs_deferred?: number
  deferred_folders_waiting?: number
}

// Admin overview (M2: GET /api/v1/admin/overview?days=)
export type ServiceState = 'ok' | 'unreachable' | 'disabled'

export interface OverviewHealth {
  db: ServiceState
  s3: ServiceState
  embedder: ServiceState
  jobs: { queued: number; running: number; failed_24h: number; oldest_queued_seconds: number | null; last_finished_at: string | null }
}

export interface OverviewDay {
  date: string
  uploads: number
  upload_bytes: number
  downloads: number
  active_users: number
  searches: number
  link_uses: number
}

export interface Overview {
  totals: Stats
  health: OverviewHealth
  daily: OverviewDay[]
  storage: { date: string; bytes: number }[]
  jobs: { kind: string; status: string; count: number }[]
  failures: { id: number | string; kind: string; last_error: string; attempts: number; at: string }[]
  top_folders: { id: string; name: string; bytes: number; files: number }[]
  active_people: { id: string; name: string; email: string; events: number; last_seen_at: string | null }[]
}

/** Token shape is not spelled out in the contract beyond the create body. */
export interface ApiToken {
  id: string
  name: string
  read_only: boolean
  root_node_id: string | null
  root_node_name?: string | null
  expires_at: string | null
  created_at: string
  last_used_at?: string | null
  prefix?: string | null
}

export interface CreatedToken extends ApiToken {
  token: string
}

export interface TextChunk {
  ordinal: number
  modality: string
  locator: Record<string, unknown> | null
  content: string
}

// Public share links (no account)
export interface PublicNode {
  id: string
  name: string
  kind: NodeKind
  size: number
  mime: string
  updated_at?: string
  thumbnail?: boolean
  /** The file's current version (absent for a folder): what the page keeps about its bytes is keyed by it. */
  version?: string
  /** In deep archive and not restored: the original can't be opened from a link. */
  archived?: boolean
}

export interface PublicLinkInfo {
  mode: LinkMode
  requires_password: boolean
  /** Present when unlocked. */
  node?: PublicNode
  /** Present when locked. */
  name?: string
  expires_at?: string | null
  /** Downloads through the link are counted against a use limit (the numbers aren't shown). */
  uses_limited?: boolean
  /** What the sender wrote for whoever opens the link (cleaned HTML). Only once unlocked. */
  message?: string
  /** Set when a signed-in member who can open the item follows the link. */
  member?: {
    name: string
    node_id: string
    can_manage: boolean
    /** The link has a password they didn't need. */
    skipped_password: boolean
    /** Only for those who can manage the link. */
    link_id?: string
  }
}

// ---- Live activity (M4: GET /api/v1/activity/live) ----

export type LiveScope = 'mine' | 'all'
export type JobStage = 'extract' | 'embed' | 'media' | 'transcribe'
export type JobStatus = 'queued' | 'running' | 'retrying' | 'failed'

export interface LiveUpload {
  upload_id: string
  name: string
  size: number
  /** null when the server didn't look it up (only the 20 newest are). */
  uploaded_bytes: number | null
  parent_id: string
  parent_name: string
  /** null for a share-link upload */
  user: { id: string; name: string; email: string } | null
  via_link: boolean
  created_at: string
}

export interface LiveJob {
  node_id: string
  version_id: string
  name: string
  stage: JobStage
  status: JobStatus
  attempts: number
  since: string
  /** Only for retrying/failed. */
  error?: string
}

export interface QueueCounts {
  queued: number
  running: number
  failed_24h: number
}

export interface LiveActivity {
  uploads: LiveUpload[]
  processing: LiveJob[]
  /** Admins with scope=all, else null. */
  queue: Partial<Record<JobStage, QueueCounts>> | null
}

// ---- Drive app (mount client) ----

export type DeviceLinkStatus = 'pending' | 'approved' | 'denied' | 'claimed' | 'expired'

/** A drive app asking to be linked, as shown on the approval page. */
export interface DeviceLink {
  user_code: string
  client: string
  machine: string
  app_version: string
  /** windows | macos | linux, or another short name; "" when the app didn't say */
  platform?: string
  ip: string
  status: DeviceLinkStatus
  created_at: string
  expires_at: string
}

/** A linked drive app. `user` and `revoked_at` come only from the admin list. */
export interface Device {
  id: string
  user?: PersonRef
  client: string
  machine: string
  app_version: string
  /** windows | macos | linux, or another short name; "" when the app didn't say */
  platform?: string
  read_only: boolean
  /** linked | mounted | syncing | paused | error | revoked | … (reported by the app) */
  state: string
  mount_path: string
  error_code: string
  last_heartbeat_at: string | null
  created_at: string
  revoked_at?: string | null
}

/** A published desktop client release (GET /api/v1/client-releases). */
export interface ClientRelease {
  id: string
  channel: string
  version: string
  published_at: string
  rollback: boolean
  min_supported?: string
  key_id: string
  /** The channel serves this one now. */
  current: boolean
  created_by: PersonRef | null
  created_at: string
  artifacts: { platform: string; role: 'installer' | 'update'; file: string; size: number; sha256: string }[]
}

export interface ClientReleases {
  items: ClientRelease[]
  channels: string[]
  platforms: string[]
}

// Actor-visible names supplied with transform run history.
export interface TransformRunNames {
  item_path?: string
  binding_folder_name?: string
  transform_name?: string
  failed_step_op?: string
}

export interface TransformRuleReference {
  id: string
  anchor_path: string
  folder_name: string
}
