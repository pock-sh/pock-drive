// Folder names with `{name}` placeholders (docs/transforms.md § 5,
// "Parameterised names"): each placeholder is bound to one step setting and
// its allowed values; presets are listed in every item, other allowed values
// open by path. Pure; the rule editor renders these and the tests pin them.
import type { FolderParam, Graph, ParamValue, Problem } from '../api/transforms'
import { schemaFields, settingMessage, type SchemaField } from './schemaForm'
import { nodesOf, type OpInfo } from './transformGraph'

/** The placeholders of a folder name, once each, in order: `preview-{size}` → `["size"]`. */
export function placeholders(name: string): string[] {
  const out: string[] = []
  for (const m of name.matchAll(/\{([^{}]*)\}/g)) {
    const p = m[1]!.trim()
    if (p && !out.includes(p)) out.push(p)
  }
  return out
}

/** Keeps one entry per placeholder: existing ones as they are, new ones empty (or from `stash`, what was removed while typing). */
export function syncParams(name: string, params: Record<string, FolderParam>, stash: Record<string, FolderParam> = {}): Record<string, FolderParam> {
  const out: Record<string, FolderParam> = {}
  for (const p of placeholders(name)) out[p] = params[p] ?? stash[p] ?? { setting: '' }
  return out
}

export interface SettingChoice {
  /** `<step id>.<setting>`, what `setting` holds. */
  path: string
  label: string
  field: SchemaField
}

/** Every scalar setting of the transform's steps a placeholder can control. */
export function settingChoices(graph: Graph | null | undefined, ops: Map<string, OpInfo>): SettingChoice[] {
  return nodesOf(graph ?? {}).flatMap((n, i) =>
    schemaFields(ops.get(n.op)?.settings)
      .filter((f) => f.kind !== 'json')
      .map((f) => ({ path: `${n.id}.${f.key}`, label: `Step ${i + 1} · ${n.id} › ${f.label}`, field: f })),
  )
}

export function isRange(p: FolderParam): boolean {
  return !Array.isArray(p.values)
}

/** How many values a placeholder allows; null when it isn't complete yet. */
export function allowedCount(p: FolderParam): number | null {
  if (!isRange(p)) return p.values!.length
  if (!isInt(p.min) || !isInt(p.max) || p.min > p.max) return null
  const step = p.step ?? 1
  if (!isInt(step) || step <= 0) return null
  return Math.floor((p.max - p.min) / step) + 1
}

/** Whether `v` is one of the placeholder's allowed values (by its folder-name spelling, ignoring case, as the drive does). */
export function allows(p: FolderParam, v: ParamValue): boolean {
  if (!isRange(p)) return p.values!.some((x) => String(x).toLowerCase() === String(v).toLowerCase())
  const n = typeof v === 'number' ? v : Number(v)
  const step = p.step ?? 1
  return isInt(n) && isInt(p.min) && isInt(p.max) && n >= p.min && n <= p.max && step > 0 && (n - p.min) % step === 0
}

/** The concrete folder names every item lists: the presets of each placeholder, combined. None when a placeholder has no presets. */
export function presetNames(name: string, params: Record<string, FolderParam>, limit = 64): { names: string[]; more: number } {
  const keys = placeholders(name)
  let combos: Record<string, string>[] = [{}]
  for (const k of keys) {
    const presets = params[k]?.presets ?? []
    if (!presets.length) return { names: [], more: 0 }
    combos = combos.flatMap((c) => presets.map((v) => ({ ...c, [k]: String(v) })))
  }
  if (!keys.length) return { names: [], more: 0 }
  const names = combos.map((c) => fillName(name, c))
  return { names: names.slice(0, limit), more: Math.max(0, names.length - limit) }
}

/** An allowed name that isn't listed: it opens by path. Null when every allowed name is a preset (or nothing is set up yet). */
export function exampleUnlisted(name: string, params: Record<string, FolderParam>): string | null {
  const keys = placeholders(name)
  if (!keys.length) return null
  const pick: Record<string, string> = {}
  let unlisted = false
  for (const k of keys) {
    const p = params[k]
    if (!p) return null
    const presets = new Set((p.presets ?? []).map((v) => String(v).toLowerCase()))
    const candidates = allowedSample(p)
    if (!candidates.length) return null
    const other = candidates.find((v) => !presets.has(String(v).toLowerCase()))
    if (other !== undefined && !unlisted) {
      pick[k] = String(other)
      unlisted = true
    } else pick[k] = String(p.presets?.[0] ?? candidates[0])
  }
  return unlisted ? fillName(name, pick) : null
}

/** A few allowed values, from the middle of a range so the example isn't an edge. */
function allowedSample(p: FolderParam): ParamValue[] {
  if (!isRange(p)) return p.values ?? []
  const n = allowedCount(p)
  if (!n) return []
  const step = p.step ?? 1
  const mid = Math.floor((n - 1) / 2)
  const idx = [mid, mid + 1, mid - 1, 0, n - 1].filter((i, j, a) => i >= 0 && i < n && a.indexOf(i) === j)
  return idx.map((i) => p.min! + i * step)
}

