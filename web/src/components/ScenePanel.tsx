// The 3D viewer's scene panel: what the scene is made of, and control over
// what's shown. Prims: the hierarchy, each subtree shown or hidden. Variants:
// each variant set's choice (rosetta recomposes the stage). Layers: the files
// the stage composed from, sublayers turned on or off. Payloads: loaded or not.

import { useState, type ReactNode } from 'react'
import type { UsdSceneControls } from '../../vendor/rosetta/js/src/index.js'
import { formatCount, formatMB } from '../lib/viewer'
import { withLayerMuted, withPayloadUnloaded, withVariant, type Composition, type LayerEntry, type PrimTree } from '../lib/sceneTree'
import { Icon } from './Icon'
import { IconButton } from './ui'

/** Children listed under one prim before "…and N more" (scenes have thousands under one parent). */
const CHILDREN_LISTED = 200

const STATUS: Record<LayerEntry['status'], string> = { loaded: 'Loaded', muted: 'Off', missing: 'Missing', unreadable: 'Unreadable', declined: 'Not fetched', other: 'Not read' }

export type SceneTab = 'prims' | 'variants' | 'layers' | 'payloads'

export function ScenePanel({
  tree,
  hidden,
  onToggle,
  onShowAll,
  layers,
  controls,
  composition,
  onCompose,
  busy,
  tab,
  onTab,
  onClose,
}: {
  tree: PrimTree | null
  /** Prims the person hid (their subtrees go with them). */
  hidden: ReadonlySet<string>
  onToggle: (id: string) => void
  onShowAll: () => void
  layers: LayerEntry[]
  /** rosetta's scene controls (USD): variant sets, sublayers, payloads. */
  controls: UsdSceneControls | null
  /** The choices the stage is open with. */
  composition: Composition
  /** Recompose with new choices (rosetta reopens the stage). */
  onCompose: (c: Composition) => void
  /** Recomposing: choices wait. */
  busy: boolean
  tab: SceneTab
  onTab: (t: SceneTab) => void
  onClose: () => void
}) {
  const [open, setOpen] = useState<ReadonlySet<string>>(() => new Set(tree?.roots ?? []))
  const toggleOpen = (id: string) => setOpen((s) => (s.has(id) ? new Set([...s].filter((x) => x !== id)) : new Set([...s, id])))
  const notLoaded = layers.filter((l) => l.status !== 'loaded' && l.status !== 'muted').length
  const variants = controls?.variantSets ?? []
  const payloads = controls?.payloads ?? []
  const shown: SceneTab = (tab === 'variants' && !variants.length) || (tab === 'payloads' && !payloads.length) ? 'prims' : tab
  const unloaded = new Set(composition.unloadedPayloads)

  const row = (id: string, depth: number, parentHidden: boolean): ReactNode => {
    const n = tree!.byId.get(id)
    if (!n) return null
    const isOpen = open.has(id)
    const off = hidden.has(id)
    const kids = n.children
    const note = n.purpose === 'proxy' || n.purpose === 'guide' ? `${n.purpose} · not drawn` : n.hiddenHere ? 'hidden in the file' : !n.visible ? 'hidden in the file (above)' : null
    return (
      <li key={id}>
        <div className={`scene-row${off || parentHidden || !n.visible ? ' is-hidden' : ''}`} style={{ paddingInlineStart: 4 + depth * 14 }}>
          {kids.length > 0 ? (
            <button type="button" className="scene-twisty" aria-label={isOpen ? `Collapse ${n.name}` : `Expand ${n.name}`} aria-expanded={isOpen} onClick={() => toggleOpen(id)}>
              <Icon name={isOpen ? 'chevron-down' : 'chevron-right'} size={12} />
            </button>
          ) : (
            <span className="scene-twisty" />
          )}
          <label className="scene-check" title={n.path}>
            <input type="checkbox" checked={!off} disabled={parentHidden} onChange={() => onToggle(id)} aria-label={`Show ${n.path}`} />
            <span className="scene-name">{n.name}</span>
          </label>
          {note && <span className="scene-note">{note}</span>}
          {kids.length > 0 && <span className="scene-count">{formatCount(kids.length)}</span>}
        </div>
        {isOpen && kids.length > 0 && (
          <ul>
            {kids.slice(0, CHILDREN_LISTED).map((c) => row(c, depth + 1, parentHidden || off))}
            {kids.length > CHILDREN_LISTED && (
              <li className="scene-more" style={{ paddingInlineStart: 22 + (depth + 1) * 14 }}>
                …and {formatCount(kids.length - CHILDREN_LISTED)} more
              </li>
            )}
          </ul>
        )}
      </li>
    )
  }

  const tabButton = (t: SceneTab, label: string) => (
    <button type="button" role="tab" aria-selected={shown === t} onClick={() => onTab(t)}>
      {label}
    </button>
  )

  return (
    <aside className="scene-panel" aria-label="Scene">
      <div className="scene-head">
        <div className="scene-tabs" role="tablist">
          {tabButton('prims', 'Prims')}
          {variants.length > 0 && tabButton('variants', `Variants · ${formatCount(variants.length)}`)}
          {tabButton('layers', `Layers${notLoaded > 0 ? ` · ${notLoaded} not loaded` : ''}`)}
          {payloads.length > 0 && tabButton('payloads', `Payloads · ${formatCount(payloads.length)}`)}
        </div>
        <IconButton icon="x" label="Close scene panel" onClick={onClose} />
      </div>
      {busy && <p className="scene-hint">Recomposing the stage…</p>}
      {shown === 'prims' &&
        (tree && tree.roots.length > 0 ? (
          <>
            {hidden.size > 0 && (
              <p className="scene-hint">
                {formatCount(hidden.size)} hidden{' '}
                <button type="button" className="link-btn" onClick={onShowAll}>
                  Show all
                </button>
              </p>
            )}
            <ul className="scene-tree">{tree.roots.map((r) => row(r, 0, false))}</ul>
          </>
        ) : (
          <p className="scene-hint">This scene has no hierarchy to show.</p>
        ))}
      {shown === 'variants' && (
        <ul className="scene-layers">
          {variants.map((v) => {
            const chosen = composition.variantSelections[v.prim]?.[v.set] ?? v.selection ?? ''
            return (
              <li key={`${v.prim}:${v.set}`} className="scene-variant">
                <span className="scene-path" title={v.prim}>
                  {v.prim.split('/').pop() || v.prim} <span className="scene-note">{v.set}</span>
                </span>
                <select aria-label={`${v.set} on ${v.prim}`} value={chosen} disabled={busy} onChange={(e) => onCompose(withVariant(composition, v.prim, v.set, e.target.value))}>
                  {chosen === '' && <option value="">(none)</option>}
                  {v.choices.map((c) => (
                    <option key={c} value={c}>
                      {c}
                      {c === v.authoredSelection ? ' (as authored)' : ''}
                    </option>
                  ))}
                </select>
              </li>
            )
          })}
          {controls?.truncated && <li className="scene-more">Only the first {formatCount(controls.limit)} are listed.</li>}
        </ul>
      )}
      {shown === 'layers' && (
        <>
          <ul className="scene-layers">
            {layers.map((l) => (
              <li key={l.path} className={`scene-layer is-${l.status}`} title={l.reason ? `${l.path}\n${l.reason}` : l.path}>
                {l.sublayer ? (
                  <input
                    type="checkbox"
                    checked={l.status !== 'muted'}
                    disabled={busy}
                    aria-label={`Use the sublayer ${l.path}`}
                    onChange={(e) => onCompose(withLayerMuted(composition, l.sublayer!, !e.target.checked))}
                  />
                ) : (
                  <span className="scene-status">{l.root ? 'Root' : STATUS[l.status]}</span>
                )}
                <span className="scene-path">{l.path}</span>
                {l.bytes !== undefined && <span className="scene-count">{formatMB(l.bytes)}</span>}
                {l.reason && l.status !== 'loaded' && <span className="scene-reason">{l.reason}</span>}
              </li>
            ))}
          </ul>
          {layers.length === 1 && layers[0]!.root && <p className="scene-hint">No other layers: this file is self-contained.</p>}
          {layers.some((l) => l.sublayer) && <p className="scene-hint">Turning a sublayer off recomposes the stage without it.</p>}
        </>
      )}
      {shown === 'payloads' && (
        <ul className="scene-layers">
          {payloads.map((p) => (
            <li key={p.prim} className={`scene-layer is-${p.reason === 'missing' ? 'missing' : 'loaded'}`} title={`${p.prim}\n${p.assetPath.resolved || p.assetPath.authored}`}>
              <input
                type="checkbox"
                checked={!unloaded.has(p.prim) && (p.loaded || p.reason === 'unloaded')}
                disabled={busy || p.reason === 'missing'}
                aria-label={`Load the payload at ${p.prim}`}
                onChange={(e) => onCompose(withPayloadUnloaded(composition, p.prim, !e.target.checked))}
              />
              <span className="scene-path">{p.prim}</span>
              {p.reason === 'missing' && <span className="scene-reason">missing: {p.assetPath.authored}</span>}
            </li>
          ))}
        </ul>
      )}
    </aside>
  )
}
