// Generated folders and files (transforms): made on demand from an item's
// sources, read-only, never stored as nodes. Listings carry `generated` with
// the state; the stream's `transform.run` events move it on (not built →
// generating, with progress → ready or failed) and are patched into the cached
// rows in place, so nothing refetches a listing while a build runs.
import type { QueryClient } from '@tanstack/react-query'
import { api, downloadUrl as downloadHref, errorMessage } from '../api/client'
import type { DriveNode, Generated, GeneratedProgress, GeneratedState, TransformRunEvent } from '../api/types'
import { dismiss, toast, updateToast } from '../components/Toast'
import { formatBytes, formatBytesRough } from './format'

export type GeneratedNode = DriveNode & { generated: Generated }

export function isGenerated(n: Pick<DriveNode, 'generated'> | null | undefined): n is GeneratedNode {
  return !!n?.generated
}

/**
 * A generated folder whose rule keeps what you send (docs/transforms.md §
 * Write-backs): you may add files there as suggested changes. They go for
 * processing; the files shown stay the generated ones. Rules that only record
 * a try (`signal`) or refuse keep the read-only folder as it always was.
 */
export function takesChanges(n: Pick<DriveNode, 'kind' | 'generated'> | null | undefined): boolean {
  return n?.kind === 'folder' && n.generated?.write_back === 'capture'
}

export const SUGGEST_NOTE = 'Files you add here are sent for processing as suggested changes. The files shown stay the generated ones.'

/** Files dropped into a generated folder that takes changes: only files at the top go (it has no folders of yours). */
export function suggestedFiles<T extends { dirs: readonly string[] }>(files: readonly T[]): { send: T[]; skipped: number } {
  const send = files.filter((f) => f.dirs.length === 0)
  return { send, skipped: files.length - send.length }
}

/** The toast when files go to a generated folder as suggested changes. */
export function suggestedToast(sent: number, skipped: number, folder: string): string {
  const what = sent === 1 ? 'a suggested change' : `${sent} suggested changes`
  const head = sent ? `Sending ${what} to ${folder} for processing. The files shown here stay the generated ones.` : ''
  const tail = skipped ? `${skipped === 1 ? 'One file' : `${skipped} files`} in folders ${skipped === 1 ? 'wasn’t' : 'weren’t'} sent: add files, not folders.` : ''
  return [head, tail].filter(Boolean).join(' ')
}

/** Plain words for an operation id; anything we don't know is "Working". */
const STEP_NAME: Record<string, string> = {
  'magick.resize': 'Resizing',
  'magick.convert': 'Converting',
  'magick.negate': 'Inverting',
  'magick.grayscale': 'Making greyscale',
  'rosetta.convert': 'Converting model',
  'rosetta.material_export': 'Exporting textures',
  'rosetta.material_files': 'Listing textures',
}

export function stepName(op: string | undefined): string {
  return (op && STEP_NAME[op]) || 'Working'
}

export const STATE_LABEL: Record<GeneratedState, string> = {
  built: 'Ready',
  not_built: 'Made when opened',
  building: 'Generating…',
  failed: 'Couldn’t be generated',
}

/**
 * A file whose last try failed, once the back-off is over: it is "not built"
 * again (opening it tries again) but still says what happened, quietly.
 */
export const FAILED_BEFORE = 'Couldn’t be generated last time · opens will try again'

export function failedBefore(g: Pick<Generated, 'state' | 'last_failed_at'>): boolean {
  return g.state === 'not_built' && !!g.last_failed_at
}

/** What the state says in a tooltip: a failure names its step. */
export function stateTitle(g: Pick<Generated, 'state' | 'error_step' | 'progress' | 'last_error_step' | 'last_failed_at'>): string {
  if (failedBefore(g)) return g.last_error_step ? `Couldn’t be generated last time (${stepName(g.last_error_step).toLowerCase()} failed) · opens will try again` : FAILED_BEFORE
  if (g.state === 'failed') return g.error_step ? `${STATE_LABEL.failed}: ${stepName(g.error_step).toLowerCase()} failed` : STATE_LABEL.failed
  if (g.state === 'building' && g.progress) return `Generating · ${progressText(g.progress)}`
  return STATE_LABEL[g.state]
}

/**
 * How far along a run is, 0–1: the finished steps plus the running step's own
 * percentage when its provider reports one. Null when nothing is counted (an
 * indeterminate bar).
 */