export function fillName(name: string, values: Record<string, string>): string {
  return name.replace(/\{([^{}]*)\}/g, (all, k: string) => values[k.trim()] ?? all)
}

/** A comma-separated list as values of the field's type: numbers for number fields, true/false for booleans. */
export function parseValues(text: string, field: SchemaField | undefined): { values: ParamValue[] } | { error: string } {
  const parts = text
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean)
  const out: ParamValue[] = []
  for (const s of parts) {
    if (field?.kind === 'integer' || field?.kind === 'number') {
      const n = Number(s)
      if (!Number.isFinite(n) || (field.kind === 'integer' && !Number.isInteger(n))) return { error: `“${s}” isn’t a ${field.kind === 'integer' ? 'whole number' : 'number'}.` }
      out.push(n)
    } else if (field?.kind === 'boolean') {
      if (s !== 'true' && s !== 'false') return { error: `“${s}” isn’t true or false.` }
      out.push(s === 'true')
    } else if (field?.kind === 'enum' && field.options?.every((o) => typeof o === 'number')) out.push(Number(s))
    else out.push(s)
  }
  return { values: out }
}

export function valuesText(values: readonly ParamValue[] | undefined): string {
  return (values ?? []).map(String).join(', ')
}

/**
 * What can be told before asking the server: the setting is chosen, the values
 * make sense, the presets are allowed. Worded as the server words the same
 * mistake (api/internal/transform/folder.go), so the two show as one.
 */
export function paramProblems(p: FolderParam, field: SchemaField | undefined): string[] {
  const out: string[] = []
  if (!p.setting) out.push('Choose the setting it controls.')
  if (isRange(p)) {
    if (!isInt(p.min)) out.push('Enter the lowest value as a whole number')
    if (!isInt(p.max)) out.push('Enter the highest value as a whole number')
    if (isInt(p.min) && isInt(p.max) && p.min > p.max) out.push(`The lowest value (${p.min}) is above the highest (${p.max})`)
    if (p.step !== undefined && (!isInt(p.step) || p.step <= 0)) out.push('The step must be a whole number above 0')
    if (field && field.kind !== 'integer' && field.kind !== 'number') out.push('A range only fits a number setting; use a list.')
    if (field && isInt(p.min) && field.min !== undefined && p.min < field.min) out.push(`The minimum value is ${field.min}.`)
    if (field && isInt(p.max) && field.max !== undefined && p.max > field.max) out.push(`The maximum value is ${field.max}.`)
  } else {
    if (!p.values?.length) out.push('List at least one value.')
    if (field?.kind === 'enum') {
      const bad = (p.values ?? []).filter((v) => !field.options?.some((o) => String(o) === String(v)))
      if (bad.length) out.push(`Not allowed by the setting: ${bad.map(String).join(', ')}.`)
    }
  }
  if (allowedCount(p) !== null) {
    const seen = new Set<string>()
    for (const v of p.presets ?? []) {
      const key = String(v).toLowerCase()
      if (!allows(p, v)) out.push(outside(p, String(v)))
      else if (seen.has(key)) out.push(`${String(v)} is listed twice`)
      seen.add(key)
    }
  }
  return out
}

/** "100 is not between 64 and 2048 in steps of 64", "4 is not one of the values". */
function outside(p: FolderParam, v: string): string {
  if (!isRange(p)) return `${v} is not one of the values`
  const step = p.step ?? 1
  return step === 1 ? `${v} is not between ${p.min} and ${p.max}` : `${v} is not between ${p.min} and ${p.max} in steps of ${step}`
}

/** Server problems for one placeholder: `params.<name>` and `params.<name>.<field>`. */
export function serverParamProblems(problems: readonly Problem[], name: string): string[] {
  return problems.filter((p) => p.path === `params.${name}` || p.path.startsWith(`params.${name}.`)).map((p) => cap(settingMessage(p.message).replace(/^[A-Za-z0-9_-]+: /, '')))
}

/** The step settings a rule's folder name controls, by step id: `{resize: ["max_px"]}`. */
export function controlledSettings(params: Record<string, FolderParam> | null | undefined): Map<string, Map<string, string>> {
  const out = new Map<string, Map<string, string>>()
  for (const [name, p] of Object.entries(params ?? {})) {
    const dot = p.setting.lastIndexOf('.')
    if (dot < 1) continue
    const node = p.setting.slice(0, dot)
    const key = p.setting.slice(dot + 1)
    if (!out.has(node)) out.set(node, new Map())
    out.get(node)!.set(key, name)
  }
  return out
}

function isInt(n: unknown): n is number {
  return typeof n === 'number' && Number.isInteger(n)
}

function cap(s: string) {
  return s ? s[0]!.toUpperCase() + s.slice(1) : s
}
