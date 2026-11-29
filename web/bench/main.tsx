// The 3D viewer bench: drive's own ModelViewer on static files, for timings on
// real GPUs without a drive (scripts/viewer-bench.mjs packs it with a corpus).
// It opens each case in cases.json one after another and resolves
// window.ready with the runs: open, first paint, complete, MDL, fps while
// orbiting, peak memory, and whether it opened natively or fell back.
import '../src/styles/tokens.css'
import '../src/styles/app.css'
import { createRoot } from 'react-dom/client'
import ModelViewer, { type ModelSource } from '../src/components/ModelViewer'
import type { ViewerRun } from '../src/lib/viewer'

interface Case {
  label: string
  /** Path under corpus/, the stage's namespace path too. */
  entry: string
  bytes: number
  /** A GLB to open as glTF instead (the worker's copy, for comparison). */
  gltf?: boolean
}

declare global {
  interface Window {
    __driveViewer?: { runs: ViewerRun[]; orbit?: (ms: number) => Promise<number> }
    ready: Promise<unknown>
  }
}

const corpus = new URL('./corpus/', location.href)
const params = new URLSearchParams(location.search)
// ?noframes=1: as in an occluded window or a background tab, animation frames never fire. Opening must still
// reach completeMs (only drawing waits for frames); the runs then have no first paint and no fps.
const noFrames = params.has('noframes')
if (noFrames) window.requestAnimationFrame = () => 0
const fetchBytes = async (path: string) => {
  const r = await fetch(new URL(path.split('/').map(encodeURIComponent).join('/'), corpus))
  if (!r.ok) throw new Error(`${r.status}`)
  return new Uint8Array(await r.arrayBuffer())
}

function source(c: Case): ModelSource {
  const url = async () => new URL(c.entry.split('/').map(encodeURIComponent).join('/'), corpus).href
  if (c.gltf) return { name: c.entry.split('/').pop()!, bytes: c.bytes, resolve: url }
  return {
    name: c.entry.split('/').pop()!,
    bytes: c.bytes,
    native: {
      url,
      sourcePath: async () => c.entry,
      files: async () => ({
        space: 'drive',
        drive: {
          resolvePath: async (path) => {
            const r = await fetch(new URL(path.replace(/^\//, '').split('/').map(encodeURIComponent).join('/'), corpus), { method: 'HEAD' })
            if (!r.ok) throw new Error(`${r.status}`)
            return { id: path.replace(/^\//, ''), kind: 'file' }
          },
          bytes: (id) => fetchBytes(id),
        },
      }),
    },
  }
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))
const memory = () => (performance as unknown as { memory?: { usedJSHeapSize: number } }).memory?.usedJSHeapSize ?? 0

async function main() {
  const cases: Case[] = await (await fetch(new URL('cases.json', corpus))).json()
  const only = params.get('only')
  const gpu = (navigator as unknown as { gpu?: { requestAdapter(): Promise<{ info?: Record<string, string> } | null> } }).gpu
  const adapter = await gpu?.requestAdapter().catch(() => null)
  const out = { userAgent: navigator.userAgent, adapter: adapter?.info ? { ...adapter.info } : null, noFrames, results: [] as unknown[] }
  const host = document.getElementById('root')!
  for (const c of cases.filter((c) => !only || only.split(',').includes(c.label))) {
    const el = document.createElement('div')
    el.style.cssText = 'width:1280px;height:800px;position:relative'
    host.replaceChildren(el)
    const root = createRoot(el)
    const index = window.__driveViewer?.runs.length ?? 0
    let peak = memory()
    const sampler = setInterval(() => (peak = Math.max(peak, memory())), 100)
    root.render(<ModelViewer key={c.label} model={source(c)} picture={null} />)
    const until = performance.now() + 600_000
    let run: ViewerRun | undefined
    let fps: number | null = null
    while (performance.now() < until) {
      ;(el.querySelector('button.btn-primary') as HTMLButtonElement | null)?.click() // "View in 3D" for big files
      run = window.__driveViewer?.runs[index]
      const refused = el.querySelector('.viewer-gate-card')?.textContent ?? ''
      if (!run && /Too big/.test(refused)) break
      // Done: failed; or shown, and (a streamed open) its MDL materials settled too.
      if (run && (run.path === 'failed' || (run.completeMs !== undefined && (run.path !== 'native' || run.nativeMode === 'convert' || run.mdl)))) break
      await sleep(250)
    }
    if (run && run.path !== 'failed' && !noFrames) fps = (await window.__driveViewer?.orbit?.(3000)) ?? null
    clearInterval(sampler)
    out.results.push({ label: c.label, gltf: !!c.gltf, refused: run ? undefined : el.textContent?.slice(0, 200), fps, peakHeapMB: Math.round(peak / 2 ** 20), run: run && { ...run, resolved: run.resolved?.length } })
    root.unmount()
    await sleep(500)
  }
  return out
}

window.ready = main()
