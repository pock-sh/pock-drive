import { Component, Suspense, useEffect, useMemo, useReducer, useRef, useState, type ComponentType, type ReactNode } from 'react'
import { useInRouterContext, useSearchParams } from 'react-router'
import type { DriveNode } from '../api/types'
import { Icon } from '../components/Icon'
import { toast } from '../components/Toast'
import { bareMime } from '../extensions/match'
import { lazyPage } from '../lib/build'
import { useMaybeSession } from '../lib/session'
import { extension } from '../lib/format'
import { pickViewer, rememberChoice, rememberedChoice, typeKey } from './choice'
import { MediaFallback, PreviewLoading } from './common'
import { viewers as defaultRegistry } from './index'
import type { ViewerRegistry } from './registry'
import { sniffSignature } from './signature'
import type { MediaSource } from './source'
import type { Signature, Surface, ViewerDefinition, ViewerFeatures, ViewerFile, ViewerProps } from './types'
import './viewers.css'

// The preview host: picks a viewer for a file from the registry and draws it.
// Gates (no read right, generating, archived) stay in front of it, in
// components/Preview.tsx. A viewer that breaks or gives up hands over to the
// next candidate, with a note saying why; when none is left, the file's card.

export interface ViewerHostProps {
  source: MediaSource
  /** Drive files only: the node the viewer may read more of (databases, versions). */
  node?: DriveNode
  surface: Surface
  large: boolean
  fragment?: string
  restricted?: boolean
  features?: ViewerFeatures
  /** Viewer ids switched off by the operator (/config viewers_disabled). */
  disabled?: readonly string[]
  /** Drawn under the viewer unless it fills the stage itself (the drive's file info). */
  after?: ReactNode
  /** Tests: a registry of their own. */
  registry?: ViewerRegistry
}

/** The facts a matcher sees, from what the caller already has. */
export function viewerFile(p: Pick<ViewerHostProps, 'source' | 'surface' | 'large' | 'features'>, signature?: Signature | null): ViewerFile {
  const s = p.source
  return {
    kind: s.kind,
    name: s.name,
    ext: extension(s.name),
    mime: bareMime(s.mime),
    rawMime: s.mime ?? '',
    size: s.size,
    signature,
    surface: p.surface,
    large: p.large,
    features: p.features ?? {},
    textAvailable: !!s.loadChunks,
    indexed: s.indexed,
    hasDerivatives: !!s.derivatives,
    forced: s.renderer,
  }
}

export function ViewerHost(props: ViewerHostProps) {
  // ?viewer=<id> picks a candidate where there's a router (links reproduce the view).
  return useInRouterContext() ? <RoutedHost {...props} /> : <HostCore {...props} param={null} />
}

function RoutedHost(props: ViewerHostProps) {
  const [search, setSearch] = useSearchParams()
  const param = search.get('viewer')
  return (
    <HostCore
      {...props}
      param={param}
      setParam={(id) =>
        setSearch(
          (prev) => {
            const next = new URLSearchParams(prev)
            next.set('viewer', id)
            return next
          },
          { replace: true, preventScrollReset: true },
        )
      }
    />
  )
}

interface Failure {
  id: string
  label: string
  reason: string
}

