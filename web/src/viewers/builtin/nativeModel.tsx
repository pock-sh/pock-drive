import { Component, Suspense, useEffect, useMemo, useState, type ReactNode } from 'react'
import { api } from '../../api/client'
import { derivativeUrl, signedDerivativeUrl } from '../../api/governance'
import { useDerivatives, type DerivativeTarget } from '../../components/AecPreview'
import { Icon } from '../../components/Icon'
import { metadataNote, metadataRows, storedPictureNote } from '../../lib/aec'
import { lazyPage } from '../../lib/build'
import { extension, formatCount } from '../../lib/format'
import { probeMaterialPackage, urlSource, type PackageProbe, type UrlSource } from '../../lib/materialSource'
import { namespacePath, type NativeFailure, type SceneFiles } from '../../lib/rosettaHost'
import { useMaybeSession } from '../../lib/session'
import { firstViewNote, formatMB, nativeGate, rangedRoot, readerNotes, viewerBudget, viewerPlan, type ViewerRun } from '../../lib/viewer'
import { MediaFallback, PreviewLoading } from '../common'
import type { MediaSource } from '../source'
import type { ViewerProps } from '../types'
import { ExtractedPreview } from './extracted'
import { TEXT_FETCH_LIMIT, TextPreview } from './text'
import { ZoomableImage } from './ZoomableImage'

// three.js is big: only people who open a model download it.
const ModelViewer = lazyPage(() => import('../../components/ModelViewer'))
const MaterialViewer = lazyPage(() => import('../../components/MaterialViewer'))


/**
 * A Revit or USD file in the big preview. It's read natively in the page by
 * rosetta, with referenced files fetched from the drive by their paths, and
 * the worker's picture shows until it opens. The worker's GLB copy is used
 * when the native open fails (the viewer says so, and why), or up front when
 * the file is over this device's budget or the worker found its geometry
 * unreadable. Without a copy, the worker's pictures and its note. Drive files
 * only get their neighbours: elsewhere (share links) the file opens on its own.
 */
function NativeModel(props: { source: MediaSource; target?: DerivativeTarget; fallback: ReactNode; restricted?: boolean }) {
  const s = props.source
  // One per file (s.id names the version): the probe and whichever viewer follows share it.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  const shared = useMemo(() => sharedOpen(s), [s.id])
  const [asModel, setAsModel] = useState(false)
  const q = useDerivatives(props.target)
  // The worker counted triangles: a model, nothing to probe. Otherwise the probe runs while the 3D viewer starts.
  const triangles = Number(q.data?.metadata?.triangles)
  const mode = props.target && q.isPending ? 'wait' : Number.isFinite(triangles) && triangles > 0 ? 'skip' : 'probe'
  const pkg = useMaterialPackage(s, shared, mode)
  // Kept while it's the same file and probe: re-rendering the page reads nothing again.
  const file = useMemo(
    () => (pkg.at === 'material' ? { name: s.name, size: s.size, source: shared.source, probe: pkg.probe, downloadHref: s.downloadHref } : null),
    [pkg, shared, s.name, s.size, s.downloadHref],
  )
  if (file && !asModel) {
    const openAsModel = () => {
      shared.settle()
      setAsModel(true)
    }
    return (
      <div className="preview preview-model is-large">
        <MaterialBoundary
          fallback={(e) => (
            <MaterialBroken message={`The material preview stopped (${e.message.slice(0, 120)}).`} downloadHref={s.downloadHref} onOpenAsModel={openAsModel} />
          )}
        >
          <Suspense fallback={<PreviewLoading />}>
            <MaterialViewer file={file} onOpenAsModel={openAsModel} />
          </Suspense>
        </MaterialBoundary>
      </div>
    )
  }
  return <NativeModelView {...props} shared={shared} />
}

/**
 * A file's one open, shared by the material probe and the viewer that follows it: one reader, one signed URL (a
 * `file.previewed` in the drive's audit). The probe adds only
 * Range reads of that same URL.
 */
interface SharedOpen {
  source: UrlSource
  /** The URL for the 3D viewer: waits for the probe, then the shared one (while fresh), a new one after that. */
  viewerUrl: (signal?: AbortSignal) => Promise<string>
  /** The probe has finished (or won't run). */
  settle(): void
}

/** A signed URL is reused for the viewer within this long of being made (they last minutes). */
const SHARED_URL_MS = 60_000

