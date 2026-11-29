import { isApiError } from '../api/client'
import type { AddressValue, FieldType, NodeAction, PlanItem, RunPlan, ScriptField, ScriptStep } from '../api/scripts'
import { activeSteps } from './when'

// The run dialog's pure parts: steps, values, what goes on the wire, the
// browser's hints, the server's refusals in words, and the preview's groups.
// The server checks everything again; nothing here decides.

/** A field's type, as the server names it (the groundwork's `boolean` and `choice` are no longer served). */
export function fieldType(f: Pick<ScriptField, 'type'>): FieldType {
  return f.type
}

/** A plain form is one untitled step. */
export function stepsOf(a: Pick<NodeAction, 'steps' | 'form'>): ScriptStep[] {
  if (a.steps && a.steps.length > 0) return a.steps
  return [{ title: '', fields: a.form ?? [] }]
}

export type PersonRef = { id: string; name: string }
export type FolderRef = { id: string; name: string }
export type AddressDraft = Partial<Omit<AddressValue, 'lat' | 'lon'>> & { lat?: number | null; lon?: number | null }
/** What a field holds while the dialog is open (people and folders keep their names to show). */
export type UiValue = string | boolean | string[] | PersonRef[] | FolderRef | AddressDraft | null | undefined
export type UiValues = Record<string, UiValue>

export function defaultValue(f: ScriptField): UiValue {
  const d = f.default
  switch (fieldType(f)) {
    case 'checkbox':
      return d === true
    case 'tags':
      return Array.isArray(d) ? d.map(String) : []
    case 'people':
      return []
    case 'folder':
    case 'address':
      return null
    case 'date':
      return typeof d === 'string' ? resolveDate(d) ?? '' : ''
    case 'select': {
      if (d !== undefined && d !== null) return String(d)
      return ''
    }
    default:
      return d === undefined || d === null ? '' : String(d)
  }
}

export function initialValues(steps: ScriptStep[]): UiValues {
  const out: UiValues = {}
  for (const s of steps) for (const f of s.fields) out[f.name] = defaultValue(f)
  return out
}

/** `today` and `today+N` (spec §7.2) as a date, in UTC like the server. */
export function resolveDate(s: string | number | undefined, now: Date = new Date()): string | undefined {
  if (s === undefined || typeof s === 'number') return undefined
  const m = /^today(?:\+(\d{1,4}))?$/.exec(s)
  if (!m) return /^\d{4}-\d{2}-\d{2}$/.test(s) ? s : undefined
  const d = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate() + Number(m[1] ?? 0)))
  return d.toISOString().slice(0, 10)
}

function empty(v: UiValue): boolean {
  if (v === undefined || v === null || v === '') return true
  if (Array.isArray(v)) return v.length === 0
  if (typeof v === 'object') return Object.values(v).every((x) => x === undefined || x === null || x === '')
  return false
}

/** One field's value as the server takes it, or undefined to leave it out. */
export function wireValue(f: ScriptField, v: UiValue): unknown {
  const t = fieldType(f)
  if (t === 'checkbox') return v === true
  if (empty(v)) return undefined
  switch (t) {
    case 'number': {
      const n = Number(v)
      return Number.isFinite(n) ? n : v
    }
    case 'people':
      return (v as PersonRef[]).map((p) => p.id)
    case 'folder':
      return (v as FolderRef).id
    case 'tags':
      return v as string[]
    case 'address': {
      const a = v as AddressDraft
      const out: Record<string, unknown> = {}
      for (const k of ['label', 'line1', 'line2', 'locality', 'region', 'postcode', 'country', 'lat', 'lon', 'pin_source'] as const) {
        const x = a[k]
        if (x !== undefined && x !== null && x !== '') out[k] = typeof x === 'string' ? x.trim() : x
      }
      if (!out.label) out.label = [out.line1, out.locality].filter(Boolean).join(', ')
      return out
    }
    default:
      return typeof v === 'string' ? v : String(v)
  }
}

/** Every applying step's answers, ready to send (values of skipped steps are dropped, as the server does). */
export function toWire(steps: ScriptStep[], values: UiValues, upTo?: number): Record<string, unknown> {
  const all: Record<string, unknown> = {}
  for (const s of steps) for (const f of s.fields) {
    const w = wireValue(f, values[f.name])
    if (w !== undefined) all[f.name] = w
  }
  const out: Record<string, unknown> = {}
  for (const i of activeSteps(steps, all)) {
    if (upTo !== undefined && i > upTo) break
    for (const f of steps[i]!.fields) if (f.name in all) out[f.name] = all[f.name]
  }
  return out
}

