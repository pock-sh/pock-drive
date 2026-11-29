// Generated files in the real app, without a backend (dev only): `npm run
// dev`, then open /demo/generated/. The whole app runs (sidebar, top bar,
// folder page, list, grid, details panel, preview) against a fake API answered
// at the fetch layer, and a fake live stream. The fixture is an item folder,
// "Harbourside chair", with a real `source/` and two generated folders:
// `preview/` (a file in every state) and `glb/`. The floating dev bar switches
// the theme and sends slow fake runs through the app's own stream handler, a
// step every 1.2 s, so the bar can be watched. Nothing here ships: the build
// only takes index.html.
import '@fontsource-variable/hanken-grotesk/wght.css'
import '@fontsource-variable/lora/wght.css'
import '@fontsource-variable/lora/wght-italic.css'
import '../../src/styles/tokens.css'
import '../../src/styles/app.css'
import '../../src/styles/governance.css'
import '../../src/styles/sharing.css'
import { useState } from 'react'
import { createRoot } from 'react-dom/client'
import { App, makeQueryClient } from '../../src/App'
import type { DriveNode, Generated, GeneratedProgress, NodeWithPath, TransformRunEvent } from '../../src/api/types'
import { downloadWhenGenerated, isGenerated } from '../../src/lib/generated'
import { applyTheme, readTheme, type ThemePref } from '../../src/lib/theme'

const NOW = new Date().toISOString()
const HOUR_AGO = new Date(Date.now() - 3_600_000).toISOString()
const ADA = { id: 'u1', name: 'Ada Lovelace' }
const MB = 1_048_576

interface Fixture {
  node: DriveNode
  /** Names from the drive root down to (not including) the node. */
  above: { id: string; name: string }[]
}
const nodes = new Map<string, Fixture>()

function add(id: string, name: string, kind: 'file' | 'folder', parent: string | null, extra: Partial<DriveNode> = {}): DriveNode {
  const parentFx = parent ? nodes.get(parent) : undefined
  const above = parentFx ? [...parentFx.above, { id: parentFx.node.id, name: parentFx.node.name }] : []
  const mime = kind === 'folder' ? '' : name.endsWith('.png') ? 'image/png' : name.endsWith('.jpg') ? 'image/jpeg' : name.endsWith('.glb') ? 'model/gltf-binary' : name.endsWith('.usd') ? 'model/vnd.usd' : 'text/markdown'
  const node: DriveNode = {
    id,
    parent_id: parent,
    kind,
    name,
    size: 0,
    mime,
    restricted: false,
    created_at: HOUR_AGO,
    updated_at: HOUR_AGO,
    created_by: ADA,
    updated_by: ADA,
    current_version: kind === 'file' ? { id: `v-${id}`, number: 1, size: extra.size ?? 0, created_at: HOUR_AGO, created_by: ADA } as DriveNode['current_version'] : null,
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: true, manage: false },
    uri: `${location.origin}/n/${id}`,
    thumbnail: false,
    indexed: kind === 'file' ? 'text' : 'none',
    index_state: kind === 'file' ? 'indexed' : undefined,
    trashed_at: null,
    ...extra,
  }
  nodes.set(id, { node, above })
  return node
}

const READ_ONLY = { read: true, upload: false, write: false, delete: false, share: false, manage: false }
const RULE = { binding_name: 'Texture previews', labels: { size: '512 px', format: 'JPEG' } }

function gen(id: string, name: string, kind: 'file' | 'folder', parent: string, g: Partial<Generated> & { binding_id: string; path: string }, size = 0): DriveNode {
  return add(id, name, kind, parent, {
    size,
    role: 'viewer',
    can: READ_ONLY,
    current_version: null,
    created_by: null,
    updated_by: null,
    indexed: 'none',
    index_state: undefined,
    updated_at: g.built_at ?? HOUR_AGO,
    generated: { item_id: 'item', built: false, size_exact: false, state: 'not_built', ...g },
  } as Partial<DriveNode>)
}

