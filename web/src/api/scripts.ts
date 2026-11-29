import { buildUrl, request } from './client'

// Scripts (docs/guide-scripts.md, docs/scripts-v2-spec.md §6). The routes
// exist only when GET /config has `scripts: true`. Every shape below is what
// the server answers: src/scripts/__fixtures__/ holds its real answers
// (written by the api's TestScriptsWebFixtures, which fails when they go
// stale), and the tests load them.

const v1 = '/api/v1'
const enc = encodeURIComponent

// --- the declaration --------------------------------------------------------

/** A right as the server words it: the sentence comes from scriptapi.Rights, never from the page. */
export interface ScriptRight {
  right: string
  scope: string
  /** The narrowing (spec S-03): tag prefixes, link modes, operations, event names, targets. */
  only?: string[]
  sentence: string
  /** The right's own risk, when the server sends it (spec §7.1). */
  risk?: 'low' | 'medium' | 'high'
  /** db.run: the databases its path pattern matches now, through the script's bindings (review 2, Medium 5). */
  databases?: MatchedDatabase[]
}

/** A database a db.run right covers now, through one binding. */
export interface MatchedDatabase {
  binding_id: string
  /** The bound folder's name. */
  folder: string
  id: string
  name: string
  /** Below the bound folder. */
  path: string
}

export interface ScriptRule {
  min_role?: string
  can?: string
  groups?: string[]
  principals?: string[]
  admins?: boolean
  /** Runs with no person may call it (spec S-16). */
  automations?: boolean
}

export type FieldType = 'text' | 'textarea' | 'number' | 'select' | 'checkbox' | 'date' | 'people' | 'folder' | 'address' | 'tags'

export interface SelectOption {
  value: string
  label: string
}

/** One field of an action's form or wizard step (spec §7.2). */
export interface ScriptField {
  name: string
  type: FieldType
  label: string
  help?: string
  required?: boolean
  default?: unknown
  placeholder?: string
  max_length?: number
  pattern?: string
  secret?: boolean
  /** number: a number; date: `YYYY-MM-DD`, `today` or `today+N`. */
  min?: number | string
  /** number and date as `min`; people and tags: how many. */
  max?: number | string
  integer?: boolean
  step?: number
  options?: SelectOption[]
  /** folder: a binding-relative glob the server checks. */
  under?: string
  /** address: ISO 3166-1 alpha-2 codes allowed. */
  countries?: string[]
  /** tags: the prefix every tag must start with. */
  prefix?: string
}

/** `when` on a wizard step (spec S-20): the field is in an earlier step. */
export interface StepWhen {
  field: string
  is?: string | number | boolean
  is_not?: string | number | boolean
  any_of?: (string | number | boolean)[]
  checked?: boolean
}

export interface ScriptStep {
  title: string
  description?: string
  fields: ScriptField[]
  when?: StepWhen | null
}

export interface ScriptActionDecl {
  label: string
  icon?: string
  placement: string[]
  where: string
  who: { see: ScriptRule; run: ScriptRule }
  confirm?: string
  form?: ScriptField[]
  steps?: ScriptStep[]
}

export interface ScriptDeclaration {
  api: number
  title: string
  description?: string
  rights: { right: string; scope: string; only?: string[] }[]
  operations?: string[]
  statements?: string[]
  actions: Record<string, ScriptActionDecl>
  /** The drive's hash of the declaration as read, functions named; every run must read the same. */
  shape?: string
}

// --- actions where people work (spec §6.1) -----------------------------------

export type Placement = 'toolbar' | 'new_menu' | 'folder_menu' | 'item_menu'

/** An action the signed-in person may see on a node: GET /nodes/{id}/actions. */
export interface NodeAction {
  binding_id: string
  /** The folder the binding is on. */
  anchor_id: string
  action: string
  label: string
  icon?: string
  placement: string[]
  confirm?: string
  form?: ScriptField[] | null
  steps?: ScriptStep[] | null
  /** Whether a preview run shows its plan to this person (spec S-19). */
  preview?: 'available' | 'withheld' | 'none'
  script: { id: string; title?: string; source: string; path: string }
  /** The rights it holds, in the server's words. */
  rights?: ScriptRight[]
  script_id: string
  /** The script's title (the same as script.title). */
  title: string
  can_run: boolean
}

export interface NodeActions {
  actions: NodeAction[]
  stopped?: boolean
}

export interface PlanItem {
  seq: number
  op: string
  summary: string
  target: { id: string; name: string; path: string } | null
  /** A placeholder id ("plan:3") for what this call would make. */
  result: string | null
  /** A nested action's plan items: "<path>#<action>". */
  via?: string
}