/** The browser's hint for one field: the server checks again and has the last word. */
export function fieldHint(f: ScriptField, v: UiValue, now: Date = new Date()): string | null {
  const t = fieldType(f)
  if (t === 'checkbox') return null
  if (empty(v)) {
    if (t === 'address' && f.required) return 'Enter an address.'
    if (t === 'people' && f.required) return 'Choose someone.'
    if (t === 'folder' && f.required) return 'Choose a folder.'
    return f.required ? 'This is needed.' : null
  }
  switch (t) {
    case 'text':
    case 'textarea': {
      const s = String(v)
      const max = f.max_length ?? (t === 'text' ? 200 : 2000)
      if ([...s].length > max) return `Use at most ${max} characters.`
      if (f.required && !s.trim()) return 'This is needed.'
      if (f.pattern) {
        try {
          if (!new RegExp(`^(?:${f.pattern})$`, 'u').test(s)) return 'This isn’t in the form asked for.'
        } catch {
          // A pattern the browser can't read: the server checks it.
        }
      }
      return null
    }
    case 'number': {
      const n = Number(v)
      if (!Number.isFinite(n)) return 'Enter a number.'
      if (f.integer && !Number.isInteger(n)) return 'Enter a whole number.'
      if (typeof f.min === 'number' && n < f.min) return `Enter ${f.min} or more.`
      if (typeof f.max === 'number' && n > f.max) return `Enter ${f.max} or less.`
      return null
    }
    case 'select': {
      const values = (f.options ?? []).map((o) => o.value)
      return values.includes(String(v)) ? null : 'Choose one of the options.'
    }
    case 'date': {
      const s = String(v)
      if (!/^\d{4}-\d{2}-\d{2}$/.test(s)) return 'Enter a date.'
      const min = resolveDate(f.min, now)
      const max = resolveDate(f.max, now)
      if (min && s < min) return `Choose ${formatDay(min)} or later.`
      if (max && s > max) return `Choose ${formatDay(max)} or earlier.`
      return null
    }
    case 'people': {
      const max = typeof f.max === 'number' ? f.max : 1
      return (v as PersonRef[]).length > max ? `Choose at most ${max === 1 ? 'one person' : `${max} people`}.` : null
    }
    case 'tags': {
      const tags = v as string[]
      const max = typeof f.max === 'number' ? f.max : 20
      if (tags.length > max) return `Use at most ${max} tags.`
      if (f.prefix) {
        const p = f.prefix
        const bad = tags.find((t) => !(t === p || t.startsWith(`${p}.`) || t.startsWith(`${p}:`)))
        if (bad) return `Tags here start with ${p}.`
      }
      return null
    }
    case 'address': {
      const a = v as AddressDraft
      if (!a.line1?.trim() || !a.locality?.trim()) return 'Enter the street and the suburb or town.'
      if (!a.country || !/^[A-Z]{2}$/.test(a.country)) return 'Choose the country.'
      if (f.countries?.length && !f.countries.includes(a.country)) return `This address must be in ${f.countries.join(', ')}.`
      if (typeof a.lat !== 'number' || typeof a.lon !== 'number') return 'Place the pin: search for the address, or click the map.'
      return null
    }
    default:
      return null
  }
}

/** Hints for a step's fields, by field name. */
export function stepHints(step: ScriptStep, values: UiValues, now?: Date): Record<string, string> {
  const out: Record<string, string> = {}
  for (const f of step.fields) {
    const h = fieldHint(f, values[f.name], now)
    if (h) out[f.name] = h
  }
  return out
}

export function formatDay(iso: string): string {
  const d = new Date(`${iso}T00:00:00Z`)
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' })
}

// --- the server's refusals ---------------------------------------------------------

type Problem = { field: string; message: string }

function bodyOf(e: unknown): Record<string, unknown> | undefined {
  return isApiError(e) ? e.body : undefined
}

/** The error code, whether the body is flat (`{error, message}`) or the spec's `{error: {code, message}}`. */
export function codeOf(e: unknown): string {
  if (!isApiError(e)) return ''
  if (typeof e.code === 'string') return e.code
  const nested = bodyOf(e)?.error as { code?: unknown } | undefined
  return typeof nested?.code === 'string' ? nested.code : ''
}

export function messageOf(e: unknown): string {
  const nested = bodyOf(e)?.error
  if (nested && typeof nested === 'object' && typeof (nested as { message?: unknown }).message === 'string') return (nested as { message: string }).message
  return e instanceof Error ? e.message : ''
}