add('root', 'Drive', 'folder', null)
add('projects', 'Projects', 'folder', 'root')
add('item', 'Harbourside chair', 'folder', 'projects')
add('source', 'source', 'folder', 'item')
add('notes', 'notes.md', 'file', 'item', { size: 4_200 })
const SRC = ['albedo', 'normal', 'roughness', 'metallic', 'height', 'ao', 'emissive']
SRC.forEach((s, i) => add(`src-${s}`, `${s}.png`, 'file', 'source', { size: Math.round((3.1 + i * 0.6) * MB) }))
add('src-usd', 'chair.usd', 'file', 'source', { size: 18 * MB })

gen('preview', 'preview', 'folder', 'item', { binding_id: 'b-preview', path: 'preview', ...RULE, sources: [{ id: 'source', name: 'source' }] })
gen('glb', 'glb', 'folder', 'item', { binding_id: 'b-glb', path: 'glb', binding_name: 'Web model', sources: [{ id: 'src-usd', name: 'chair.usd' }] })
const file = (s: string, g: Partial<Generated>, size = 1.2 * MB) =>
  gen(`p-${s}`, `${s}.jpg`, 'file', 'preview', { binding_id: 'b-preview', path: `preview/${s}.jpg`, ...RULE, can_retry: true, sources: [{ id: `src-${s}`, name: `${s}.png` }], ...g }, Math.round(size))
file('albedo', { state: 'built', built: true, size_exact: true, built_at: HOUR_AGO, build_ms: 2400, result_key: 'r-albedo' }, 0.41 * MB)
nodes.get('p-albedo')!.node.thumbnail = true
file('normal', {})
file('roughness', { state: 'building', progress: { run_id: 'run-1', step: 2, steps: 3, label: 'magick.resize' } })
file('metallic', { state: 'building' })
file('height', { state: 'failed', error_step: 'magick.resize', error: 'convert: no decode delegate for this image format `EXR`', run_id: 'run-9' })
file('ao', {})
file('emissive', { state: 'built', built: true, size_exact: true, built_at: HOUR_AGO, build_ms: 1800, result_key: 'r-emissive' }, 0.22 * MB)
nodes.get('p-emissive')!.node.thumbnail = true
gen('g-chair', 'chair.glb', 'file', 'glb', { binding_id: 'b-glb', path: 'glb/chair.glb', binding_name: 'Web model', sources: [{ id: 'src-usd', name: 'chair.usd' }] }, 9.5 * MB)

const children = (id: string) => [...nodes.values()].map((f) => f.node).filter((n) => n.parent_id === id)
const pathOf = (id: string) => {
  const f = nodes.get(id)!
  return [...f.above.map((a) => a.name).slice(1), f.node.name].join('/')
}

function json(body: unknown, status = 200, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', ...headers } })
}

// A small picture for built previews (content and thumbnails).
function swatch(seed: string) {
  const hue = [...seed].reduce((h, c) => (h * 31 + c.charCodeAt(0)) % 360, 7)
  const c = document.createElement('canvas')
  c.width = c.height = 256
  const x = c.getContext('2d')!
  const g = x.createLinearGradient(0, 0, 256, 256)
  g.addColorStop(0, `hsl(${hue} 22% 62%)`)
  g.addColorStop(1, `hsl(${(hue + 40) % 360} 18% 38%)`)
  x.fillStyle = g
  x.fillRect(0, 0, 256, 256)
  return c.toDataURL('image/png')
}

