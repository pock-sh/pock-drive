// The transform editor's graph view as plain data: a graph's inputs, steps and
// outputs as canvas nodes with typed ports, its wiring (`in`, an output's
// `from` and `probe`) as wires, a left-to-right layout, and the edits the
// canvas makes. Every edit is graph → graph like transformGraph.ts, so the
// form, the JSON and the canvas share one object; the canvas adds no field.
//
// Every edit that changes wiring or `each` goes through one gate (`gate`):
// the server's structural check (transformValidate.ts, a port of Validate)
// before and after. A wire or `each` the user asks for is made only if it adds
// no problem outside ALLOWED; otherwise it's refused with the problem it would
// cause, in the server's words, on the port it's about. Removing a wire or a
// node is always allowed; `each` is then adjusted where that keeps the step
// running as it did, and whatever problem is left shows at once.
// Pure apart from the position store at the end; tested in transformCanvas.test.ts.
import type { Graph, GraphInput, GraphNode, GraphOutput, PortRef, Problem } from '../api/transforms'
import { inputsOf, isSetInput, nodesOf, outputsOf, plainProblem, type OpInfo } from './transformGraph'
import type { GraphPart } from './transformProblems'
import { analyzeGraph, asRef, decodeIssues, domainName, isZero, validateGraph, type Ref } from './transformValidate'

export type CanvasKind = GraphPart

export interface CanvasPort {
  /** `in:<port>` / `out:<port>` on a step, `out` on an input, `from` / `probe` on an output. */
  handle: string
  name: string
  /** '' when it takes anything. */
  kind: string
  set: boolean
  /** Named by the JSON but not a port of the operation (or the operation isn't known): shown, never wired from. */
  unknown?: boolean
}

export interface CanvasNode {
  /** `in:<name>`, `step:<id>` (`#<index>` added to an earlier step a repeated id hides), `out:<index>`. */
  id: string
  kind: CanvasKind
  /** Its place among the graph's inputs, nodes or outputs. */
  index: number
  /** The input's name, the step's id, the output's path. */
  name: string
  ins: CanvasPort[]
  outs: CanvasPort[]
  /** The graph's own object, untouched. */
  data: GraphInput | GraphNode | GraphOutput
  /** A step whose id a later step repeats: references go to the later one (as on the server). */
  shadowed?: boolean
}

export interface CanvasEdge {
  /** `<target>|<target handle>`: a port reads one wire. */
  id: string
  source: string
  sourceHandle: string
  target: string
  targetHandle: string
  /** What the source gives. */
  kind: string
  set: boolean
}

export interface CanvasModel {
  nodes: CanvasNode[]
  edges: CanvasEdge[]
  /** Paths of wiring the server can't read (kept as is, not drawn). */
  malformed: string[]
}

export interface XY {
  x: number
  y: number
}

const isObj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v)

// ---------- references ----------

/**
 * A reference the canvas can draw, read as the server reads it: an input when
 * `input` is set and `node`/`port` are empty (`{"input":"x","node":""}` is an
 * input), a step's port when `input` is empty and both are set. Anything else
 * (the zero reference, a mix, wiring the server can't decode) draws no wire;
 * the server's check names the problem on the port.
 */
export function refOf(v: unknown): PortRef | null {
  if (v !== null && v !== undefined && !isObj(v)) return null
  if (isObj(v) && Object.entries(v).some(([k, x]) => !['input', 'node', 'port'].includes(k) || (x !== null && typeof x !== 'string'))) return null
  const r = asRef(v)
  if (r.input !== '') return r.node === '' && r.port === '' ? { input: r.input } : null
  return r.node !== '' && r.port !== '' ? { node: r.node, port: r.port } : null
}

/** The compatible-kinds rule the server uses. */
export function compatibleKinds(source: string | undefined, dest: string | undefined): boolean {
  const s = source ?? ''
  const d = dest ?? ''
  return s === d || s === '' || s === 'any' || d === '' || d === 'any'
}

export function edgeId(target: string, handle: string): string {
  return `${target}|${handle}`
}

/** Steps by id, the last of a repeated id winning, as the server resolves them. */
function stepsById(g: Graph): { byId: Map<string, GraphNode>; index: Map<string, number> } {
  const byId = new Map<string, GraphNode>()
  const index = new Map<string, number>()
  nodesOf(g).forEach((n, i) => {
    if (isObj(n) && typeof n.id === 'string') {
      byId.set(n.id, n)
      index.set(n.id, i)
    }
  })
  return { byId, index }
}

const insOf = (n: GraphNode | undefined): Record<string, unknown> => (isObj(n) && isObj(n.in) ? n.in : {})

// ---------- graph → canvas ----------