export interface RunPlan {
  items: PlanItem[]
  counts: Record<string, number>
  sentence: string
}

/** What a run made and showed the person who started it (spec S-24). */
export interface RevealedItem {
  id: string
  name: string
  uri: string
  kind?: 'folder' | 'file' | 'database' | 'link'
  /** Links only: the address to hand on. */
  url?: string
}

export interface ScriptRun {
  id: string
  /** The idempotency key the run was started with (its id when none). */
  key?: string
  script_id: string
  version_id: string
  binding_id: string | null
  folder_id?: string | null
  trigger: string
  entry: string
  caller: { id: string; name: string } | null
  state: string
  input: unknown
  result: unknown
  /** script_failed: the script stopped on purpose (std.fail); its fields name the answers to change ("field:<name>"). */
  error: { code: string; message: string; line?: number; fields?: Record<string, string> } | null
  log: { level: string; msg: string; fields?: unknown }[]
  log_dropped: number
  calls: { seq: number; method: string; target?: string; outcome: string; ms: number }[]
  writes: { seq: number; method: string; target?: string; outcome: string; node?: string; created?: string[] }[]
  revealed: RevealedItem[]
  duration_ms: number | null
  peak_rss_kib: number | null
  queued_at: string
  started_at?: string | null
  finished_at: string | null
  /** Per operation, how many calls it made. */
  counts?: Record<string, number>
  /** A preview run (spec S-19). */
  dry_run?: boolean
  plan?: RunPlan | null
  plan_withheld?: boolean
  result_withheld?: boolean
  redacted?: boolean
  parent_run_id?: string | null
  children?: { id: string; action: string; state: string }[]
  /** Admins only: the run's place in its chain, the root first and itself last. */
  lineage?: LineageHop[] | null
}

export interface RunRequest {
  input: Record<string, unknown>
  preview?: boolean
  request_id?: string
}

export interface ValidateAnswer {
  ok: boolean
  problems: { field: string; message: string }[]
  active_steps: number[]
}

/** The address field's value (spec S-20). */
export interface AddressValue {
  label: string
  line1: string
  line2?: string
  locality: string
  region?: string
  postcode?: string
  country: string
  lat: number
  lon: number
  pin_source: 'geocoder:nominatim' | 'manual'
}

export interface GeocodeMatch {
  label: string
  lat: number
  lon: number
  /** south, west, north, east */
  bbox?: [number, number, number, number]
  address?: { line1?: string; locality?: string; region?: string; postcode?: string; country?: string }
}

// --- admin (spec §6.2) --------------------------------------------------------

export interface ScriptVersionSummary {
  id: string
  script_id: string
  path: string
  sha256: string
  bundle_id: string
  bundle_sha256: string
  tag: string | null
  commit: string | null
  version: string | null
  state: 'fetched' | 'invalid' | 'approved' | 'superseded' | 'rejected' | 'revoked'
  title?: string
  fetched_at: string
  decided_at?: string
}

type RightRef = { right: string; scope: string; only?: string[] }

export interface ScriptChange {
  added_rights: RightRef[]
  removed_rights: RightRef[]
  unchanged_rights: RightRef[]
  /** Same right and scope, with `only` values added or the list removed (spec S-04). */
  widened_rights?: { right: string; scope: string; added: string[] }[]
  narrowed_rights?: { right: string; scope: string; removed?: string[] }[]
  added_actions: string[]
  removed_actions: string[]
  who_changed: string[]
  added_operations?: string[]
  added_hooks?: string[]
  removed_hooks?: string[]
  /** Hooks kept whose filter (where) or reentrant changed. */
  changed_hooks?: string[]
  added_schedules?: string[]
  changed_schedules?: string[]
  added_events?: string[]
  webhook_changed?: string[]
  steps_changed?: string[]
  first_version: boolean
}

export interface BinderProblem {
  right: string
  scope: string
  reason: string
}

