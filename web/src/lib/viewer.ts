// What the in-browser 3D viewer may open. A model is fetched whole and held
// in memory twice over (the bytes, then GPU buffers), so the budget follows
// the device: phones and small-memory machines get far less. No React here.

import { extension } from './format'
import { NATIVE_EXT, ROSETTA_REVISION, type NativeFailure, type ReaderRevision } from './rosettaHost'

/** Files the viewer opens as they are. */
export const VIEWABLE_EXT = new Set(['glb', 'gltf'])

export interface ViewerBudget {
  /** Opened without asking up to this size. */
  autoBytes: number
  /** Never fetched above this. */
  maxBytes: number
  /** Dropped after parsing above this (or refused up front when the worker counted them). */
  maxTriangles: number
  /** Revit projects read in the page: elements rosetta converts before it stops (the rest are "missing"). */
  maxElements: number
  /** Render: the path tracer's texture atlas (baked materials, resized copies, packed pages); decal text needs room. */
  maxAtlasBytes: number
  /** USD root layers up to this size get the interim stage-light query (lib/stageLights.ts), which opens them twice. */
  maxLightQueryBytes: number
  /**
   * rosetta's stream output (maxOutputBytes): chunks plus the summary. Its 256 MiB default stops a stream near 1.8M
   * triangles, far below maxTriangles; above 2^28 rosetta hands results over as transferred buffers (convertBuffer).
   */
  maxOutputBytes: number
  /**
   * USD roots over maxBytes and up to this are read in ranges (rosetta's working set over drive's by-path URLs), never
   * fetched whole: rosetta reads what the first view needs.
   */
  maxRangedBytes: number
}

const MB = 1024 * 1024
/** Desktop stream output: measured on a 9M-triangle stage (PR table); SMALL keeps rosetta's 256 MiB default. */
const OUTPUT_DESKTOP = 1024 * MB

export const DESKTOP: ViewerBudget = { autoBytes: 25 * MB, maxBytes: 200 * MB, maxTriangles: 8_000_000, maxElements: 20_000, maxAtlasBytes: 1536 * MB, maxLightQueryBytes: 32 * MB, maxOutputBytes: OUTPUT_DESKTOP, maxRangedBytes: 8 * 1024 * MB }
export const SMALL: ViewerBudget = { autoBytes: 8 * MB, maxBytes: 50 * MB, maxTriangles: 1_500_000, maxElements: 1_500, maxAtlasBytes: 512 * MB, maxLightQueryBytes: 8 * MB, maxOutputBytes: 256 * MB, maxRangedBytes: 2 * 1024 * MB }

type Nav = Pick<Navigator, 'userAgent' | 'maxTouchPoints'> & { deviceMemory?: number }

/** Phones, tablets and machines reporting ≤ 4 GB of memory get the small budget. */
export function viewerBudget(nav: Nav | undefined = typeof navigator === 'undefined' ? undefined : navigator): ViewerBudget {
  if (!nav) return DESKTOP
  const ua = nav.userAgent ?? ''
  // iPadOS reports itself as a Mac; touch points give it away.
  const handheld = /Mobi|Android|iPhone|iPad/.test(ua) || (/Macintosh/.test(ua) && (nav.maxTouchPoints ?? 0) > 1)
  const lowMemory = nav.deviceMemory !== undefined && nav.deviceMemory <= 4
  return handheld || lowMemory ? SMALL : DESKTOP
}

export type ViewerPlan =
  /** Open it now. */
  | { mode: 'auto' }
  /** Big: show the picture and offer to open it. */
  | { mode: 'ask' }
  /** Too big for this device: say why, offer the download. */
  | { mode: 'too_large'; reason: string }

/** USD roots, which rosetta can read in ranges (a working set) instead of whole. */
const USD_ROOT = /\.(usd|usda|usdc|usdz)$/i

/** Read in ranges rather than fetched whole: a USD root over the whole-file budget, within the ranged one. */
export function rangedRoot(name: string, bytes: number, budget: ViewerBudget): boolean {
  return USD_ROOT.test(name) && bytes > budget.maxBytes && bytes <= budget.maxRangedBytes
}

/**
 * Decide before fetching anything. `triangles` is the worker's count, when it has one. `ranged`: this file can be read
 * in ranges (rangedRoot, with a by-path URL space for it), so its size alone doesn't rule it out.
 */