/** The canvas for a graph: one node per input, step and output; one wire per reference that names something. */
export function canvasFromGraph(g: Graph, ops: Map<string, OpInfo>): CanvasModel {
  const nodes: CanvasNode[] = []
  const malformed = decodeIssues(g)
  const bad = new Set(malformed)
  const inputIds = new Map<string, CanvasNode>()

  inputsOf(g).forEach(([name, input], index) => {
    const n: CanvasNode = {
      id: `in:${name}`,
      kind: 'input',
      index,
      name,
      ins: [],
      outs: [{ handle: 'out', name, kind: isObj(input) && typeof input.kind === 'string' ? input.kind : '', set: isSetInput(input) }],
      data: input,
    }
    inputIds.set(name, n)
    nodes.push(n)
  })

  const { index: lastIndex } = stepsById(g)
  const stepIds = new Map<string, CanvasNode>()
  nodesOf(g).forEach((n, index) => {
    const sid = isObj(n) && typeof n.id === 'string' ? n.id : ''
    const shadowed = isObj(n) && typeof n.id === 'string' && lastIndex.get(sid) !== index
    const op = isObj(n) ? ops.get(n.op) : undefined
    const ins: CanvasPort[] = (op?.inputs ?? []).map((p) => ({ handle: `in:${p.name}`, name: p.name, kind: p.kind ?? '', set: !!p.set }))
    for (const k of Object.keys(insOf(n))) if (!ins.some((p) => p.name === k)) ins.push({ handle: `in:${k}`, name: k, kind: '', set: false, unknown: true })
    const outs: CanvasPort[] = (op?.outputs ?? []).map((p) => ({ handle: `out:${p.name}`, name: p.name, kind: p.kind ?? '', set: !!p.set }))
    const node: CanvasNode = { id: shadowed ? `step:${sid}#${index}` : `step:${sid}`, kind: 'step', index, name: sid, ins, outs, data: n, ...(shadowed ? { shadowed } : {}) }
    nodes.push(node)
    if (!shadowed) stepIds.set(sid, node)
  })

  outputsOf(g).forEach((o, index) => {
    nodes.push({
      id: `out:${index}`,
      kind: 'output',
      index,
      name: isObj(o) && typeof o.path === 'string' ? o.path : '',
      ins: [
        { handle: 'from', name: 'made by', kind: '', set: false },
        { handle: 'probe', name: 'names from', kind: 'json', set: false },
      ],
      outs: [],
      data: o,
    })
  })

  // A wire from a port the operation doesn't have still draws (marked unknown), so the JSON's wiring is all visible.
  const resolve = (ref: PortRef): { source: CanvasNode; port: CanvasPort } | null => {
    if ('input' in ref) {
      const n = inputIds.get(ref.input)
      return n ? { source: n, port: n.outs[0]! } : null
    }
    const n = stepIds.get(ref.node)
    if (!n) return null
    const handle = `out:${ref.port}`
    let port = n.outs.find((p) => p.handle === handle)
    if (!port) {
      port = { handle, name: ref.port, kind: '', set: false, unknown: true }
      n.outs.push(port)
    }
    return { source: n, port }
  }

  const edges: CanvasEdge[] = []
  const wire = (target: CanvasNode, handle: string, raw: unknown, path: string) => {
    if (bad.has(path)) return
    const ref = refOf(raw)
    const r = ref && resolve(ref)
    if (!r) return
    edges.push({ id: edgeId(target.id, handle), source: r.source.id, sourceHandle: r.port.handle, target: target.id, targetHandle: handle, kind: r.port.kind, set: r.port.set })
  }
  for (const n of nodes) {
    if (n.kind === 'step') {
      if (bad.has(`nodes[${n.index}].in`)) continue
      for (const [port, ref] of Object.entries(insOf(n.data as GraphNode))) wire(n, `in:${port}`, ref, `nodes[${n.index}].in.${port}`)
    } else if (n.kind === 'output') {
      const d = n.data as GraphOutput
      if (!isObj(d)) continue
      if (d.from !== undefined) wire(n, 'from', d.from, `outputs[${n.index}].from`)
      if (d.probe !== undefined) wire(n, 'probe', d.probe, `outputs[${n.index}].probe`)
    }
  }
  return { nodes, edges, malformed }
}

// ---------- the gate ----------

const checked = new WeakMap<Graph, { ops: Map<string, OpInfo>; problems: Problem[] }>()
/** validateGraph, remembered per graph object (dragging a wire asks about the same graph many times). */
export function structuralProblems(g: Graph, ops: Map<string, OpInfo>): Problem[] {
  const hit = checked.get(g)
  if (hit && hit.ops === ops) return hit.problems
  const problems = validateGraph(g, ops)
  checked.set(g, { ops, problems })
  return problems
}

/** A problem keyed by what it's on (a step's id, an output's path), so moving steps doesn't make it new. */
function problemKey(g: Graph, p: Problem): string {
  let m = /^nodes\[(\d+)\](.*)$/.exec(p.path)
  if (m) {
    const n = nodesOf(g)[Number(m[1])]
    return `node:${isObj(n) ? String(n.id) : '?'}${m[2]}|${p.message}`
  }
  m = /^outputs\[(\d+)\](.*)$/.exec(p.path)
  if (m) {
    const o = outputsOf(g)[Number(m[1])]
    return `out:${isObj(o) ? String(o.path) : '?'}${m[2]}|${p.message}`
  }
  return `${p.path}|${p.message}`
}

/** Problems `after` has that `before` didn't (as a multiset: a second copy of a problem is new). */
export function introducedProblems(before: Graph, after: Graph, ops: Map<string, OpInfo>): Problem[] {
  const had = new Map<string, number>()
  for (const p of structuralProblems(before, ops)) {
    const k = problemKey(before, p)
    had.set(k, (had.get(k) ?? 0) + 1)
  }
  const out: Problem[] = []
  for (const p of structuralProblems(after, ops)) {
    const k = problemKey(after, p)
    const n = had.get(k) ?? 0
    if (n > 0) had.set(k, n - 1)
    else out.push(p)
  }
  return out
}

