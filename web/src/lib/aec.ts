// Pure logic behind AEC previews: which files show the worker's preview
// image instead of their own bytes, the metadata panel's rows, PDF page
// numbers and the gentle polling for pages the worker hasn't drawn yet.

import { extension, formatCount, formatDateTime, formatDuration } from './format'

/** Formats the browser can't draw but the worker makes a `preview` image for. */
const DERIVED_EXT = new Set([
  // photos
  'heic', 'heif', 'tif', 'tiff',
  // camera raw
  'cr2', 'cr3', 'nef', 'arw', 'dng', 'raf', 'orf', 'rw2', 'pef',
  // plans
  'dxf', 'dwg',
  // point clouds
  'las', 'laz', 'e57',
])
const DERIVED_MIME = new Set(['image/heic', 'image/heif', 'image/tiff', 'image/vnd.dxf', 'image/vnd.dwg', 'application/acad', 'application/dxf'])

export function prefersDerivedPreview(name: string, mime?: string | null): boolean {
  return DERIVED_EXT.has(extension(name)) || DERIVED_MIME.has((mime ?? '').toLowerCase())
}

// ---- PDF pages ----

/** The worker draws PDF pages in blocks of this many. */
export const PAGE_BLOCK = 24

/** Which block of 24 a page is in (0 for pages 1–24). */
export function pageBlock(page: number): number {
  return Math.floor((page - 1) / PAGE_BLOCK)
}

/**
 * The page a preview should open at: "page=3" from a citation or ?at=, or
 * ?page=3 in the URL. Null when there's none (or it's not a positive number).
 */
export function initialPage(fragment?: string | null, search?: string | null): number | null {
  const from = (s: string | null | undefined, sep: RegExp) => {
    if (!s) return null
    const m = s.replace(/^[#?]/, '').split(sep).map((p) => /^page=(\d+)$/.exec(p.trim()))
    const hit = m.find(Boolean)
    const n = hit ? Number(hit[1]) : NaN
    return Number.isInteger(n) && n > 0 ? n : null
  }
  return from(fragment, /[&;]/) ?? from(search, /&/)
}

export function clampPage(page: number, count: number): number {
  if (!Number.isFinite(page) || count < 1) return 1
  return Math.min(Math.max(1, Math.round(page)), count)
}

/** A page image's answer: ready (its signed URL), still being drawn, or not coming. */
export type PageAnswer = { status: 'ready'; url: string } | { status: 'pending'; retryAfter: number } | { status: 'missing' }

export interface PollOptions {
  /** Waits between asks; the server's Retry-After wins when it's longer. */
  minDelayMs?: number
  maxDelayMs?: number
  /** Gives up after this many asks (a block the worker can't finish stays a placeholder). */
  maxAttempts?: number
  signal?: AbortSignal
  sleep?: (ms: number, signal?: AbortSignal) => Promise<void>
}

export class PollAborted extends Error {
  constructor() {
    super('Aborted')
    this.name = 'AbortError'
  }
}

function defaultSleep(ms: number, signal?: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    if (signal?.aborted) return reject(new PollAborted())
    const t = setTimeout(resolve, ms)
    signal?.addEventListener(
      'abort',
      () => {
        clearTimeout(t)
        reject(new PollAborted())
      },
      { once: true },
    )
  })
}

/** The wait before the next ask: the server's Retry-After, backing off gently (×1.5) up to the cap. */
export function nextDelay(attempt: number, retryAfterS: number, opts: Pick<PollOptions, 'minDelayMs' | 'maxDelayMs'> = {}): number {
  const min = opts.minDelayMs ?? 3000
  const max = opts.maxDelayMs ?? 15_000
  const backoff = min * 1.5 ** Math.max(0, attempt)
  return Math.round(Math.min(max, Math.max(backoff, (retryAfterS || 0) * 1000)))
}

/**
 * Ask for a page until it's drawn. Resolves to its URL, or null when it
 * won't come (404, or still pending after maxAttempts). Other errors throw.
 */
