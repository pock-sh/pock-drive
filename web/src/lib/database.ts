import type { DBEdit, DBTable, DBValue } from '../api/databases'
import { isApiError } from '../api/client'
import { formatBytes } from './format'

// The database viewer's pure parts: how cells read, and the batch of grid
// edits a person builds up before Save (docs/databases.md, "Web").

const DB_EXTENSIONS = ['.sqlite', '.sqlite3', '.db', '.db3']
const DB_MIMES = ['application/vnd.sqlite3', 'application/x-sqlite3']

/** What the drive opens as a database (the same rule as the API's). */
export function isDatabaseFile(name: string, mime?: string): boolean {
  const n = name.toLowerCase()
  return DB_EXTENSIONS.some((e) => n.endsWith(e)) || (!!mime && DB_MIMES.includes(mime.split(';')[0].trim().toLowerCase()))
}

export type CellKind = 'null' | 'number' | 'text' | 'long' | 'blob'

export function cellKind(v: DBValue): CellKind {
  if (v === null || v === undefined) return 'null'
  if (typeof v === 'number') return 'number'
  if (typeof v === 'string') return 'text'
  if ('$text' in v) return 'long'
  return 'blob'
}

/** A cell as text for the grid. */
export function cellText(v: DBValue): string {
  if (v === null || v === undefined) return 'NULL'
  if (typeof v === 'number') return String(v)
  if (typeof v === 'string') return v
  if ('$text' in v) return `${v.$text}…`
  if ('$blob_size' in v) return `BLOB · ${formatBytes(v.$blob_size)}`
  return `BLOB · ${formatBytes(Math.floor((v.$blob.length * 3) / 4))}`
}

/** A note for a cell the grid shortens. */
export function cellNote(v: DBValue): string | null {
  if (v && typeof v === 'object' && '$text' in v) return `${v.$length.toLocaleString()} characters; run a query to read it all`
  if (v && typeof v === 'object') return 'Binary data: the grid shows its size only'
  return null
}

/** Cells the grid can edit in place: not BLOBs, not shortened text. */
export function editableCell(v: DBValue): boolean {
  const k = cellKind(v)
  return k !== 'blob' && k !== 'long'
}

/** Whether a table can be edited from the grid at all. */
export function editableTable(t: DBTable | undefined): boolean {
  return !!t && t.type === 'table' && t.key_columns.length > 0
}

function affinity(type: string): 'integer' | 'real' | 'numeric' | 'text' | 'blob' {
  const t = type.toUpperCase()
  if (t.includes('INT')) return 'integer'
  if (t.includes('CHAR') || t.includes('CLOB') || t.includes('TEXT')) return 'text'
  if (t === '' || t.includes('BLOB')) return 'blob'
  if (t.includes('REAL') || t.includes('FLOA') || t.includes('DOUB')) return 'real'
  return 'numeric'
}

/**
 * What a person typed, as the value to store: numbers for numeric columns
 * when the text is a number, otherwise the text as it is. NULL is chosen
 * explicitly, never inferred from an empty box.
 */
export function parseInput(text: string, columnType: string): DBValue {
  const a = affinity(columnType)
  const s = text.trim()
  // Digits too big for a safe integer stay text rather than lose precision.
  if (/^[-+]?\d+$/.test(s) && !Number.isSafeInteger(Number(s))) return text
  if ((a === 'integer' || a === 'numeric') && /^[-+]?\d+$/.test(s) && Number.isSafeInteger(Number(s))) return Number(s)
  if ((a === 'real' || a === 'numeric' || a === 'integer') && s !== '' && /^[-+]?(\d+\.?\d*|\.\d+)(e[-+]?\d+)?$/i.test(s)) return Number(s)
  return text
}

/** A typed parameter for a named statement: JSON when it parses as a scalar, else text. */
export function parseParam(text: string): unknown {
  const s = text.trim()
  if (s === '') return ''
  if (s === 'null' || s === 'true' || s === 'false' || /^-?\d+(\.\d+)?(e[-+]?\d+)?$/i.test(s) || s.startsWith('"')) {
    try {
      return JSON.parse(s)
    } catch {
      return text
    }
  }
  return text
}

// ---- the edit batch ----

export type RowKey = Record<string, DBValue>

export interface PendingUpdate {
  table: string
  key: RowKey
  values: Record<string, DBValue>
  /** What the cells held when they were first changed, for the review. */
  before: Record<string, DBValue>
}

export interface PendingInsert {
  id: string
  table: string
  values: Record<string, DBValue>
}

export interface Batch {
  updates: Record<string, PendingUpdate>
  deletes: Record<string, { table: string; key: RowKey }>
  inserts: PendingInsert[]
}

export const emptyBatch = (): Batch => ({ updates: {}, deletes: {}, inserts: [] })

export function rowId(table: string, key: RowKey): string {
  return `${table}\u0000${JSON.stringify(Object.keys(key).sort().map((k) => [k, key[k]]))}`
}