/**
 * New problems a wiring or `each` edit may leave, because the user is plainly
 * part way through: a port of a step that isn't wired yet, and an output's
 * path (its text is the user's to fix, in the panel, and the canvas doesn't
 * write it). Everything else the server would reject refuses the edit.
 */
export function allowedMidEdit(p: Problem): boolean {
  return p.message === 'missing input port' || /^outputs\[\d+\]\.path$/.test(p.path)
}

/**
 * The problems an edit from `before` to `after` would cause that refuse it.
 * `touched` are paths (in `after`) of ports the edit wires that read nothing
 * before: any problem there is the new wire's, even if the empty port had a
 * problem with the same words (a probed output with no `from` already "needs a
 * set output port"; wiring a single file to it mustn't count as no change).
 */
export function gate(before: Graph, after: Graph, ops: Map<string, OpInfo>, touched: readonly string[] = []): Problem[] {
  const fresh = introducedProblems(before, after, ops)
  const there = structuralProblems(after, ops).filter((p) => touched.includes(p.path) && !fresh.includes(p))
  return [...fresh, ...there].filter((p) => !allowedMidEdit(p))
}

/** Where a problem is, in the editor's words: `resize › in`, `output {src.stem}/ › names from`. */
export function describeProblem(g: Graph, p: Problem): string {
  let m = /^nodes\[(\d+)\](?:\.in\.(.+)|\.(\w+))?$/.exec(p.path)
  let where = ''
  if (m) {
    const n = nodesOf(g)[Number(m[1])]
    const id = isObj(n) ? String(n.id) : `step ${Number(m[1]) + 1}`
    where = m[2] ? `${id} › ${m[2]}` : m[3] === 'each' ? `${id} › runs` : id
  } else if ((m = /^outputs\[(\d+)\](?:\.(\w+))?$/.exec(p.path))) {
    const o = outputsOf(g)[Number(m[1])]
    const name = `output ${(isObj(o) && o.path) || `${Number(m[1]) + 1}`}`
    where = m[2] === 'from' ? `${name} › made by` : m[2] === 'probe' ? `${name} › names from` : m[2] === 'path' ? `${name} › path` : name
  }
  const words = plainProblem(p.message)
  return where ? `${where}: ${words}` : words
}

// ---------- fan-out (`each`) ----------

/** What a step runs once per file of, as the server works it out: `images`, `split.parts`, or '' (once). */
export function runsPerFileOf(g: Graph, ops: Map<string, OpInfo>): Map<string, string> {
  const { domains } = analyzeGraph(g, ops)
  return new Map([...domains].map(([id, d]) => [id, isZero(d) ? '' : domainName(d)]))
}

/** `each` values worth trying for a step, best first: as it is, what it ran per file of, what it reads, the new source's set, none. */
function eachCandidates(before: Graph, ops: Map<string, OpInfo>, node: GraphNode, extra: (string | undefined)[] = []): (string | undefined)[] {
  const a = analyzeGraph(before, ops)
  const out: (string | undefined)[] = [typeof node.each === 'string' && node.each !== '' ? node.each : undefined]
  const was = a.domains.get(node.id)
  if (was && !isZero(was)) out.push(domainName(was))
  for (const raw of Object.values(insOf(node))) {
    const r = asRef(raw)
    const parent = r.node !== '' ? a.domains.get(r.node) : undefined
    if (parent && !isZero(parent)) out.push(domainName(parent))
    if (r.input !== '' && isSetInput(before.inputs?.[r.input])) out.push(r.input)
    if (r.node !== '' && r.port !== '' && ops.get(a.nodes.get(r.node)?.op ?? '')?.outputs.find((p) => p.name === r.port)?.set) out.push(`${r.node}.${r.port}`)
  }
  out.push(...extra, undefined)
  const seen = new Set<string>()
  return out.filter((e) => {
    const k = e ?? '\u0000none'
    if (seen.has(k)) return false
    seen.add(k)
    return true
  })
}

function withEach(n: GraphNode, each: string | undefined): GraphNode {
  if ((n.each ?? undefined) === each) return n
  const c = { ...n }
  if (each === undefined) delete c.each
  else c.each = each
  return c
}

const FAN_MESSAGES = new Set([
  'each requires an input set',
  'each requires a known, unambiguous input set or upstream set port',
  'cannot combine different each input sets',
  'input set requires a set port or each',
  'each input must be consumed by the node chain',
  'probe and producer must have the same fan-out',
])

/**
 * After a removal: where it left a fan-out problem on a step, give that step
 * the `each` that clears it, if one does (keeping it running per file as it
 * did, or dropping an `each` nothing reads any more). Problems no `each` fixes
 * are left for the canvas to show.
 */