export async function pollPage(ask: (signal?: AbortSignal) => Promise<PageAnswer>, opts: PollOptions = {}): Promise<string | null> {
  const sleep = opts.sleep ?? defaultSleep
  const max = opts.maxAttempts ?? 20
  for (let attempt = 0; attempt < max; attempt++) {
    if (opts.signal?.aborted) throw new PollAborted()
    const a = await ask(opts.signal)
    if (a.status === 'ready') return a.url
    if (a.status === 'missing') return null
    if (attempt + 1 >= max) break
    await sleep(nextDelay(attempt, a.retryAfter, opts), opts.signal)
  }
  return null
}

/** Parse Retry-After (seconds, or an HTTP date) into seconds; 3 when absent or odd. */
export function retryAfterSeconds(header: string | null | undefined, now: number = Date.now()): number {
  if (!header) return 3
  const n = Number(header)
  if (Number.isFinite(n) && n >= 0) return n
  const t = Date.parse(header)
  return Number.isNaN(t) ? 3 : Math.max(0, Math.ceil((t - now) / 1000))
}

// ---- Metadata panel ----

export interface MetaRow {
  label: string
  value: string
}

type Meta = Record<string, unknown>

const str = (v: unknown): string | null => (typeof v === 'string' && v.trim() ? v.trim() : typeof v === 'number' && Number.isFinite(v) ? String(v) : null)
const num = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null)
const round = (n: number, d = 2) => String(Number(n.toFixed(d)))

/** "841 × 594 mm (A1)": paper sizes named when they're a standard ISO sheet, either way round. */
export function sheetSize(mm: unknown): string | null {
  if (!Array.isArray(mm) || mm.length < 2) return null
  const [w, h] = mm.map(Number)
  if (!Number.isFinite(w!) || !Number.isFinite(h!)) return null
  const iso: Record<string, [number, number]> = { A0: [841, 1189], A1: [594, 841], A2: [420, 594], A3: [297, 420], A4: [210, 297] }
  const lo = Math.min(w!, h!)
  const hi = Math.max(w!, h!)
  const name = Object.entries(iso).find(([, [a, b]]) => Math.abs(a - lo) <= 2 && Math.abs(b - hi) <= 2)?.[0]
  return `${Math.round(w!)} × ${Math.round(h!)} mm${name ? ` (${name}${w! > h! ? ' landscape' : ''})` : ''}`
}

function point(p: unknown): string | null {
  if (Array.isArray(p)) return p.map((x) => (typeof x === 'number' ? round(x) : '?')).join(', ')
  if (p && typeof p === 'object') {
    const o = p as Record<string, unknown>
    if ('x' in o) return ['x', 'y', 'z'].filter((k) => k in o).map((k) => round(Number(o[k]))).join(', ')
  }
  return null
}

function extents(e: unknown): string | null {
  if (!e || typeof e !== 'object') return null
  const o = e as Record<string, unknown>
  const a = point(o.min)
  const b = point(o.max)
  return a && b ? `${a} → ${b}` : null
}

function listOf(v: unknown, max = 6): string | null {
  if (!Array.isArray(v) || v.length === 0) return null
  const names = v.map((x) => (typeof x === 'string' ? x : x && typeof x === 'object' && 'name' in x ? String((x as { name: unknown }).name) : null)).filter((x): x is string => !!x)
  if (!names.length) return null
  return names.length > max ? `${names.slice(0, max).join(', ')} and ${formatCount(names.length - max)} more` : names.join(', ')
}

function crs(v: unknown): string | null {
  if (!v || typeof v !== 'object') return str(v)
  const o = v as Record<string, unknown>
  const name = str(o.name)
  const epsg = num(o.epsg) ?? (str(o.epsg) ? Number(o.epsg) : null)
  if (name && epsg) return `${name} (EPSG:${epsg})`
  if (epsg) return `EPSG:${epsg}`
  return name ?? (str(o.wkt) ? 'Custom (WKT)' : null)
}

