import '@xyflow/react/dist/base.css'
import '../../styles/transformCanvas.css'
import { useCallback, useEffect, useMemo, useRef, useState, type MutableRefObject, type ReactNode } from 'react'
import {
  Background,
  BackgroundVariant,
  Controls,
  Handle,
  Position,
  ReactFlow,
  ReactFlowProvider,
  getBezierPath,
  getViewportForBounds,
  useNodesInitialized,
  useReactFlow,
  type Connection,
  type ConnectionLineComponentProps,
  type Edge,
  type EdgeChange,
  type FinalConnectionState,
  type Node,
  type NodeChange,
  type NodeProps,
} from '@xyflow/react'
import type { Graph, GraphInput, GraphNode, GraphOutput, Problem } from '../../api/transforms'
import { Icon } from '../../components/Icon'
import { Badge, Button, IconButton } from '../../components/ui'
import { plural } from '../../lib/format'
import {
  NODE_WIDTH,
  addCanvasOutput,
  addStep,
  autoLayout,
  canvasFromGraph,
  canvasWords,
  checkConnection,
  connect,
  deleteFromCanvas,
  eachChanges,
  identityOf,
  loadPositions,
  localProblems,
  persistKeys,
  problemsByNode,
  savePositions,
  setEach,
  trackIdentity,
  wireRef,
  type CanvasKind,
  type CanvasModel,
  type CanvasNode,
  type CanvasPort,
  type Endpoint,
  type Identity,
  type NodeProblems,
  type PanelTools,
  type XY,
} from '../../lib/transformCanvas'
import { addInput, outputMode, renameStepAt, type OpInfo } from '../../lib/transformGraph'
import { whereProblem, type Where } from '../../lib/transformProblems'
import { ClassBadge } from './TransformsShared'

/** What the graph view keeps while the editor is open, across switches to the form or the JSON. */
export interface CanvasMemory {
  /** Node positions by identity (a new transform has no id to store them under yet). */
  positions?: Record<string, XY>
  ident?: { graph: Graph; ids: Identity }
  selected?: string | null
  /** The user's choice to show or hide the palette; unset lets the width decide. */
  palette?: boolean
  /** The canvas's last edit, so Undo survives a look at the form or the JSON. */
  last?: LastEdit | null
}

/** Ask the view to select (and show) the node a problem is on. `n` makes a repeat a new request. */
export type CanvasReveal = Where & { n: number }

export interface TransformCanvasProps {
  graph: Graph
  onChange: (g: Graph) => void
  ops: Map<string, OpInfo>
  /** The editor's problems: the server's (live check or save) and its own. */
  problems: readonly Problem[]
  /** Remembers node positions for a saved transform, in this browser. */
  transformId: string | null
  memory: MutableRefObject<CanvasMemory | null>
  reveal?: CanvasReveal | null
  /** Called once the side panel shows a newly selected node (to focus a field in it). */
  onPanel?: () => void
  /** The side panel's fields for the selected node; `tools` wire it as the canvas does (a step or an output). */
  renderPanel: (node: CanvasNode, tools?: PanelTools) => ReactNode
}

/** The canvas's last edit, for Undo while the graph is still what it made. */
export interface LastEdit {
  before: Graph
  after: Graph
  /** How the edit changed what steps run once per file of. */
  notes: string[]
}

type NodeData = {
  node: CanvasNode
  op?: OpInfo
  problems?: NodeProblems
  connected: string[]
}
type FlowNode = Node<NodeData, 'tf'>

const NODE_TYPES = { tf: TfNode }
const KIND_WORDS: Record<CanvasKind, string> = { input: 'Input', step: 'Step', output: 'Output' }
const FIT = { padding: 0.12, maxZoom: 1 }
/** Below this the canvas is too narrow for the palette, the graph and the panel side by side. */
const ROOMY = 1180
/** Don't shrink the graph past this to fit it next to the panel; show the selected node instead. */
const READABLE_ZOOM = 0.6
/** Space above the graph when it's fitted. */
const TOP_GAP = 28