function settleEach(before: Graph, after: Graph, ops: Map<string, OpInfo>): Graph {
  let next = after
  for (let round = 0; round < nodesOf(after).length; round++) {
    const fresh = introducedProblems(before, next, ops)
    if (!fresh.length) return next
    const steps = new Set<number>()
    for (const p of fresh) {
      const m = /^nodes\[(\d+)\]/.exec(p.path)
      if (m && FAN_MESSAGES.has(p.message)) steps.add(Number(m[1]))
    }
    // A probe that no longer matches its producer: either step's each may be the fix.
    for (const p of fresh) {
      const m = /^outputs\[(\d+)\]\.probe$/.exec(p.path)
      if (!m || !FAN_MESSAGES.has(p.message)) continue
      const o = outputsOf(next)[Number(m[1])]
      for (const ref of [o?.probe, o?.from]) {
        const r = asRef(ref)
        const i = stepsById(next).index.get(r.node)
        if (i !== undefined) steps.add(i)
      }
    }
    let best: { graph: Graph; count: number } | null = null
    for (const i of steps) {
      const node = nodesOf(next)[i]!
      for (const each of eachCandidates(before, ops, node)) {
        const nodes = nodesOf(next).slice()
        nodes[i] = withEach(node, each)
        const cand = { ...next, nodes }
        const count = introducedProblems(before, cand, ops).length
        if (count < (best?.count ?? fresh.length)) best = { graph: cand, count }
      }
    }
    if (!best) return next
    next = best.graph
  }
  return next
}

/** Steps whose `each` an edit changed, said plainly: "resize now runs once, not once per file of maps". */
export function eachChanges(before: Graph, after: Graph, ops: Map<string, OpInfo>): string[] {
  const was = new Map<string, string | undefined>()
  for (const n of nodesOf(before)) if (isObj(n)) was.set(n.id, n.each)
  const runsBefore = runsPerFileOf(before, ops)
  const runsAfter = runsPerFileOf(after, ops)
  const out: string[] = []
  for (const n of nodesOf(after)) {
    if (!isObj(n) || !was.has(n.id) || was.get(n.id) === n.each) continue
    const a = runsAfter.get(n.id) ?? ''
    const b = runsBefore.get(n.id) ?? ''
    if (a === b) out.push(a ? `${n.id} now says it runs per file of ${a} (it already did, through what it reads).` : `${n.id} no longer names a set to run per file of (it ran once already).`)
    else if (!a) out.push(`${n.id} now runs once, not per file of ${b}.`)
    else out.push(b ? `${n.id} now runs per file of ${a}, not of ${b}.` : `${n.id} now runs per file of ${a}.`)
  }
  return out
}

// ---------- layout ----------

export const NODE_WIDTH = 240
const COLUMN_GAP = 96
const ROW_GAP = 28

/** Roughly how tall a node draws (head, sub line, a row per port); the layout only needs it to stack. */
export function nodeHeight(n: CanvasNode): number {
  return 62 + Math.max(n.ins.length, n.outs.length, 1) * 26 + 10
}

/** Columns by topological depth (inputs, steps by longest path from an input, then outputs), left to right. */
export function autoLayout(m: CanvasModel): Record<string, XY> {
  const byId = new Map(m.nodes.map((n) => [n.id, n]))
  const into = new Map<string, CanvasEdge[]>()
  for (const e of m.edges) into.set(e.target, [...(into.get(e.target) ?? []), e])
  const depth = new Map<string, number>()
  const visiting = new Set<string>()
  const depthOf = (id: string): number => {
    const n = byId.get(id)
    if (!n || n.kind === 'input') return 0
    const known = depth.get(id)
    if (known !== undefined) return known
    if (visiting.has(id)) return 0
    visiting.add(id)
    let d = 1
    for (const e of into.get(id) ?? []) d = Math.max(d, depthOf(e.source) + 1)
    visiting.delete(id)
    depth.set(id, d)
    return d
  }
  const steps = m.nodes.filter((n) => n.kind === 'step')
  for (const n of steps) depthOf(n.id)
  const last = Math.max(0, ...steps.map((n) => depth.get(n.id) ?? 1))
  const col = (n: CanvasNode) => (n.kind === 'input' ? 0 : n.kind === 'output' ? last + 1 : (depth.get(n.id) ?? 1))

  const columns = new Map<number, CanvasNode[]>()
  for (const n of m.nodes) columns.set(col(n), [...(columns.get(col(n)) ?? []), n])
  const pos: Record<string, XY> = {}
  const heights: number[] = []
  for (const c of [...columns.keys()].sort((a, b) => a - b)) {
    // Within a column, sit each node near what feeds it (the mean of its sources' rows), else keep graph order.
    const list = columns.get(c)!.map((n) => {
      const ys = (into.get(n.id) ?? []).map((e) => pos[e.source]).filter((p): p is XY => !!p).map((p) => p.y)
      return { n, key: ys.length ? ys.reduce((a, b) => a + b, 0) / ys.length : Number.POSITIVE_INFINITY }
    })
    list.sort((a, b) => (a.key === b.key ? kindRank(a.n) - kindRank(b.n) || a.n.index - b.n.index : a.key - b.key))
    let y = 0
    for (const { n } of list) {
      pos[n.id] = { x: c * (NODE_WIDTH + COLUMN_GAP), y }
      y += nodeHeight(n) + ROW_GAP
    }
    heights[c] = y - ROW_GAP
  }
  // Centre the columns on the tallest.
  const tallest = Math.max(0, ...heights.filter((h) => h !== undefined))
  for (const n of m.nodes) {
    const h = heights[col(n)] ?? 0
    pos[n.id] = { x: pos[n.id]!.x, y: pos[n.id]!.y + Math.round((tallest - h) / 2) }
  }
  return pos
}