export interface ScriptVersionDetail extends ScriptVersionSummary {
  source: string
  declaration: ScriptDeclaration | null
  problems: { field: string; message: string }[]
  rights: ScriptRight[]
  risk: { level: 'low' | 'medium' | 'high'; reason: string } | null
  trust?: string
  /** The server's other sentences: automation, webhooks, the store, the write guarantee (spec §7.1). */
  trusts?: string[]
  // The server's own words for each action: who may run and see it, and
  // the groups its rules name (pinned to a group when approved: item 5).
  actions: { action: string; label: string; run: string; see: string; groups?: ScriptGroupRef[] }[]
  /** Loops approving this version makes possible with the approved scripts (a warning, never a refusal). */
  cycle_warnings?: CycleWarning[]
  change: ScriptChange | null
  code_unchanged: boolean
  granted: ScriptRight[]
  /** What approving without choosing rights grants: the declared rights less what the last approval withheld. */
  proposed?: ScriptRight[]
  /** What the last approval withheld and stays withheld unless chosen. */
  withheld?: ScriptRight[]
  /** The approval this review compares against; an approval sends it back (409 with a fresh review when stale). */
  baseline?: string
  /** Hook deliveries still queued under another version. */
  pending_deliveries?: number
  note?: string
  /** Per existing binding, what the admin looking could not grant there (spec S-05); null in an approve answer. */
  binder_problems: { binding_id: string; problems: BinderProblem[] }[] | null
  /** In an approve answer: the bindings it paused, and why. */
  paused_bindings?: { id: string; anchor_id: string; problems: BinderProblem[] }[]
}

/** A group a rule names, and the group it means: pinned at approval, or as it resolves now. */
export interface ScriptGroupRef {
  ref: string
  resolved: boolean
  id?: string
  name?: string
  pinned?: boolean
}

/** A possible loop in the static "can trigger" graph: bindings, with the event between each. */
export interface CycleWarning {
  path: string[]
  all_reentrant: boolean
  message: string
}

export interface ScriptBinding {
  id: string
  script_id: string
  anchor_id: string
  anchor_name: string
  version_id: string | null
  state: 'on' | 'paused'
  state_reason?: string | null
  bound_with_override?: boolean
  role: string
  created_at: string
  /** What its db.run rights change now, and the sentence for them (review 2, Medium 5). */
  databases?: MatchedDatabase[]
  databases_note?: string
  /** Only in the answer to binding it: loops it makes possible with the bindings it overlaps. */
  cycle_warnings?: CycleWarning[]
}

export interface Script {
  id: string
  source: string
  path: string
  principal: { id: string; name: string }
  approved_version: ScriptVersionSummary | null
  versions: ScriptVersionSummary[]
  pending: number
  revoked_at?: string
  revoke_reason?: string
  bindings: ScriptBinding[]
  created_at: string
}

/** A row of GET /admin/script-bindings. */
export interface BindingRow {
  id: string
  script: ScriptRef
  folder: { id: string; name: string; uri: string }
  state: 'on' | 'paused'
  state_reason: string | null
  bound_with_override: boolean
  /** The id of the admin who bound it. */
  created_by: string | null
  created_at: string
  actions: string[]
  hooks: string[]
  schedules: string[]
  /** What its db.run rights change now, and the sentence for them (review 2, Medium 5). */
  databases?: MatchedDatabase[]
  databases_note?: string
}

/** A script as the admin lists show it. */
export interface ScriptRef {
  id: string
  source: string
  path: string
  title?: string
}

export interface AutomationSubscription {
  id: string
  binding_id: string
  script: ScriptRef
  kind: 'on' | 'every'
  name: string
  next_at?: string | null
  last?: { state: string; at: string; run_id: string | null } | null
  queued: number
  dead: number
  /** Events this hook could not take while it fell behind. */
  dropped: number
  skipped_self: number
  missed_ticks: number
}

/** The release switches (scripts_parts.go): clicks are the base; the rest are each off unless set. */
export interface ScriptParts {
  clicks?: boolean
  hooks: boolean
  schedules: boolean
  calls: boolean
}

export interface AutomationState {
  on: boolean
  parts?: ScriptParts
  off_reason?: string
  slots: number
  automation_slots: number
  cursor: { seq: number; horizon: number; lag_seconds: number }
  gap?: { from_seq: number; to_seq: number; at: string } | null
  subscriptions: AutomationSubscription[]
}

export interface Delivery {
  id: string
  subscription: { id: string; kind: 'on' | 'every'; name: string }
  binding_id: string
  event?: { id: string; type: string; node_id: string | null } | null
  tick_at?: string | null
  state: 'queued' | 'running' | 'succeeded' | 'dead' | 'skipped' | 'cancelled'
  reason: string | null
  attempts: number
  next_at: string
  last_run_id: string | null
  last_error: { code?: string; message?: string } | null
  created_at: string
}

export interface Chain {
  id: string
  root_kind: 'click' | 'event' | 'schedule'
  root_run_id: string | null
  person?: { id: string; name: string } | null
  runs: number
  writes: number
  run_ms: number
  max_depth: number
  limited: 'depth' | 'runs' | 'writes' | 'time' | 'fanout' | 'loop' | null
  created_at: string
}