/**
 * The transform as a graph: inputs on the left, steps by depth, outputs on the
 * right. Every edit goes through the same graph object the form and the JSON
 * edit (lib/transformCanvas.ts); positions stay in this browser.
 */
export default function TransformCanvas(props: TransformCanvasProps) {
  return (
    <ReactFlowProvider>
      <Canvas {...props} />
    </ReactFlowProvider>
  )
}

let minted = 0
const mint = (kind: CanvasKind) => `${kind}-${++minted}`

function Canvas({ graph, onChange, ops, problems, transformId, memory, reveal, onPanel, renderPanel }: TransformCanvasProps) {
  const flow = useReactFlow<FlowNode, Edge>()
  const wrap = useRef<HTMLDivElement>(null)
  const stage = useRef<HTMLDivElement>(null)
  if (!memory.current) memory.current = {}
  const mem = memory.current

  /** Stable ids for the graph's parts, carried across edits (reorder, rename). Cached per graph object. */
  const identify = (g: Graph): Identity => {
    if (mem.ident?.graph === g) return mem.ident.ids
    const ids = trackIdentity(mem.ident ?? null, g, mint)
    mem.ident = { graph: g, ids }
    return ids
  }
  const ids = identify(graph)
  const model = useMemo(() => canvasFromGraph(graph, ops), [graph, ops])
  const layout = useMemo(() => autoLayout(model), [model])
  const keyOf = useCallback((n: CanvasNode) => identityOf(ids, n) ?? n.id, [ids])

  const [placed, setPlacedState] = useState<Record<string, XY>>(() => mem.positions ?? fromStored(loadPositions(transformId), model, ids))
  const [measured, setMeasured] = useState<Record<string, { width: number; height: number }>>({})
  const [selKey, setSelKeyState] = useState<string | null>(mem.selected ?? null)
  const [selEdge, setSelEdge] = useState<string | null>(null)
  const [refusal, setRefusal] = useState<string | null>(null)
  const [last, setLastState] = useState<LastEdit | null>(mem.last ?? null)
  const setLast = (l: LastEdit | null) => {
    mem.last = l
    setLastState(l)
  }
  const undoable = last && last.after === graph ? last : null
  const [paletteChoice, setPaletteChoice] = useState<boolean | undefined>(mem.palette)
  const [width, setWidth] = useState(0)
  const selectedNode = selKey ? (model.nodes.find((n) => keyOf(n) === selKey) ?? null) : null
  const showPalette = paletteChoice ?? !(selectedNode && width > 0 && width < ROOMY)

  const setSelKey = (k: string | null) => {
    mem.selected = k
    setSelKeyState(k)
  }
  const select = (canvasId: string | null) => {
    const n = canvasId ? model.nodes.find((x) => x.id === canvasId) : null
    setSelKey(n ? keyOf(n) : null)
  }

  const setPlaced = useCallback(
    (next: Record<string, XY>) => {
      mem.positions = next
      setPlacedState(next)
    },
    [mem],
  )
  // Store positions under names that outlive the session, only for nodes that still exist.
  useEffect(() => {
    if (!Object.keys(placed).length) return savePositions(transformId, {})
    savePositions(transformId, toStored(placed, model, ids))
  }, [placed, model, ids, transformId])

  // The editor asks for a node (a problem's): select it.
  useEffect(() => {
    if (!reveal) return
    const n = model.nodes.find((x) => x.kind === reveal.kind && x.index === reveal.index)
    if (n) setSelKey(keyOf(n))
    // Only a new request selects; the model changing under an old one doesn't.
  }, [reveal])
  const panelFor = selectedNode ? keyOf(selectedNode) : null
  useEffect(() => {
    if (panelFor) onPanel?.()
  }, [panelFor, onPanel])

  // Fit the graph to the canvas whenever the canvas changes size (the panel or palette opening or
  // closing, the window resizing), keeping the selected node in view and readable.
  const selectedId = selectedNode?.id ?? null
  const selectedRef = useRef<string | null>(selectedId)
  selectedRef.current = selectedId
  const fit = useCallback(
    (duration = 200) => {
      const r = stage.current?.getBoundingClientRect()
      const all = flow.getNodes()
      if (!r || !r.width || !r.height || !all.length) return
      const b = flow.getNodesBounds(all)
      const view = getViewportForBounds(b, r.width, r.height, 0.25, FIT.maxZoom, FIT.padding)
      const sel = selectedRef.current ? flow.getInternalNode(selectedRef.current) : undefined
      // Too small to read beside the panel: keep the selected node readable and in view instead.
      if (sel && view.zoom < READABLE_ZOOM) {
        const zoom = READABLE_ZOOM
        const w = sel.measured.width ?? NODE_WIDTH
        const h = sel.measured.height ?? 120
        const cx = sel.internals.positionAbsolute.x + w / 2
        view.zoom = zoom
        view.x = r.width / 2 - cx * zoom
        view.y = TOP_GAP - b.y * zoom
        const bottom = (sel.internals.positionAbsolute.y + h) * zoom + view.y
        if (bottom > r.height - TOP_GAP) view.y = r.height / 2 - (sel.internals.positionAbsolute.y + h / 2) * zoom
      } else if (b.height * view.zoom + 2 * TOP_GAP < r.height) {
        // A wide graph in a tall canvas: start at the top rather than float in the middle.
        view.y = TOP_GAP - b.y * view.zoom
      }
      void flow.setViewport(view, duration ? { duration } : undefined)
    },
    [flow],
  )
  // Once the nodes have their sizes, fit (top-aligned) without animating.
  const ready = useNodesInitialized()
  const fitted = useRef(false)
  useEffect(() => {
    if (!ready || fitted.current) return
    fitted.current = true
    fit(0)
  }, [ready, fit])
  useEffect(() => {
    const el = stage.current
    const outer = wrap.current
    if (!el || !outer || typeof ResizeObserver === 'undefined') return
    let last = el.getBoundingClientRect().width
    let raf = 0
    const ro = new ResizeObserver(() => {
      setWidth(outer.getBoundingClientRect().width)
      const w = el.getBoundingClientRect().width
      if (Math.abs(w - last) < 2) return
      last = w
      cancelAnimationFrame(raf)
      raf = requestAnimationFrame(() => fit())
    })
    ro.observe(el)
    ro.observe(outer)
    return () => {
      ro.disconnect()
      cancelAnimationFrame(raf)
    }
  }, [fit])

  // A newly selected node that's out of view (or cut off) is brought into it.
  useEffect(() => {
    if (!selectedId) return
    const raf = requestAnimationFrame(() => {
      const n = flow.getInternalNode(selectedId)
      const r = stage.current?.getBoundingClientRect()
      if (!n || !r || !r.width) return
      const { x, y, zoom } = flow.getViewport()
      const w = n.measured.width ?? NODE_WIDTH
      const h = n.measured.height ?? 120
      const left = n.internals.positionAbsolute.x * zoom + x
      const top = n.internals.positionAbsolute.y * zoom + y
      if (left >= 0 && top >= 0 && left + w * zoom <= r.width && top + h * zoom <= r.height) return
      const cx = n.internals.positionAbsolute.x + w / 2
      const cy = n.internals.positionAbsolute.y + h / 2
      void flow.setViewport({ x: r.width / 2 - cx * zoom, y: r.height / 2 - cy * zoom, zoom }, { duration: 200 })
    })
    return () => cancelAnimationFrame(raf)
  }, [selectedId, flow])

  // The server's problems, and what its check (run here) finds in the graph as it is now, before it answers.
  const shown = useMemo(() => {
    const own = localProblems(graph, ops).filter((l) => !problems.some((p) => p.path === l.path && p.message === l.message))
    return problemsByNode(model, [...problems, ...own], (path) => whereProblem(path, graph))
  }, [model, graph, ops, problems])

  /** Every canvas edit lands here: remembered for Undo, with a note when it changed how a step runs. */
  const apply = (next: Graph) => {
    if (next === graph) return
    setRefusal(null)
    setLast({ before: graph, after: next, notes: eachChanges(graph, next, ops) })
    onChange(next)
  }
  const undo = () => {
    if (!undoable) return
    setLast(null)
    setRefusal(null)
    onChange(undoable.before)
  }

  /** The panel's selects for a step or an output, through the same gate as the canvas. */
  const tools: PanelTools | undefined =
    selectedNode && selectedNode.kind !== 'input'
      ? {
          refusal: (handle, ref) => {
            const r = wireRef(graph, ops, { node: selectedNode.id, handle }, ref, model)
            return 'error' in r ? r.error : null
          },
          wire: (handle, ref) => {
            const r = wireRef(graph, ops, { node: selectedNode.id, handle }, ref, model)
            if ('error' in r) setRefusal(r.error)
            else apply(r.graph)
          },
          eachRefusal: (each) => {
            const r = setEach(graph, ops, selectedNode.index, each)
            return 'error' in r ? r.error : null
          },
          setEach: (each) => {
            const r = setEach(graph, ops, selectedNode.index, each)
            if ('error' in r) setRefusal(r.error)
            else apply(r.graph)
          },
          rename: (to) => apply(renameStepAt(graph, selectedNode.index, to)),
        }
      : undefined

  const nodes: FlowNode[] = useMemo(() => {
    const connected = new Map<string, string[]>()
    for (const e of model.edges) {
      connected.set(e.target, [...(connected.get(e.target) ?? []), e.targetHandle])
      connected.set(e.source, [...(connected.get(e.source) ?? []), e.sourceHandle])
    }
    return model.nodes.map((n) => ({
      id: n.id,
      type: 'tf' as const,
      position: placed[keyOf(n)] ?? layout[n.id] ?? { x: 0, y: 0 },
      data: { node: n, op: n.kind === 'step' ? ops.get((n.data as GraphNode).op) : undefined, problems: shown.get(n.id), connected: connected.get(n.id) ?? [] },
      selected: n.id === selectedId,
      ariaLabel: `${KIND_WORDS[n.kind]} ${n.name || '(unnamed)'}`,
      width: NODE_WIDTH,
      ...(measured[n.id] ? { measured: measured[n.id] } : {}),
    }))
  }, [model, placed, layout, ops, shown, selectedId, measured, keyOf])

  const edges: Edge[] = useMemo(
    () =>
      model.edges.map((e) => {
        const bad = !!shown.get(e.target)?.byHandle[e.targetHandle]?.length
        return {
          id: e.id,
          source: e.source,
          sourceHandle: e.sourceHandle,
          target: e.target,
          targetHandle: e.targetHandle,
          selected: e.id === selEdge,
          className: [e.targetHandle === 'probe' ? 'is-probe' : '', e.set ? 'is-set' : '', bad ? 'has-problem' : ''].filter(Boolean).join(' ') || undefined,
          ariaLabel: `Wire to ${e.target.replace(/^\w+:/, '')} ${e.targetHandle.replace(/^in:/, '')}`,
        }
      }),
    [model, selEdge, shown],
  )

  const onNodesChange = (changes: NodeChange<FlowNode>[]) => {
    let dims: typeof measured | null = null
    let pos: Record<string, XY> | null = null
    for (const c of changes) {
      if (c.type === 'dimensions' && c.dimensions) {
        dims ??= { ...measured }
        dims[c.id] = c.dimensions
      } else if (c.type === 'position') {
        // The first drag fixes every node where it is, so the rest don't re-flow around it.
        pos ??= Object.fromEntries(nodes.map((n) => [keyOf(n.data.node), n.position]))
        const n = model.nodes.find((x) => x.id === c.id)
        if (c.position && n) pos[keyOf(n)] = c.position
      }
    }
    if (dims) setMeasured(dims)
    if (pos) setPlaced(pos)
    const sel = changes.filter((c) => c.type === 'select')
    const on = sel.find((c) => c.selected)
    if (on) {
      select(on.id)
      setSelEdge(null)
    } else if (sel.some((c) => !c.selected && c.id === selectedId)) select(null)
  }

  const onEdgesChange = (changes: EdgeChange<Edge>[]) => {
    for (const c of changes) {
      if (c.type !== 'select') continue
      if (c.selected) setSelEdge(c.id)
      else setSelEdge((cur) => (cur === c.id ? null : cur))
    }
  }

  const endpoints = (c: Connection | Edge): [Endpoint, Endpoint] => [
    { node: c.source, handle: c.sourceHandle ?? '' },
    { node: c.target, handle: c.targetHandle ?? '' },
  ]

  const onConnect = (c: Connection) => {
    const r = connect(graph, ops, ...endpoints(c), model)
    if ('error' in r) setRefusal(r.error)
    else apply(r.graph)
  }

  const onConnectEnd = (_e: unknown, state: FinalConnectionState) => {
    if (!state.fromHandle || !state.toHandle || state.isValid) return
    const [a, b] = [state.fromHandle, state.toHandle]
    const [s, t] = a.type === 'source' ? [a, b] : [b, a]
    if (s.type === t.type) {
      setRefusal(s.type === 'source' ? 'Connect a result to a port that reads, not to another result.' : 'Connect a port that reads to a result, not to another port that reads.')
      return
    }
    const check = checkConnection(graph, ops, { node: s.nodeId, handle: s.id ?? '' }, { node: t.nodeId, handle: t.id ?? '' }, model)
    if (!check.ok) setRefusal(check.reason)
  }

  const remove = (sel: { nodes?: string[]; edges?: string[] }) => {
    apply(deleteFromCanvas(graph, ops, sel))
    setSelEdge(null)
  }

  /** A new node goes where the user is looking once they've arranged things; until then the layout places it. */
  const placeNew = (g: Graph, kind: CanvasKind, index: number) => {
    const key = identityOf(identify(g), { kind, index })
    if (!key) return
    setSelKey(key)
    if (!Object.keys(placed).length) return
    const r = stage.current?.getBoundingClientRect()
    if (!r || !r.width) return
    const p = flow.screenToFlowPosition({ x: r.left + r.width / 2, y: r.top + r.height / 2 })
    const nudge = (Object.keys(placed).length % 5) * 16
    setPlaced({ ...placed, [key]: { x: p.x - NODE_WIDTH / 2 + nudge, y: p.y - 40 + nudge } })
  }

  const addOp = (op: OpInfo) => {
    const r = addStep(graph, op)
    placeNew(r.graph, 'step', r.index)
    onChange(r.graph)
  }
  const addIn = () => {
    const r = addInput(graph)
    const index = Object.keys(r.graph.inputs ?? {}).indexOf(r.name)
    placeNew(r.graph, 'input', index)
    onChange(r.graph)
  }
  const addOut = () => {
    const r = addCanvasOutput(graph)
    placeNew(r.graph, 'output', r.index)
    onChange(r.graph)
  }
  const tidy = () => {
    setPlaced({})
    requestAnimationFrame(() => fit())
  }
  const togglePalette = () => {
    mem.palette = !showPalette
    setPaletteChoice(!showPalette)
  }

  const cls = ['tfc', selectedNode ? 'has-panel' : '', showPalette ? 'has-palette' : ''].filter(Boolean).join(' ')
  return (
    <div className={cls} ref={wrap}>
      {showPalette && <Palette ops={ops} onOp={addOp} onInput={addIn} onOutput={addOut} />}
      <div className="tfc-stage">
        <div className="tfc-bar nokey">
          <Button size="s" variant="ghost" icon={showPalette ? 'chevron-left' : 'plus'} onClick={togglePalette} aria-expanded={showPalette} title={showPalette ? 'Hide the list of steps' : 'Show the list of steps to add'}>
            {showPalette ? 'Hide steps' : 'Add'}
          </Button>
          {refusal ? (
            <p className="tfc-refusal" role="alert">
              <Icon name="alert" size={15} /> <span>Can’t connect: {refusal}</span>
              <IconButton icon="x" label="Dismiss" size={15} onClick={() => setRefusal(null)} />
            </p>
          ) : (
            <p className="tfc-hint muted">Drag a result (right side) onto a port (left side). Delete removes what’s selected.</p>
          )}
          <span className="panel-bar-gap" />
          {undoable && !undoable.notes.length && (
            <Button size="s" variant="ghost" icon="rotate-ccw" onClick={undo} title="Put back what the last change on the graph changed">
              Undo
            </Button>
          )}
          <Button size="s" variant="ghost" icon="grid" onClick={tidy} disabled={!Object.keys(placed).length} title="Lay the graph out left to right again">
            Tidy up
          </Button>
        </div>
        {undoable && undoable.notes.length > 0 && (
          <div className="tfc-note tfc-each-note nokey" role="status">
            <Icon name="info" size={14} />
            <span>{undoable.notes.join(' ')}</span>
            <Button size="s" variant="ghost" icon="rotate-ccw" onClick={undo}>
              Undo
            </Button>
            <IconButton icon="x" label="Dismiss" size={15} onClick={() => setLast({ ...undoable, notes: [] })} />
          </div>
        )}
        {model.malformed.length > 0 && <MalformedNote model={model} />}
        <div className="tfc-flow" ref={stage}>
          <ReactFlow<FlowNode, Edge>
            nodes={nodes}
            edges={edges}
            nodeTypes={NODE_TYPES}
            onNodesChange={onNodesChange}
            onEdgesChange={onEdgesChange}
            onConnect={onConnect}
            onConnectStart={() => setRefusal(null)}
            onConnectEnd={onConnectEnd}
            isValidConnection={(c) => checkConnection(graph, ops, ...endpoints(c), model).ok}
            onBeforeDelete={async () => keysAreForCanvas(stage.current)}
            onDelete={({ nodes: ns, edges: es }) => remove({ nodes: ns.map((n) => n.id), edges: es.map((e) => e.id) })}
            onPaneClick={() => {
              select(null)
              setSelEdge(null)
            }}
            connectionLineComponent={ConnectionLine}
            deleteKeyCode={['Delete', 'Backspace']}
            selectionKeyCode={null}
            multiSelectionKeyCode={null}
            fitView
            fitViewOptions={FIT}
            minZoom={0.25}
            maxZoom={1.75}
            defaultEdgeOptions={{ interactionWidth: 14 }}
          >
            <Background variant={BackgroundVariant.Dots} gap={18} size={1} />
            <Controls showInteractive={false} className="nokey" />
          </ReactFlow>
        </div>
      </div>
      {selectedNode && (
        <aside className="tfc-panel nokey" aria-label={`${KIND_WORDS[selectedNode.kind]} ${selectedNode.name}`}>
          <div className="tfc-panel-head">
            <span className="tf-sub">{KIND_WORDS[selectedNode.kind]}</span>
            <span className="panel-bar-gap" />
            <Button size="s" variant="danger-ghost" icon="trash" onClick={() => remove({ nodes: [selectedNode.id] })}>
              Delete
            </Button>
            <IconButton icon="x" label="Close" size={16} onClick={() => setSelKey(null)} />
          </div>
          <div className="tfc-panel-body" key={panelFor ?? ''}>
            {renderPanel(selectedNode, tools)}
          </div>
        </aside>
      )}
    </div>
  )
}