const kindRank = (n: CanvasNode) => (n.kind === 'input' ? 0 : n.kind === 'step' ? 1 : 2)

// ---------- connecting ----------

export interface Endpoint {
  node: string
  handle: string
}

export type Check = { ok: true } | { ok: false; reason: string }
export type Edit = { graph: Graph } | { error: string }

/** A step's ids reachable upstream through drawable `in` references. */
function upstreamOf(g: Graph, stepId: string): Set<string> {
  const { byId } = stepsById(g)
  const seen = new Set<string>()
  const stack = [stepId]
  while (stack.length) {
    for (const raw of Object.values(insOf(byId.get(stack.pop()!)))) {
      const r = refOf(raw)
      if (r && 'node' in r && !seen.has(r.node)) {
        seen.add(r.node)
        stack.push(r.node)
      }
    }
  }
  return seen
}

/** Steps reading `stepId`, directly or through others. */
function downstreamOf(g: Graph, stepId: string): Set<string> {
  const steps = nodesOf(g).filter(isObj)
  const seen = new Set<string>([stepId])
  for (let grew = true; grew; ) {
    grew = false
    for (const n of steps) {
      if (seen.has(n.id)) continue
      if (
        Object.values(insOf(n)).some((raw) => {
          const r = refOf(raw)
          return !!r && 'node' in r && seen.has(r.node)
        })
      ) {
        seen.add(n.id)
        grew = true
      }
    }
  }
  seen.delete(stepId)
  return seen
}

const kindWord = (k: string) => (k === '' || k === 'any' ? 'anything' : k)

/** Whether a wire from `source` to `target` is allowed, and if not, why. */
export function checkConnection(g: Graph, ops: Map<string, OpInfo>, source: Endpoint, target: Endpoint, m?: CanvasModel): Check {
  const r = connect(g, ops, source, target, m)
  return 'error' in r ? { ok: false, reason: r.error } : { ok: true }
}

/**
 * Adds (or replaces) the wire into `target`, through the gate. For a step,
 * `each` is chosen from eachCandidates, in that order: the first that leaves
 * no new problem wins. If none does, the edit is refused with the first
 * problem the best try would cause. A step that now reads a later step moves
 * (as little as possible) so steps stay after what they read.
 */
export function connect(g: Graph, ops: Map<string, OpInfo>, source: Endpoint, target: Endpoint, model?: CanvasModel): Edit {
  const m = model ?? canvasFromGraph(g, ops)
  const s = m.nodes.find((n) => n.id === source.node)
  const t = m.nodes.find((n) => n.id === target.node)
  const sp = s?.outs.find((p) => p.handle === source.handle)
  const tp = t?.ins.find((p) => p.handle === target.handle)
  if (!s || !t || !sp || !tp) return { error: 'Connect a result (on the right of a node) to a port that reads (on the left).' }
  if (s.id === t.id) return { error: 'A step can’t read its own result.' }
  if (s.shadowed || t.shadowed) return { error: `Another step is also called ${(s.shadowed ? s : t).name}: rename one first.` }
  if (sp.unknown) return { error: `${s.name} has no result called ${sp.name}: the JSON names it, but nothing can read from it.` }
  const ref: PortRef = s.kind === 'input' ? { input: s.name } : { node: s.name, port: sp.name }
  const refuse = (cand: Graph, problems: Problem[]): Edit => ({ error: describeProblem(cand, problems[0]!) })

  if (t.kind === 'output') {
    if (s.kind !== 'step') return { error: 'An output is made by a step: connect a step’s result, not an input.' }
    const outputs = outputsOf(g).slice()
    outputs[t.index] = { ...outputs[t.index]!, [tp.handle]: ref }
    const cand: Graph = { ...g, outputs }
    const was = (outputsOf(g)[t.index] as unknown as Record<string, unknown>)[tp.handle]
    const bad = gate(g, cand, ops, isZero(asRef(was)) ? [`outputs[${t.index}].${tp.handle}`] : [])
    return bad.length ? refuse(cand, bad) : { graph: cand }
  }

  // A step's input port.
  const from = s.kind === 'input' ? `input ${s.name}` : `${s.name} › ${sp.name}`
  if (!compatibleKinds(sp.kind, tp.kind)) return { error: `Kind mismatch: ${from} gives ${kindWord(sp.kind)}, ${t.name} › ${tp.name} takes ${kindWord(tp.kind)}.` }
  if (s.kind === 'step' && upstreamOf(g, s.name).has(t.name)) return { error: `That would make a loop: ${s.name} already reads from ${t.name}.` }

  const node = t.data as GraphNode
  const wired: GraphNode = { ...node, in: { ...insOf(node), [tp.name]: ref } as Record<string, PortRef> }
  const extra = sp.set && !tp.set ? [s.kind === 'input' ? s.name : `${s.name}.${sp.name}`] : []
  let best: { graph: Graph; problems: Problem[] } | null = null
  for (const each of eachCandidates(g, ops, wired, extra)) {
    const nodes = nodesOf(g).slice()
    nodes[t.index] = withEach(wired, each)
    const cand: Graph = { ...g, nodes }
    const bad = gate(g, cand, ops, isZero(asRef(insOf(node)[tp.name])) ? [`nodes[${t.index}].in.${tp.name}`] : [])
    if (!bad.length) {
      const graph = s.kind === 'step' && s.index > t.index ? { ...cand, nodes: moveAfterDependency(nodesOf(cand), s.index, t.index) } : cand
      return { graph }
    }
    if (!best || bad.length < best.problems.length) best = { graph: cand, problems: bad }
  }
  return refuse(best!.graph, best!.problems)
}