function storeys(v: unknown): string | null {
  if (!Array.isArray(v) || !v.length) return null
  const rows = v.map((s) => {
    const o = (s ?? {}) as Record<string, unknown>
    const e = num(o.elevation)
    return `${str(o.name) ?? 'Unnamed'}${e !== null ? ` (${round(e)})` : ''}`
  })
  return rows.length > 8 ? `${rows.slice(0, 8).join(', ')} and ${rows.length - 8} more` : rows.join(', ')
}

function elements(v: unknown): string | null {
  if (!v || typeof v !== 'object') return null
  const top = Object.entries(v as Record<string, unknown>)
    .filter(([, n]) => typeof n === 'number' && n > 0)
    .sort((a, b) => (b[1] as number) - (a[1] as number))
  if (!top.length) return null
  const show = top.slice(0, 5).map(([k, n]) => `${formatCount(n as number)} ${k.replace(/^Ifc/, '').toLowerCase()}${(n as number) === 1 ? '' : 's'}`)
  return top.length > 5 ? `${show.join(', ')}, …` : show.join(', ')
}

const yes = (v: unknown) => (v === true ? 'Yes' : v === false ? 'No' : null)

/** The format's own name for the panel heading. */
export function metadataTitle(meta: Meta | null | undefined): string {
  const f = str(meta?.format)?.toLowerCase()
  switch (f) {
    case 'pdf':
      return 'PDF'
    case 'photo':
      return 'Photo'
    case 'raw':
      return 'Camera raw'
    case 'dxf':
    case 'dwg':
      return `${f.toUpperCase()} drawing`
    case 'ifc':
      return 'IFC model'
    case 'las':
    case 'laz':
    case 'e57':
      return `${f.toUpperCase()} point cloud`
    case 'rvt':
      return 'Revit project'
    case 'rfa':
      return 'Revit family'
    case 'usd':
    case 'usda':
    case 'usdc':
    case 'usdz':
      return 'USD model'
    case 'glb':
    case 'gltf':
      return 'glTF model'
    default:
      return f ? f.toUpperCase() : 'File'
  }
}

/** The rows the metadata panel lists, per format; unknown and empty fields are left out. */
export function metadataRows(meta: Meta | null | undefined): MetaRow[] {
  if (!meta || typeof meta !== 'object') return []
  const rows: MetaRow[] = []
  const add = (label: string, value: string | null | undefined) => {
    if (value) rows.push({ label, value })
  }
  const count = (v: unknown) => (num(v) !== null ? formatCount(num(v)) : null)
  const f = str(meta.format)?.toLowerCase()
  switch (f) {
    case 'pdf':
      add('Pages', count(meta.page_count))
      add('Sheet size', sheetSize(meta.page_size_mm))
      add('Title', str(meta.title))
      add('Author', str(meta.author))
      add('Made with', str(meta.creator))
      break
    case 'photo':
    case 'raw': {
      const w = num(meta.width)
      const h = num(meta.height)
      if (w && h) add('Size', `${formatCount(w)} × ${formatCount(h)} px`)
      add('Camera', str(meta.camera))
      add('Lens', str(meta.lens))
      add('Taken', str(meta.taken_at) ? formatDateTime(String(meta.taken_at)) : null)
      break
    }
    case 'dxf':
    case 'dwg':
      add('Version', str(meta.version))
      add('Units', str(meta.units))
      add('Entities', count(meta.entities))
      add('Layers', num(meta.layer_count) !== null ? `${formatCount(num(meta.layer_count))}${listOf(meta.layers, 5) ? `: ${listOf(meta.layers, 5)}` : ''}` : listOf(meta.layers, 5))
      add('Layouts', listOf(meta.layouts))
      add('Drawn', typeof meta.drawn === 'number' ? formatCount(meta.drawn) : yes(meta.drawn))
      add('Extents', extents(meta.extents))
      add('Converted with', str(meta.converter))
      break
    case 'ifc':
      add('Schema', str(meta.schema))
      add('Project', str(meta.project))
      add('Site', str(meta.site))
      add('Building', str(meta.building))
      add('Storeys', storeys(meta.storeys))
      add('Elements', elements(meta.elements))
      add('Entities', count(meta.entities))
      add('Length unit', str(meta.length_unit))
      add('Made with', str(meta.application))
      break
    case 'las':
    case 'laz':
    case 'e57':
      add('Points', count(meta.point_count))
      add('Bounds', extents(meta.bounds))
      add('Coordinates', crs(meta.crs))
      add('Colour', yes(meta.has_color))
      add('Intensity', yes(meta.has_intensity))
      add('Scans', num(meta.scans) !== null ? `${formatCount(num(meta.scans))}${listOf(meta.scan_names, 4) ? `: ${listOf(meta.scan_names, 4)}` : ''}` : null)
      add('Images', count(meta.images))
      add('Version', str(meta.version))
      add('Point format', str(meta.point_format))
      add('Made with', str(meta.software))
      add('Created', str(meta.created))
      add('Preview from', num(meta.sampled_points) !== null ? `${formatCount(num(meta.sampled_points))} sampled points` : null)
      break
    case 'rvt':
    case 'rfa':
    case 'usd':
    case 'usda':
    case 'usdc':
    case 'usdz':
    case 'glb':
    case 'gltf':
      modelRows(meta, add)
      break
    default:
      for (const [k, v] of Object.entries(meta)) {
        if (k === 'format' || k === 'preview' || k === 'note') continue
        // A unit in the key ("duration_s") is said in the value, not left on the label.
        const seconds = /_s$/.test(k) ? num(v) : null
        const s = seconds !== null ? formatDuration(seconds) : str(v)
        if (s) add(k.replace(/_s$/, '').replace(/_/g, ' ').replace(/^./, (c) => c.toUpperCase()), s)
      }
  }
  return rows
}