/**
 * Delete and Backspace delete the selection only when the canvas has the keyboard (or nothing does):
 * not while a button or field elsewhere in the editor is focused. The panel, palette and bar are
 * also marked `nokey`, which React Flow checks first.
 */
function keysAreForCanvas(canvas: HTMLElement | null): boolean {
  const a = document.activeElement
  return !a || a === document.body || !!canvas?.contains(a)
}

/** Stored positions (by input name, step id, output path) onto this session's identities. */
function fromStored(stored: Record<string, XY>, m: CanvasModel, ids: Identity): Record<string, XY> {
  const keys = persistKeys(m)
  const out: Record<string, XY> = {}
  for (const n of m.nodes) {
    const p = stored[keys.get(n.id)!]
    const id = identityOf(ids, n)
    if (p && id) out[id] = p
  }
  return out
}

/** This session's positions under stored keys, for the nodes there are now. */
function toStored(placed: Record<string, XY>, m: CanvasModel, ids: Identity): Record<string, XY> {
  const keys = persistKeys(m)
  const out: Record<string, XY> = {}
  for (const n of m.nodes) {
    const id = identityOf(ids, n)
    const p = id ? placed[id] : undefined
    if (p) out[keys.get(n.id)!] = p
  }
  return out
}

function MalformedNote({ model }: { model: CanvasModel }) {
  const list = model.malformed
  return (
    <p className="tfc-note nokey" role="note">
      <Icon name="alert" size={14} />
      <span>
        The JSON has wiring the graph can’t show ({list.slice(0, 3).join(', ')}
        {list.length > 3 ? ` and ${list.length - 3} more` : ''}). It’s kept as it is; fix it in the JSON.
      </span>
    </p>
  )
}