/** Sets a step's `each` ('' or undefined: once), through the gate. */
export function setEach(g: Graph, ops: Map<string, OpInfo>, index: number, each: string | undefined): Edit {
  const node = nodesOf(g)[index]
  if (!isObj(node)) return { error: 'There’s no such step.' }
  const nodes = nodesOf(g).slice()
  nodes[index] = withEach(node, each || undefined)
  const cand: Graph = { ...g, nodes }
  const bad = gate(g, cand, ops)
  return bad.length ? { error: describeProblem(cand, bad[0]!) } : { graph: cand }
}

/**
 * Restores "steps after what they read" when the step at `ti` now reads the
 * step at `si` (si > ti), moving as few steps as possible and only between
 * them: either the target and what depends on it go after the source, or the
 * source and what it needs go before the target.
 */
export function moveAfterDependency(nodes: GraphNode[], si: number, ti: number): GraphNode[] {
  if (si <= ti) return nodes
  const g: Graph = { nodes }
  const t = nodes[ti]!
  const s = nodes[si]!
  const down = downstreamOf(g, t.id)
  down.add(t.id)
  const up = upstreamOf(g, s.id)
  up.add(s.id)
  const window = nodes.slice(ti, si + 1)
  const moveDown = window.filter((n) => isObj(n) && down.has(n.id))
  const moveUp = window.filter((n) => isObj(n) && up.has(n.id))
  const before = nodes.slice(0, ti)
  const after = nodes.slice(si + 1)
  if (moveDown.length <= moveUp.length) {
    const stay = window.filter((n) => !moveDown.includes(n))
    return [...before, ...stay, ...moveDown, ...after]
  }
  const stay = window.filter((n) => !moveUp.includes(n))
  return [...before, ...moveUp, ...stay, ...after]
}

// ---------- removing ----------

/** Removes the wire with this id (always allowed); `each` follows as settleEach says. */
export function disconnect(g: Graph, ops: Map<string, OpInfo>, id: string): Graph {
  return settleEach(g, unwire(g, ops, id), ops)
}

function unwire(g: Graph, ops: Map<string, OpInfo>, id: string): Graph {
  const m = canvasFromGraph(g, ops)
  const e = m.edges.find((x) => x.id === id)
  return e ? clearPort(g, m, { node: e.target, handle: e.targetHandle }) : g
}

/** Removes whatever a port reads (a step's `in` entry, an output's `from` or `probe`), drawn or not. */
function clearPort(g: Graph, m: CanvasModel, target: Endpoint): Graph {
  const t = m.nodes.find((n) => n.id === target.node)
  if (!t || t.kind === 'input') return g
  if (t.kind === 'output') {
    const outputs = outputsOf(g).slice()
    const o = { ...outputs[t.index]! }
    if (!(target.handle in o)) return g
    delete o[target.handle as 'from' | 'probe']
    outputs[t.index] = o
    return { ...g, outputs }
  }
  const node = t.data as GraphNode
  const ins = { ...insOf(node) }
  const port = target.handle.replace(/^in:/, '')
  if (!(port in ins)) return g
  delete ins[port]
  const nodes = nodesOf(g).slice()
  nodes[t.index] = { ...node, in: ins as Record<string, PortRef> }
  return { ...g, nodes }
}

/**
 * What the side panel's selects do: wire `target` to `ref` through the same
 * gate as a drag on the canvas, or (null) clear it, which is always allowed.
 */
export function wireRef(g: Graph, ops: Map<string, OpInfo>, target: Endpoint, ref: PortRef | null, model?: CanvasModel): Edit {
  const m = model ?? canvasFromGraph(g, ops)
  if (!ref) return { graph: settleEach(g, clearPort(g, m, target), ops) }
  const source: Endpoint = 'input' in ref ? { node: `in:${ref.input}`, handle: 'out' } : { node: `step:${ref.node}`, handle: `out:${ref.port}` }
  if (!m.nodes.some((n) => n.id === source.node)) return { error: 'input' in ref ? `There’s no input called ${ref.input}.` : `There’s no step called ${ref.node}.` }
  return connect(g, ops, source, target, m)
}

/**
 * The graph view's side panel edits wiring and `each` through these, so a
 * select offers only what the canvas would allow (and says why not).
 * Handles are the canvas's: `in:<port>` on a step, `from` / `probe` on an output.
 */
export interface PanelTools {
  refusal: (handle: string, ref: PortRef | null) => string | null
  wire: (handle: string, ref: PortRef | null) => void
  eachRefusal: (each: string | undefined) => string | null
  setEach: (each: string | undefined) => void
  /** Renames this step only (not another step that shares its id). */
  rename: (to: string) => void
}