export interface ChainRun {
  id: string
  parent_run_id: string | null
  script: ScriptRef
  entry: string
  trigger: string
  depth: number
  state: string
  duration_ms: number | null
  writes: number
  /** Its path from the chain's root, the root first and the run itself last (admins only). */
  lineage?: LineageHop[] | null
}

/** One run on the path to another (the event call tree). */
export interface LineageHop {
  hop: number
  kind: 'click' | 'event' | 'schedule' | 'call'
  binding_id: string
  entry: string
  event_type?: string
  run_id: string
}

/** A delivery a chain's events made: run, or not, and why (loop_detected, chain_limit …). */
export interface ChainDelivery {
  id: string
  binding_id: string
  script: ScriptRef
  hook: string
  depth: number
  state: Delivery['state']
  reason: string | null
  run_id: string | null
  /** The ancestry it was queued with. */
  lineage?: LineageHop[] | null
}

export interface ScriptGraph {
  /** id: "binding:<binding id>" or "event:<event type>". */
  nodes: { id: string; kind: 'binding' | 'event'; label: string }[]
  edges: { from: string; to: string; kind: 'emits' | 'writes' | 'subscribes' | 'calls' }[]
}

export interface ScriptsState {
  stopped: boolean
  reason?: string
  stopped_at?: string
}

export interface ScriptUpload {
  bundle_id: string
  sha256: string
  repo: string
  existed: boolean
  versions: ScriptVersionSummary[]
}

/** The run limits a chain shares (spec S-15): depth 0–4, 20 runs, 200 writes, 120 s. */
export const CHAIN_LIMITS = { depth: 4, runs: 20, writes: 200, run_ms: 120_000 } as const

export const scriptKeys = {
  all: ['admin', 'scripts'] as const,
  state: ['admin', 'scripts', 'state'] as const,
  version: (id: string) => ['admin', 'scripts', 'version', id] as const,
  runs: (id: string) => ['admin', 'scripts', 'runs', id] as const,
  bindings: ['admin', 'scripts', 'bindings'] as const,
  automation: ['admin', 'scripts', 'automation'] as const,
  deliveries: (state: string) => ['admin', 'scripts', 'deliveries', state] as const,
  chains: (limited: boolean) => ['admin', 'scripts', 'chains', limited] as const,
  chain: (id: string) => ['admin', 'scripts', 'chain', id] as const,
  graph: ['admin', 'scripts', 'graph'] as const,
  /** The actions a person may run on a node. */
  nodeActions: (id: string) => ['script-actions', id] as const,
}