export function viewerPlan(bytes: number, triangles: number | null | undefined, budget: ViewerBudget, ranged = false): ViewerPlan {
  if (bytes > budget.maxBytes && !ranged) return { mode: 'too_large', reason: `It’s ${formatMB(bytes)}; this device opens models up to ${formatMB(budget.maxBytes)}.` }
  if (triangles && triangles > budget.maxTriangles) {
    return { mode: 'too_large', reason: `It has ${formatCount(triangles)} triangles; this device shows up to ${formatCount(budget.maxTriangles)}.` }
  }
  return bytes > budget.autoBytes ? { mode: 'ask' } : { mode: 'auto' }
}

/** Is this file one the viewer opens directly (not through a converted copy)? */
export function viewsDirectly(name: string): boolean {
  return VIEWABLE_EXT.has(extension(name))
}

/**
 * Why a USD or Revit file shouldn't be read in the page at all, or null to
 * read it: over this device's budget (the worker's smaller copy may still fit),
 * or the worker found its geometry unreadable (a Revit version rosetta can't
 * read yet), which would only download the file to fail.
 */
export function nativeGate(
  bytes: number,
  triangles: number | null | undefined,
  metadata: Record<string, unknown> | null | undefined,
  budget: ViewerBudget,
  page: ReaderRevision = ROSETTA_REVISION,
  ranged = false,
): NativeFailure | null {
  // The worker's own rosetta found no geometry it can read (a Revit build it doesn't admit yet). Trusted unless
  // this page's reader is newer than the one that read the file (it may admit the build now); a file read
  // before the worker recorded its revision is trusted as before.
  const revit = /^(rvt|rfa)$/i.test(String(metadata?.format ?? ''))
  const unreadable = metadata?.geometry === 'unsupported' || (revit && metadata?.viewer === 'unsupported')
  if (unreadable && !readerNewer(page, metadata?.converter_revision)) {
    // The picture's own note (storedPictureNote) says which Revit version; this is the short reason.
    return { stage: 'support', code: 'worker.geometry_unsupported', message: 'There’s no 3D view: its geometry can’t be read yet.' }
  }
  const plan = viewerPlan(bytes, triangles, budget, ranged)
  return plan.mode === 'too_large' ? { stage: 'budget', code: 'viewer.source_bytes', message: plan.reason } : null
}

/** Is the page's reader newer than the one recorded in the file's metadata (`converter_revision`)? */
export function readerNewer(page: ReaderRevision, file: unknown): boolean {
  const f = file as Partial<ReaderRevision> | null | undefined
  if (!f?.commit || !f.time || f.commit === page.commit) return false
  const a = Date.parse(page.time)
  const b = Date.parse(f.time)
  return Number.isFinite(a) && Number.isFinite(b) && a > b
}

/** Is this file one rosetta opens natively in the page (USD, Revit)? */
export function viewsNatively(name: string): boolean {
  return NATIVE_EXT.has(extension(name))
}

export function formatMB(bytes: number): string {
  const mb = bytes / MB
  if (mb >= 1024) return `${(mb / 1024).toFixed(1)} GB`
  return `${mb >= 10 ? Math.round(mb) : mb.toFixed(1)} MB`
}