export function progressFraction(p: GeneratedProgress | undefined): number | null {
  if (!p || !(p.steps > 0) || !(p.step > 0)) return null
  const within = typeof p.percent === 'number' ? Math.min(100, Math.max(0, p.percent)) / 100 : 0
  return Math.min(1, Math.max(0, (p.step - 1 + within) / p.steps))
}

/** "Step 2 of 3 · Resizing"; one step is just its name (and percentage). */
export function progressText(p: GeneratedProgress | undefined): string {
  if (!p) return STATE_LABEL.building
  const parts: string[] = []
  if (p.steps > 1 && p.step > 0) parts.push(`Step ${p.step} of ${p.steps}`)
  parts.push(stepName(p.label))
  if (typeof p.percent === 'number') parts.push(`${Math.round(Math.min(100, Math.max(0, p.percent)))}%`)
  return parts.join(' · ')
}

/**
 * The few words a row says after the name while a file isn't ready: "Made
 * when opened", "Generating · step 2 of 3", "Couldn’t be generated". A ready
 * file says nothing (null). The step's name is for the tooltip.
 */
export function rowStateText(g: Pick<Generated, 'state' | 'progress' | 'last_failed_at'>): string | null {
  if (g.state === 'built') return null
  if (failedBefore(g)) return FAILED_BEFORE
  if (g.state !== 'building') return STATE_LABEL[g.state]
  const p = g.progress
  if (p && p.steps > 1 && p.step > 0) return `Generating · step ${p.step} of ${p.steps}`
  if (p && typeof p.percent === 'number') return `Generating · ${Math.round(Math.min(100, Math.max(0, p.percent)))}%`
  return STATE_LABEL.building
}

/** A size; an estimate (not built yet) is marked "~" and kept to two significant figures. */
export function generatedSize(n: Pick<DriveNode, 'kind' | 'size' | 'generated'>): string {
  if (n.kind !== 'file') return '—'
  return n.generated && !n.generated.size_exact ? `~${formatBytesRough(n.size)}` : formatBytes(n.size)
}

/** "2.4 s", "850 ms", "3 min 5 s". */
export function formatBuildTime(ms: number | undefined): string {
  if (ms === undefined || !Number.isFinite(ms) || ms < 0) return ''
  if (ms < 1000) return `${Math.round(ms)} ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1).replace(/\.0$/, '')} s`
  const m = Math.floor(ms / 60_000)
  const s = Math.round((ms % 60_000) / 1000)
  return s ? `${m} min ${s} s` : `${m} min`
}

/** A generated folder's files by state: "1 ready, 2 made when opened". */
export function stateCounts(nodes: readonly DriveNode[]): string {
  const order: GeneratedState[] = ['built', 'building', 'not_built', 'failed']
  const words: Record<GeneratedState, string> = { built: 'ready', building: 'generating', not_built: 'made when opened', failed: 'couldn’t be generated' }
  const n = new Map<GeneratedState, number>()
  for (const x of nodes) if (x.kind === 'file' && x.generated) n.set(x.generated.state, (n.get(x.generated.state) ?? 0) + 1)
  return order
    .filter((s) => n.get(s))
    .map((s) => `${n.get(s)!.toLocaleString('en-US')} ${words[s]}`)
    .join(', ')
}

/** The run to retry: the last one recorded, else the one last seen running. */
export function retryRunId(g: Generated): string | undefined {
  return g.run_id ?? g.progress?.run_id
}

function sameEntry(g: Generated, e: Pick<TransformRunEvent, 'item_id' | 'binding_id' | 'path'>) {
  return g.item_id === e.item_id && g.binding_id === e.binding_id && g.path === e.path
}

/** One cached node moved on by an event; the same object when it isn't the one. */
function patchNode(n: DriveNode, e: TransformRunEvent): DriveNode {
  const g = n.generated
  if (!g || n.kind !== 'file' || !sameEntry(g, e)) return n
  const next: Generated = {
    ...g,
    state: e.state,
    built: e.state === 'built',
    size_exact: e.state === 'built' && (e.size !== undefined || g.size_exact),
    progress: e.state === 'building' ? e.progress : undefined,
    error_step: e.state === 'failed' ? e.error_step : undefined,
    error: e.state === 'failed' ? e.error : undefined,
    run_id: e.run_id ?? e.progress?.run_id,
    // A live event supersedes what happened last time.
    last_error_step: undefined,
    last_error: undefined,
    last_failed_at: undefined,
  }
  return { ...n, size: e.size ?? n.size, generated: next }
}