function sharedOpen(s: MediaSource): SharedOpen {
  const fresh = (signal?: AbortSignal) => (s.resolveSrc ? s.resolveSrc(signal) : Promise.resolve(s.src))
  let signedAt = 0
  const source = urlSource(
    // The signal: urlSource's own timeout on the ask (SIGN_TIMEOUT_MS), not any one read's.
    async (signal) => {
      const u = await fresh(signal)
      signedAt = Date.now()
      return u
    },
    s.size,
    {},
  )
  let settle!: () => void
  const settled = new Promise<void>((r) => (settle = r))
  let handed = false
  return {
    source,
    settle: () => settle(),
    viewerUrl: async (signal) => {
      await new Promise<void>((resolve, reject) => {
        if (signal?.aborted) return reject(new DOMException('Aborted', 'AbortError'))
        signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')), { once: true })
        void settled.then(resolve)
      })
      if (!handed && (!signedAt || Date.now() - signedAt < SHARED_URL_MS)) {
        handed = true
        return source.href()
      }
      return fresh(signal)
    },
  }
}

type MaterialPackageState = { at: 'probing' } | { at: 'model' } | { at: 'material'; probe: PackageProbe }

/** Past this, the probe gives up and the file is a model (the 3D viewer is already starting). */
const PROBE_TIMEOUT_MS = 4000

/**
 * Is this a library material package (a `.usdz` of materials and no geometry, lib/materialPackage.ts)? Its root
 * layer and zip directory are read in ranges through the file's shared reader, while the 3D viewer starts (it waits
 * for the probe only before fetching the file). `mode` wait: the worker's metadata isn't in yet; skip: it counted
 * geometry. Anything else, a read that fails or a probe past PROBE_TIMEOUT_MS opens in the 3D viewer as before.
 */
function useMaterialPackage(s: MediaSource, shared: SharedOpen, mode: 'wait' | 'skip' | 'probe'): MaterialPackageState {
  const usdz = extension(s.name) === 'usdz' && s.size > 0
  const [state, setState] = useState<MaterialPackageState>(usdz ? { at: 'probing' } : { at: 'model' })
  useEffect(() => {
    if (mode === 'wait') return
    if (!usdz || mode === 'skip') {
      shared.settle()
      setState({ at: 'model' })
      return
    }
    let live = true
    const abort = new AbortController()
    const timer = setTimeout(() => abort.abort(), PROBE_TIMEOUT_MS)
    // The 3D viewer goes on only for a model: for a package it stays waiting until it's replaced (or chosen).
    const model = () => {
      setState({ at: 'model' })
      shared.settle()
    }
    probeMaterialPackage(shared.source, abort.signal)
      .then((probe) => {
        if (!live) return
        if (probe && !abort.signal.aborted) setState({ at: 'material', probe })
        else model()
      })
      .catch(() => live && model())
      .finally(() => clearTimeout(timer))
    return () => {
      live = false
      clearTimeout(timer)
      abort.abort()
    }
  }, [mode, usdz, shared])
  return state
}

/** Catches the material previewer breaking (a bug, a chunk that won't load): its card, not a blank page. */
class MaterialBoundary extends Component<{ children: ReactNode; fallback: (error: Error) => ReactNode }, { error: Error | null }> {
  override state: { error: Error | null } = { error: null }
  static getDerivedStateFromError(error: unknown) {
    return { error: error instanceof Error ? error : new Error(String(error)) }
  }
  override componentDidCatch(error: unknown) {
    console.warn('[drive-material] viewer', error)
  }
  override render() {
    return this.state.error ? this.props.fallback(this.state.error) : this.props.children
  }
}

/** MaterialViewer's failure card, drawn here (the viewer's own chunk may be what failed). */
function MaterialBroken({ message, downloadHref, onOpenAsModel }: { message: string; downloadHref?: string; onOpenAsModel: () => void }) {
  return (
    <div className="viewer viewer-gate">
      <div className="viewer-picture">
        <div className="viewer-icon">
          <Icon name="cube" size={56} strokeWidth={1.25} />
        </div>
      </div>
      <div className="viewer-gate-card" role="alert">
        <Icon name="alert" size={18} />
        <p>
          <strong>Can’t preview this material.</strong> {message}
        </p>
        <div className="material-actions">
          <button type="button" className="btn btn-ghost btn-s" onClick={onOpenAsModel}>
            <Icon name="cube" size={15} />
            <span>Open in the 3D viewer</span>
          </button>
          {downloadHref && (
            <a className="btn btn-ghost btn-s" href={downloadHref} download>
              <Icon name="download" size={15} />
              <span>Download</span>
            </a>
          )}
        </div>
      </div>
    </div>
  )
}