export function formatCount(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(n >= 10_000_000 ? 0 : 1)} million`
  return n.toLocaleString('en-AU')
}

/** Render mode: samples per pixel the path-traced picture converges to before the tracer stops. */
export const TARGET_SPP = 256

/** One opening of a model, for the measurements (window.__driveViewer) and the console. */
export interface ViewerRun {
  name: string
  /** `native` (rosetta or point clouds in the page), `fallback` (the worker's GLB after a native failure), `gltf` (a glTF file), `failed`. */
  path: 'native' | 'fallback' | 'gltf' | 'failed'
  startedAt: number
  /** How rosetta opened it natively: streamed into three (USD and, since ec232da, Revit), or converted in the page (a format the stream refuses). */
  nativeMode?: 'stream' | 'convert'
  /** Revit projects (streamed or converted): elements included, refused by the reader, over the budget. */
  coverage?: { included: number; refused: number; missing: number }
  /** three's backend: WebGPU, or its WebGL 2 fallback. */
  backend?: 'webgpu' | 'webgl2'
  /** Why the native open failed (fallback and failed). */
  failure?: { stage: string; code: string; message: string; detail?: string }
  openMs?: number
  firstPaintMs?: number
  completeMs?: number
  /** rosetta's own textures applied (they load after the stream ends), ms from the start. */
  texturesMs?: number
  triangles?: number
  /** Browser point-cloud / splat measurements; timings are from startedAt except probeMs. */
  format?: string
  points?: number
  pointBudget?: number
  sampled?: boolean
  firstPointsMs?: number
  probeMs?: number
  bytesFetched?: number
  /** Realtime frames drawn (the viewer draws only while something moves). */
  frames?: number
  peakWasmBytes?: number
  /** Files rosetta asked for, and what came of each. */
  resolved?: { path: string; outcome: string; source?: string; code?: string; bytes?: number }[]
  /** Files fetched ahead of rosetta's passes, and how many it then asked for. */
  prefetch?: { started: number; used: number }
  /** What the reader said, each with its severity, message and prim/layer path: the first MAX_RUN_DIAGNOSTICS. */
  diagnostics?: ViewerDiagnostic[]
  /** Every diagnostic by code, past the cap too. */
  diagnosticCounts?: Record<string, number>
  /** When each of rosetta's open phases first showed (ms from the start): where an open's time goes. */
  phases?: Record<string, number>
  /** How the source was read: fetched whole (root and layers), or in ranges (rosetta's working set); bytes read either way. */
  source?: { mode: 'whole' | 'ranged'; bytes: number; rootBytes?: number }
  /** How much of the scene the stream drew: a budget-bounded first view says so (rosetta's summary). */
  firstView?: FirstView
  summary?: Record<string, number>
  /** Render mode (lib/pathtrace.ts): snapshot setup, and the last convergence. */
  render?: {
    setupMs: number
    /** The tracer's diagnostics by code (pathtrace.skipped_mesh: 311 …). */
    diagnostics: Record<string, number>
    /** mdl-web's accounting for the trace (handle.stats). */
    stats?: unknown
    /** …and each one verbatim, with its mesh path (first 500). */
    messages?: { code: string; message: string; path?: string }[]
    spp?: number
    convergeMs?: number
  }
  /** The light it's shown in (lib/stageLights.ts): the stage's DomeLight, or the viewer's room and why. */
  lighting?: { source: 'dome' | 'room'; path?: string; reason?: string; intensity?: number; ignored?: string[]; ms?: number }
  /** The scene's materials as read (name, rosetta's material source, MDL module): for the Contents view. */
  materials?: { name: string; source?: string; mdl?: string }[]
  /** Live MDL (lib/mdlLive.ts), once settled; times from the run's start. */
  mdl?: { materials: number; compiled: number; failed: number; startMs?: number; firstMs?: number; compiledMs?: number; texturedMs?: number; codes: Record<string, number>; loads: Record<string, number>; modules?: Record<string, string> }
}

/** Keeps the page's runs on window.__driveViewer; a fallback logs its reason (a native-open gap to file). */
/** One reader note: rosetta's stream (summary diagnostics), its three adapter, or the viewer itself. */
export interface ViewerDiagnostic {
  code: string
  from: 'stream' | 'adapter' | 'viewer'
  severity?: string
  message?: string
  /** The prim or layer it's about, when the reader names one. */
  path?: string
}

/** Diagnostics kept per run, each in full (the counts go on past it). */
export const MAX_RUN_DIAGNOSTICS = 200

export function addRunDiagnostic(run: ViewerRun, d: ViewerDiagnostic): void {
  const counts = (run.diagnosticCounts ??= {})
  counts[d.code] = (counts[d.code] ?? 0) + 1
  const list = (run.diagnostics ??= [])
  if (list.length < MAX_RUN_DIAGNOSTICS) list.push(d)
}

/** The stream's own account of what it drew (rosetta's summary chunk). */
export interface FirstView {
  /** Everything the source has was drawn. */
  complete: boolean
  /** A budget stopped the stream: more geometry remains beyond this first view. */
  moreAvailable: boolean
  triangles?: number
  meshParts?: number
  /** All the triangles the scene has (rosetta's exact count; absent when it can't prove one). */
  trianglesAvailable?: number
  /** rosetta's usd.partial note: layers and textures missing, prims omitted. */
  partial?: string
  /** Revit coverage or USD coverage, as rosetta reports it. */
  coverage?: Record<string, unknown>
}

export function firstViewOf(summary: unknown): FirstView | undefined {
  const s = summary as { complete?: unknown; moreAvailable?: unknown; counts?: Record<string, unknown>; diagnostics?: { code?: string; message?: string }[]; coverage?: Record<string, unknown> } | null
  if (!s) return undefined
  const n = (v: unknown) => (typeof v === 'number' ? v : undefined)
  const partial = s.diagnostics?.find((d) => d?.code === 'usd.partial')?.message
  return {
    complete: s.complete !== false,
    moreAvailable: s.moreAvailable === true,
    ...(n(s.counts?.triangles) !== undefined ? { triangles: n(s.counts?.triangles) } : {}),
    ...(n(s.counts?.meshParts) !== undefined ? { meshParts: n(s.counts?.meshParts) } : {}),
    ...(n(s.counts?.trianglesAvailable) !== undefined ? { trianglesAvailable: n(s.counts?.trianglesAvailable) } : {}),
    ...(partial ? { partial } : {}),
    ...(s.coverage ? { coverage: s.coverage } : {}),
  }
}

/** The Contents line for a first view that isn't the whole scene, or null when it is. */
export function firstViewNote(v: FirstView | undefined): string | null {
  if (!v || (v.complete && !v.moreAvailable)) return null
  const parts: string[] = []
  if (v.moreAvailable) {
    const drawn = v.triangles !== undefined ? formatCount(v.triangles) : null
    parts.push(
      drawn && v.trianglesAvailable !== undefined
        ? `${drawn} of ${formatCount(v.trianglesAvailable)} triangles drawn within this device’s budget`
        : `${drawn ? `${drawn} triangles drawn` : 'Drawn'} within this device’s budget; more is available`,
    )
  }
  // rosetta's note says what's missing ("partial: 2 referenced layer(s) and 0 texture(s) missing, …"); drop its zeros.
  const missing = v.partial?.match(/(\d+) referenced layer\(s\) and (\d+) texture\(s\) missing, (\d+) prim\(s\) omitted/)
  if (missing) {
    const [layers, textures, prims] = missing.slice(1).map(Number) as [number, number, number]
    const bits = [layers && `${formatCount(layers)} referenced ${layers === 1 ? 'layer' : 'layers'} missing`, textures && `${formatCount(textures)} ${textures === 1 ? 'texture' : 'textures'} missing`, prims && `${formatCount(prims)} ${prims === 1 ? 'prim' : 'prims'} left out`].filter(Boolean)
    if (bits.length) parts.push(bits.join(', '))
  } else if (v.partial) parts.push(v.partial)
  return parts.length ? `Partial: ${parts.join('; ')}` : 'Partial'
}

/** Reader notes shown per code, each with its first entries (path and message). */
const NOTES_LISTED = 20

/** The run's reader notes by code, most frequent first: how many (past the run's cap too) and the first entries. */
export function readerNotes(run: ViewerRun | null): { code: string; count: number; items: ViewerDiagnostic[] }[] {
  const byCode = new Map<string, ViewerDiagnostic[]>()
  for (const d of run?.diagnostics ?? []) {
    const list = byCode.get(d.code) ?? []
    if (!byCode.has(d.code)) byCode.set(d.code, list)
    if (list.length < NOTES_LISTED) list.push(d)
  }
  const counts = run?.diagnosticCounts ?? {}
  for (const code of Object.keys(counts)) if (!byCode.has(code)) byCode.set(code, [])
  return [...byCode]
    .map(([code, items]) => ({ code, count: Math.max(counts[code] ?? 0, items.length), items }))
    .sort((a, b) => b.count - a.count || (a.code < b.code ? -1 : 1))
}

export function recordViewerRun(run: ViewerRun) {
  if (typeof window === 'undefined') return
  const w = window as unknown as { __driveViewer?: { runs: ViewerRun[] } }
  ;(w.__driveViewer ??= { runs: [] }).runs.push(run)
  if (run.path === 'fallback' || (run.path === 'failed' && run.failure)) console.warn('[drive-viewer] native open failed', run.name, run.failure)
}
