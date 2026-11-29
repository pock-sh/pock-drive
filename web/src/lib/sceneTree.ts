// The scene panel's model of a streamed USD/Revit scene: its prim hierarchy
// (rosetta's SceneNode records, as rosetta-three keeps them on adapter.nodes),
// hiding whole subtrees (rosetta-three's SceneAdapter.setNodeVisible), the
// stage's composition choices (variants, muted sublayers, unloaded payloads:
// rosetta reopens with them) and the layers it composed.

import type { UsdSceneControls } from '../../vendor/rosetta/js/src/index.js'

export interface PrimNode {
  id: string
  path: string
  name: string
  parent: string | null
  /** Drawn as the file has it (rosetta's effective `visible`: authored visibility down the ancestors, a drawn purpose). */
  visible: boolean
  /** `invisible` authored on this prim itself. */
  hiddenHere: boolean
  /** Effective purpose: proxy and guide geometry isn't drawn. */
  purpose: 'default' | 'render' | 'proxy' | 'guide'
  children: string[]
}

export interface PrimTree {
  roots: string[]
  byId: Map<string, PrimNode>
}

/** The hierarchy from rosetta's node records (any order; a parent missing from the records makes a root). */
export function primTree(nodes: Iterable<{ id: string; path?: string; name?: string; parent?: string | null; visible?: boolean; authoredVisible?: boolean; purpose?: string }>): PrimTree {
  const byId = new Map<string, PrimNode>()
  for (const n of nodes) {
    const path = n.path ?? n.id
    const purpose = n.purpose === 'render' || n.purpose === 'proxy' || n.purpose === 'guide' ? n.purpose : 'default'
    byId.set(n.id, { id: n.id, path, name: n.name || path.split('/').pop() || path, parent: n.parent ?? null, visible: n.visible !== false, hiddenHere: n.authoredVisible === false, purpose, children: [] })
  }
  const roots: string[] = []
  for (const n of byId.values()) {
    const parent = n.parent !== null ? byId.get(n.parent) : undefined
    if (parent) parent.children.push(n.id)
    else roots.push(n.id)
  }
  const byPath = (a: string, b: string) => (byId.get(a)!.path < byId.get(b)!.path ? -1 : 1)
  roots.sort(byPath)
  for (const n of byId.values()) n.children.sort(byPath)
  return { roots, byId }
}

/** Every node under the hidden ones (themselves included). */
export function hiddenSet(tree: PrimTree, hidden: Iterable<string>): Set<string> {
  const out = new Set<string>()
  const stack = [...hidden]
  while (stack.length) {
    const id = stack.pop()!
    if (out.has(id)) continue
    out.add(id)
    stack.push(...(tree.byId.get(id)?.children ?? []))
  }
  return out
}

/** One entry of the panel's layer list: a file the open read or went without, and why. */
export interface LayerEntry {
  path: string
  /** The file that was opened (the stage's root layer). */
  root?: boolean
  /** A sublayer of the stage, which can be turned off (muted): its identifier as rosetta takes it in mutedLayers. */
  sublayer?: string
  status: 'loaded' | 'missing' | 'unreadable' | 'declined' | 'muted' | 'other'
  reason?: string
  bytes?: number
}

const LAYER_FILE = /\.(usda?|usdc|usdz)$/i

/**
 * The stage's layers: the opened root first, then what rosetta asked for and what came of it, and what it reports it
 * composed without (summary.missingLayers): loaded ones first, then the rest, each path once. Textures and MDL
 * modules aren't layers and stay out.
 */