export const scriptsApi = {
  // Person routes.
  nodeActions: (nodeId: string, signal?: AbortSignal) => request<NodeActions>('GET', `${v1}/nodes/${enc(nodeId)}/actions`, { signal }),
  /** POST …/runs answers the run itself (finished, or still going: follow it with getRun). */
  startRun: (nodeId: string, bindingId: string, action: string, body: RunRequest, signal?: AbortSignal) =>
    request<ScriptRun>('POST', `${v1}/nodes/${enc(nodeId)}/actions/${enc(bindingId)}/${enc(action)}/runs`, { body, signal }),
  validate: (nodeId: string, bindingId: string, action: string, body: { input: Record<string, unknown>; step?: number }, signal?: AbortSignal) =>
    request<ValidateAnswer>('POST', `${v1}/nodes/${enc(nodeId)}/actions/${enc(bindingId)}/${enc(action)}/validate`, { body, signal }),
  getRun: (id: string, signal?: AbortSignal) => request<ScriptRun>('GET', `${v1}/script-runs/${enc(id)}`, { signal }),
  /** Address search (Nominatim through the drive), as the spec's table names it: `results`. */
  geocode: async (q: string, signal?: AbortSignal) =>
    (await request<{ results: GeocodeMatch[] }>('GET', buildUrl(`${v1}/geocode`, { q }), { signal })).results,

  // Admin routes.
  list: (signal?: AbortSignal) => request<{ items: Script[] }>('GET', `${v1}/admin/scripts`, { signal }),
  upload: (file: Blob, source?: string) =>
    request<ScriptUpload>('POST', `${v1}/admin/scripts/bundles`, { raw: file, query: source ? { source } : undefined }),
  version: (id: string, signal?: AbortSignal) => request<ScriptVersionDetail>('GET', `${v1}/admin/script-versions/${enc(id)}`, { signal }),
  approve: (id: string, sha256: string, note?: string, baseline?: string) =>
    request<ScriptVersionDetail>('POST', `${v1}/admin/script-versions/${enc(id)}/approve`, {
      body: { version_sha256: sha256, baseline: baseline ?? '', note: note ?? '' },
    }),
  reject: (id: string, note: string) => request<ScriptVersionDetail>('POST', `${v1}/admin/script-versions/${enc(id)}/reject`, { body: { note } }),
  revoke: (id: string, reason: string) => request<Script>('POST', `${v1}/admin/scripts/${enc(id)}/revoke`, { body: { reason } }),
  bind: (id: string, folderId: string, opts: { useOverride?: boolean; versionId?: string } = {}) =>
    request<ScriptBinding>('POST', `${v1}/admin/scripts/${enc(id)}/bindings`, {
      body: { folder_id: folderId, ...(opts.versionId ? { version_id: opts.versionId } : {}), ...(opts.useOverride ? { use_override: true } : {}) },
    }),
  unbind: (bindingId: string) => request<void>('DELETE', `${v1}/admin/script-bindings/${enc(bindingId)}`),
  bindings: (query: { script?: string; folder?: string; state?: string } = {}, signal?: AbortSignal) =>
    request<{ bindings: BindingRow[] }>('GET', buildUrl(`${v1}/admin/script-bindings`, query), { signal }),
  pauseBinding: (id: string, reason: string) => request<{ binding: BindingRow }>('POST', `${v1}/admin/script-bindings/${enc(id)}/pause`, { body: { reason } }),
  resumeBinding: (id: string, useOverride = false) =>
    request<{ binding: BindingRow }>('POST', `${v1}/admin/script-bindings/${enc(id)}/resume`, { body: useOverride ? { use_override: true } : {} }),
  runs: (id: string, signal?: AbortSignal) => request<{ items: ScriptRun[] }>('GET', `${v1}/admin/scripts/${enc(id)}/runs`, { signal }),
  state: (signal?: AbortSignal) => request<ScriptsState>('GET', `${v1}/admin/scripts/state`, { signal }),
  setState: (stopped: boolean, reason: string) => request<ScriptsState>('PUT', `${v1}/admin/scripts/state`, { body: { stopped, reason } }),
  automation: (signal?: AbortSignal) => request<AutomationState>('GET', `${v1}/admin/scripts/automation`, { signal }),
  deliveries: (query: { state?: string; binding?: string; cursor?: string; limit?: number } = {}, signal?: AbortSignal) =>
    request<{ deliveries: Delivery[]; next_cursor: string | null }>('GET', buildUrl(`${v1}/admin/scripts/deliveries`, query), { signal }),
  retryDelivery: (id: string) => request<{ delivery: Delivery }>('POST', `${v1}/admin/script-deliveries/${enc(id)}/retry`),
  skipDelivery: (id: string, reason?: string) => request<{ delivery: Delivery }>('POST', `${v1}/admin/script-deliveries/${enc(id)}/skip`, { body: reason ? { reason } : {} }),
  chains: (query: { limited?: boolean; cursor?: string } = {}, signal?: AbortSignal) =>
    request<{ chains: Chain[]; next_cursor: string | null }>('GET', buildUrl(`${v1}/admin/script-chains`, { limited: query.limited ? 'true' : undefined, cursor: query.cursor }), { signal }),
  chain: (id: string, signal?: AbortSignal) => request<{ chain: Chain; runs: ChainRun[]; deliveries?: ChainDelivery[] }>('GET', `${v1}/admin/script-chains/${enc(id)}`, { signal }),
  graph: (signal?: AbortSignal) => request<ScriptGraph>('GET', `${v1}/admin/scripts/graph`, { signal }),
  /** The groundwork's direct run (Admin › Scripts › Attached to). */
  run: (nodeId: string, bindingId: string, action: string, input: Record<string, unknown>) =>
    scriptsApi.startRun(nodeId, bindingId, action, { input }),
}

/** A script's name for people: its title, else its file's name made readable ("classified_log.lua" → "Classified log"). */
export function scriptName(s: ScriptRef | undefined, fallback = 'a script'): string {
  if (!s) return fallback
  return s.title || fileTitle(s.path) || `${s.source}/${s.path}`
}

/** "scripts/inbox_tagger.lua" → "Inbox tagger". */
export function fileTitle(path: string): string {
  const base = (path.split('/').pop() ?? '').replace(/\.lua$/i, '')
  const words = base.replace(/[_-]+/g, ' ').trim()
  return words ? words[0]!.toUpperCase() + words.slice(1) : ''
}