function NativeModelView({
  source: s,
  target,
  fallback,
  restricted,
  shared,
}: {
  source: MediaSource
  target?: DerivativeTarget
  fallback: ReactNode
  restricted?: boolean
  shared: SharedOpen
}) {
  const q = useDerivatives(target)
  const session = useMaybeSession()
  const rootId = session?.me.root_id
  const budget = useMemo(() => viewerBudget(), [])
  const [tab, setTab] = useState<ModelTab | null>(null)
  const [run, setRun] = useState<ViewerRun | null>(null)
  if (target && q.isPending) return <PreviewLoading block />
  const d = q.data
  const version = d?.version_id ?? target?.versionId
  const glb = d?.items?.find((i) => i.kind === 'model')
  const previewSrc = target && d?.items?.some((i) => i.kind === 'preview') ? derivativeUrl(target.nodeId, 'preview', version) : null
  const triangles = Number(d?.metadata?.triangles)
  const counted = Number.isFinite(triangles) && triangles > 0 ? triangles : undefined
  const picture = previewSrc ? <MediaFallback name={s.name} mime={s.mime} kind={s.kind} thumbnailSrc={previewSrc} large /> : s.thumbnailSrc ? fallback : null
  const nodeId = target?.nodeId
  // Not worth reading here: over this device's budget (the copy may fit), or the worker found no readable geometry.
  // A big USD root in the drive can be read in ranges (drive's by-path URLs), so its size alone doesn't rule it out.
  const ranged = !!nodeId && !!rootId && rangedRoot(s.name, s.size, budget)
  const gate = nativeGate(s.size, counted, d?.metadata, budget, undefined, ranged)
  // The worker's copy, when it stands in, is over this device's budget too: no 3D, both reasons, the pictures.
  const copyPlan = gate && glb ? viewerPlan(glb.size, counted, budget) : null
  const skip: NativeFailure | null =
    gate && copyPlan?.mode === 'too_large' ? { ...gate, code: `${gate.code} · viewer.glb_budget`, message: `${gate.message} Its converted copy is too big too: ${copyPlan.reason}` } : gate
  const viewer = skip ? (
    glb && nodeId && copyPlan?.mode !== 'too_large' ? (
      <div className="preview preview-model is-large">
        <Suspense fallback={<PreviewLoading />}>
          <ModelViewer
            onRun={setRun}
            model={{
              name: s.name,
              bytes: glb.size,
              triangles: counted,
              resolve: (signal) => signedDerivativeUrl(nodeId, 'model', version, signal),
              notice: skip,
              downloadHref: s.downloadHref,
            }}
            picture={picture}
          />
        </Suspense>
      </div>
    ) : null
  ) : (
    <div className="preview preview-model is-large">
      <Suspense fallback={<PreviewLoading />}>
        <ModelViewer
          onRun={setRun}
          model={{
            name: s.name,
            bytes: s.size,
            triangles: counted,
            native: {
              url: shared.viewerUrl,
              sourcePath: async () => {
                if (!nodeId || !rootId) return null
                const { path } = await api.node(nodeId)
                return namespacePath(path, s.name, rootId)
              },
              // Read in ranges: the root and everything it refers to by path below the person's root folder
              // (GET /api/v1/files/{folder}/{path…}, Range through to storage), as the person.
              ranged: ranged
                ? async () => {
                    const { path } = await api.node(nodeId!)
                    const ns = namespacePath(path, s.name, rootId!)
                    if (!ns) return null
                    const base = `${location.origin}/api/v1/files/${encodeURIComponent(rootId!)}/`
                    return { rootUrl: new URL(ns.split('/').map(encodeURIComponent).join('/'), base).href, sourceResolver: { baseUrl: base, credentials: 'same-origin', range: true } }
                  }
                : undefined,
              files:
                nodeId && rootId
                  ? async (): Promise<SceneFiles> => ({
                      drive: {
                        resolvePath: (path) => api.resolve({ path }),
                        bytes: async (id, signal) => {
                          const r = await fetch(await api.signedContentUrl(id, { disposition: 'inline' }, signal), { signal, credentials: 'omit' })
                          if (!r.ok) throw new Error(`Couldn’t download a referenced file (${r.status}).`)
                          return new Uint8Array(await r.arrayBuffer())
                        },
                      },
                    })
                  : undefined,
            },
            resolve: glb && nodeId ? (signal) => signedDerivativeUrl(nodeId, 'model', version, signal) : undefined,
            downloadHref: s.downloadHref,
          }}
          picture={picture}
        />
      </Suspense>
    </div>
  )
  // Text for a .usda layer (its own bytes), or the worker's extracted text for the rest.
  const text = extension(s.name) === 'usda' && s.size <= TEXT_FETCH_LIMIT ? 'raw' : s.loadChunks && (s.indexed === 'text' || s.indexed === 'semantic') ? 'extracted' : null
  const tabs: { id: ModelTab; label: string }[] = [...(viewer ? [{ id: '3d' as const, label: '3D' }] : []), { id: 'contents', label: 'Contents' }, ...(text ? [{ id: 'text' as const, label: 'Text' }] : [])]
  // Nothing to draw, or the 3D open failed with nothing to fall back to: the Contents, with why.
  const current = tab && tabs.some((t) => t.id === tab) ? tab : viewer && run?.path !== 'failed' ? '3d' : 'contents'
  return (
    <div className="preview model-tabs is-large">
      <div className="tabs" role="tablist" aria-label="Model views">
        {tabs.map((t) => (
          <button key={t.id} type="button" role="tab" aria-selected={current === t.id} className={`tab ${current === t.id ? 'is-on' : ''}`} onClick={() => setTab(t.id)}>
            {t.label}
          </button>
        ))}
      </div>
      <div className="model-tabs-panel" role="tabpanel">
        {/* The 3D view stays open behind the other tabs: reopening a model is the expensive part. */}
        {viewer && <div className="model-tab-3d" hidden={current !== '3d'}>{viewer}</div>}
        {current === 'contents' && (
          <ModelContents source={s} metadata={d?.metadata} pictures={!viewer} previewSrc={previewSrc} skip={viewer ? null : skip} run={run} fallback={fallback} />
        )}
        {current === 'text' && (text === 'raw' ? <TextPreview source={s} large as="text" /> : <ExtractedPreview source={s} restricted={restricted} />)}
      </div>
    </div>
  )
}