/**
 * Deletes canvas nodes and wires (always allowed). A deleted input or step
 * takes its wires with it: ports that read it become unconnected and outputs
 * it made keep their path but lose `from`/`probe`, so they're flagged, not
 * dropped. `each` follows as settleEach says.
 */
export function deleteFromCanvas(g: Graph, ops: Map<string, OpInfo>, sel: { nodes?: readonly string[]; edges?: readonly string[] }): Graph {
  const m = canvasFromGraph(g, ops)
  const gone = new Set(sel.nodes ?? [])
  let next = g
  for (const id of sel.edges ?? []) {
    const e = m.edges.find((x) => x.id === id)
    if (e && !gone.has(e.source) && !gone.has(e.target)) next = unwire(next, ops, id)
  }
  const doomed = m.nodes.filter((n) => gone.has(n.id))
  if (doomed.length) next = removeNodes(next, doomed)
  return settleEach(g, next, ops)
}

function removeNodes(g: Graph, doomed: CanvasNode[]): Graph {
  const inputNames = new Set(doomed.filter((n) => n.kind === 'input').map((n) => n.name))
  const stepIndexes = new Set(doomed.filter((n) => n.kind === 'step').map((n) => n.index))
  // References resolve to the step that wins its id. Deleting it cuts them (an
  // earlier copy doesn't inherit them); deleting a copy it hides cuts nothing.
  const stepNames = new Set(doomed.filter((n) => n.kind === 'step' && !n.shadowed).map((n) => n.name))
  const outIndexes = new Set(doomed.filter((n) => n.kind === 'output').map((n) => n.index))
  const reads = (raw: unknown) => {
    const r = asRef(raw)
    return (r.input !== '' && inputNames.has(r.input)) || (r.input === '' && r.node !== '' && stepNames.has(r.node))
  }
  const out: Graph = { ...g }
  if (inputNames.size && g.inputs) out.inputs = Object.fromEntries(Object.entries(g.inputs).filter(([k]) => !inputNames.has(k)))
  if (g.nodes)
    out.nodes = nodesOf(g)
      .filter((_, i) => !stepIndexes.has(i))
      .map((n) => {
        if (!isObj(n) || !isObj(n.in) || !Object.values(n.in).some(reads)) return n
        return { ...n, in: Object.fromEntries(Object.entries(n.in).filter(([, r]) => !reads(r))) }
      })
  if (g.outputs)
    out.outputs = outputsOf(g)
      .filter((_, i) => !outIndexes.has(i))
      .map((o) => {
        if (!isObj(o) || (!reads(o.from) && !reads(o.probe))) return o
        const c = { ...o }
        if (reads(c.from)) delete c.from
        if (reads(c.probe)) delete c.probe
        return c
      })
  return out
}

// ---------- adding ----------

/** A new, unwired step for an operation; its id is the operation's last word, made unique. */
export function addStep(g: Graph, op: OpInfo): { graph: Graph; index: number } {
  const steps = nodesOf(g)
  const taken = new Set(steps.map((n) => (isObj(n) ? n.id : '')))
  const base = op.id.split('.').pop() || 'step'
  let id = base
  for (let i = 2; taken.has(id); i++) id = `${base}${i}`
  return { graph: { ...g, nodes: [...steps, { id, op: op.id, settings: {}, in: {} }] }, index: steps.length }
}

/** A new, unwired output with no path yet. */
export function addCanvasOutput(g: Graph): { graph: Graph; index: number } {
  const outputs = outputsOf(g)
  return { graph: { ...g, outputs: [...outputs, { path: '' }] }, index: outputs.length }
}

// ---------- problems on the canvas ----------

export interface NodeProblems {
  /** Every problem on the node, ports included. */
  all: Problem[]
  byHandle: Record<string, Problem[]>
}

/** Problems grouped by canvas node id, given where each points (whereProblem). */
export function problemsByNode(m: CanvasModel, problems: readonly Problem[], where: (path: string) => { kind: CanvasKind; index: number; handle?: string } | null): Map<string, NodeProblems> {
  const out = new Map<string, NodeProblems>()
  for (const p of problems) {
    const w = where(p.path)
    if (!w) continue
    const n = m.nodes.find((x) => x.kind === w.kind && x.index === w.index)
    if (!n) continue
    const entry = out.get(n.id) ?? { all: [], byHandle: {} }
    entry.all.push(p)
    if (w.handle) entry.byHandle[w.handle] = [...(entry.byHandle[w.handle] ?? []), p]
    out.set(n.id, entry)
  }
  return out
}

/**
 * What the canvas shows before the server answers (and if it can't): the
 * server's structural problems, worked out here, plus a note on a step whose
 * id a later step repeats (the server flags only the later one).
 */
export function localProblems(g: Graph, ops: Map<string, OpInfo>): Problem[] {
  const out = structuralProblems(g, ops).slice()
  const { index: last } = stepsById(g)
  nodesOf(g).forEach((n, i) => {
    if (isObj(n) && typeof n.id === 'string' && last.get(n.id) !== i)
      out.push({ path: `nodes[${i}].id`, message: `A later step is also called ${n.id}; wires to ${n.id} go to that one. Rename one of them.` })
  })
  return out
}

