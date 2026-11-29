import { request } from './client'

// SQLite databases stored in the drive (docs/databases.md). The routes exist
// only when GET /config has `databases`.

const v1 = '/api/v1'
const enc = encodeURIComponent

/** A cell as the API sends it. BLOBs: `{$blob}` (base64, /query) or `{$blob_size}` (grid); long grid text: `{$text, $length}`. */
export type DBValue = null | number | string | { $blob: string } | { $blob_size: number } | { $text: string; $length: number }

export interface DBColumn {
  name: string
  type: string
  not_null: boolean
  default: string | null
  pk: number
  generated?: boolean
}

export interface DBTable {
  name: string
  type: 'table' | 'view'
  sql: string
  rows: number | null
  columns: DBColumn[]
  /** The primary key, or ['rowid'] for a rowid table without one; empty: not editable. */
  key_columns: string[]
  without_rowid?: boolean
  strict?: boolean
  /** A virtual table: listed, never read ("not previewable"). */
  virtual?: boolean
  foreign_keys: { from: string; table: string; to: string }[]
}

export interface DBStatement {
  name: string
  sql: string
  description: string
  params: string[]
  /** Runs only as a step of a registered operation, never called on its own. */
  internal: boolean
  updated_by?: { id: string; name: string }
  updated_at: string
}

/** A registered operation: named, ordered statements run only as a whole. */
export interface DBRegisteredOperation {
  name: string
  description: string
  params: string[]
  /** each: the step runs once per object of that array param. */
  steps: { statement: string; each?: string }[]
  min_role: 'editor' | 'manager'
  principals: { type: 'user' | 'group'; id: string }[]
  /** The caller may call it (the server checks regardless). */
  may_call: boolean
  updated_by?: { id: string; name: string }
  updated_at: string
}

/** One call of a transaction: a statement (with params or param_sets) or an operation. */
export type DBCall =
  | { name: string; params?: Record<string, unknown>; param_sets?: Record<string, unknown>[] }
  | { operation: string; params?: Record<string, unknown> }

export interface DBCan {
  read: boolean
  write: boolean
  manage: boolean
  edit_rows: boolean
}

export interface DBInfo {
  node_id: string
  name: string
  version_id: string
  head_version_id: string
  is_head: boolean
  size: number
  seq: number
  user_version: number
  application_id: number
  tables: DBTable[]
  statements: DBStatement[]
  operations: DBRegisteredOperation[]
  /** Statements registered or protected_set: only managers replace the file; editors edit rows only with editors_edit_rows. */
  protected: boolean
  /** A manager switched protection on (rather than implied by statements). */
  protected_set: boolean
  editors_edit_rows: boolean
  can: DBCan
  limits: DBLimits
}

/** What a client needs to plan reads and writes (docs/databases.md, "Limits"). */
export interface DBLimits {
  max_bytes: number
  statement_ms: number
  transaction_ms: number
  max_rows: number
  max_result_bytes: number
  /** Statement calls per transaction, and steps per registered operation. */
  max_statements: number
  max_params_bytes: number
  /** Statement executions per transaction once param_sets and each steps are expanded. */
  max_bulk: number
  max_operation_steps: number
  /** Row edits per batch. */
  max_edits: number
  /** The expanded request's size: each statement once, every execution's own params. */
  max_job_bytes: number
  /** The most one answer may take, as encoded. */
  max_reply_bytes: number
  /** A write's log entry: distinct statement and operation names (each once, with " ×N"), and their bytes. */
  max_log_names?: number
  max_log_bytes?: number
  /** The most one page of the change log (or an admin list) holds, as encoded. */
  max_list_bytes?: number
}

export interface DBRows {
  version_id: string
  table: string
  type: 'table' | 'view'
  columns: string[]
  key_columns: string[]
  /** Each row's key values, in key_columns order. */
  keys: DBValue[][]
  rows: DBValue[][]
  total: number
  offset: number
  limit: number
  /** The page stopped early at the result size limit; the next starts at offset + rows.length. */
  truncated?: boolean
}

export interface DBQueryResult {
  version_id: string
  columns: string[]
  rows: DBValue[][]
  truncated: boolean
  limit: number
}

export interface DBStatementResult {
  name: string
  columns?: string[]
  rows?: DBValue[][]
  truncated?: boolean
  changes: number
  last_insert_rowid: number
  /** An operation's steps, in order. */
  steps?: DBStatementResult[]
}

export interface DBCommit {
  operation_id: string
  node_id: string
  version_id: string
  base_version_id: string | null
  seq: number
  attempts: number
  replayed: boolean
  statements: DBStatementResult[]
  /** A replay of a result over 64 KiB: counts without the returned rows. */
  result_truncated?: boolean
  /** A replay past the result retention: which commit it was, no counts. */
  result_expired?: boolean
}

export interface DBChange {
  seq: number
  /** commit: a transaction, edit, migration or the create. replaced: the file was replaced outside them (how). */
  kind: 'commit' | 'replaced'
  how?: 'upload' | 'webdav' | 'restore'
  version_id: string
  base_version_id: string | null
  operation_id?: string
  statements: string[]
  operations: string[]
  actor: { id: string; name: string } | null
  at: string
}

export interface DBChanges {
  items: DBChange[]
  next_cursor: number
  /** The page stopped at its row or byte cap: the log goes on after next_cursor. */
  more?: boolean
  seq: number
  head_version_id: string
  head_committed: boolean
}

export type DBEdit =
  | { op: 'update'; table: string; key: Record<string, DBValue>; values: Record<string, DBValue> }
  | { op: 'insert'; table: string; values: Record<string, DBValue> }
  | { op: 'delete'; table: string; key: Record<string, DBValue> }