/** "1.14 × 0.6 × 0.71 m" from the worker's size in metres (width, depth, height as the file has them). */
export function modelSize(v: unknown): string | null {
  if (!Array.isArray(v) || v.length !== 3 || !v.every((n) => typeof n === 'number' && Number.isFinite(n))) return null
  return `${v.map((n) => round(n as number)).join(' × ')} m`
}

// What a model contains, in the order people ask about it.
const MODEL_COUNTS: [string, string, string][] = [
  ['levels', 'level', 'levels'],
  ['families', 'family', 'families'],
  ['types', 'type', 'types'],
  ['instances', 'placed instance', 'placed instances'],
  ['views', 'view', 'views'],
  ['sheets', 'sheet', 'sheets'],
  ['meshes', 'mesh', 'meshes'],
  ['nodes', 'node', 'nodes'],
  ['materials', 'material', 'materials'],
]

function modelCounts(v: unknown): string | null {
  if (!v || typeof v !== 'object') return null
  const o = v as Record<string, unknown>
  const parts = MODEL_COUNTS.flatMap(([k, one, many]) => {
    const n = num(o[k])
    return n ? [`${formatCount(n)} ${n === 1 ? one : many}`] : []
  })
  return parts.length ? parts.join(', ') : null
}

/** Revit families and projects, USD and glTF: rosetta's summary (worker preview/model.py). */
function modelRows(meta: Meta, add: (label: string, value: string | null | undefined) => void) {
  const f = str(meta.format)?.toLowerCase()
  add(f === 'rfa' ? 'Family' : f === 'rvt' ? 'Project' : 'Name', str(meta.title))
  add('Category', str(meta.category))
  add('OmniClass', str(meta.omniclass))
  add('Types', listOf(meta.types))
  for (const [label, key] of [['Project name', 'project_name'], ['Project number', 'project_number'], ['Client', 'project_client'], ['Address', 'project_address'], ['Status', 'project_status']] as const) {
    add(label, str(meta[key]))
  }
  add('Size', modelSize(meta.size_m))
  add('Levels', listOf(meta.levels))
  add('Contains', modelCounts(meta.counts))
  add('Triangles', num(meta.triangles) ? formatCount(num(meta.triangles)) : null)
  add('Materials', listOf(meta.materials, 5))
  add('Units', str(meta.units) ? `${str(meta.units)}${str(meta.up_axis) ? `, ${str(meta.up_axis)} up` : ''}` : null)
  add('Made with', str(meta.application) ? `${str(meta.application)}${str(meta.build) ? ` (build ${str(meta.build)})` : ''}` : null)
  const params = Array.isArray(meta.parameters) ? (meta.parameters as { name?: unknown; value?: unknown }[]) : []
  const shown = params.slice(0, 12)
  // A break opportunity after each underscore, so BENCHTOP_THICKNESS wraps at a word.
  for (const p of shown) add((str(p.name) ?? '').replace(/_/g, '_​'), str(p.value))
  if (params.length > shown.length) add('More parameters', `${formatCount(params.length - shown.length)} more saved values`)
  // Catalog-only Revit builds: the names are known, not the values.
  add('Parameters', listOf(meta.parameter_names, 12)?.replace(/_/g, '_​'))
  add('Nested families', listOf(meta.families, 8)?.replace(/_/g, '_​'))
  add('Family updated', str(meta.updated) ? formatDate(str(meta.updated)!) : null)
  add('3D view', meta.viewer === 'too_large' ? 'Too big to open in a browser' : meta.viewer === 'unsupported' ? notViewable(meta) : null)
  add('3D model', modelCoverage(meta.model_coverage))
  add('Surfaces', meta.surfaces === 'cage' ? 'Shown without smoothing (subdivision cage)' : null)
  add('Read', meta.partial === true ? 'Partly: some elements couldn’t be decoded' : null)
  add('Read with', str(meta.converter))
}

