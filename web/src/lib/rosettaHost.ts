// rosetta in the page: where its JS host is served, the drive files namespace
// its `sourcePath`/`resolve` read through, and why a native open can fail.
// The host itself loads only when someone opens a USD or Revit file
// (components/ModelViewer.tsx). No React and no browser globals at import:
// vite.config.ts imports this file too.

import type { PathSegment } from '../api/types'
import pin from '../../vendor/rosetta/PROVENANCE.json'

/** Pinned rosetta commit (vendor/rosetta/PROVENANCE.json). */
export const ROSETTA_COMMIT: string = pin.commit
/** The page's reader, as the worker's metadata records its own (converter_revision): to compare which is newer. */
export const ROSETTA_REVISION: ReaderRevision = { commit: pin.commit, time: pin.commitTime }

export interface ReaderRevision {
  commit: string
  /** Commit time, RFC 3339. */
  time: string
}

/** Where the host's src/ and dist/ are served: immutable, named for the commit. */
export const ROSETTA_BASE = `/assets/rosetta-${pin.commit.slice(0, 7)}/`

/** Files rosetta opens natively in the page (and the worker used to convert). */
export const NATIVE_EXT = new Set(['rvt', 'rfa', 'usd', 'usda', 'usdc', 'usdz'])

/**
 * The file's place in rosetta's files namespace: its drive path under the
 * root, without the leading slash (`Projects/Kitchen_set/Kitchen_set.usd`),
 * from GET /nodes/{id}'s root→parent `path` (as lib/paths.ts reads it). Null
 * when a folder above it is hidden from this person (no id, "…"): its
 * siblings can't be looked up by path, so the file opens on its own.
 */
export function namespacePath(path: readonly PathSegment[], name: string, rootId: string): string | null {
  const segs = path[0] && (path[0].id === rootId || path[0].id === null) ? path.slice(1) : path
  if (segs.some((s) => !s.id)) return null
  return [...segs.map((s) => s.name), name].join('/')
}

/** URL dependencies rosetta hands the resolver verbatim. */
const SCHEME = /^[A-Za-z][A-Za-z0-9+.-]*:/

export interface DriveFiles {
  /** GET /api/v1/resolve?path=: the node at a drive path. Throws (404) when missing or unreadable. */
  resolvePath: (path: string, signal?: AbortSignal) => Promise<{ id: string; kind: string }>
  /** The node's bytes, with this person's access. */
  bytes: (id: string, signal?: AbortSignal) => Promise<Uint8Array>
}

export interface ResolveLog {
  path: string
  /** `file` (supplied), or why it was declined. */
  outcome: 'file' | 'url' | 'missing' | 'unavailable' | 'folder' | 'outside'
  /** Where it came from (`file`), or where it was refused. */
  source?: 'drive'
  /** The refusal as the status panel shows it, verbatim, when there is one. */
  code?: string
  bytes?: number
}

/** Where the stage's namespace paths (`sourcePath` and what it refers to by relative path) are read from. */
export interface SceneFiles {
  drive?: DriveFiles
}

/** What came of fetching one file. */
type Got = { bytes: Uint8Array; source: 'drive' } | { outcome: Exclude<ResolveLog['outcome'], 'file'>; source?: 'drive'; code?: string }

/** Where a request goes: a drive path, or nowhere. */
type Target = { kind: 'drive'; path: string } | { kind: 'decline'; got: Got }

/** Read-ahead counts for the run report: layers fetched ahead, and how many rosetta then asked for. */
export interface PrefetchStats {
  started: number
  used: number
}

/** Files fetched at once for one open (the drive API lets a person have 8 in flight). */
export const SCENE_FETCHES = 8
/** Of those, how many read-ahead may hold: rosetta's own requests always have the rest. */
const READ_AHEAD_SLOTS = 2
/** Read-ahead per open, layers taken from one layer, and the biggest layer scanned. */
const PREFETCH_MAX = 500
const PREFETCH_PER_LAYER = 200
const SCAN_MAX_BYTES = 8 << 20

const LAYER = /\.(usda?|usdc|usdz)$/i

/**
 * The layers a text .usda names (`@…@` sublayers, references, payloads).
 * Read-ahead is a stopgap until rosetta's sourceResolver opens a scene once:
 * only layers (textures and MDL are read when rosetta asks), and only text
 * layers (a .usdc's tokens are LZ4-compressed: scanning its bytes finds
 * fragments, not paths).
 */
