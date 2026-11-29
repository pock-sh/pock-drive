// Operation settings as form fields, generated from the operation's JSON Schema
// (the subset in docs/transforms.md § 8). Pure: the admin screens render these
// and the tests pin them down. A value left empty is not stored, so the
// default (or the transform's own value, for a rule) applies.
import type { JsonSchema } from '../api/transforms'

export type FieldKind = 'enum' | 'integer' | 'number' | 'boolean' | 'string' | 'json'

export interface SchemaField {
  key: string
  label: string
  kind: FieldKind
  required: boolean
  /** The schema's default; undefined when it has none. */
  default?: unknown
  /** `enum` fields: the allowed values, in the schema's order. */
  options?: unknown[]
  min?: number
  max?: number
  description?: string
}

/** Fields for an object schema: required ones first, each group in the schema's order. */
export function schemaFields(schema: JsonSchema | null | undefined): SchemaField[] {
  const props = schema?.properties ?? {}
  const required = new Set(schema?.required ?? [])
  const fields = Object.entries(props).map(([key, s]): SchemaField => {
    const kind: FieldKind = Array.isArray(s.enum)
      ? 'enum'
      : s.type === 'integer' || s.type === 'number' || s.type === 'boolean' || s.type === 'string'
        ? s.type
        : 'json'
    return {
      key,
      label: s.title || humanize(key),
      kind,
      required: required.has(key),
      default: s.default,
      options: Array.isArray(s.enum) ? s.enum : undefined,
      min: typeof s.minimum === 'number' ? s.minimum : undefined,
      max: typeof s.maximum === 'number' ? s.maximum : undefined,
      description: s.description,
    }
  })
  return [...fields.filter((f) => f.required), ...fields.filter((f) => !f.required)]
}

/** Accepts keys beyond its properties (no `properties`, or `additionalProperties: true`). */
export function isOpenSchema(schema: JsonSchema | null | undefined): boolean {
  if (!schema) return true
  return !schema.properties || schema.additionalProperties === true
}

/** "max_px" → "Max px". */
export function humanize(key: string): string {
  const s = key.replace(/[_-]+/g, ' ').trim()
  return s ? s[0]!.toUpperCase() + s.slice(1) : key
}

/** A value as people read it: strings bare, everything else as JSON. */
export function formatValue(v: unknown): string {
  if (v === undefined) return ''
  if (typeof v === 'string') return v
  if (typeof v === 'boolean') return v ? 'yes' : 'no'
  return JSON.stringify(v)
}

/** One line on what a field takes: "Whole number, 16 to 8192. Default 85." */
export function describeField(f: SchemaField, opts: { required?: boolean } = {}): string {
  const parts: string[] = []
  switch (f.kind) {
    case 'enum':
      parts.push(`One of ${(f.options ?? []).map(formatValue).join(', ')}`)
      break
    case 'integer':
    case 'number': {
      const what = f.kind === 'integer' ? 'Whole number' : 'Number'
      if (f.min !== undefined && f.max !== undefined) parts.push(`${what}, ${f.min} to ${f.max}`)
      else if (f.min !== undefined) parts.push(`${what}, at least ${f.min}`)
      else if (f.max !== undefined) parts.push(`${what}, at most ${f.max}`)
      else parts.push(what)
      break
    }
    case 'boolean':
      parts.push('Yes or no')
      break
    case 'string':
      parts.push('Text')
      break
    default:
      parts.push('JSON value')
  }
  let line = parts.join('')
  if (f.default !== undefined) line += `. Default ${formatValue(f.default)}`
  else if (f.required && opts.required !== false) line += '. Required'
  return `${line}.`
}

/**
 * `value` is stored; `warning` is shown beside it (a number out of range is
 * still stored, so the JSON shows what was typed and the server confirms it);
 * `error` means nothing is stored.
 */
export type Parsed = { value: unknown; warning?: string } | { error: string } | { empty: true }

/** What someone typed into a field, as the value to store. Empty means "not set". */
export function parseFieldValue(f: SchemaField, raw: string): Parsed {
  const t = raw.trim()
  if (t === '') return { empty: true }
  switch (f.kind) {
    case 'enum': {
      const hit = (f.options ?? []).find((o) => formatValue(o) === raw)
      return hit === undefined ? { error: `Choose one of ${(f.options ?? []).map(formatValue).join(', ')}` } : { value: hit }
    }
    case 'integer':
    case 'number': {
      const n = Number(t)
      if (!Number.isFinite(n)) return { error: 'Enter a number' }
      if (f.kind === 'integer' && !Number.isInteger(n)) return { error: 'Enter a whole number' }
      if (f.min !== undefined && n < f.min) return { value: n, warning: `At least ${f.min}` }
      if (f.max !== undefined && n > f.max) return { value: n, warning: `At most ${f.max}` }
      return { value: n }
    }
    case 'boolean':
      return t === 'yes' || t === 'true' ? { value: true } : t === 'no' || t === 'false' ? { value: false } : { error: 'Yes or no' }
    case 'string':
      return { value: raw }
    default:
      try {
        return { value: JSON.parse(t) }
      } catch {
        return { error: 'Not valid JSON' }
      }
  }
}

/** The text a field shows for a stored value (the inverse of parseFieldValue). */
export function fieldText(f: SchemaField, v: unknown): string {
  if (v === undefined) return ''
  if (f.kind === 'boolean') return v === true ? 'yes' : v === false ? 'no' : JSON.stringify(v)
  if (f.kind === 'json') return JSON.stringify(v)
  return formatValue(v)
}

/** Keys in `values` the schema doesn't declare (kept as they are; shown as JSON). */
export function extraKeys(schema: JsonSchema | null | undefined, values: Record<string, unknown> | undefined): string[] {
  const known = new Set(Object.keys(schema?.properties ?? {}))
  return Object.keys(values ?? {}).filter((k) => !known.has(k))
}

/**
 * The settings key a validation message is about: the API reports schema
 * problems on `nodes[i].settings` with the key in the message
 * ("settings.max_px violates maximum 8192").
 */
export function settingKeyOf(message: string): string | null {
  const m = /(?:^|\s)settings\.([A-Za-z0-9_-]+)/.exec(message)
  return m ? m[1]! : null
}

/** A settings message shown beside its own field, without the key it names: "At most 8192". */
export function settingMessage(message: string): string {
  // "settings.max_px violates maximum 8192", or "settings.max_px: The minimum value is 16." (per key, with a colon).
  const m = /settings\.[A-Za-z0-9_-]+:? (.+)$/.exec(message)
  if (!m) return message
  const rest = m[1]!
  let b = /^violates (maximum|minimum) (.+)$/.exec(rest)
  if (b) return b[1] === 'maximum' ? `At most ${b[2]}` : `At least ${b[2]}`
  if (rest === 'is required') return 'Required'
  if (rest === 'is not in enum') return 'Not one of the allowed values'
  if (rest === 'is an unknown setting') return 'Not a setting of this operation'
  b = /^must be (.+)$/.exec(rest)
  if (b) return `Must be ${b[1]}`
  return message
}