function formatDate(iso: string): string | null {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? null : d.toLocaleDateString('en-AU', { day: 'numeric', month: 'short', year: 'numeric', timeZone: 'UTC' })
}

/** "Revit 2022" from "Autodesk Revit 2022", when the worker read the version. */
function revitVersion(meta: Meta): string | null {
  return str(meta.application)?.match(/Revit \d{4}/)?.[0] ?? null
}

/** A Revit project's GLB: how many elements it holds and what was left out. */
export function modelCoverage(v: unknown): string | null {
  if (!v || typeof v !== 'object') return null
  const c = v as { included?: unknown; refused?: unknown; missing?: unknown; complete?: unknown }
  const included = num(c.included)
  if (included === null) return null
  const parts = [`${formatCount(included)} ${included === 1 ? 'element' : 'elements'}`]
  if (num(c.refused)) parts.push(`${formatCount(num(c.refused))} couldn’t be read`)
  if (num(c.missing)) parts.push(`${formatCount(num(c.missing))} over the size limit`)
  if (c.complete === false && !num(c.refused) && !num(c.missing)) parts.push('some detail not decoded yet')
  return parts.join(', ')
}

function notViewable(meta: Meta): string {
  if (meta.geometry === 'unsupported') return `Not yet for ${revitVersion(meta) ?? 'this Revit version'} files`
  if (str(meta.format)?.toLowerCase() !== 'rvt') return 'Not available for this file'
  const version = revitVersion(meta)
  return version ? `Not yet for this ${version} project` : 'Not available for this project'
}

/**
 * Under a Revit file's picture when it's the small one Revit saved in the file
 * (no render, no 3D): what it is and why there's nothing better yet.
 */
export function storedPictureNote(meta: Meta | null | undefined): string | null {
  if (!meta || meta.picture !== 'stored') return null
  const why =
    meta.geometry === 'unsupported'
      ? `Its geometry can’t be read from ${revitVersion(meta) ?? 'this Revit version'} files yet, so there’s no sharper view or 3D.`
      : str(meta.format)?.toLowerCase() === 'rvt'
        ? 'A sharper view wasn’t possible for this project.'
        : 'A sharper view wasn’t possible for this file.'
  return `The small picture Revit saved in the file. ${why}`
}

/** Why there's no preview, when the worker said so. */
export function metadataNote(meta: Meta | null | undefined): string | null {
  if (!meta || meta.preview !== 'none') return null
  const note = str(meta.note)
  // The worker's notes are short phrases ("model unreadable"); shown as a sentence.
  return note ? note.charAt(0).toUpperCase() + note.slice(1) : 'The worker couldn’t make a preview of this file.'
}