export function keyOf(columns: string[], values: DBValue[]): RowKey {
  const k: RowKey = {}
  columns.forEach((c, i) => (k[c] = values[i]))
  return k
}

const same = (a: DBValue, b: DBValue) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null)

/** Change one cell of an existing row; back to its original value drops the change. */
export function setCell(b: Batch, table: string, key: RowKey, column: string, value: DBValue, original: DBValue): Batch {
  const id = rowId(table, key)
  if (b.deletes[id]) return b
  const prev = b.updates[id] ?? { table, key, values: {}, before: {} }
  const values = { ...prev.values }
  const before = { ...prev.before }
  const was = column in before ? before[column] : original
  if (same(value, was)) {
    delete values[column]
    delete before[column]
  } else {
    values[column] = value
    before[column] = was
  }
  const updates = { ...b.updates }
  if (Object.keys(values).length === 0) delete updates[id]
  else updates[id] = { table, key, values, before }
  return { ...b, updates }
}

/** Mark a row for deletion; its pending cell changes go with it. */
export function deleteRow(b: Batch, table: string, key: RowKey): Batch {
  const id = rowId(table, key)
  const updates = { ...b.updates }
  delete updates[id]
  return { ...b, updates, deletes: { ...b.deletes, [id]: { table, key } } }
}

export function undeleteRow(b: Batch, table: string, key: RowKey): Batch {
  const deletes = { ...b.deletes }
  delete deletes[rowId(table, key)]
  return { ...b, deletes }
}

let seq = 0
export function addRow(b: Batch, table: string): Batch {
  seq += 1
  return { ...b, inserts: [...b.inserts, { id: `new-${Date.now().toString(36)}-${seq}`, table, values: {} }] }
}

/** Set a new row's cell; undefined leaves it to the column default. */
export function setInsertCell(b: Batch, id: string, column: string, value: DBValue | undefined): Batch {
  return {
    ...b,
    inserts: b.inserts.map((r) => {
      if (r.id !== id) return r
      const values = { ...r.values }
      if (value === undefined) delete values[column]
      else values[column] = value
      return { ...r, values }
    }),
  }
}

export function removeInsert(b: Batch, id: string): Batch {
  return { ...b, inserts: b.inserts.filter((r) => r.id !== id) }
}

export function batchSize(b: Batch): number {
  return Object.keys(b.updates).length + Object.keys(b.deletes).length + b.inserts.length
}

/** The edits to send: deletes first (so a re-added key does not collide), then updates, then new rows. */
export function toEdits(b: Batch): DBEdit[] {
  return [
    ...Object.values(b.deletes).map((d): DBEdit => ({ op: 'delete', table: d.table, key: d.key })),
    ...Object.values(b.updates).map((u): DBEdit => ({ op: 'update', table: u.table, key: u.key, values: u.values })),
    ...b.inserts.map((r): DBEdit => ({ op: 'insert', table: r.table, values: r.values })),
  ]
}

const show = (v: DBValue) => (typeof v === 'string' ? `“${v.length > 60 ? `${v.slice(0, 60)}…` : v}”` : cellText(v))
const keyText = (k: RowKey) =>
  Object.entries(k)
    .map(([c, v]) => `${c} ${show(v)}`)
    .join(', ')

/** One plain line per change, for the review before saving. */
export function describeBatch(b: Batch): string[] {
  const out: string[] = []
  for (const d of Object.values(b.deletes)) out.push(`${d.table}: delete the row with ${keyText(d.key)}`)
  for (const u of Object.values(b.updates)) {
    const cells = Object.entries(u.values).map(([c, v]) => `${c} ${show(u.before[c] ?? null)} → ${show(v)}`)
    out.push(`${u.table}, row with ${keyText(u.key)}: ${cells.join('; ')}`)
  }
  for (const r of b.inserts) {
    const cells = Object.entries(r.values).map(([c, v]) => `${c} ${show(v)}`)
    out.push(`${r.table}: add a row${cells.length ? ` (${cells.join(', ')})` : ' (all defaults)'}`)
  }
  return out
}

/** The database moved on since the version being edited or viewed. */
export function isConflict(e: unknown): boolean {
  return isApiError(e) && e.status === 409 && e.code === 'version_conflict'
}

/** A plain message for a failed query or save. */
export function sqlErrorMessage(e: unknown): string {
  if (!isApiError(e)) return 'Something went wrong. Try again.'
  switch (e.code) {
    case 'statement_timeout':
      return `It ran too long and was stopped. ${e.message}`
    case 'rate_limited':
      return 'The drive is busy with other database work. Try again in a moment.'
    case 'forbidden':
      return 'You don’t have permission to do that.'
  }
  const at = e.body && typeof e.body.statement === 'string' ? ` (in ${e.body.statement})` : ''
  return `${e.message}${at}`
}

export function newOperationId(prefix: string): string {
  const c = globalThis.crypto
  const r = c && typeof c.randomUUID === 'function' ? c.randomUUID() : `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`
  return `${prefix}:${r}`
}