function patchList(items: unknown, e: TransformRunEvent): unknown {
  if (!Array.isArray(items)) return items
  let changed = false
  const out = items.map((n) => {
    if (!n || typeof n !== 'object' || !('generated' in n)) return n
    const p = patchNode(n as DriveNode, e)
    if (p !== n) changed = true
    return p
  })
  return changed ? out : items
}

/**
 * Patches every cached copy of the entry: listings (paged or not), search
 * results and the node itself. Shapes it doesn't know are left alone, and a
 * cache it doesn't change keeps its object (no re-render, no refetch).
 */
function patchData(d: unknown, e: TransformRunEvent): unknown {
  if (!d || typeof d !== 'object') return d
  const o = d as Record<string, unknown>
  if (Array.isArray(o.pages)) {
    let changed = false
    const pages = o.pages.map((p) => {
      if (!p || typeof p !== 'object' || !Array.isArray((p as { items?: unknown }).items)) return p
      const items = patchList((p as { items: unknown[] }).items, e)
      if (items === (p as { items: unknown }).items) return p
      changed = true
      return { ...(p as object), items }
    })
    return changed ? { ...o, pages } : d
  }
  if (Array.isArray(o.items)) {
    const items = patchList(o.items, e)
    return items === o.items ? d : { ...o, items }
  }
  if (o.node && typeof o.node === 'object' && 'generated' in (o.node as object)) {
    const node = patchNode(o.node as DriveNode, e)
    return node === o.node ? d : { ...o, node }
  }
  return d
}

export function applyTransformRun(qc: QueryClient, e: TransformRunEvent) {
  for (const q of qc.getQueryCache().getAll()) {
    const before = q.state.data
    if (before === undefined) continue
    const after = patchData(before, e)
    if (after !== before) qc.setQueryData(q.queryKey, after)
  }
}

type Listener = (e: TransformRunEvent) => void
const listeners = new Set<Listener>()

/** Hear every `transform.run` event (a download waiting for its file). */
export function onTransformRun(l: Listener): () => void {
  listeners.add(l)
  return () => void listeners.delete(l)
}

/** The stream's handler: patch the caches, then tell whoever is waiting. */
export function createTransformHandler(qc: QueryClient) {
  return (e: TransformRunEvent) => {
    applyTransformRun(qc, e)
    for (const l of [...listeners]) l(e)
  }
}

/** Shown at once after asking for a build, before the stream says more. */
export function markBuilding(qc: QueryClient, g: Pick<Generated, 'item_id' | 'binding_id' | 'path'>) {
  applyTransformRun(qc, { item_id: g.item_id, binding_id: g.binding_id, path: g.path, state: 'building' })
}

/**
 * "Download" on a file not built yet: start it, say how far it has got in a
 * toast that can be cancelled, and download once the stream says it's ready.
 * Cancelling stops the wait here only; the build carries on for the next reader.
 */
export function downloadWhenGenerated(qc: QueryClient, n: GeneratedNode, start: (url: string) => void): () => void {
  const g = n.generated
  let done = false
  const line = (p?: GeneratedProgress) => `Generating “${n.name}” · ${p ? progressText(p) : 'waiting to start'}`
  const stop = () => {
    if (done) return
    done = true
    off()
    dismiss(id)
  }
  const id = toast(line(g.state === 'building' ? g.progress : undefined), {
    durationMs: 0,
    progress: progressFraction(g.state === 'building' ? g.progress : undefined),
    action: { label: 'Cancel', onClick: () => stop() },
    onDismiss: () => stop(),
  })
  const off = onTransformRun((e) => {
    if (done || !sameEntry(g, e)) return
    if (e.state === 'building') updateToast(id, { message: line(e.progress), progress: progressFraction(e.progress) })
    else if (e.state === 'built') {
      stop()
      start(downloadHref(n.id))
    } else if (e.state === 'failed') {
      stop()
      toast(`Couldn’t generate “${n.name}”${e.error_step ? `: ${stepName(e.error_step).toLowerCase()} failed` : ''}.`, { tone: 'danger' })
    }
  })
  if (g.state !== 'building') {
    markBuilding(qc, g)
    api.buildGenerated(g.item_id, g.path).catch((err) => {
      if (done) return
      stop()
      toast(`Couldn’t generate “${n.name}”. ${errorMessage(err)}`, { tone: 'danger' })
    })
  }
  return stop
}