/** The fake API: what the app asks for on a folder page, and the two transform routes. */
async function answer(url: URL, method: string): Promise<Response | null> {
  const p = url.pathname
  if (!p.startsWith('/api/')) return null
  if (p === '/api/v1/config') return json({ auth_mode: 'dev', public_base_url: location.origin, embedder: false })
  if (p === '/api/v1/me')
    return json({
      root_id: 'root',
      user: { ...ADA, email: 'ada@pock.test', is_staff: false, base_role: 'member', last_seen_at: NOW, capabilities: { public_links: true, upload_links: true, api_access: true, webhooks: false, mount: true, manage_transforms: false } },
    })
  let m = p.match(/^\/api\/v1\/nodes\/([^/]+)$/)
  if (m && method === 'GET') {
    const f = nodes.get(decodeURIComponent(m[1]!))
    return f ? json({ node: f.node, path: f.above } satisfies NodeWithPath) : json({ error: 'not_found', message: 'Not found' }, 404)
  }
  m = p.match(/^\/api\/v1\/nodes\/([^/]+)\/children$/)
  if (m) return json({ items: children(decodeURIComponent(m[1]!)).sort((a, b) => (a.kind === b.kind ? a.name.localeCompare(b.name) : a.kind === 'folder' ? -1 : 1)), next_cursor: null })
  if (p === '/api/v1/resolve') {
    const want = (url.searchParams.get('path') ?? '').replace(/^\/+|\/+$/g, '')
    const hit = [...nodes.keys()].find((id) => id !== 'root' && pathOf(id) === want)
    return hit ? json(nodes.get(hit)!.node) : json({ error: 'not_found', message: 'Not found' }, 404)
  }
  m = p.match(/^\/api\/v1\/transforms\/items\/([^/]+)\/build$/)
  if (m && method === 'POST') {
    const at = url.searchParams.get('path') ?? ''
    for (const f of nodes.values()) {
      const g = f.node.generated
      if (f.node.kind === 'file' && g && g.state === 'not_built' && (g.path === at || g.path.startsWith(`${at}/`) || !at)) void fakeRun(g)
    }
    return json({}, 202)
  }
  if (/^\/api\/v1\/transforms\/runs\/[^/]+\/retry$/.test(p) && method === 'POST') {
    for (const f of nodes.values()) if (f.node.generated?.state === 'failed') void fakeRun(f.node.generated)
    return json({}, 202)
  }
  if (p === '/api/v1/activity/live') return json({ uploads: [], processing: [], queue: null })
  if (/\/(activity|versions|access|links|events)\b/.test(p)) return json({ items: [], next_cursor: null })
  if (p.endsWith('/tags') || p.startsWith('/api/v1/tags')) return json({ items: [] })
  if (p === '/api/v1/pins' || p === '/api/v1/saved-searches') return json({ items: [] })
  console.info('[demo] unanswered', method, p)
  return json({ error: 'not_found', message: 'Not in the demo' }, 404)
}

const realFetch = window.fetch.bind(window)
window.fetch = async (input, init) => {
  const url = new URL(typeof input === 'string' || input instanceof URL ? String(input) : input.url, location.href)
  const res = await answer(url, (init?.method ?? 'GET').toUpperCase())
  return res ?? realFetch(input, init)
}

// Images (content, thumbnails) are <img> requests, not fetches: point built previews at a swatch.
const imgSrc = Object.getOwnPropertyDescriptor(HTMLImageElement.prototype, 'src')!
Object.defineProperty(HTMLImageElement.prototype, 'src', {
  configurable: true,
  get() {
    return imgSrc.get!.call(this)
  },
  set(v: string) {
    const m = String(v).match(/\/api\/v1\/nodes\/([^/?]+)\/(content|thumbnail)/)
    imgSrc.set!.call(this, m ? swatch(m[1]!) : v)
  },
})

// The live stream: a fake EventSource the dev bar sends `transform.run` through.
type Listener = (ev: MessageEvent) => void
const sources = new Set<FakeSource>()
class FakeSource {
  onopen: ((ev: Event) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  private listeners = new Map<string, Listener[]>()
  constructor() {
    sources.add(this)
    setTimeout(() => this.onopen?.(new Event('open')), 0)
  }
  addEventListener(type: string, l: Listener) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), l])
  }
  close() {
    sources.delete(this)
  }
  emit(type: string, data: unknown) {
    for (const l of this.listeners.get(type) ?? []) l(new MessageEvent(type, { data: JSON.stringify(data) }))
  }
}
;(window as unknown as { EventSource: unknown }).EventSource = FakeSource

/** Keeps the fixture in step (so a refetch agrees) and tells the app. */
function send(e: TransformRunEvent) {
  for (const f of nodes.values()) {
    const g = f.node.generated
    if (f.node.kind !== 'file' || !g || g.binding_id !== e.binding_id || g.path !== e.path) continue
    f.node = { ...f.node, generated: { ...g, state: e.state, built: e.state === 'built' || g.built, progress: e.progress, error_step: e.error_step, size_exact: e.state === 'built' || g.size_exact, built_at: e.state === 'built' ? new Date().toISOString() : g.built_at } }
  }
  for (const s of sources) s.emit('transform.run', e)
}

const wait = (ms: number) => new Promise((r) => setTimeout(r, ms))

