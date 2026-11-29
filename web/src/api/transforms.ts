// Transforms management (docs/api.md § Transforms, docs/transforms.md): for
// admins and accounts with the `manage_transforms` capability. Everyone else
// gets 403. The graph is kept as plain JSON data: the admin form edits it in
// place and keeps every field it doesn't know.
import type { PersonRef, TransformRuleReference, TransformRunNames } from './types'
import { isApiError, request } from './client'

const tf = '/api/v1/transforms'
const enc = encodeURIComponent

/** A JSON Schema subset (docs/transforms.md § 8): what operation settings use. */
export interface JsonSchema {
  type?: 'object' | 'string' | 'integer' | 'number' | 'boolean' | 'array' | string
  properties?: Record<string, JsonSchema>
  additionalProperties?: boolean
  required?: string[]
  enum?: unknown[]
  minimum?: number
  maximum?: number
  default?: unknown
  title?: string
  description?: string
}

export type PortKind = 'image' | 'image-set' | 'usd' | 'glb' | 'video' | 'audio' | 'json' | 'any' | string

export interface Port {
  name: string
  kind: PortKind
  /** Takes (or gives) many files. */
  set?: boolean
}

export type RunClass = 'inline' | 'job' | 'dedicated' | string

export interface Operation {
  id: string
  inputs: Port[]
  outputs: Port[]
  settings: JsonSchema
  class: RunClass
  timeout_seconds: number
  memory_mb: number
  deterministic: boolean
}

export interface Provider {
  id: string
  available: boolean
  digest: string
  operations: Operation[]
}

/** Where a step's input port reads from: a graph input, or an earlier step's output. */
export type PortRef = { input: string } | { node: string; port: string }

export interface GraphInput {
  match: string
  min?: number
  max?: number | null
  kind?: PortKind
  [extra: string]: unknown
}

export interface GraphNode {
  id: string
  op: string
  settings?: Record<string, unknown>
  in?: Record<string, PortRef>
  each?: string
  [extra: string]: unknown
}

export interface GraphOutput {
  path: string
  from?: { node: string; port: string }
  /** A probed output: an inline step whose JSON list (`port: "list"`) names the files `from` makes. */
  probe?: { node: string; port: string }
  [extra: string]: unknown
}

export interface Graph {
  inputs?: Record<string, GraphInput>
  nodes?: GraphNode[]
  outputs?: GraphOutput[]
  [extra: string]: unknown
}

export interface Transform {
  binding_count: number
  id: string
  name: string
  graph: Graph
  class: RunClass
  created_by?: string
  created_at: string
  updated_at: string
}

export interface Problem {
  path: string
  message: string
}

export type OnMiss = 'wait' | 'fail'

/** A folder name placeholder's value: what `values` and `presets` hold. */
export type ParamValue = string | number | boolean

/**
 * One `{name}` of a parameterised folder name (docs/transforms.md § 5): the
 * step setting it controls (`<step id>.<setting>`), the allowed values as a
 * list or an integer range, and the presets listed in the item.
 */
export interface FolderParam {
  setting: string
  values?: ParamValue[]
  min?: number
  max?: number
  step?: number
  presets?: ParamValue[]
}

/** When a rule's files are made besides on open (which is always). */
export type BuildWhen = 'on_read' | 'on_source_change' | 'on_binding_change'

/** What a rule saves (PUT replaces the whole rule; unknown fields are refused). */
export interface BindingIn {
  anchor_id: string
  pattern: string
  transform_id: string
  folder_name: string
  /** One entry per `{name}` in the folder name; empty for a literal name. */
  params: Record<string, FolderParam>
  /** Always includes `on_read`. */
  build: BuildWhen[]
  /** Per step id: only the settings this rule changes. */
  settings: Record<string, Record<string, unknown>>
  on_miss: OnMiss
  wait_seconds: number
  keep_days: number | null
  outputs_public: boolean
  never_archive: boolean
  labels: Record<string, string>
  state: 'on' | 'off'
  /** What writes into the rule's folders do (docs/transforms.md § Write-backs). Omitted on an update: kept. */
  write_back?: WriteBackPolicy
}

export type WriteBackMode = 'refuse' | 'signal' | 'capture'

/** A rule's write-back policy. The server fills the defaults. */
export interface WriteBackPolicy {
  mode: WriteBackMode
  /** Globs relative to the generated folder. */
  accept: string[]
  max_bytes: number
  keep_days: number
  quota_bytes: number
  /** A service account that reads and resolves them with its token. Admins only. */
  service_id: string | null
}

export type WriteBackState = 'new' | 'claimed' | 'applied' | 'rejected' | 'expired' | 'superseded'

