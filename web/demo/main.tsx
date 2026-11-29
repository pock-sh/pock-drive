// The 3D viewer demo: drive's own ModelViewer on a local machine, no drive and
// no backend (scripts/viewer-demo.mjs packs it). Pick a bundled public case,
// or drop a USD/Revit file or folder from the disk: it opens natively in the
// page (rosetta in a Web Worker, WebGPU, live MDL, the Render toggle) and
// nothing leaves the browser. The panel shows how it opened, the timings and
// any refusal in rosetta's own words.
import '../src/styles/tokens.css'
import '../src/styles/app.css'
import { useEffect, useState, type DragEvent } from 'react'
import { createRoot } from 'react-dom/client'
import ModelViewer, { type ModelSource } from '../src/components/ModelViewer'
import { formatCount, formatMB, type ViewerRun } from '../src/lib/viewer'

interface Case {
  label: string
  entry: string
  bytes: number
}

/** What's open: a bundled case, or files from the disk by namespace path. */
type Opened = { key: string; title: string; entry: string; bytes: number; local?: boolean; read: (path: string) => Promise<Uint8Array | null>; url: () => Promise<string> }

const OPENABLE = /\.(usd|usda|usdc|usdz|rvt|rfa|glb|gltf)$/i
const corpus = new URL('./corpus/', location.href)
const enc = (p: string) => p.split('/').map(encodeURIComponent).join('/')

function bundled(c: Case): Opened {
  const read = async (path: string) => {
    const r = await fetch(new URL(enc(path), corpus))
    return r.ok ? new Uint8Array(await r.arrayBuffer()) : null
  }
  return { key: c.label, title: c.label, entry: c.entry, bytes: c.bytes, read, url: async () => new URL(enc(c.entry), corpus).href }
}

function local(files: Map<string, File>, entry: string): Opened {
  const file = files.get(entry)!
  const read = async (path: string) => {
    const f = files.get(path)
    return f ? new Uint8Array(await f.arrayBuffer()) : null
  }
  let url: string | null = null
  return { key: `local:${entry}:${file.size}:${file.lastModified}`, title: entry, entry, bytes: file.size, local: true, read, url: async () => (url ??= URL.createObjectURL(file)) }
}