type ModelTab = '3d' | 'contents' | 'text'

/**
 * What a USD or Revit file holds, shown even when there's no 3D: why not
 * (rosetta's or the worker's reason, verbatim), the worker's picture and file
 * details, and what this page's open found (how it opened, materials and their
 * MDL, referenced files and which are missing, diagnostics). rosetta's
 * inspect() (hierarchy, references, Revit project info) will fill it out.
 */
function ModelContents({
  source: s,
  metadata,
  pictures,
  previewSrc,
  skip,
  run,
  fallback,
}: {
  source: MediaSource
  metadata?: Record<string, unknown> | null
  /** No 3D view: show the worker's picture (or Revit's stored one) here. */
  pictures: boolean
  previewSrc: string | null
  skip: NativeFailure | null
  run: ViewerRun | null
  fallback: ReactNode
}) {
  const [pictureFailed, setPictureFailed] = useState(false)
  const rows = metadataRows(metadata)
  const why = skip ?? run?.failure ?? null
  const note = metadataNote(metadata)
  const resolved = run?.resolved ?? []
  const notRead = resolved.filter((r) => r.outcome !== 'file')
  const facts: [string, string][] = []
  if (run) {
    facts.push(['Opened', run.path === 'native' ? (run.nativeMode === 'convert' ? 'In the page (converted)' : 'In the page (streamed)') : run.path === 'fallback' ? 'From the converted copy' : run.path === 'failed' ? 'Not opened' : 'As glTF'])
    if (run.triangles) facts.push(['Triangles', formatCount(run.triangles)])
    if (run.coverage) facts.push(['Revit elements', `${formatCount(run.coverage.included)} shown, ${formatCount(run.coverage.refused)} refused, ${formatCount(run.coverage.missing)} over the budget`])
    if (run.source) facts.push(['Read', run.source.mode === 'ranged' ? `In ranges: ${formatMB(run.source.bytes)} of a ${formatMB(s.size)} root and what it refers to` : `Whole: ${formatMB(run.source.bytes)}`])
    if (resolved.length) facts.push(['Referenced files', `${formatCount(resolved.length - notRead.length)} read, ${formatCount(notRead.length)} not`])
    if (run.mdl?.materials) facts.push(['MDL materials', `${run.mdl.compiled} of ${run.mdl.materials} compiled`])
  }
  const notes = readerNotes(run)
  const partial = firstViewNote(run?.firstView)
  if (partial) facts.push(['First view', partial])
  return (
    <div className="model-contents">
      {why && (
        <p className="model-contents-why" role="status">
          <Icon name="info" size={14} />
          <span>
            {why.message} <code>{why.code}</code>
            {why.detail && why.detail !== why.message && <span className="model-contents-detail">{why.detail}</span>}
          </span>
        </p>
      )}
      {!why && note && (
        <p className="model-contents-why">
          <Icon name="info" size={14} />
          <span>{note}</span>
        </p>
      )}
      {pictures && previewSrc && !pictureFailed ? (
        <div className="model-contents-picture">
          <ZoomableImage source={{ ...s, id: `${s.id}:preview`, src: previewSrc }} onFail={() => setPictureFailed(true)} />
        </div>
      ) : pictures && s.thumbnailSrc ? (
        storedPictureNote(metadata) ? <SmallPicture src={s.thumbnailSrc} name={s.name} note={storedPictureNote(metadata)!} fallback={fallback} /> : <div className="model-contents-picture">{fallback}</div>
      ) : null}
      {rows.length > 0 && (
        <section>
          <h3>File</h3>
          <dl className="aec-meta-list">
            {rows.map((r) => (
              <div key={r.label} className="aec-meta-row">
                <dt>{r.label}</dt>
                <dd>{r.value}</dd>
              </div>
            ))}
          </dl>
        </section>
      )}
      {facts.length > 0 && (
        <section>
          <h3>In this view</h3>
          <dl className="aec-meta-list">
            {facts.map(([k, v]) => (
              <div key={k} className="aec-meta-row">
                <dt>{k}</dt>
                <dd>{v}</dd>
              </div>
            ))}
          </dl>
        </section>
      )}
      {run?.materials && run.materials.length > 0 && (
        <details>
          <summary>
            {formatCount(run.materials.length)} {run.materials.length === 1 ? 'material' : 'materials'}
          </summary>
          <ul className="model-contents-list">
            {run.materials.map((m, i) => (
              <li key={`${m.name}:${i}`}>
                {m.name}
                {m.mdl ? <span> · MDL {m.mdl}</span> : m.source ? <span> · {m.source}</span> : null}
              </li>
            ))}
          </ul>
        </details>
      )}
      {notRead.length > 0 && (
        <details>
          <summary>{formatCount(notRead.length)} referenced files not read</summary>
          <ul className="model-contents-list">
            {notRead.slice(0, 500).map((r) => (
              <li key={r.path}>
                {r.path} <span>· {r.outcome}</span>
              </li>
            ))}
          </ul>
        </details>
      )}
      {notes.length > 0 && (
        <details>
          <summary>{notes.length} kinds of reader notes</summary>
          <ul className="model-contents-list">
            {notes.map((n) => (
              <li key={n.code}>
                <details>
                  <summary>
                    <code>{n.code}</code> × {formatCount(n.count)}
                  </summary>
                  <ul className="model-contents-list">
                    {n.items.map((d, i) => (
                      <li key={i}>
                        {d.path && <code>{d.path}</code>} {d.message}
                      </li>
                    ))}
                    {n.count > n.items.length && <li>…and {formatCount(n.count - n.items.length)} more</li>}
                  </ul>
                </details>
              </li>
            ))}
          </ul>
        </details>
      )}
      <p className="model-contents-later">The scene’s hierarchy, references and Revit project details will show here too once the in-browser reader can list them.</p>
    </div>
  )
}