function Palette({ ops, onOp, onInput, onOutput }: { ops: Map<string, OpInfo>; onOp: (op: OpInfo) => void; onInput: () => void; onOutput: () => void }) {
  const byProvider = new Map<string, OpInfo[]>()
  for (const op of ops.values()) byProvider.set(op.provider, [...(byProvider.get(op.provider) ?? []), op])
  const ports = (list: CanvasPort[] | { kind: string; set?: boolean }[]) => list.map((p) => `${p.kind || 'any'}${p.set ? ' files' : ''}`).join(', ') || 'nothing'
  return (
    <aside className="tfc-palette nokey" aria-label="Add to the graph">
      <div className="tfc-palette-add">
        <Button size="s" icon="plus" onClick={onInput}>
          Input
        </Button>
        <Button size="s" icon="plus" onClick={onOutput}>
          Output
        </Button>
      </div>
      <h3 className="tf-sub">Steps</h3>
      {byProvider.size === 0 && <p className="muted tfc-none">No provider is registered.</p>}
      {[...byProvider].map(([provider, list]) => (
        <section key={provider} className="tfc-provider" aria-label={provider}>
          <h4 className="tfc-provider-name">
            {provider}
            {list.some((o) => !o.available) && <Badge tone="danger">Unavailable</Badge>}
          </h4>
          <ul>
            {list.map((op) => (
              <li key={op.id}>
                <button type="button" className="tfc-op" onClick={() => onOp(op)} title={`Add a ${op.id} step: ${ports(op.inputs)} → ${ports(op.outputs)}`}>
                  <span className="tfc-op-name">{op.id.startsWith(`${provider}.`) ? op.id.slice(provider.length + 1) : op.id}</span>
                  <span className="tfc-op-ports">
                    {ports(op.inputs)} → {ports(op.outputs)}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </aside>
  )
}

function kindLabel(p: CanvasPort): string {
  return `${p.kind || 'any'}${p.set ? ' files' : ''}`
}

const OUTPUT_WORDS = { declared: 'Named here', open: 'Whatever it makes', probed: 'Named by a step' } as const

function TfNode({ data, selected }: NodeProps<FlowNode>) {
  const { node, op, problems, connected } = data
  const all = problems?.all ?? []
  const nodeProblems = all.filter((p) => !Object.values(problems?.byHandle ?? {}).some((list) => list.includes(p)))
  let tag: ReactNode
  let title = node.name
  let sub: ReactNode = null
  if (node.kind === 'input') {
    const d = node.data as GraphInput
    tag = 'Input'
    sub = <code>{d?.match || 'No files chosen'}</code>
  } else if (node.kind === 'step') {
    const d = node.data as GraphNode
    tag = op ? (
      <>
        {op.provider} <ClassBadge cls={op.class} />
      </>
    ) : (
      'Unknown operation'
    )
    sub = (
      <>
        <code>{d?.op || 'No operation'}</code>
        {d?.each ? <span> · per file of {d.each}</span> : null}
      </>
    )
  } else {
    const d = node.data as GraphOutput
    tag = 'Output'
    title = d?.path || (d?.probe ? '(top of the folder)' : 'No path yet')
    sub = OUTPUT_WORDS[outputMode(d ?? { path: '' })]
  }
  const cls = ['tfc-node', `is-${node.kind}`, selected ? 'is-selected' : '', all.length ? 'has-problem' : '', node.shadowed ? 'is-shadowed' : ''].filter(Boolean).join(' ')
  return (
    <div className={cls}>
      <div className="tfc-node-head">
        <span className="tfc-node-tag">{tag}</span>
        {all.length > 0 && (
          <span className="tfc-node-flag" title={all.map(canvasWords).join('\n')}>
            <Icon name="alert" size={13} /> {plural(all.length, 'problem')}
          </span>
        )}
      </div>
      <div className="tfc-node-title">{title || '(unnamed)'}</div>
      {sub && <div className="tfc-node-sub">{sub}</div>}
      {nodeProblems.length > 0 && (
        <ul className="tfc-node-problems">
          {nodeProblems.slice(0, 2).map((p, i) => (
            <li key={i}>{canvasWords(p)}</li>
          ))}
          {nodeProblems.length > 2 && <li>and {nodeProblems.length - 2} more</li>}
        </ul>
      )}
      <div className="tfc-ports">
        <div className="tfc-ports-col">
          {node.ins.map((p) => (
            <PortRow key={p.handle} port={p} side="in" problems={problems?.byHandle[p.handle] ?? []} connected={connected.includes(p.handle)} quiet={node.kind === 'output' && p.handle === 'probe' && !connected.includes('probe')} />
          ))}
        </div>
        <div className="tfc-ports-col is-out">
          {node.outs.map((p) => (
            <PortRow key={p.handle} port={p} side="out" problems={[]} connected={connected.includes(p.handle)} label={node.kind === 'input' ? (p.set ? 'files' : 'file') : undefined} />
          ))}
        </div>
      </div>
    </div>
  )
}

function PortRow({ port, side, problems, connected, label, quiet }: { port: CanvasPort; side: 'in' | 'out'; problems: Problem[]; connected: boolean; label?: string; quiet?: boolean }) {
  const cls = ['tfc-port', `is-${side}`, problems.length ? 'has-problem' : '', connected ? 'is-connected' : '', port.unknown ? 'is-unknown' : '', quiet ? 'is-quiet' : ''].filter(Boolean).join(' ')
  const why = problems.map(canvasWords).join('\n')
  // A result the JSON names but the operation doesn't have: drawn so its wire shows, never a source.
  const dead = side === 'out' && !!port.unknown
  return (
    <div className={cls} title={why || (port.unknown ? 'Not a port of this operation' : undefined)}>
      <Handle
        type={side === 'in' ? 'target' : 'source'}
        position={side === 'in' ? Position.Left : Position.Right}
        id={port.handle}
        className={`tfc-handle${port.set ? ' is-set' : ''}`}
        isConnectable={!dead}
        isConnectableStart={!dead}
      />
      <span className="tfc-port-name">{label ?? port.name}</span>
      <span className="tfc-port-kind">{kindLabel(port)}</span>
      {problems.length > 0 && <Icon name="alert" size={12} className="tfc-port-flag" aria-label={why} />}
    </div>
  )
}

function ConnectionLine({ fromX, fromY, fromPosition, toX, toY, toPosition, connectionStatus }: ConnectionLineComponentProps<FlowNode>) {
  const [path] = getBezierPath({ sourceX: fromX, sourceY: fromY, sourcePosition: fromPosition, targetX: toX, targetY: toY, targetPosition: toPosition })
  return <path className={`tfc-connection${connectionStatus === 'invalid' ? ' is-invalid' : ''}`} d={path} fill="none" />
}