/** A write sent into a generated folder (docs/api.md § Write-backs). */
export interface WriteBackEvent {
  id: string
  seq: number
  binding_id: string | null
  item_id: string
  /** Left out when you can't open the item. */
  item_path?: string
  folder_name: string
  /** Inside the generated folder. */
  path: string
  generated_id: string | null
  op: 'put' | 'delete' | 'mkdir' | 'move'
  destination: string | null
  actor: PersonRef | null
  surface: 'api' | 'upload' | 'webdav' | 'mount'
  mode: 'signal' | 'capture'
  size: number | null
  sha256: string | null
  mime: string | null
  has_content: boolean
  base_sha256: string | null
  state: WriteBackState
  repeats: number
  claimed_by: PersonRef | null
  claim_expires_at: string | null
  resolved_by: PersonRef | null
  resolved_at: string | null
  note: string | null
  created_at: string
  last_seen_at: string
  expires_at: string
}

export interface WriteBackFilters {
  binding_id?: string
  item_id?: string
  state?: WriteBackState | 'open'
  limit?: number
  order?: 'desc'
}

export interface Binding extends BindingIn {
  anchor_path: string
  id: string
  created_by?: string
  created_at: string
  updated_at: string
}

export interface PreviewItem {
  folders?: string[]
  item_id: string
  path: string
  /** Reached through a folder shortcut: `path` is the shortcut's, `item_id` the folder it points at. */
  via_shortcut?: boolean
}

export interface BindingPreview {
  matches: PreviewItem[] | null
  failures: (PreviewItem & { problems: Problem[] | null })[] | null
  truncated: boolean
}

export type RunState = 'queued' | 'running' | 'done' | 'failed' | 'cancelled'
export const RUN_STATES: RunState[] = ['queued', 'running', 'done', 'failed', 'cancelled']

export interface Run extends TransformRunNames {
  /** The concrete folder it built, e.g. `preview-1024` for `preview-{size}`. */
  concrete_folder?: string
  /** An inline run that ran out of time and moved to the queue. */
  handed_off_at: string | null
  /** Started by an eager build (sources or rule changed), not by a reader. */
  eager: boolean
  /** Who opened or asked for the file that queued it; null for background work (or a removed account). */
  started_by: PersonRef | null
  /** When a reader joined it while it waited as background work. */
  promoted_at: string | null
  /** Waiting with no worker serving its kind since then. */
  unserved_since: string | null
  id: string
  item_id: string | null
  binding_id: string | null
  key: string
  class: RunClass
  state: RunState
  error: string | null
  worker: string | null
  queued_at: string
  started_at: string | null
  finished_at: string | null
}

export interface PlanInput {
  port: string
  name: string
  /** A source: its path in the item (`[redacted]` when the reader can't open it). */
  rel?: string
  /** Left out when the reader can't open the source. */
  version_id?: string
  /** An upstream step's result instead of a source. */
  step_key?: string
  output?: string
}

export const REDACTED = '[redacted]'

export interface PlanStep {
  id: string
  op: string
  key: string
  digest?: string
  node_id: string
  element?: string
  provider_id?: string
  settings?: Record<string, unknown>
  inputs?: PlanInput[] | null
}

export interface StepRecord {
  step_id: string
  key: string
  state: RunState
  error: string | null
  provider_id?: string
  bytes_in: number | null
  bytes_out: number | null
  percent?: number | null
  /** Served from a stored result instead of running. */
  cache_hit?: boolean
  started_at: string | null
  finished_at: string | null
}

export interface RunDetail extends Run {
  plan?: { key: string; steps: PlanStep[] | null; outputs?: { path: string; output: string; step_key: string; open?: boolean }[] | null } | null
  steps: StepRecord[] | null
}

export type FreezeState = 'building' | 'ready' | 'failed'

/** A publication freeze (docs/api.md § Publication freezes). */
export interface Freeze {
  id: string
  folder_id: string
  /** The frozen folder's path as you see it ("…" for folders above it you can't open). */
  folder_path: string
  state: FreezeState
  /** Who froze it (or last tried it again); null for a removed account. */
  created_by: PersonRef | null
  created_at: string
  /** False until background work has recorded every item's sources. */
  captured: boolean
  /** When the capture completed: the date "Frozen" shows. */
  captured_at: string | null
  built: number
  total: number
  failed: number
  failures: { item_id: string; path: string; error: string }[] | null
  /** The last background error, or why it failed as a whole. */
  error?: string
  /** Something wrong with a ready freeze, e.g. the mount reaching more paths through it than a freeze records. */
  problem?: string
}

/** A live transform worker (heartbeat within two minutes). */
export interface TransformWorker {
  id: string
  kinds: string[]
  providers: { id: string; digest: string }[]
  started_at: string
  seen_at: string
}

/** One queue kind: served by a live worker, and its live runs (drive-wide). */
export interface KindLoad {
  kind: string
  served: boolean
  queued: number
  running: number
}

export interface WorkerStatus {
  served: string[]
  workers: TransformWorker[]
  kinds: KindLoad[]
}

export interface RunFilters {
  state?: RunState
  provider?: string
  binding_id?: string
  limit?: number
}