/**
 * A small picture (Revit's own 128 px one) in the big preview: at most twice
 * its size, so it isn't blown up into a blur, with what it is under it.
 */
function SmallPicture({ src, name, note, fallback }: { src: string; name: string; note: string; fallback: ReactNode }) {
  const [natural, setNatural] = useState<{ w: number; h: number } | null>(null)
  const [failed, setFailed] = useState(false)
  if (failed) return <>{fallback}</>
  return (
    <div className="preview preview-image preview-small-picture is-large">
      <img
        src={src}
        alt={`Picture saved in ${name}`}
        onLoad={(e) => setNatural({ w: e.currentTarget.naturalWidth, h: e.currentTarget.naturalHeight })}
        onError={() => setFailed(true)}
        style={natural ? { width: natural.w * 2, maxWidth: '100%' } : { opacity: 0 }}
      />
      <p className="small-picture-note">
        <Icon name="info" size={14} />
        <span>{note}</span>
      </p>
    </div>
  )
}

/** Revit and USD: read natively in the page (the worker's GLB copy only if that fails). Large preview only. */
export function NativeModelViewer({ source, fallback, restricted }: ViewerProps) {
  return <NativeModel key={source.id} source={source} target={source.derivatives} fallback={fallback} restricted={restricted} />
}