/** A problem in the canvas's words where the server's would puzzle: an unwired port, an output nothing makes. */
export function canvasWords(p: Problem): string {
  if (p.message === 'missing input port') return 'Not connected.'
  if (/^outputs\[\d+\]\.from$/.test(p.path) && p.message === 'reference requires a node and port') return 'Nothing makes this output: connect a step’s result to it.'
  return plainProblem(p.message)
}

// ---------- identity across edits ----------

/** A stable id per input, step and output for the life of the view, surviving reorder and rename. */
export interface Identity {
  inputs: string[]
  nodes: string[]
  outputs: string[]
}

/**
 * Carries identities from one version of the graph to the next: the same
 * object, then the same name (an input's), id (a step's) or path (an
 * output's; equal ones in order), then (a rename or an edit in place) the same
 * position whose previous occupant is gone. Anything else is new.
 */
export function trackIdentity(prev: { graph: Graph; ids: Identity } | null, next: Graph, mint: (kind: CanvasKind) => string): Identity {
  const claim = <T>(before: readonly T[], beforeIds: readonly string[], after: readonly T[], kind: CanvasKind, sameKey: (a: T, b: T) => boolean, stillThere: (a: T) => boolean): string[] => {
    const used = new Set<number>()
    const ids: (string | null)[] = after.map(() => null)
    const pass = (match: (a: T, b: T, i: number, j: number) => boolean) =>
      after.forEach((a, i) => {
        if (ids[i] !== null) return
        const j = before.findIndex((b, jj) => !used.has(jj) && match(a, b, i, jj))
        if (j >= 0) {
          used.add(j)
          ids[i] = beforeIds[j]!
        }
      })
    pass((a, b) => a === b)
    pass((a, b) => sameKey(a, b))
    pass((_a, b, i, j) => i === j && !stillThere(b))
    return ids.map((id) => id ?? mint(kind))
  }
  const pg = prev?.graph ?? {}
  const pi = prev?.ids ?? { inputs: [], nodes: [], outputs: [] }
  const nextNames = new Set(Object.keys(next.inputs ?? {}))
  const nextSteps = nodesOf(next)
  const nextIds = new Set(nextSteps.map((n) => (isObj(n) ? n.id : undefined)))
  const nextOuts = outputsOf(next)
  const nextPaths = new Set(nextOuts.map((o) => (isObj(o) ? o.path : undefined)))
  const pathOf = (o: GraphOutput) => (isObj(o) ? o.path : undefined)
  return {
    inputs: claim(Object.keys(pg.inputs ?? {}), pi.inputs, Object.keys(next.inputs ?? {}), 'input', (a, b) => a === b, (b) => nextNames.has(b)),
    nodes: claim(nodesOf(pg), pi.nodes, nextSteps, 'step', (a, b) => isObj(a) && isObj(b) && a.id === b.id, (b) => isObj(b) && nextIds.has(b.id)),
    outputs: claim(outputsOf(pg), pi.outputs, nextOuts, 'output', (a, b) => pathOf(a) === pathOf(b), (b) => nextOuts.includes(b) || nextPaths.has(pathOf(b))),
  }
}

export function identityOf(ids: Identity, n: { kind: CanvasKind; index: number }): string | undefined {
  return (n.kind === 'input' ? ids.inputs : n.kind === 'step' ? ids.nodes : ids.outputs)[n.index]
}

// ---------- remembered positions ----------

/** Where someone put the nodes of a saved transform, in this browser. Never in the graph. */
export function positionsKey(transformId: string): string {
  return `drive.transform-canvas.${transformId}`
}

/**
 * What a node's position is stored under: its input name, step id, or output
 * path, a repeated path counted in order (`out:a`, `out:a#2`), as trackIdentity
 * matches them, so reordering outputs in the JSON keeps each one's place.
 */
export function persistKeys(m: CanvasModel): Map<string, string> {
  const seen = new Map<string, number>()
  return new Map(
    m.nodes.map((n) => {
      if (n.kind !== 'output') return [n.id, n.id]
      const k = (seen.get(n.name) ?? 0) + 1
      seen.set(n.name, k)
      return [n.id, k === 1 ? `out:${n.name}` : `out:${n.name}#${k}`]
    }),
  )
}

export function loadPositions(transformId: string | null | undefined): Record<string, XY> {
  if (!transformId) return {}
  try {
    const raw = localStorage.getItem(positionsKey(transformId))
    const v: unknown = raw ? JSON.parse(raw) : null
    if (!isObj(v)) return {}
    const out: Record<string, XY> = {}
    for (const [k, p] of Object.entries(v)) if (isObj(p) && Number.isFinite(p.x) && Number.isFinite(p.y)) out[k] = { x: Number(p.x), y: Number(p.y) }
    return out
  } catch {
    return {}
  }
}

/** Stores positions under the nodes' keys, only for nodes that still exist. */
export function savePositions(transformId: string | null | undefined, pos: Record<string, XY>): void {
  if (!transformId) return
  try {
    if (Object.keys(pos).length) localStorage.setItem(positionsKey(transformId), JSON.stringify(pos))
    else localStorage.removeItem(positionsKey(transformId))
  } catch {
    // Private mode or a full store: positions just aren't remembered.
  }
}

export type { Ref }
