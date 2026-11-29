import { afterEach, describe, expect, it, vi } from 'vitest'
import { Suspense, createElement, isValidElement, type ReactElement, type ReactNode } from 'react'
import { cleanup, render, waitFor } from '@testing-library/react'
import type { DriveNode, IndexedState, NodeKind } from '../api/types'
import { prefersDerivedPreview } from '../lib/aec'
import { isDatabaseFile } from '../lib/database'
import { rendererFor, type Renderer } from '../lib/preview'
import { viewsNatively } from '../lib/viewer'
import { pickViewer } from './choice'
import { viewers } from './index'
import { ARCHIVE_EXTS, ZIP_CONTAINERS } from './defs/archive'
import { createViewerRegistry } from './registry'
import type { MediaSource } from './source'
import { fileFor } from './testing'
import type { Surface, ViewerDefinition, ViewerFeatures, ViewerProps } from './types'
import { ViewerHost, viewerFile } from './ViewerHost'

// The registry must show every file exactly as the preview did before it.
// The oracle below is the ORIGINAL code, not a restatement of the registry's
// rules: it is ported from origin/main at e6e1d1d (before this branch).

vi.mock('./signature', async (importOriginal) => ({ ...(await importOriginal<typeof import('./signature')>()), sniffSignature: async () => null }))
// Lazily loaded components carry the name of the module they load, to compare with the oracle's names.
vi.mock('../lib/build', async (importOriginal) => {
  const real = await importOriginal<typeof import('../lib/build')>()
  return {
    ...real,
    lazyPage: (load: Parameters<typeof real.lazyPage>[0]) => {
      const name = /\/([A-Za-z]+)(?:\.tsx?)?["'`]/.exec(String(load))?.[1]
      return Object.assign(real.lazyPage(load), { displayName: name ?? 'lazy' })
    },
  }
})
const zoomed: Record<string, unknown>[] = []
vi.mock('./builtin/ZoomableImage', () => ({
  ZoomableImage: (p: Record<string, unknown>) => {
    zoomed.push(p)
    return null
  },
}))

// =============================================================================
// ORACLE (test-only). Ported verbatim from origin/main e6e1d1d,
// web/src/components/Preview.tsx: Preview() (lines 134-151: the database
// branch, then MediaPreview) and MediaPreview() (lines 171-253), with each
// JSX element written as h(type, props, ...children) and the components'
// useState (loaded/failed) at their initial values. Call sites at e6e1d1d:
// the drive (DetailsPanel, PreviewModal) went through Preview; share links
// MediaPreview directly, all `large`. The helpers it calls (rendererFor,
// prefersDerivedPreview, viewsNatively, isDatabaseFile) are unchanged since
// e6e1d1d.
// =============================================================================

interface El {
  type: string
  key?: string
  props: Record<string, unknown>
}
function h(type: string, props: Record<string, unknown> & { key?: string }, ...children: unknown[]): El {
  const { key, ...rest } = props
  return { type, key, props: children.length ? { ...rest, children: children.length === 1 ? children[0] : children } : rest }
}
const onFail = () => {}

/** e6e1d1d Preview(): the drive's branch in front of MediaPreview. */
function oldPreview(node: DriveNode, source: MediaSource, { large = false, fragment, databases }: { large?: boolean; fragment?: string; databases?: { max_bytes: number } }): El {
  // A SQLite file opens as a database in the big preview when the drive has them on; otherwise as before.
  if (large && databases && node.kind === 'file' && isDatabaseFile(node.name, node.mime)) {
    return h('Suspense', { fallback: h('PreviewLoading', { block: true }) }, h('DatabasePreview', { key: node.id, node, maxBytes: databases.max_bytes }))
  }
  return oldMediaPreview({ large, fragment, restricted: node.restricted, source })
}

/** e6e1d1d MediaPreview(). */
function oldMediaPreview({ source: s, large = false, fragment, restricted }: { source: MediaSource; large?: boolean; fragment?: string; restricted?: boolean }): El {
  const renderer = s.renderer ?? rendererFor(s.kind, s.mime, s.name, { textAvailable: !!s.loadChunks, indexed: s.indexed })
  const loaded = false
  const failed = false

  const fallback = h('MediaFallback', { name: s.name, mime: s.mime, kind: s.kind, thumbnailSrc: s.thumbnailSrc, large, restricted, downloadHref: large ? s.downloadHref : undefined })
  // HEIC, raw, TIFF, DXF/DWG: the worker's preview image, not the file itself.
  if (renderer !== 'pointcloud' && s.derivatives && prefersDerivedPreview(s.name, s.mime)) {
    return h('DerivedPreview', { key: s.id, target: s.derivatives, fallback }, (src: string, onFail: () => void) =>
      large ? h('ZoomableImage', { source: { ...s, id: `${s.id}:preview`, src }, onFail }) : h('div', { className: 'preview preview-image' }, h('img', { src, alt: s.name, onError: onFail })),
    )
  }
  if (failed || renderer === 'none') return fallback
  const frag = fragment ? `#${fragment}` : ''

  switch (renderer) {
    case 'image':
      if (large) return h('ZoomableImage', { key: s.id, source: s, onFail })
      return h('div', { className: 'preview preview-image' }, !loaded && h('PreviewLoading', {}), h('img', { src: s.src, alt: s.name, style: loaded ? undefined : { opacity: 0 } }))
    case 'pdf':
      return h('PdfPreview', { source: s, large, frag })
    case 'video':
      return h('VideoPreview', { key: s.id, source: s, large, fragment, restricted })
    case 'audio':
      return h('div', { className: `preview preview-audio ${large ? 'is-large' : ''}` }, h('FileIcon', { kind: 'file', mime: s.mime, name: s.name, size: large ? 64 : 40 }), h('audio', { key: s.id, src: `${s.src}${frag}`, controls: true, preload: 'metadata' }))
    case 'pointcloud':
      return h('Suspense', { fallback: h('PreviewLoading', {}) }, h('PointCloudPreview', { key: s.id, source: s, large, fallback }))
    case 'model':
      // The details pane shows the picture; the 3D view needs the room of the big preview.
      if (!large) return fallback
      // Revit and USD: read natively in the page (the worker's GLB copy only if that fails).
      if (viewsNatively(s.name)) return h('NativeModel', { key: s.id, source: s, target: s.derivatives, fallback, restricted })
      return h(
        'div',
        { className: 'preview preview-model is-large' },
        h(
          'Suspense',
          { fallback: h('PreviewLoading', {}) },
          h('ModelViewer', {
            key: s.id,
            model: { name: s.name, bytes: s.size, resolve: async (signal?: AbortSignal) => (s.resolveSrc ? s.resolveSrc(signal) : s.src), downloadHref: s.downloadHref },
            picture: s.thumbnailSrc ? fallback : null,
          }),
        ),
      )
    case 'markdown':
    case 'csv':
    case 'text':
      return h('TextPreview', { source: s, large, as: renderer })
    case 'extracted':
      // The details pane stays light: the thumbnail is enough there.
      return large ? h('ExtractedPreview', { source: s, restricted }) : fallback
  }
}
// ============================== end of oracle ================================

/** The old choice, by name. */
function shownBefore(el: El): string {
  switch (el.type) {
    case 'Suspense': {
      const inner = el.props.children as El
      return inner.type === 'DatabasePreview' ? 'database' : 'pointcloud'
    }
    case 'DerivedPreview':
      return 'derived-image'
    case 'MediaFallback':
      return 'fallback'
    case 'ZoomableImage':
      return 'image'
    case 'PdfPreview':
      return 'pdf'
    case 'VideoPreview':
      return 'video'
    case 'NativeModel':
      return 'model.native'
    case 'TextPreview':
      return String(el.props.as)
    case 'ExtractedPreview':
      return 'extracted'
    case 'div': {
      const c = String(el.props.className)
      return c.includes('preview-audio') ? 'audio' : c.includes('preview-model') ? 'model.gltf' : 'image'
    }
  }
  throw new Error(`unknown ${el.type}`)
}

/** The registry's choice as ViewerHost makes it (no ?viewer=, nothing remembered, no signature found). */
function shownNow(source: MediaSource, surface: Surface, large: boolean, features: ViewerFeatures, disabled: readonly string[] = []): { shown: string; count: number } {
  const f = viewerFile({ source, surface, large, features }, null)
  const { candidates } = viewers.resolve(f, { disabled })
  const def = pickViewer(candidates, {})
  if (!def) return { shown: 'fallback', count: 0 }
  if (!large && def.small === 'picture') return { shown: 'fallback', count: candidates.length }
  return { shown: def.id.replace(/^drive\./, ''), count: candidates.length }
}

function src(name: string, o: { mime?: string; kind?: NodeKind; text?: boolean; indexed?: IndexedState; derivatives?: boolean; renderer?: Renderer; thumb?: boolean } = {}): MediaSource {
  return {
    id: 'n1:v1',
    name,
    mime: o.mime ?? '',
    size: 1000,
    kind: o.kind ?? 'file',
    src: '/api/v1/nodes/n1/content',
    resolveSrc: async () => 'https://storage.test/signed',
    thumbnailSrc: o.thumb ? '/thumb/n1' : null,
    textKey: ['text', 'n1'],
    loadChunks: o.text ? async () => [] : undefined,
    indexed: o.indexed,
    downloadHref: '/download/n1',
    derivatives: o.derivatives ? { nodeId: 'n1', versionId: 'v1', fresh: false } : undefined,
    renderer: o.renderer,
  }
}
function nodeOf(s: MediaSource): DriveNode {
  return { id: 'n1', name: s.name, mime: s.mime, kind: s.kind, size: s.size, restricted: false } as DriveNode
}

const EXTS =
  'pdf png jpg jpeg gif webp avif svg heic heif tif tiff bmp exr hdr psd cr2 nef dng mp4 mov m4v webm mkv avi mxf mp3 wav m4a aac flac ogg txt md markdown csv tsv log rtf json yaml yml xml html css js ts py go sh toml sql xls xlsx numbers ods doc docx pages odt ppt pptx key odp zip rar tar gz tgz usd usda usdc usdz glb gltf obj fbx blend skp max c4d e57 las laz ply splat spz ksplat dwg dxf rvt rfa ifc pln step stp nwd sqlite sqlite3 db db3 mdl kit'.split(
    ' ',
  )
const MIMES = ['', 'application/octet-stream', 'text/plain', 'text/markdown', 'text/csv', 'image/png', 'image/tiff', 'video/mp4', 'audio/mpeg', 'application/pdf', 'model/gltf-binary', 'application/vnd.sqlite3', 'application/x-sqlite3; charset=binary', 'image/heic', 'Image/PNG']
const SURFACES: Surface[] = ['drive', 'share', 'embed']
const INDEXED: (IndexedState | undefined)[] = [undefined, 'text', 'pending']
const FORCED: (Renderer | undefined)[] = [undefined, 'model', 'text', 'none']
const DB = { max_bytes: 1 << 26 }
const ARCHIVE_IDS = ['drive.archive', 'drive.archive-contents']

interface Case {
  source: MediaSource
  surface: Surface
  large: boolean
  databases?: { max_bytes: number }
}
function* cases(): Generator<Case> {
  for (const ext of EXTS)
    for (const mime of MIMES)
      for (const surface of SURFACES)
        for (const large of [true, false])
          for (const databases of [undefined, DB])
            for (const derivatives of [true, false])
              for (const indexed of INDEXED)
                // Drive files have the extracted-text endpoint; links don't.
                yield { source: src(`file.${ext}`, { mime, derivatives, indexed, text: surface === 'drive' }), surface, large, databases }
  // A source can name its renderer itself.
  for (const renderer of FORCED)
    for (const name of ['stage.usda', 'mat.mdl', 'app.kit', 'notes.txt', 'big.usd']) for (const large of [true, false]) yield { source: src(name, { renderer }), surface: 'share', large }
  // Folders never preview.
  yield { source: src('Projects', { kind: 'folder', text: true }), surface: 'drive', large: true, databases: DB }
}

function before(c: Case): El {
  return c.surface === 'drive' ? oldPreview(nodeOf(c.source), c.source, { large: c.large, databases: c.databases }) : oldMediaPreview({ source: c.source, large: c.large })
}

describe('viewer registry parity with the preview at e6e1d1d', () => {
  it('picks what the original code picked for every file, surface (drive, share, embed) and size, offering no choice among built-ins', () => {
    let n = 0
    const wrong: string[] = []
    for (const c of cases()) {
      n++
      const b = shownBefore(before(c))
      // Only the drive has features (the old share and embed call sites had no databases).
      // The archive viewers are new (checked on their own below): the built-ins must still agree without them.
      const a = shownNow(c.source, c.surface, c.large, c.surface === 'drive' && c.databases ? { databases: c.databases } : {}, ARCHIVE_IDS)
      if (a.shown !== b || a.count > 1)
        wrong.push(`${c.source.name} ${c.source.mime || '-'} ${c.surface} large=${c.large} db=${!!c.databases} deriv=${!!c.source.derivatives} idx=${c.source.indexed} forced=${c.source.renderer}: before ${b}, after ${a.shown} (${a.count} candidates)`)
    }
    expect(n).toBeGreaterThan(10_000)
    expect(wrong.slice(0, 20)).toEqual([])
  })

  it('keeps the cases the old tests named', () => {
    const now = (name: string, o: Parameters<typeof fileFor>[1] = {}) => {
      const d = viewers.resolve(fileFor(name, { signature: null, ...o })).candidates[0]
      return !d ? 'fallback' : o.large === false && d.small === 'picture' ? 'fallback' : d.id.replace(/^drive\./, '')
    }
    expect(now('a.png', { mime: 'image/png' })).toBe('image')
    expect(now('Desk.GLB', { large: false })).toBe('fallback')
    expect(now('Desk.GLB')).toBe('model.gltf')
    expect(now('site.rvt')).toBe('model.native')
    expect(now('Brief.docx')).toBe('extracted')
    expect(now('photo.heic')).toBe('derived-image')
    expect(now('cloud.e57')).toBe('pointcloud')
    expect(now('todo.sqlite', { features: { databases: DB } })).toBe('database')
    expect(now('todo.sqlite')).not.toBe('database')
  })

  // Intended changes, each with its reason. Nothing else may differ.
  it('differs only where intended: a .zip opens as its contents; formats built on zip keep their viewer and offer "Archive" second', () => {
    let zips = 0
    let offered = 0
    const wrong: string[] = []
    for (const c of cases()) {
      const features = c.surface === 'drive' && c.databases ? { databases: c.databases } : {}
      const f = viewerFile({ source: c.source, surface: c.surface, large: c.large, features }, null)
      const ids = viewers.resolve(f).candidates.map((d) => d.id)
      const ext = f.ext
      const where = `${c.source.name} ${c.source.mime || '-'} ${c.surface} large=${c.large}`
      if (ARCHIVE_EXTS.includes(ext)) {
        zips++
        // The archive first; in the side panel its picture card (small: 'picture'), as before.
        if (ids[0] !== 'drive.archive') wrong.push(`${where}: ${ids.join(',')}`)
        if (!c.large && shownNow(c.source, c.surface, c.large, features).shown !== 'fallback') wrong.push(`${where}: side panel loads the archive`)
      } else if (ids.includes('drive.archive')) wrong.push(`${where}: archive offered for a non-zip`)
      if (ids.includes('drive.archive-contents')) {
        offered++
        // Never the default: last, after the viewer the file had before.
        if (!ZIP_CONTAINERS.includes(ext) || ids.length < 2 || ids[ids.length - 1] !== 'drive.archive-contents' || !c.large) wrong.push(`${where}: ${ids.join(',')}`)
      }
    }
    expect(zips).toBeGreaterThan(100)
    expect(offered).toBeGreaterThan(100)
    expect(wrong.slice(0, 20)).toEqual([])
    // Named cases.
    const ids = (name: string, o: Parameters<typeof fileFor>[1] = {}) => viewers.resolve(fileFor(name, { signature: null, ...o })).candidates.map((d) => d.id)
    expect(ids('scene.zip')).toEqual(['drive.archive'])
    expect(ids('download', { mime: 'application/zip' })).toEqual(['drive.archive'])
    expect(ids('Brief.docx')).toEqual(['drive.extracted', 'drive.archive-contents'])
    expect(ids('room.usdz')[0]).not.toBe('drive.archive-contents')
    // Zip-based formats without a viewer get the file card, not the archive.
    expect(ids('tool.jar')).toEqual([])
    expect(ids('print.3mf')).toEqual([])
    expect(ids('Brief.docx', { mime: 'application/zip' })).toEqual(['drive.extracted', 'drive.archive-contents'])
    // The other archive formats the viewer reads.
    for (const n of ['old.7z', 'set.rar', 'src.tar', 'src.tar.gz', 'src.tgz', 'log.gz']) expect(ids(n)).toEqual(['drive.archive'])
    expect(ids('download', { mime: 'application/x-7z-compressed' })).toEqual(['drive.archive'])
  }, 30_000)


  it('differs only where intended: a project file (OPRJ) gets the project page first, with the database one click away', () => {
    const OPRJ = { format: 'sqlite' as const, application_id: 0x4f50524a, app: 'OPRJ', user_version: 10000 }
    const on = { databases: DB }
    // The original showed the database for this file; the registry adds the project page above it (roadmap: viewers).
    expect(shownBefore(oldPreview(nodeOf(src('project.sqlite')), src('project.sqlite'), { large: true, databases: DB }))).toBe('database')
    expect(viewers.resolve(fileFor('project.sqlite', { features: on, signature: OPRJ })).candidates.map((d) => d.id)).toEqual(['drive.project', 'drive.database'])
    expect(viewers.resolve(fileFor('project.sqlite', { features: on, signature: null })).candidates.map((d) => d.id)).toEqual(['drive.database'])
    // Deciding needs the file's first bytes, read once, only in the big drive preview with databases on.
    expect(viewers.resolve(fileFor('project.sqlite', { features: on })).needsSignature).toBe(true)
    for (const f of [fileFor('project.sqlite', {}), fileFor('project.sqlite', { features: on, surface: 'share' }), fileFor('project.sqlite', { features: on, surface: 'embed' }), fileFor('project.sqlite', { features: on, large: false })]) {
      const r = viewers.resolve(f)
      expect(r.needsSignature).toBe(false)
      expect(r.candidates.map((d) => d.id)).not.toContain('drive.project')
    }
    // An operator can switch a viewer off (/config viewers_disabled): new, nothing switched off by default.
    expect(viewers.resolve(fileFor('project.sqlite', { features: on, signature: OPRJ }), { disabled: ['drive.project'] }).candidates.map((d) => d.id)).toEqual(['drive.database'])
  })
})

// --- props and sizing: what each built-in viewer is handed ------------------

/** The real registry, each definition drawing nothing and keeping what ViewerHost handed it. */
function capturing() {
  const seen: { def?: ViewerDefinition; props?: ViewerProps } = {}
  const reg = createViewerRegistry()
  for (const d of viewers.all()) {
    reg.register({
      ...d,
      load: undefined,
      component: (p: ViewerProps) => {
        seen.def = d
        seen.props = p
        return null
      },
    })
  }
  return { reg, seen }
}

/** A React element or a value, in the oracle's terms: functions are "fn", the source itself is "source". */
function norm(v: unknown, s: MediaSource, depth = 0): unknown {
  if (v === s) return 'source'
  if (typeof v === 'function') return 'fn'
  if (isValidElement(v)) {
    const el = v as ReactElement<Record<string, unknown>>
    const t = el.type as unknown
    const type = t === Suspense ? 'Suspense' : typeof t === 'string' ? t : ((t as { displayName?: string; name?: string }).displayName ?? (t as { name?: string }).name ?? 'lazy')
    return { type, key: el.key ?? undefined, props: norm(el.props, s, depth + 1) }
  }
  if (v && typeof v === 'object' && 'type' in v && 'props' in v && depth < 20) {
    const el = v as El
    return { type: el.type, key: el.key, props: norm(el.props, s, depth + 1) }
  }
  if (Array.isArray(v)) return v.map((x) => norm(x, s, depth + 1))
  if (v && typeof v === 'object') return Object.fromEntries(Object.entries(v as Record<string, unknown>).filter(([, x]) => x !== undefined && x !== false).map(([k, x]) => [k, norm(x, s, depth + 1)]))
  return v
}

/** Draws `source` through the real ViewerHost; returns the definition chosen and the props it handed over. */
async function handed(source: MediaSource, o: { surface: Surface; large: boolean; fragment?: string; restricted?: boolean; node?: DriveNode; features?: ViewerFeatures }) {
  const { reg, seen } = capturing()
  render(createElement(ViewerHost, { source, surface: o.surface, large: o.large, fragment: o.fragment, restricted: o.restricted, node: o.node, features: o.features, registry: reg }))
  await waitFor(() => expect(seen.def).toBeTruthy())
  cleanup()
  return { def: seen.def!, props: seen.props! }
}

/** What a viewer component returns for these props (components without hooks). */
async function drawn(def: ViewerDefinition, props: ViewerProps): Promise<ReactNode> {
  const C = def.component ?? (await def.load!()).default
  return (C as (p: ViewerProps) => ReactNode)(props)
}

describe('viewer registry parity: what each built-in is handed, against e6e1d1d’s call sites', () => {
  afterEach(() => {
    zoomed.length = 0
    cleanup()
  })

  const big = { surface: 'drive' as Surface, large: true, fragment: 'page=3', restricted: true }

  it('PDF: source, size and the #fragment', async () => {
    const s = src('plan.pdf', { mime: 'application/pdf', derivatives: true, text: true })
    const { def, props } = await handed(s, big)
    expect(def.id).toBe('drive.pdf')
    expect(norm(await drawn(def, props), s)).toEqual(norm(oldMediaPreview({ source: s, large: true, fragment: 'page=3', restricted: true }), s))
  })

  it('video: source, size, fragment and restricted', async () => {
    const s = src('walk.mp4', { mime: 'video/mp4', derivatives: true, text: true })
    for (const large of [true, false]) {
      const { def, props } = await handed(s, { ...big, large, fragment: 't=83' })
      expect(def.id).toBe('drive.video')
      expect(norm(await drawn(def, props), s)).toEqual(norm(oldMediaPreview({ source: s, large, fragment: 't=83', restricted: true }), s))
    }
  })

  it('markdown, CSV and text: source, size and how it is read', async () => {
    for (const [name, mime] of [
      ['notes.md', 'text/markdown'],
      ['levels.csv', 'text/csv'],
      ['log.txt', 'text/plain'],
    ]) {
      const s = src(name!, { mime, derivatives: true, text: true })
      for (const large of [true, false]) {
        const { def, props } = await handed(s, { ...big, large })
        expect(norm(await drawn(def, props), s)).toEqual(norm(oldMediaPreview({ source: s, large, fragment: 'page=3', restricted: true }), s))
      }
    }
  })

  it('3D (glTF): the same model, picture and full-size stage', async () => {
    const s = src('desk.glb', { mime: 'model/gltf-binary', derivatives: true, text: true, thumb: true })
    const { def, props } = await handed(s, big)
    expect(def.id).toBe('drive.model.gltf')
    const now = norm(await drawn(def, props), s) as { props: { children: { props: { children: { props: { model: unknown } } } } } }
    const was = norm(oldMediaPreview({ source: s, large: true, fragment: 'page=3', restricted: true }), s)
    expect(now).toEqual(was)
    // The model resolves to the same address.
    const model = ((await drawn(def, props)) as ReactElement<{ children: ReactElement<{ children: ReactElement<{ model: { resolve: () => Promise<string> } }> }> }>).props.children.props.children.props.model
    await expect(model.resolve()).resolves.toBe('https://storage.test/signed')
  })

  it('3D (Revit/USD natively): source, derivatives, fallback and restricted', async () => {
    const s = src('site.rvt', { derivatives: true, text: true, thumb: true })
    const { def, props } = await handed(s, big)
    expect(def.id).toBe('drive.model.native')
    expect(norm(await drawn(def, props), s)).toEqual(norm(oldMediaPreview({ source: s, large: true, fragment: 'page=3', restricted: true }), s))
  })

  it('database: the node and the drive’s size limit, full stage', async () => {
    const s = src('todo.sqlite', { mime: 'application/vnd.sqlite3', derivatives: true, text: true })
    const node = nodeOf(s)
    const { def, props } = await handed(s, { ...big, node, features: { databases: DB } })
    expect(def.id).toBe('drive.database')
    expect(def.capabilities?.fullStage).toBe(true)
    const was = oldPreview(node, s, { large: true, databases: DB })
    // The old branch wrapped it in Suspense with a block spinner; ViewerHost does the same for a loaded viewer.
    expect(norm(await drawn(def, props), s)).toEqual(norm((was.props.children as El), s))
  })

  it('extracted text, derived pictures and point clouds: as before', async () => {
    for (const s of [src('Brief.docx', { derivatives: true, text: true }), src('photo.heic', { derivatives: true, text: true }), src('cloud.e57', { derivatives: true, text: true })]) {
      const { def, props } = await handed(s, big)
      const now = norm(await drawn(def, props), s) as { props: Record<string, unknown> }
      const was = oldMediaPreview({ source: s, large: true, fragment: 'page=3', restricted: true })
      expect(now).toEqual(norm(was, s))
      if (was.type === 'DerivedPreview') {
        // And what it draws once the picture is there.
        const make = (await drawn(def, props)) as ReactElement<{ children: (src: string, f: () => void) => ReactNode }>
        expect(norm(make.props.children('blob:x', onFail), s)).toEqual(norm((was.props.children as (src: string, f: () => void) => El)('blob:x', onFail), s))
      }
    }
  })

  it('images: the zoomable image in the big preview with the same source; the plain picture in the side panel', async () => {
    const s = src('a.png', { mime: 'image/png', derivatives: true, text: true })
    const { def, props } = await handed(s, big)
    expect(def.id).toBe('drive.image')
    render(createElement(def.component!, props))
    expect(zoomed).toHaveLength(1)
    expect(zoomed[0]!.source).toBe(s)
    const small = await handed(s, { ...big, large: false })
    const { container } = render(createElement(small.def.component!, small.props))
    const img = container.querySelector('.preview.preview-image img')!
    expect(img.getAttribute('src')).toBe(s.src)
    expect(img.getAttribute('alt')).toBe(s.name)
  })

  it('every viewer gets the fallback the old preview built, and the size it was asked for', async () => {
    for (const surface of SURFACES) {
      for (const large of [true, false]) {
        const s = src('walk.mp4', { mime: 'video/mp4', derivatives: surface === 'drive', text: surface === 'drive', thumb: true })
        const { props } = await handed(s, { surface, large, restricted: true })
        const was = oldMediaPreview({ source: s, large, restricted: true })
        expect(props.large).toBe(large)
        expect(norm(props.fallback, s)).toEqual(norm(h('MediaFallback', { name: s.name, mime: s.mime, kind: s.kind, thumbnailSrc: s.thumbnailSrc, large, restricted: true, downloadHref: large ? s.downloadHref : undefined }), s))
        expect(was.type).toBe('VideoPreview')
      }
    }
  })
})