function HostCore(props: ViewerHostProps & { param: string | null; setParam?: (id: string) => void }) {
  const { source: s, node, large, fragment, restricted, after, param, setParam } = props
  const registry = props.registry ?? defaultRegistry
  const features = useMemo(() => props.features ?? {}, [props.features])
  // A remembered "view as" is the signed-in person's own (none on link pages).
  const userId = useMaybeSession()?.me.user.id
  // Per file version: what its bytes say, which viewers failed, and a choice made here.
  const [sig, setSig] = useState<{ id: string; value: Signature | null } | null>(null)
  const [failed, setFailed] = useState<{ id: string; items: Failure[] }>({ id: s.id, items: [] })
  const [chosen, setChosen] = useState<{ id: string; viewer: string } | null>(null)
  // The remembered choice lives in storage: a change to it re-renders through this.
  const [, bump] = useReducer((x: number) => x + 1, 0)
  const signature = sig?.id === s.id ? sig.value : undefined
  const failures = failed.id === s.id ? failed.items : []

  const file = viewerFile({ source: s, surface: props.surface, large, features }, signature)
  const resolution = registry.resolve(file, { disabled: props.disabled })
  // Only the big preview reads a file's first bytes, and only when a viewer that would win needs them.
  const sniff = resolution.needsSignature && large && signature === undefined
  useEffect(() => {
    if (!sniff) return
    let live = true
    void sniffSignature(s).then((value) => live && setSig({ id: s.id, value }))
    return () => {
      live = false
    }
  }, [sniff, s])

  const fallback = <MediaFallback name={s.name} mime={s.mime} kind={s.kind} thumbnailSrc={s.thumbnailSrc} large={large} restricted={restricted} downloadHref={large ? s.downloadHref : undefined} />
  if (sniff) return <PreviewLoading block />

  const candidates = resolution.candidates.filter((c) => !failures.some((f) => f.id === c.id))
  const key = typeKey(file)
  const remembered = rememberedChoice(key, userId)
  const def = pickViewer(candidates, { param: chosen?.id === s.id ? chosen.viewer : param, remembered })
  const note = failures.length > 0 ? <FailureNote failures={failures} now={def} /> : null

  if (!def) {
    const last = failures[failures.length - 1]
    return (
      <>
        {last ? <MediaFallback name={s.name} mime={s.mime} kind={s.kind} large={large} restricted={restricted} reason={`Couldn’t show this file: ${last.reason}`} downloadHref={large ? s.downloadHref : undefined} /> : fallback}
        {after}
      </>
    )
  }
  // The side panel shows these as their picture, without loading them.
  if (!large && def.small === 'picture') {
    return (
      <>
        {fallback}
        {after}
      </>
    )
  }

  const fail = (d: ViewerDefinition, reason: string) => {
    console.warn(`[drive-viewer] ${d.id}`, reason)
    setFailed((cur) => {
      const items = cur.id === s.id ? cur.items : []
      return items.some((f) => f.id === d.id) ? cur : { id: s.id, items: [...items, { id: d.id, label: d.label, reason }] }
    })
  }
  const choose = (id: string) => {
    if (!candidates.some((c) => c.id === id)) return
    setChosen({ id: s.id, viewer: id })
    setParam?.(id)
  }
  const isDefault = (remembered && candidates.some((c) => c.id === remembered) ? remembered : candidates[0]!.id) === def.id
  // This viewer opens these files because the person said so (not because it's the best match).
  const rememberedHere = isDefault && remembered === def.id && def.id !== candidates[0]!.id
  const keep = (id: string | null, message: string, undoTo: string | null) => {
    rememberChoice(key, id, userId)
    setChosen({ id: s.id, viewer: def.id })
    bump()
    toast(message, {
      action: {
        label: 'Undo',
        onClick: () => {
          rememberChoice(key, undoTo, userId)
          bump()
        },
      },
    })
  }
  const switcher =
    large && candidates.length > 1 ? (
      <ViewerSwitch
        candidates={candidates}
        current={def.id}
        onChoose={choose}
        canRemember={!isDefault}
        onRemember={() => keep(def.id === candidates[0]!.id ? null : def.id, `Files like this will open as ${def.label} from now on.`, remembered)}
        remembered={rememberedHere}
        onForget={() => keep(null, `Files like this will open as ${candidates[0]!.label} again.`, remembered)}
      />
    ) : null
  const Viewer = componentFor(def)
  const viewerProps: ViewerProps = {
    source: s,
    node,
    large,
    fragment,
    restricted,
    features,
    signature,
    fallback,
    onUnsupported: (reason) => fail(def, reason),
    switcher: def.capabilities?.placesSwitcher ? switcher : undefined,
    onChoose: choose,
    alternatives: candidates.filter((c) => c.id !== def.id).map((c) => ({ id: c.id, label: c.label })),
  }
  let body: ReactNode = (
    <ViewerBoundary key={`${def.id}|${s.id}`} onError={(e) => fail(def, e.message.slice(0, 160) || 'it stopped')}>
      {def.load ? (
        <Suspense fallback={<PreviewLoading block={large} />}>
          <Viewer {...viewerProps} />
        </Suspense>
      ) : (
        <Viewer {...viewerProps} />
      )}
    </ViewerBoundary>
  )
  const bar = switcher && !def.capabilities?.placesSwitcher ? switcher : null
  if (bar || note) {
    body = (
      <div className="viewer-host">
        {(bar || note) && (
          <div className="viewer-host-bar">
            {bar}
            {note}
          </div>
        )}
        <div className="viewer-host-stage">{body}</div>
      </div>
    )
  }
  return (
    <>
      {body}
      {!def.capabilities?.fullStage && after}
    </>
  )
}