// ---- admin monitor ----

export interface DBAdminRow {
  node_id: string
  name: string
  path: string
  size: number
  head_version_id: string | null
  seq: number
  commits_hour: number
  commits_day: number
  reads_hour: number
  reads_day: number
  conflicts_day: number
  errors_day: number
  queue_ms_day: number
  transaction_ms_day: number
  last_writer: { id: string; name: string } | null
  last_commit_at: string | null
  inflight_now: number
  hot_score: number
  editors_edit_rows: boolean
  protected: boolean
  /** Ready versions of the file, and the bytes they hold (each object once). */
  versions: number
  version_bytes: number
}

export interface DBInflightRow {
  id: string
  node_id: string
  name: string
  kind: string
  state: 'queued' | 'running'
  actor: { id: string; name: string } | null
  channel: string
  statements: string[]
  replica: string
  started_at: string
  heartbeat_at: string
  age_ms: number
}

export interface DBInflight {
  items: DBInflightRow[]
  next_cursor?: string | null
  copies_per_replica: number
  queue_per_replica: number
  running_by_replica: Record<string, number>
}

export type DBOpKind = 'query' | 'transaction' | 'edit' | 'migrate' | 'create' | 'statements' | 'settings'
export type DBOutcome = 'committed' | 'replayed' | 'conflict' | 'refused' | 'error' | 'ok'

export interface DBOperation {
  id: string
  node_id: string
  name: string
  kind: DBOpKind
  actor: { id: string; name: string } | null
  actor_kind: string
  token_name: string | null
  channel: string
  statements: string[] | null
  operation_id: string | null
  outcome: DBOutcome
  reason: string | null
  rows_changed: number
  version_id: string | null
  attempts: number
  queue_ms: number
  duration_ms: number
  sql_excerpt: string | null
  at: string
}

export interface DBOperationFilter {
  node_id?: string
  actor_id?: string
  kind?: string
  outcome?: string
  since?: string
  until?: string
  before?: string
  /** A next_cursor: the page after it. */
  cursor?: string
  limit?: number
}

export interface DBDelivery {
  id: string
  event_id: string
  event_type: string
  status: string
  attempts: number
  response_code: number | null
  last_error: string | null
  created_at: string
  delivered_at: string | null
  webhook_id: string
  webhook_url: string
  seq: number | null
}

export interface DBAdminDetail {
  database: DBAdminRow
  operations: DBOperation[]
  changes: DBChange[]
  statements: DBStatement[]
  deliveries: DBDelivery[]
  /** Each section's cursor where its page stopped (null: whole); send it back as <section>_cursor. */
  next?: { operations: string | null; changes: string | null; statements: string | null; deliveries: string | null }
}

/** A page of an admin list; next_cursor (null: the end) continues it as cursor. */
type Items<T> = { items: T[]; next_cursor?: string | null }

export const dbKeys = {
  info: (id: string, version?: string) => ['database', id, version ?? 'head'] as const,
  rows: (id: string, version: string, table: string, order: string, desc: boolean, offset: number) => ['database', id, version, 'rows', table, order, desc, offset] as const,
  changes: (id: string) => ['database', id, 'changes'] as const,
  all: (id: string) => ['database', id] as const,
  admin: (q: string, sort: string) => ['admin', 'databases', q, sort] as const,
  adminInflight: ['admin', 'databases', 'inflight'] as const,
  adminOps: (f: DBOperationFilter) => ['admin', 'databases', 'operations', f] as const,
  adminDetail: (id: string) => ['admin', 'databases', 'detail', id] as const,
}

const node = (id: string) => `${v1}/nodes/${enc(id)}/database`

export const dbApi = {
  info: (id: string, version?: string, signal?: AbortSignal) => request<DBInfo>('GET', node(id), { query: { version_id: version }, signal }),
  rows: (id: string, body: { table: string; order_by?: string; desc?: boolean; offset?: number; limit?: number; version_id?: string }, signal?: AbortSignal) =>
    request<DBRows>('POST', `${node(id)}/rows`, { body, signal }),
  query: (id: string, body: { sql: string; params?: Record<string, unknown>; version_id?: string; limit?: number }, signal?: AbortSignal) =>
    request<DBQueryResult>('POST', `${node(id)}/query`, { body, signal }),
  edits: (id: string, body: { operation_id: string; base_version_id: string; edits: DBEdit[] }) => request<DBCommit>('POST', `${node(id)}/edits`, { body }),
  transaction: (id: string, body: { operation_id: string; base_version_id?: string; statements: DBCall[] }) =>
    request<DBCommit>('POST', `${node(id)}/transactions`, { body }),
  changes: (id: string, after = 0, limit = 50, signal?: AbortSignal) => request<DBChanges>('GET', `${node(id)}/changes`, { query: { after, limit }, signal }),
  settings: (id: string, body: { editors_edit_rows?: boolean; protected?: boolean }) => request<DBInfo>('PATCH', `${node(id)}/settings`, { body }),

  adminList: (q: string, sort: string, signal?: AbortSignal) => request<Items<DBAdminRow>>('GET', `${v1}/admin/databases`, { query: { q, sort }, signal }),
  adminInflight: (signal?: AbortSignal) => request<DBInflight>('GET', `${v1}/admin/databases/inflight`, { signal }),
  adminOperations: (f: DBOperationFilter, signal?: AbortSignal) =>
    request<Items<DBOperation>>('GET', `${v1}/admin/databases/operations`, { query: { ...f }, signal }),
  adminDetail: (id: string, signal?: AbortSignal) => request<DBAdminDetail>('GET', `${v1}/admin/databases/${enc(id)}`, { signal }),
}