export function layerEntries(
  resolved: readonly { path: string; outcome: string; bytes?: number; code?: string }[],
  missing: readonly { path: string; reason: string }[],
  /** The opened file itself, listed first: rosetta never asks for it. */
  root?: { path: string; bytes?: number },
  /** rosetta's scene controls: the stage's sublayers (also those it read itself, in ranges), muted or not. */
  controls?: Pick<UsdSceneControls, 'layers'> | null,
): LayerEntry[] {
  const out = new Map<string, LayerEntry>()
  const isLayer = (p: string) => LAYER_FILE.test(p.split(/[?#]/)[0]!)
  for (const r of resolved) {
    if (!isLayer(r.path) || out.get(r.path)?.status === 'loaded') continue
    const status: LayerEntry['status'] = r.outcome === 'file' ? 'loaded' : r.outcome === 'missing' ? 'missing' : r.outcome === 'url' || r.outcome === 'outside' ? 'declined' : 'other'
    out.set(r.path, { path: r.path, status, ...(status !== 'loaded' ? { reason: r.code ?? r.outcome } : {}), ...(r.bytes !== undefined ? { bytes: r.bytes } : {}) })
  }
  for (const m of missing) {
    // rosetta's word wins: a layer the page fetched can still be unreadable to it.
    const reason = m.reason
    const status: LayerEntry['status'] = reason.startsWith('unreadable') ? 'unreadable' : reason.startsWith('missing') ? 'missing' : 'declined'
    out.set(m.path, { ...out.get(m.path), path: m.path, status, reason })
  }
  for (const l of controls?.layers ?? []) {
    if (l.kind !== 'sublayer') continue
    const path = l.identifier.resolved || l.identifier.authored
    const was = out.get(path)
    const status: LayerEntry['status'] = l.muted ? 'muted' : l.missing ? (was?.status === 'unreadable' ? 'unreadable' : 'missing') : 'loaded'
    out.set(path, { ...was, path, status, sublayer: l.identifier.authored || path })
  }
  const order = { loaded: 0, muted: 1, unreadable: 2, missing: 3, declined: 4, other: 5 }
  const rest = [...out.values()].filter((e) => e.path !== root?.path).sort((a, b) => order[a.status] - order[b.status] || (a.path < b.path ? -1 : 1))
  return root ? [{ path: root.path, root: true, status: 'loaded', ...(root.bytes !== undefined ? { bytes: root.bytes } : {}) }, ...rest] : rest
}

/** What the person chose for the stage's composition: rosetta opens (and reopens) with it. */
export interface Composition {
  /** Prim path → variant set → choice. */
  variantSelections: Record<string, Record<string, string>>
  /** Sublayers turned off (rosetta's mutedLayers: authored or resolved identifiers). */
  mutedLayers: string[]
  /** Prims whose payloads are unloaded (here and below). */
  unloadedPayloads: string[]
}

export const AS_AUTHORED: Composition = { variantSelections: {}, mutedLayers: [], unloadedPayloads: [] }

/** The open options for a composition, leaving out what's as authored (rosetta keeps its cache keys then). */
export function compositionOptions(c: Composition): { variantSelections?: Composition['variantSelections']; mutedLayers?: string[]; unloadedPayloads?: string[] } {
  return {
    ...(Object.keys(c.variantSelections).length ? { variantSelections: c.variantSelections } : {}),
    ...(c.mutedLayers.length ? { mutedLayers: c.mutedLayers } : {}),
    ...(c.unloadedPayloads.length ? { unloadedPayloads: c.unloadedPayloads } : {}),
  }
}

/** A stable key for a composition (React remounts the stage when it changes). */
export function compositionKey(c: Composition): string {
  const sorted = (o: Record<string, Record<string, string>>) => Object.keys(o).sort().map((p) => [p, Object.keys(o[p]!).sort().map((k) => [k, o[p]![k]])])
  return JSON.stringify([sorted(c.variantSelections), [...c.mutedLayers].sort(), [...c.unloadedPayloads].sort()])
}

export function withVariant(c: Composition, prim: string, set: string, choice: string): Composition {
  return { ...c, variantSelections: { ...c.variantSelections, [prim]: { ...c.variantSelections[prim], [set]: choice } } }
}

const toggled = (list: string[], item: string, on: boolean) => (on ? (list.includes(item) ? list : [...list, item]) : list.filter((x) => x !== item))

export function withLayerMuted(c: Composition, layer: string, muted: boolean): Composition {
  return { ...c, mutedLayers: toggled(c.mutedLayers, layer, muted) }
}

export function withPayloadUnloaded(c: Composition, prim: string, unloaded: boolean): Composition {
  return { ...c, unloadedPayloads: toggled(c.unloadedPayloads, prim, unloaded) }
}