export const tfKeys = {
  all: ['transforms'] as const,
  providers: ['transforms', 'providers'] as const,
  workers: ['transforms', 'workers'] as const,
  list: ['transforms', 'list'] as const,
  bindings: ['transforms', 'bindings'] as const,
  runs: (f?: RunFilters) => (f === undefined ? (['transforms', 'runs'] as const) : (['transforms', 'runs', f] as const)),
  run: (id: string) => ['transforms', 'run', id] as const,
  freezes: ['transforms', 'freezes'] as const,
  freeze: (id: string) => ['transforms', 'freeze', id] as const,
  writeBacks: (f: WriteBackFilters) => ['transforms', 'writebacks', f] as const,
}

export const tfApi = {
  providers: (signal?: AbortSignal) => request<{ items: Provider[] | null }>('GET', `${tf}/providers`, { signal }),
  workers: (signal?: AbortSignal) => request<WorkerStatus>('GET', `${tf}/workers`, { signal }),
  list: (signal?: AbortSignal) => request<{ items: Transform[] | null }>('GET', tf, { signal }),
  create: (body: { name: string; graph: Graph }) => request<Transform>('POST', tf, { body }),
  update: (id: string, body: { name: string; graph: Graph }) => request<Transform>('PUT', `${tf}/${enc(id)}`, { body }),
  remove: (id: string) => request<void>('DELETE', `${tf}/${enc(id)}`),
  validate: (graph: Graph, signal?: AbortSignal) => request<{ problems: Problem[] | null }>('POST', `${tf}/validate`, { body: { graph }, signal }),
  bindings: (signal?: AbortSignal) => request<{ items: Binding[] | null }>('GET', `${tf}/bindings`, { signal }),
  createBinding: (body: BindingIn) => request<Binding>('POST', `${tf}/bindings`, { body }),
  updateBinding: (id: string, body: BindingIn) => request<Binding>('PUT', `${tf}/bindings/${enc(id)}`, { body }),
  removeBinding: (id: string) => request<void>('DELETE', `${tf}/bindings/${enc(id)}`),
  preview: (body: BindingIn, limit = 100, signal?: AbortSignal) =>
    request<BindingPreview>('POST', `${tf}/bindings/preview`, { body, query: { limit }, signal }),
  runs: (f: RunFilters, signal?: AbortSignal) => request<{ items: Run[] | null }>('GET', `${tf}/runs`, { query: { ...f }, signal }),
  run: (id: string, signal?: AbortSignal) => request<RunDetail>('GET', `${tf}/runs/${enc(id)}`, { signal }),
  retry: (id: string) => request<void>('POST', `${tf}/runs/${enc(id)}/retry`),
  cancel: (id: string) => request<void>('POST', `${tf}/runs/${enc(id)}/cancel`),
  freezes: (folderId?: string, signal?: AbortSignal) => request<{ items: Freeze[] | null }>('GET', `${tf}/freezes`, { query: { folder_id: folderId }, signal }),
  freeze: (id: string, signal?: AbortSignal) => request<Freeze>('GET', `${tf}/freezes/${enc(id)}`, { signal }),
  /** `requireSealed` (default true): refuse unless the folder is sealed. */
  createFreeze: (folderId: string, requireSealed = true) => request<Freeze>('POST', `${tf}/freezes`, { body: { folder_id: folderId, require_sealed: requireSealed } }),
  /** Capture a failed freeze again from the start, as the same record. */
  retryFreeze: (id: string) => request<Freeze>('POST', `${tf}/freezes/${enc(id)}/retry`),
  removeFreeze: (id: string) => request<void>('DELETE', `${tf}/freezes/${enc(id)}`),
  writeBacks: (f: WriteBackFilters, signal?: AbortSignal) => request<{ items: WriteBackEvent[]; next: number }>('GET', `${tf}/writebacks`, { query: { ...f }, signal }),
  resolveWriteBack: (id: string, state: 'applied' | 'rejected', note?: string) =>
    request<WriteBackEvent>('POST', `${tf}/writebacks/${enc(id)}/resolve`, { body: { state, note: note ?? '' } }),
}

/** The bytes a write-back captured, as a download. */
export function writeBackContentUrl(id: string): string {
  return `${tf}/writebacks/${enc(id)}/content`
}

/** 422 `problems` from a save or preview, when the server sent them. */
export function problemsOf(e: unknown): Problem[] | null {
  if (!isApiError(e) || e.status !== 422) return null
  const p = e.body?.problems
  return Array.isArray(p) ? (p as Problem[]) : null
}

/** 422 `bindings` from a transform save: the rules the new graph would break. */
export function brokenBindingsOf(e: unknown): string[] | null {
  if (!isApiError(e) || e.status !== 422) return null
  const b = e.body?.bindings
  return Array.isArray(b) ? (b as string[]) : null
}

/** 403: this account may not manage transforms (or lost the capability). */
export function isForbidden(e: unknown): boolean {
  return isApiError(e) && e.status === 403
}

export function rulesUsingTransform(e: unknown): TransformRuleReference[] | null {
  if (!isApiError(e) || e.code !== 'transform_in_use') return null
  const rules = e.body?.bindings
  return Array.isArray(rules) ? rules as TransformRuleReference[] : []
}