const lazyViewers = new Map<string, ComponentType<ViewerProps>>()

function componentFor(def: ViewerDefinition): ComponentType<ViewerProps> {
  if (def.component) return def.component
  let c = lazyViewers.get(def.id)
  if (!c) {
    c = lazyPage(def.load!)
    lazyViewers.set(def.id, c)
  }
  return c
}

/** Catches a viewer breaking (a bug, bad data, a chunk that won't load): the host moves on instead of a blank stage. */
class ViewerBoundary extends Component<{ children: ReactNode; onError: (e: Error) => void }, { error: Error | null }> {
  override state: { error: Error | null } = { error: null }
  static getDerivedStateFromError(error: unknown) {
    return { error: error instanceof Error ? error : new Error(String(error)) }
  }
  override componentDidCatch(error: unknown) {
    this.props.onError(error instanceof Error ? error : new Error(String(error)))
  }
  override render() {
    return this.state.error ? null : this.props.children
  }
}

/** "Couldn't open as Project: …. Showing Database." */
function FailureNote({ failures, now }: { failures: Failure[]; now?: ViewerDefinition }) {
  const last = failures[failures.length - 1]!
  return (
    <p className="viewer-note" role="status">
      <Icon name="info" size={14} />
      <span>
        Couldn’t open as {last.label}: {last.reason}
        {now ? ` Showing ${now.label}.` : ''}
      </span>
    </p>
  )
}

/** The "view as" switch: one click between the viewers that can show this file. */
export function ViewerSwitch({
  candidates,
  current,
  onChoose,
  canRemember,
  onRemember,
  remembered = false,
  onForget,
}: {
  candidates: readonly ViewerDefinition[]
  current: string
  onChoose: (id: string) => void
  canRemember: boolean
  onRemember: () => void
  /** The current viewer is the person's remembered choice: say so, with a way back to the default. */
  remembered?: boolean
  onForget?: () => void
}) {
  const group = useRef<HTMLDivElement>(null)
  const label = candidates.find((c) => c.id === current)?.label ?? ''
  return (
    <div className="viewer-switch">
      <div className="segmented" role="group" aria-label="View as" ref={group}>
        {candidates.map((c) => (
          <button key={c.id} type="button" className={c.id === current ? 'is-on' : ''} aria-pressed={c.id === current} onClick={() => onChoose(c.id)}>
            {c.icon && <Icon name={c.icon} size={14} />}
            <span>{c.label}</span>
          </button>
        ))}
      </div>
      {canRemember && (
        <button
          type="button"
          className="viewer-remember"
          onClick={() => {
            // This button goes away once remembered: focus stays on the viewer now chosen, not the page.
            group.current?.querySelector<HTMLElement>('[aria-pressed="true"]')?.focus()
            onRemember()
          }}
        >
          Always open these files this way
        </button>
      )}
      {!canRemember && remembered && onForget && (
        <span className="viewer-remembered">
          <span>Always opens as {label}</span>
          <button
            type="button"
            className="viewer-remember"
            onClick={() => {
              group.current?.querySelector<HTMLElement>('[aria-pressed="true"]')?.focus()
              onForget()
            }}
          >
            Use the default
          </button>
        </span>
      )}
    </div>
  )
}