/** A slow fake run: three steps, the middle one with a percentage. */
async function fakeRun(g: Pick<Generated, 'item_id' | 'binding_id' | 'path'>, fail = false) {
  const base = { item_id: g.item_id, binding_id: g.binding_id, path: g.path }
  const run = `run-${Math.random().toString(36).slice(2, 8)}`
  const step = (progress?: GeneratedProgress) => send({ ...base, state: 'building', progress })
  step()
  await wait(1200)
  step({ run_id: run, step: 1, steps: 3, label: 'magick.convert' })
  await wait(1200)
  for (const percent of [20, 45, 70, 95]) {
    step({ run_id: run, step: 2, steps: 3, label: 'magick.resize', percent })
    await wait(600)
  }
  if (fail) return send({ ...base, state: 'failed', error_step: 'magick.resize' })
  step({ run_id: run, step: 3, steps: 3, label: 'magick.convert' })
  await wait(1200)
  send({ ...base, state: 'built' })
}

applyTheme(readTheme())
const qc = makeQueryClient()

function reset(id: string) {
  const f = nodes.get(id)!
  if (f.node.generated) f.node = { ...f.node, generated: { ...f.node.generated, state: 'not_built', built: false, size_exact: false, progress: undefined, error_step: undefined } }
  return f.node.generated!
}

function DevBar() {
  const [theme, setTheme] = useState<ThemePref>(readTheme())
  const [open, setOpen] = useState(true)
  const pick = (t: ThemePref) => {
    setTheme(t)
    applyTheme(t)
  }
  if (!open) {
    return (
      <button type="button" className="btn btn-secondary btn-s demo-bar-toggle" onClick={() => setOpen(true)}>
        Dev
      </button>
    )
  }
  return (
    <div className="demo-bar" role="toolbar" aria-label="Demo controls">
      <div className="segmented" role="group" aria-label="Theme">
        {(['light', 'dark', 'system'] as const).map((t) => (
          <button key={t} type="button" className={`seg ${theme === t ? 'is-on' : ''}`} aria-pressed={theme === t} onClick={() => pick(t)}>
            {t[0]!.toUpperCase() + t.slice(1)}
          </button>
        ))}
      </div>
      <button type="button" className="btn btn-secondary btn-s" onClick={() => void fakeRun(reset('p-ao'))}>
        Slow build
      </button>
      <button type="button" className="btn btn-secondary btn-s" onClick={() => void fakeRun(reset('p-normal'), true)}>
        Slow failure
      </button>
      <button
        type="button"
        className="btn btn-secondary btn-s"
        onClick={() => {
          const n = nodes.get('g-chair')!.node
          if (isGenerated(n)) downloadWhenGenerated(qc, n, (u) => console.info('[demo] download', u))
        }}
      >
        Download chair.glb
      </button>
      <button type="button" className="btn btn-ghost btn-s" aria-label="Hide demo controls" onClick={() => setOpen(false)}>
        ✕
      </button>
    </div>
  )
}

// The dev bar's own look, from the app's tokens.
const style = document.createElement('style')
style.textContent = `
.demo-bar { position: fixed; right: 16px; bottom: 16px; z-index: 90; display: flex; flex-wrap: wrap; align-items: center; gap: 6px; max-width: calc(100vw - 32px); padding: 6px; border-radius: var(--r-l); background: var(--sheet); box-shadow: var(--shadow-pop); }
.demo-bar .segmented { display: inline-flex; gap: 2px; padding: 2px; border-radius: var(--r-m); background: var(--sheet-2); }
.demo-bar .seg { height: 26px; padding: 0 9px; border: 0; border-radius: var(--r-s); background: transparent; color: var(--ink-2); font: inherit; font-size: 12.5px; cursor: pointer; }
.demo-bar .seg.is-on { background: var(--sheet); color: var(--ink); box-shadow: 0 0 0 1px var(--rule); }
.demo-bar-toggle { position: fixed; right: 16px; bottom: 16px; z-index: 90; }
`
document.head.appendChild(style)

createRoot(document.getElementById('root')!).render(
  <>
    <App queryClient={qc} initialEntries={[new URLSearchParams(location.search).get('at') ?? '/f/item']} />
    <DevBar />
  </>,
)