/** Per-field problems from a 400 `invalid` (or the groundwork's 422), or null. */
export function problemsOf(e: unknown): Problem[] | null {
  const b = bodyOf(e)
  if (!b) return null
  const nested = b.error && typeof b.error === 'object' ? (b.error as { problems?: unknown }).problems : undefined
  const list = (b.problems ?? nested) as unknown
  if (!Array.isArray(list)) return null
  const out = list.filter((p): p is Problem => !!p && typeof p === 'object' && typeof (p as Problem).message === 'string').map((p) => ({ field: p.field ?? '', message: p.message }))
  return out.length > 0 ? out : null
}

export type Refusal = { kind: 'busy' | 'in_flight' | 'off' | 'forbidden' | 'gone' | 'other'; message: string; retry: boolean }

/** A refused request in the person's words (spec §6.1's error list). */
export function refusalOf(e: unknown): Refusal {
  const status = isApiError(e) ? e.status : 0
  const code = codeOf(e)
  if (status === 429 || code === 'busy') return { kind: 'busy', message: 'The drive is busy right now. Try again in a few seconds.', retry: true }
  if (status === 409 || code === 'conflict') return { kind: 'in_flight', message: 'You already have an action running. Try again once it has finished.', retry: true }
  if (status === 503 || code === 'scripts_off') return { kind: 'off', message: 'Actions are switched off on this drive right now.', retry: false }
  if (status === 403) return { kind: 'forbidden', message: 'You can’t run this action here.', retry: false }
  if (status === 404) return { kind: 'gone', message: 'This action isn’t available here any more.', retry: false }
  if (status === 0 && isApiError(e)) return { kind: 'other', message: messageOf(e), retry: true }
  return { kind: 'other', message: messageOf(e) || 'Something went wrong.', retry: true }
}

export const RUNNING_STATES = new Set(['queued', 'running'])
export function isTerminal(state: string): boolean {
  return !RUNNING_STATES.has(state)
}

// --- the preview --------------------------------------------------------------------

const GROUPS: { match: (op: string) => boolean; title: string; tone?: 'warn' }[] = [
  { match: (op) => op.startsWith('drive.folders.'), title: 'Folders' },
  { match: (op) => op === 'drive.db.create', title: 'Databases' },
  { match: (op) => op === 'drive.db.run', title: 'Database changes' },
  { match: (op) => op.startsWith('drive.tags.'), title: 'Tags' },
  { match: (op) => op.startsWith('drive.links.'), title: 'Share links' },
  { match: (op) => op === 'drive.nodes.rename', title: 'Renames' },
  { match: (op) => op === 'drive.nodes.move', title: 'Moves', tone: 'warn' },
  { match: (op) => op === 'drive.nodes.trash', title: 'To the trash', tone: 'warn' },
  { match: (op) => op === 'drive.events.emit', title: 'Announcements' },
  { match: (op) => op.startsWith('drive.store.'), title: 'Remembered for later runs' },
]

export interface PlanGroup {
  title: string
  tone?: 'warn'
  items: { seq: number; text: string; via?: string }[]
}

/** Placeholder ids ("plan:3") with the names they will get, from any planned item that names one. */
export function placeholderNames(plan: RunPlan): Map<string, string> {
  const names = new Map<string, string>()
  for (const it of plan.items) if (it.target && it.target.id.startsWith('plan:') && it.target.name) names.set(it.target.id, it.target.name)
  return names
}

/** A plan item's words, with placeholders shown as the names they will get. */
export function planText(it: PlanItem, names: Map<string, string>): string {
  return it.summary.replace(/plan:\d+/g, (id) => (names.has(id) ? `“${names.get(id)}”` : 'the new item'))
}

/** The plan's items grouped by what they do, in the order the groups first appear. */
export function planGroups(plan: RunPlan): PlanGroup[] {
  const names = placeholderNames(plan)
  const groups = new Map<string, PlanGroup>()
  for (const it of [...plan.items].sort((a, b) => a.seq - b.seq)) {
    const g = GROUPS.find((x) => x.match(it.op))
    const title = g?.title ?? 'Other changes'
    if (!groups.has(title)) groups.set(title, { title, tone: g?.tone, items: [] })
    groups.get(title)!.items.push({ seq: it.seq, text: planText(it, names), via: it.via })
  }
  return [...groups.values()]
}

export function newRequestId(): string {
  const c = globalThis.crypto as Crypto | undefined
  if (c && typeof c.randomUUID === 'function') return c.randomUUID()
  return `r-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}