export function layerAssetPaths(bytes: Uint8Array): string[] {
  if (bytes.byteLength > SCAN_MAX_BYTES || String.fromCharCode(...bytes.subarray(0, 5)) !== '#usda') return []
  const out = new Set<string>()
  for (const m of new TextDecoder().decode(bytes).matchAll(/@([^@\n]+)@/g)) {
    const p = m[1]!
    if (p.length < 1024 && LAYER.test(p.split(/[?#]/)[0]!) && !p.includes('<') && !/^\s|\s$/.test(p)) out.add(p)
  }
  return [...out]
}

/** Where `ref`, written in the layer rosetta asked for as `layer`, is asked for in turn; null if it can't be told. */
export function requestPath(layer: string, ref: string): string | null {
  if (SCHEME.test(ref)) return ref
  if (ref.startsWith('/') || ref.startsWith('\\')) return null
  if (SCHEME.test(layer)) {
    try {
      return new URL(ref, layer).href
    } catch {
      return null
    }
  }
  // Namespace paths, as rosetta composes them: no percent-decoding, ./ and ../ applied, never above the root.
  const segs = layer.replace(/\\/g, '/').split('/').slice(0, -1)
  for (const s of ref.replace(/\\/g, '/').split('/')) {
    if (s === '' || s === '.') continue
    if (s === '..') {
      if (!segs.length) return null
      segs.pop()
    } else segs.push(s)
  }
  return segs.join('/')
}

/** Fetch slots for one open: SCENE_FETCHES in all, read-ahead never more than READ_AHEAD_SLOTS of them. */
class Slots {
  private active = 0
  private ahead = 0
  private waiting: { entry: { urgent: boolean }; go: () => void }[] = []
  private free(urgent: boolean) {
    return this.active < SCENE_FETCHES && (urgent || this.ahead < READ_AHEAD_SLOTS)
  }
  private next() {
    // rosetta's own requests first, then read-ahead while it has room.
    const i = this.waiting.findIndex((w) => w.entry.urgent)
    const j = i >= 0 ? i : this.free(false) ? 0 : -1
    if (j < 0 || !this.waiting.length || !this.free(this.waiting[j]!.entry.urgent)) return
    this.waiting.splice(j, 1)[0]!.go()
  }
  /** Waits for a slot; `entry.urgent` may be raised while it waits (rosetta asked for it). */
  acquire(entry: { urgent: boolean }, signal: AbortSignal): Promise<() => void> {
    return new Promise((resolve, reject) => {
      if (signal.aborted) return reject(signal.reason)
      const go = () => {
        const urgent = entry.urgent
        this.active++
        if (!urgent) this.ahead++
        signal.removeEventListener('abort', abort)
        resolve(() => {
          this.active--
          if (!urgent) this.ahead--
          this.next()
        })
      }
      const w = { entry, go }
      const abort = () => {
        this.waiting = this.waiting.filter((x) => x !== w)
        reject(signal.reason)
      }
      if (this.free(entry.urgent) && !this.waiting.some((x) => x.entry.urgent)) return go()
      signal.addEventListener('abort', abort, { once: true })
      this.waiting.push(w)
    })
  }
  /** A waiting entry became urgent: it may go now. */
  poke() {
    this.next()
  }
}

/**
 * Fetching for one open, shared by rosetta's resolver and the MDL compiler.
 * While rosetta composes the scene: each file is fetched once (cached by
 * where it is, not how it was asked for), at most SCENE_FETCHES at a time,
 * and the layers a text layer names are fetched ahead of rosetta's next pass
 * (two slots at most, within `maxBytes`). Only bytes and "not there" are
 * kept: a failed read-ahead is fetched again when rosetta asks. finish()
 * (rosetta done, or the preview closed) stops read-ahead, drops what rosetta
 * never took, and from then on nothing is cached: the MDL compiler's own
 * cache does that job.
 */
export function sceneFetcher(files: SceneFiles, signal: AbortSignal, opts: { maxBytes?: number } = {}) {
  // A file's bytes are held only until someone takes them: rosetta's and the MDL compiler's workers keep their own
  // copies. After that the entry only says it was seen (so it isn't read ahead again).
  type Entry = { got: Promise<Got> | null; urgent: boolean; prefetched: boolean; used: boolean }
  const cache = new Map<string, Entry>()
  const scanned = new Set<string>()
  const slots = new Slots()
  const stats: PrefetchStats = { started: 0, used: 0 }
  let fetchedBytes = 0
  let finished = false
  const finish = () => {
    finished = true
    cache.clear()
    scanned.clear()
  }
  signal.addEventListener('abort', finish, { once: true })

  const target = (path: string): Target => {
    const decline = (got: Got): Target => ({ kind: 'decline', got })
    // A URL (https://, omniverse://, file://…) names something outside the drive: rosetta goes without it.
    if (SCHEME.test(path)) return decline({ outcome: 'url' })
    const clean = path.replace(/\\/g, '/').replace(/^\/+/, '')
    if (!clean || clean.split('/').some((s) => s === '..' || s === '.')) return decline({ outcome: 'outside' })
    if (!files.drive) return decline({ outcome: 'missing' })
    return { kind: 'drive', path: `/${clean}` }
  }

  const fromDrive = async (path: string): Promise<Got> => {
    let node: Awaited<ReturnType<DriveFiles['resolvePath']>>
    try {
      node = await files.drive!.resolvePath(path, signal)
    } catch (e) {
      if (signal.aborted) throw e
      return { outcome: 'missing', source: 'drive' }
    }
    if (node.kind !== 'file') return { outcome: 'folder', source: 'drive' }
    // A file that can't be fetched now (403, 5xx, network) is missing from this open, not the end of it:
    // rosetta opens the rest (allowPartial) and reports it.
    try {
      return { bytes: await files.drive!.bytes(node.id, signal), source: 'drive' }
    } catch (e) {
      if (signal.aborted) throw e
      return { outcome: 'unavailable', source: 'drive' }
    }
  }

  /** Fetches t (in a slot), counting its bytes and reading ahead from it if it's a layer seen for the first time. */
  const load = async (t: { kind: 'drive'; path: string }, key: string, asked: string, e: { urgent: boolean }): Promise<Got> => {
    const release = await slots.acquire(e, signal)
    let got: Got
    try {
      got = await fromDrive(t.path)
    } finally {
      release()
    }
    if ('bytes' in got) {
      fetchedBytes += got.bytes.byteLength
      if (!scanned.has(key) && LAYER.test(asked.split(/[?#]/)[0]!)) {
        scanned.add(key)
        readAhead(asked, got.bytes)
      }
    }
    return got
  }

  /** The cached entry for t, or a new fetch; null once finished (nothing is cached then). */
  const fetch = (t: { kind: 'drive'; path: string }, asked: string, urgent: boolean): Entry & { got: Promise<Got> } => {
    const key = `${t.kind}:${t.path}`
    const entry = finished ? undefined : cache.get(key)
    if (entry?.got) {
      if (urgent && !entry.urgent) {
        entry.urgent = true
        slots.poke()
      }
      return entry as Entry & { got: Promise<Got> }
    }
    const e: Entry & { got: Promise<Got> } = { got: Promise.resolve<Got>({ outcome: 'unavailable' }), urgent, prefetched: !urgent && !entry, used: urgent }
    e.got = load(t, key, asked, e)
    if (!finished) cache.set(key, e)
    // Only bytes and "not there" stand: anything else is asked again next time.
    void e.got.then((got) => !('bytes' in got) && got.outcome !== 'missing' && cache.get(key) === e && cache.delete(key)).catch(() => cache.get(key) === e && cache.delete(key))
    return e
  }

  const readAhead = (layer: string, bytes: Uint8Array) => {
    let taken = 0
    for (const ref of layerAssetPaths(bytes)) {
      if (finished || signal.aborted || stats.started >= PREFETCH_MAX || taken >= PREFETCH_PER_LAYER) return
      if (opts.maxBytes !== undefined && fetchedBytes >= opts.maxBytes) return
      const asked = requestPath(layer, ref)
      if (!asked) continue
      const t = target(asked)
      if (t.kind === 'decline' || cache.has(`${t.kind}:${t.path}`)) continue
      taken++
      stats.started++
      void fetch(t, asked, false).got.catch(() => {})
    }
  }

  return {
    stats,
    /** rosetta is done composing (or gave up): stop reading ahead, drop what it never took, cache nothing more. */
    finish,
    /** rosetta's `resolve(path)`: bytes, or null with why (logged). */
    resolve: async (path: string, log?: (entry: ResolveLog) => void): Promise<Uint8Array | null> => {
      const t = target(path)
      let entry = t.kind === 'decline' ? null : fetch(t, path, true)
      if (entry && entry.prefetched && !entry.used) {
        entry.used = true
        stats.used++
      }
      const pending = entry?.got
      let got = pending ? await pending : (t as { got: Got }).got
      // A read-ahead that failed (busy, 5xx, network) doesn't answer for rosetta: ask once more, as rosetta.
      if (entry && entry.prefetched && !('bytes' in got) && got.outcome !== 'missing' && t.kind !== 'decline') {
        entry = fetch(t, path, true)
        got = await entry.got
      }
      // Handed over: the cache stops holding the bytes.
      if (entry && 'bytes' in got && cache.get(`${(t as { kind: string; path: string }).kind}:${(t as { path: string }).path}`) === entry) (entry as Entry).got = null
      if ('bytes' in got) {
        log?.({ path, outcome: 'file', source: got.source, bytes: got.bytes.byteLength })
        return got.bytes
      }
      log?.({ path, ...got })
      return null
    },
  }
}

/**
 * rosetta's `resolve(path)` over the drive, fetched lazily with the person's
 * own access (sceneFetcher). Namespace paths are drive paths (rosetta never
 * asks above the namespace root). Anything that can't be read now (missing,
 * denied, a folder, a URL of any scheme, a failed download) is declined
 * (null): rosetta reports it and opens the rest.
 */
export function sceneResolver(files: SceneFiles, signal: AbortSignal, log?: (entry: ResolveLog) => void, fetcher = sceneFetcher(files, signal)) {
  return (path: string) => fetcher.resolve(path, log)
}

/** Dependencies the open went without, for the status panel: each with its refusal, verbatim where there is one. */
export function unresolved(log: readonly ResolveLog[]): { path: string; reason: string }[] {
  const out: { path: string; reason: string }[] = []
  const seen = new Set<string>()
  for (const e of log) {
    if (e.outcome === 'file' || seen.has(e.path)) continue
    seen.add(e.path)
    out.push({ path: e.path, reason: e.code ?? e.outcome })
  }
  return out
}

/** Why a native open didn't show the model: the stage, and rosetta's code when it gave one. */
export interface NativeFailure {
  stage: 'support' | 'load' | 'open' | 'stream' | 'convert' | 'budget' | 'empty'
  code: string
  message: string
  /** rosetta's own message, verbatim (for gap reports; the viewer shows `message`). */
  detail?: string
}

/**
 * rosetta's conversion, run in the page, for a format its scene stream
 * refuses (since ec232da the stream reads every format drive opens natively,
 * Revit included; this stays as the fallback): the drive worker's own `model`
 * settings plus merged meshes, with a longer time budget since nothing else
 * waits on it.
 */
/** Tessellation for both in-page reads: the worker's viewer detail (curved Revit families at ~1/10 the triangles). */
export const NATIVE_DETAIL = 'viewer' as const

export const IN_PAGE_CONVERT = { target: 'glb', allowPartial: true, glb: { quantize: true, mergeMeshes: true }, detail: NATIVE_DETAIL } as const
export const IN_PAGE_CONVERT_MS = 180_000

/** The stream refused the format itself (not the file): convert it in the page instead. */
export function streamUnsupported(f: NativeFailure): boolean {
  return f.code === 'operation.unsupported'
}

/**
 * The layers rosetta composed without, to the end, and why in its words (`missing`, or `unreadable: <its reader's
 * message>` for a layer it was given but couldn't read): the stream summary's `missingLayers` (rosetta rc2.4; rc2.3
 * draws past them but only counts them, in its usd.partial warning), or `coverage.missing`.
 */
export function missingLayers(summary: unknown): { path: string; reason: string }[] {
  const s = summary as { missingLayers?: unknown; coverage?: { missing?: unknown } } | null
  const missing = s?.missingLayers ?? s?.coverage?.missing
  if (!Array.isArray(missing)) return []
  return missing.flatMap((m: { resolved?: unknown; reason?: unknown; detail?: unknown }) =>
    typeof m?.resolved === 'string'
      ? [{ path: m.resolved, reason: [typeof m.reason === 'string' ? m.reason : 'missing', typeof m.detail === 'string' ? m.detail.slice(0, 120) : ''].filter(Boolean).join(': ') }]
      : [],
  )
}

/** What the bar lists as not loaded: what the page couldn't fetch, then what rosetta said it went without. */
export function notLoaded(log: readonly ResolveLog[], refused: readonly { path: string; reason: string }[]): { path: string; reason: string }[] {
  const out = unresolved(log)
  const seen = new Set(out.map((m) => m.path))
  for (const m of refused) if (!seen.has(m.path)) (seen.add(m.path), out.push(m))
  return out
}

/**
 * A stream refusal after opening (rosetta can refuse a format as it starts pulling chunks) still goes to the
 * in-page conversion, as long as nothing has been drawn yet; after that, it's an ordinary failure.
 */
export function convertAfterRefusal(f: NativeFailure, drawn: boolean): boolean {
  return streamUnsupported(f) && !drawn
}

/**
 * The limits both in-page reads take (openScene, and the conversion's derive), from this device's budget, so
 * the two can't drift: placed triangles (each repeat counted) stop a read at the device's triangle budget in
 * one pass, Revit projects at its element budget, and big ones get the conversion's time budget.
 */
export function nativeLimits(budget: { maxBytes: number; maxTriangles: number; maxElements: number; maxOutputBytes: number }) {
  return {
    maxSourceBytes: budget.maxBytes,
    maxOutputBytes: budget.maxOutputBytes,
    maxTriangles: budget.maxTriangles,
    maxConvertElements: budget.maxElements,
    maxConvertTriangles: budget.maxTriangles,
    maxConvertPlacedTriangles: budget.maxTriangles,
    timeBudgetMs: IN_PAGE_CONVERT_MS,
  }
}

/** USD's own look for surfaces with no material (Hydra's fallback); glTF's for the rest (Revit, glTF). */
export function unboundMaterialFor(name: string): 'usd' | 'gltf' {
  return /\.(usd|usda|usdc|usdz)$/i.test(name) ? 'usd' : 'gltf'
}

export interface Coverage {
  included: number
  refused: number
  missing: number
}

/**
 * A Revit read's coverage (the conversion's report, or the stream's summary chunk), and the bar's notice when
 * elements are actually left out (rosetta marks every Revit project partial).
 */
export function coverageOf(report: { partial?: boolean; coverage?: { summary?: Partial<Coverage> } } | null | undefined): { coverage?: Coverage; notice: string | null } {
  const c = report?.coverage?.summary
  const coverage = c && typeof c.included === 'number' ? { included: c.included, refused: c.refused ?? 0, missing: c.missing ?? 0 } : undefined
  if (!report?.partial) return { coverage, notice: null }
  if (!coverage) return { coverage, notice: 'Some elements aren’t shown' }
  const all = coverage.included + coverage.refused + coverage.missing
  const n = (x: number) => x.toLocaleString('en-AU')
  return { coverage, notice: all > coverage.included ? `${n(coverage.included)} of ${n(all)} elements shown` : null }
}

/** Can this browser run rosetta at all? (WebAssembly and module Web Workers.) */
export function nativeSupport(g: { WebAssembly?: unknown; Worker?: unknown } = globalThis as never): NativeFailure | null {
  if (typeof g.WebAssembly !== 'object' || !g.WebAssembly) return { stage: 'support', code: 'browser.no_wasm', message: 'This browser can’t run WebAssembly.' }
  if (typeof g.Worker !== 'function') return { stage: 'support', code: 'browser.no_worker', message: 'This browser can’t run Web Workers.' }
  return null
}

/** A failure from rosetta (RosettaError has `code`; a trap or a JS error doesn't). */
export function nativeFailure(stage: NativeFailure['stage'], e: unknown): NativeFailure {
  const err = e as { code?: unknown; error?: { code?: string; backendCode?: string; message?: string; detail?: { limit?: string } }; message?: unknown; name?: string }
  const code = typeof err?.code === 'string' ? err.code : err?.name === 'RosettaTrap' ? 'internal.trap' : 'js.error'
  const raw = err?.error?.message ?? (typeof err?.message === 'string' ? err.message : String(e))
  // A geometry-free stage (rosetta-rc2 refuses it under drive's limits): nothing to draw, as the viewer's own check says.
  if (err?.error?.backendCode === 'scene.empty') return { stage: 'empty', code: 'scene.empty', message: 'The in-browser reader found nothing to draw in it.', detail: raw }
  if (code === 'limit.exceeded') return { stage: 'budget', code, message: `It’s over this device’s budget (${err.error?.detail?.limit ?? 'limit'}).`, detail: raw }
  return { stage, code, message: describe(code, raw), detail: raw }
}

function describe(code: string, raw: string): string {
  switch (code) {
    case 'source.unsupported':
    case 'operation.unsupported':
      return 'The in-browser reader doesn’t support this file’s content yet.'
    case 'source.corrupt':
      return 'The in-browser reader found this file damaged.'
    case 'source.too_large':
      return 'It’s too big to open in the browser.'
    case 'source.unrecognized':
      return 'The in-browser reader didn’t recognise this file.'
    case 'source.unavailable':
      return 'The in-browser reader couldn’t fetch part of this file.'
    default:
      return `The in-browser reader stopped: ${raw.slice(0, 160)}`
  }
}