function source(o: Opened): ModelSource {
  const name = o.entry.split('/').pop()!
  if (/\.(glb|gltf)$/i.test(name)) return { name, bytes: o.bytes, local: o.local, resolve: o.url }
  return {
    name,
    bytes: o.bytes,
    local: o.local,
    native: {
      url: o.url,
      sourcePath: async () => o.entry,
      files: async () => ({
        space: 'drive',
        drive: {
          // The dropped files (or the bundle) stand in for the drive: same paths, nothing fetched elsewhere.
          resolvePath: async (path) => {
            const p = path.replace(/^\//, '')
            if (!(await o.read(p))) throw new Error('404')
            return { id: p, kind: 'file' }
          },
          bytes: async (id) => (await o.read(id)) ?? Promise.reject(new Error('404')),
        },
      }),
    },
  }
}

/** Files from a drop, with their folder paths (a dropped folder keeps its tree, so a USD layer finds its neighbours). */
async function dropped(e: DragEvent): Promise<Map<string, File>> {
  const out = new Map<string, File>()
  const walk = async (entry: FileSystemEntry, prefix: string): Promise<void> => {
    if (entry.isFile) {
      const f = await new Promise<File>((ok, fail) => (entry as FileSystemFileEntry).file(ok, fail))
      out.set(prefix + entry.name, f)
    } else if (entry.isDirectory) {
      const reader = (entry as FileSystemDirectoryEntry).createReader()
      for (;;) {
        const batch = await new Promise<FileSystemEntry[]>((ok, fail) => reader.readEntries(ok, fail))
        if (!batch.length) break
        for (const child of batch) await walk(child, `${prefix}${entry.name}/`)
      }
    }
  }
  const entries = [...e.dataTransfer.items].map((i) => i.webkitGetAsEntry()).filter((x): x is FileSystemEntry => !!x)
  for (const entry of entries) await walk(entry, '')
  return out
}

function Demo() {
  const [cases, setCases] = useState<Case[]>([])
  const [files, setFiles] = useState<Map<string, File> | null>(null)
  const [opened, setOpened] = useState<Opened | null>(null)
  const [run, setRun] = useState<ViewerRun | null>(null)
  const [over, setOver] = useState(false)

  useEffect(() => {
    void fetch(new URL('cases.json', corpus))
      .then((r) => r.json())
      .then((cs: Case[]) => {
        setCases(cs)
        const first = cs.find((c) => c.label === 'mdltest') ?? cs[0]
        if (first) setOpened(bundled(first))
      })
  }, [])

  // The viewer records each opening on window.__driveViewer; show the latest, live.
  useEffect(() => {
    const t = setInterval(() => {
      const runs = (window as unknown as { __driveViewer?: { runs: ViewerRun[] } }).__driveViewer?.runs
      const last = runs?.[runs.length - 1]
      setRun(last ? { ...last } : null)
    }, 500)
    return () => clearInterval(t)
  }, [])

  const openFiles = (map: Map<string, File>) => {
    const entries = [...map.keys()].filter((p) => OPENABLE.test(p)).sort((a, b) => a.split('/').length - b.split('/').length || a.localeCompare(b))
    if (!entries.length) return
    setFiles(map)
    setOpened(local(map, entries[0]!))
  }
  const localEntries = files ? [...files.keys()].filter((p) => OPENABLE.test(p)).sort() : []

  return (
    <div
      style={{ display: 'grid', gridTemplateColumns: 'minmax(0, 1fr) 320px', gap: 12, height: '100vh', padding: 12, boxSizing: 'border-box', background: 'var(--sheet-2)', color: 'var(--ink)', fontFamily: 'system-ui, sans-serif', fontSize: 13 }}
      onDragOver={(e) => (e.preventDefault(), setOver(true))}
      onDragLeave={() => setOver(false)}
      onDrop={(e) => {
        e.preventDefault()
        setOver(false)
        void dropped(e).then(openFiles)
      }}
    >
      <main className="preview preview-model is-large" style={{ position: 'relative', minHeight: 0, outline: over ? '2px dashed var(--accent)' : undefined }}>
        {opened && <ModelViewer key={opened.key} model={source(opened)} picture={null} />}
      </main>
      <aside style={{ display: 'flex', flexDirection: 'column', gap: 12, overflow: 'auto' }}>
        <section>
          <h1 style={{ fontSize: 15, margin: '0 0 8px' }}>Pock viewer demo</h1>
          <p style={{ margin: 0, color: 'var(--ink-2)' }}>
            Everything runs in this page: rosetta reads the file in a Web Worker, three draws it with WebGPU, MDL materials compile live. Nothing is uploaded.
          </p>
        </section>
        <label style={{ display: 'grid', gap: 4 }}>
          <span>Bundled cases</span>
          <select value={opened && !opened.key.startsWith('local:') ? opened.key : ''} onChange={(e) => (setFiles(null), setOpened(bundled(cases.find((c) => c.label === e.target.value)!)))}>
            <option value="" disabled>
              Choose…
            </option>
            {cases.map((c) => (
              <option key={c.label} value={c.label}>
                {c.label === 'mdltest' ? 'mdltest (MDL materials)' : c.label} · {c.bytes < 1024 * 1024 ? `${Math.max(1, Math.round(c.bytes / 1024))} KB` : formatMB(c.bytes)}
              </option>
            ))}
          </select>
        </label>
        <section style={{ display: 'grid', gap: 6 }}>
          <span>Your files (stay on this machine)</span>
          <input type="file" accept=".usd,.usda,.usdc,.usdz,.rvt,.rfa,.glb,.gltf" onChange={(e) => e.target.files?.[0] && openFiles(new Map([[e.target.files[0].name, e.target.files[0]]]))} />
          <span style={{ color: 'var(--ink-3)' }}>Or drop a file, or a folder (a USD layer with what it refers to), anywhere on the page.</span>
          {localEntries.length > 1 && (
            <select value={opened?.entry ?? ''} onChange={(e) => files && setOpened(local(files, e.target.value))}>
              {localEntries.map((p) => (
                <option key={p} value={p}>
                  {p}
                </option>
              ))}
            </select>
          )}
        </section>
        <Status run={run} />
      </aside>
    </div>
  )
}

function Status({ run }: { run: ViewerRun | null }) {
  if (!run) return null
  const s = (ms?: number) => (ms === undefined ? '…' : `${(ms / 1000).toFixed(1)} s`)
  const rows: [string, string][] = [
    ['Opened', run.path === 'native' ? `natively (${run.nativeMode === 'convert' ? 'converted in the page' : 'streamed'})` : run.path],
    ['Renderer', run.backend === 'webgpu' ? 'WebGPU' : run.backend === 'webgl2' ? 'WebGL 2 (no WebGPU)' : '…'],
    ['Read', s(run.openMs)],
    ['First frame', s(run.firstPaintMs)],
    ['Complete', s(run.completeMs)],
    ['Triangles', run.triangles ? formatCount(run.triangles) : '…'],
  ]
  if (run.peakWasmBytes) rows.push(['Reader memory', formatMB(run.peakWasmBytes)])
  if (run.resolved?.length) rows.push(['Referenced files', `${run.resolved.filter((r) => r.outcome === 'file').length} read, ${run.resolved.filter((r) => r.outcome !== 'file').length} missing`])
  if (run.coverage) rows.push(['Revit elements', `${formatCount(run.coverage.included)} shown, ${formatCount(run.coverage.refused)} refused, ${formatCount(run.coverage.missing)} over budget`])
  if (run.mdl) rows.push(['MDL', run.mdl.materials ? `${run.mdl.compiled} of ${run.mdl.materials} compiled${run.mdl.failed ? `, ${run.mdl.failed} kept approximate` : ''}${run.mdl.texturedMs !== undefined ? `, textured at ${s((run.mdl.startMs ?? 0) + run.mdl.texturedMs)}` : ''}` : 'none in this file'])
  if (run.render) rows.push(['Render', run.render.setupMs < 0 ? 'not available' : `setup ${s(run.render.setupMs)}${run.render.spp !== undefined ? `, ${run.render.spp} samples in ${s(run.render.convergeMs)}` : ''}`])
  return (
    <section style={{ display: 'grid', gap: 6 }}>
      <table style={{ borderCollapse: 'collapse' }}>
        <tbody>
          {rows.map(([k, v]) => (
            <tr key={k}>
              <td style={{ color: 'var(--ink-2)', padding: '2px 8px 2px 0', verticalAlign: 'top', whiteSpace: 'nowrap' }}>{k}</td>
              <td style={{ fontVariantNumeric: 'tabular-nums' }}>{v}</td>
            </tr>
          ))}
        </tbody>
      </table>
      {run.failure && (
        <div style={{ padding: 8, borderRadius: 6, background: 'var(--sheet)', boxShadow: 'inset 0 0 0 1px var(--rule)' }}>
          <strong>{run.path === 'fallback' ? 'Fell back' : 'Not opened natively'}</strong> at {run.failure.stage}: <code>{run.failure.code}</code>
          <pre style={{ whiteSpace: 'pre-wrap', margin: '6px 0 0', fontSize: 12 }}>{run.failure.detail ?? run.failure.message}</pre>
        </div>
      )}
      <span style={{ color: 'var(--ink-3)' }}>Element selection isn’t in drive’s viewer yet.</span>
    </section>
  )
}

createRoot(document.getElementById('root')!).render(<Demo />)
