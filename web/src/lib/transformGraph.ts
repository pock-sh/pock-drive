// A transform's graph as plain data (docs/transforms.md § 4), and the edits the
// admin form makes to it. Every edit copies only what it changes, so fields the
// form doesn't know survive (the raw JSON tab, and a node editor later, see the
// same object). Pure; tested in transformGraph.test.ts.
import type { Graph, GraphInput, GraphNode, GraphOutput, Operation, PortRef, Problem, Provider } from '../api/transforms'
import { isOpenSchema } from './schemaForm'

export const INPUT_KINDS = ['any', 'image', 'image-set', 'usd', 'glb', 'video', 'audio', 'json'] as const

export type OpInfo = Operation & { provider: string; available: boolean }

/** Every operation by id, with its provider. */
export function operationsById(providers: readonly Provider[] | null | undefined): Map<string, OpInfo> {
  const m = new Map<string, OpInfo>()
  for (const p of providers ?? []) for (const op of p.operations ?? []) m.set(op.id, { ...op, provider: p.id, available: p.available })
  return m
}

export function inputsOf(g: Graph): [string, GraphInput][] {
  return Object.entries(g.inputs ?? {})
}

export function nodesOf(g: Graph): GraphNode[] {
  return Array.isArray(g.nodes) ? g.nodes : []
}

export function outputsOf(g: Graph): GraphOutput[] {
  return Array.isArray(g.outputs) ? g.outputs : []
}

/** No max, or a max above 1, makes a set: it can feed `each`. */
export function isSetInput(i: GraphInput | undefined): boolean {
  if (!i) return false
  return i.max === undefined || i.max === null || i.max > 1
}

// ---------- wiring ----------

/** A port reference as one string, for a <select>: `input:<name>` or `node:<id>:<port>`. */
export function refKey(ref: PortRef | undefined | null): string {
  if (!ref) return ''
  if ('input' in ref) return `input:${ref.input}`
  return `node:${ref.node}:${ref.port}`
}

export function parseRefKey(key: string): PortRef | undefined {
  if (key.startsWith('input:')) return { input: key.slice(6) }
  if (key.startsWith('node:')) {
    const rest = key.slice(5)
    const i = rest.lastIndexOf(':')
    if (i > 0) return { node: rest.slice(0, i), port: rest.slice(i + 1) }
  }
  return undefined
}

export interface Source {
  key: string
  label: string
  group: 'Made from' | 'Earlier steps'
}

/** What a step's input port can read: any graph input, or an output of a step above it. */
export function sourcesFor(g: Graph, nodeIndex: number, ops: Map<string, OpInfo>): Source[] {
  const out: Source[] = inputsOf(g).map(([name, i]) => ({
    key: refKey({ input: name }),
    label: `${name}${isSetInput(i) ? ' (files)' : ''}`,
    group: 'Made from',
  }))
  nodesOf(g)
    .slice(0, Math.max(0, nodeIndex))
    .forEach((n, i) => {
      for (const port of ops.get(n.op)?.outputs ?? []) {
        out.push({ key: refKey({ node: n.id, port: port.name }), label: `Step ${i + 1} · ${n.id} → ${port.name}`, group: 'Earlier steps' })
      }
    })
  return out
}

/** Every step output, for an output's "from". */
export function stepOutputs(g: Graph, ops: Map<string, OpInfo>): Source[] {
  return nodesOf(g).flatMap((n, i) =>
    (ops.get(n.op)?.outputs ?? []).map((port) => ({ key: refKey({ node: n.id, port: port.name }), label: `Step ${i + 1} · ${n.id} → ${port.name}`, group: 'Earlier steps' as const })),
  )
}

/** Set ports of the steps above this one, for `each`: `extract.files`. */
export function upstreamSetPorts(g: Graph, nodeIndex: number, ops: Map<string, OpInfo>): { value: string; label: string }[] {
  return nodesOf(g)
    .slice(0, Math.max(0, nodeIndex))
    .flatMap((n, i) =>
      (ops.get(n.op)?.outputs ?? []).filter((p) => p.set).map((p) => ({ value: `${n.id}.${p.name}`, label: `Once per file of step ${i + 1} · ${n.id} → ${p.name}` })),
    )
}

// ---------- outputs: declared, open, probed ----------

export type OutputMode = 'declared' | 'open' | 'probed'

/** Probed when it names a probe; open for `*` or a directory template; else declared. */
export function outputMode(o: GraphOutput): OutputMode {
  if (o.probe) return 'probed'
  if (o.path === '*' || (o.path ?? '').endsWith('/')) return 'open'
  return 'declared'
}

/** Steps that can name a probed output: inline, deterministic, a scalar JSON port, reading only source inputs. */
export function probeSources(g: Graph, ops: Map<string, OpInfo>): Source[] {
  return nodesOf(g).flatMap((n, i) => {
    const op = ops.get(n.op)
    if (!op || op.class !== 'inline' || !op.deterministic) return []
    if (Object.values(n.in ?? {}).some((r) => r && 'node' in r)) return []
    return op.outputs
      .filter((p) => !p.set && (p.kind === 'json' || !p.kind || p.kind === 'any'))
      .map((p) => ({ key: refKey({ node: n.id, port: p.name }), label: `Step ${i + 1} · ${n.id} → ${p.name}`, group: 'Earlier steps' as const }))
  })
}

/** Switch an output's mode, giving it the path that mode needs (a folder per file when it fans out). */
export function withOutputMode(g: Graph, o: GraphOutput, mode: OutputMode, ops: Map<string, OpInfo>): GraphOutput {
  const fan = o.from?.node ? fanOutOf(g, o.from.node) : null
  const next: GraphOutput = { ...o }
  delete next.probe
  if (mode === 'declared') next.path = (o.path ?? '').endsWith('/') || o.path === '*' ? '' : o.path
  if (mode === 'open') next.path = fan ? `{${fan}.stem}/` : '*'
  if (mode === 'probed') {
    const first = probeSources(g, ops)[0]
    const ref = first ? parseRefKey(first.key) : undefined
    if (ref && 'node' in ref) next.probe = ref
    else next.probe = { node: '', port: 'list' }
    next.path = fan ? `{${fan}.stem}/` : ''
  }
  return next
}

/** A local check the server makes too, said plainly: a fanned-out open or probed output needs a folder per file. */
export function outputPathProblem(g: Graph, o: GraphOutput): string | null {
  const mode = outputMode(o)
  if (mode === 'declared') return null
  const fan = o.from?.node ? fanOutOf(g, o.from.node) : null
  if (fan && !(o.path ?? '').endsWith('/'))
    return `This step runs once per file of ${fan}, so each file needs its own folder: use a folder name ending in /, like {${fan}.stem}/.`
  if (mode === 'probed' && o.path && !o.path.endsWith('/')) return 'A probed output lists into a folder: leave the path empty, or end it with /.'
  return null
}

/** Providers with a dedicated operation that the steps use; a transform may use one. */
export function dedicatedProviders(g: Graph, ops: Map<string, OpInfo>): string[] {
  const dedicated = new Set([...ops.values()].filter((o) => o.class === 'dedicated').map((o) => o.provider))
  const used = nodesOf(g)
    .map((n) => ops.get(n.op)?.provider)
    .filter((p): p is string => !!p && dedicated.has(p))
  return [...new Set(used)]
}

/** The server's words for an output, in the form's. */
export function plainProblem(message: string): string {
  const m: Record<string, string> = {
    'a fanned-out probed or open output requires a directory template ending in /': 'Its step runs once per file, so each file needs its own folder: end the path with /, like {images.stem}/.',
    'a set output requires a probed or open member path': 'This step makes many files: choose “Whatever it makes” or “Named by a step”.',
    'a probed output requires a set output port': 'A probed output must be made by a step that makes many files.',
    'probe requires a scalar JSON list output port': 'The probe must be a step’s single JSON list port.',
    'probe must be inline and deterministic': 'The probe step must run while you wait and give the same answer every time.',
    'probe must be runnable from source inputs alone': 'The probe step must read only the item’s own files, not another step’s results.',
    'probe and producer must have the same fan-out': 'The probe and the step it names must run the same number of times.',
    'a probed path must be a directory template': 'A probed output lists into a folder: leave the path empty, or end it with /.',
    'a graph can use only one dedicated provider': 'A transform can use only one provider that needs a dedicated worker.',
  }
  const v = /^output requires a template variable for fan-out input "(.+)"$/.exec(message)
  if (v) return `Its step runs once per file of ${v[1]}: put {${v[1]}.stem} or {${v[1]}.name} in the name.`
  return m[message] ?? message
}

/**
 * The input a step runs once per file of: its own `each`, else the fan-out it
 * inherits from an upstream step (single-file ports inherit it). Null: it runs once.
 */
export function fanOutOf(g: Graph, nodeId: string, seen: Set<string> = new Set()): string | null {
  if (seen.has(nodeId)) return null
  seen.add(nodeId)
  const n = nodesOf(g).find((x) => x.id === nodeId)
  if (!n) return null
  if (n.each) return n.each
  for (const ref of Object.values(n.in ?? {})) {
    if (ref && 'node' in ref) {
      const up = fanOutOf(g, ref.node, seen)
      if (up) return up
    }
  }
  return null
}

/** Template variables an output path can use: `{<input>.stem|name|ext}` for the input it fans out over. */
export function templateVariables(g: Graph, output: GraphOutput): { input: string | null; vars: { token: string; means: string }[] } {
  const input = output.from?.node ? fanOutOf(g, output.from.node) : null
  if (!input) return { input: null, vars: [] }
  return {
    input,
    vars: [
      { token: `{${input}.stem}`, means: 'file name without extension' },
      { token: `{${input}.name}`, means: 'file name with extension' },
      { token: `{${input}.ext}`, means: 'extension, without the dot' },
    ],
  }
}

// ---------- edits (each returns a new graph) ----------

export function setInput(g: Graph, name: string, next: GraphInput): Graph {
  return { ...g, inputs: { ...(g.inputs ?? {}), [name]: next } }
}

export function addInput(g: Graph): { graph: Graph; name: string } {
  const taken = new Set(Object.keys(g.inputs ?? {}))
  let i = taken.size + 1
  while (taken.has(`input${i}`)) i++
  const name = `input${i}`
  return { graph: setInput(g, name, { match: '', min: 1 }), name }
}

export function removeInput(g: Graph, name: string): Graph {
  const inputs = { ...(g.inputs ?? {}) }
  delete inputs[name]
  return { ...g, inputs }
}

/** Renames an input, keeping its place, and every step that reads it, its `each`, and output templates. */
export function renameInput(g: Graph, from: string, to: string): Graph {
  if (from === to || !g.inputs || !(from in g.inputs) || to in g.inputs) return g
  const inputs: Record<string, GraphInput> = {}
  for (const [k, v] of Object.entries(g.inputs)) inputs[k === from ? to : k] = v
  const nodes = nodesOf(g).map((n) => {
    let changed = false
    const ins: Record<string, PortRef> = {}
    for (const [port, ref] of Object.entries(n.in ?? {})) {
      if (ref && 'input' in ref && ref.input === from) {
        ins[port] = { ...ref, input: to }
        changed = true
      } else ins[port] = ref
    }
    const each = n.each === from ? to : n.each
    return changed || each !== n.each ? { ...n, ...(n.in ? { in: ins } : {}), ...(each !== undefined ? { each } : {}) } : n
  })
  const token = new RegExp(`\\{${escapeRe(from)}\\.(stem|name|ext)\\}`, 'g')
  const outputs = outputsOf(g).map((o) => {
    const path = typeof o.path === 'string' ? o.path.replace(token, `{${to}.$1}`) : o.path
    return path === o.path ? o : { ...o, path }
  })
  return { ...g, inputs, ...(g.nodes ? { nodes } : {}), ...(g.outputs ? { outputs } : {}) }
}

export function setNode(g: Graph, index: number, next: GraphNode): Graph {
  const nodes = nodesOf(g).slice()
  nodes[index] = next
  return { ...g, nodes }
}

/** Renames a step and every reference to it (later steps' wiring, outputs). */
export function renameNode(g: Graph, from: string, to: string): Graph {
  if (from === to || nodesOf(g).some((n) => n.id === to)) return g
  const nodes = nodesOf(g).map((n) => {
    const base = n.id === from ? { ...n, id: to } : n
    const ins = Object.entries(base.in ?? {})
    if (!ins.some(([, r]) => r && 'node' in r && r.node === from)) return base
    return { ...base, in: Object.fromEntries(ins.map(([p, r]) => [p, r && 'node' in r && r.node === from ? { ...r, node: to } : r])) }
  })
  const outputs = outputsOf(g).map((o) => (o.from?.node === from ? { ...o, from: { ...o.from, node: to } } : o))
  return { ...g, nodes, ...(g.outputs ? { outputs } : {}) }
}

/**
 * Renames the step at `index` only. References follow it only if they were
 * its: when it's the step the server resolves the id to (the last with that
 * id). Renaming an earlier step that shares the id leaves references alone.
 */
export function renameStepAt(g: Graph, index: number, to: string): Graph {
  const nodes = nodesOf(g)
  const target = nodes[index]
  if (!target || target.id === to || nodes.some((n) => n?.id === to)) return g
  const from = target.id
  const winner = nodes.findLastIndex((n) => n?.id === from) === index
  const move = (r: unknown) => winner && !!r && typeof r === 'object' && (r as PortRef & { node?: unknown }).node === from && !('input' in r && (r as { input?: unknown }).input)
  const moved = <T,>(r: T): T => (move(r) ? ({ ...r, node: to } as T) : r)
  const next = nodes.map((n, i) => {
    const base = i === index ? { ...n, id: to } : n
    const ins = Object.entries(base?.in ?? {})
    if (!ins.some(([, r]) => move(r))) return base
    return { ...base, in: Object.fromEntries(ins.map(([p, r]) => [p, moved(r)])) }
  })
  const outputs = outputsOf(g).map((o) => (move(o?.from) || move(o?.probe) ? { ...o, ...(move(o.from) ? { from: moved(o.from) } : {}), ...(move(o.probe) ? { probe: moved(o.probe) } : {}) } : o))
  return { ...g, nodes: next, ...(g.outputs ? { outputs } : {}) }
}

/** A new step at the end, wired to the step above it (or the first input) where the kinds allow. */
export function addNode(g: Graph, op: OpInfo | undefined, ops: Map<string, OpInfo>): Graph {
  const nodes = nodesOf(g)
  const taken = new Set(nodes.map((n) => n.id))
  const base = op ? op.id.split('.').pop()! : 'step'
  let id = base
  for (let i = 2; taken.has(id); i++) id = `${base}${i}`
  const node: GraphNode = { id, op: op?.id ?? '', settings: {}, in: {} }
  if (op) {
    const prev = nodes[nodes.length - 1]
    const prevOut = prev ? ops.get(prev.op)?.outputs?.[0] : undefined
    const firstInput = inputsOf(g)[0]
    const port = op.inputs.find((p) => !p.set)
    if (port) {
      if (prev && prevOut) node.in = { [port.name]: { node: prev.id, port: prevOut.name } }
      else if (firstInput) {
        node.in = { [port.name]: { input: firstInput[0] } }
        if (isSetInput(firstInput[1])) node.each = firstInput[0]
      }
    }
  }
  return { ...g, nodes: [...nodes, node] }
}

/** Switches a step's operation: keeps settings and wiring the new one still has. */
export function changeOp(node: GraphNode, op: OpInfo | undefined): GraphNode {
  if (!op) return { ...node, op: node.op }
  const props = op.settings?.properties ?? {}
  const open = isOpenSchema(op.settings)
  const settings = Object.fromEntries(Object.entries(node.settings ?? {}).filter(([k]) => open || k in props))
  const ports = new Set(op.inputs.map((p) => p.name))
  const ins = Object.fromEntries(Object.entries(node.in ?? {}).filter(([k]) => ports.has(k)))
  return { ...node, op: op.id, settings, in: ins }
}

export function removeNode(g: Graph, index: number): Graph {
  return { ...g, nodes: nodesOf(g).filter((_, i) => i !== index) }
}

export function moveNode(g: Graph, index: number, by: -1 | 1): Graph {
  const nodes = nodesOf(g).slice()
  const j = index + by
  if (j < 0 || j >= nodes.length) return g
  ;[nodes[index], nodes[j]] = [nodes[j]!, nodes[index]!]
  return { ...g, nodes }
}

export function setOutput(g: Graph, index: number, next: GraphOutput): Graph {
  const outputs = outputsOf(g).slice()
  outputs[index] = next
  return { ...g, outputs }
}

export function addOutput(g: Graph, ops: Map<string, OpInfo>): Graph {
  const last = nodesOf(g).at(-1)
  const port = last ? ops.get(last.op)?.outputs?.[0]?.name : undefined
  const out: GraphOutput = { path: '', ...(last && port ? { from: { node: last.id, port } } : {}) }
  return { ...g, outputs: [...outputsOf(g), out] }
}

export function removeOutput(g: Graph, index: number): Graph {
  return { ...g, outputs: outputsOf(g).filter((_, i) => i !== index) }
}

// ---------- summaries ----------

/** "magick.resize per images" / "rosetta.convert → magick.resize". */
export function stepsSummary(g: Graph): string {
  const nodes = nodesOf(g)
  if (!nodes.length) return 'No steps'
  return nodes.map((n) => (n.each ? `${n.op || '?'} per ${n.each}` : n.op || '?')).join(' → ')
}

// ---------- JSON tab ----------

export function graphText(g: Graph): string {
  return JSON.stringify(g, null, 2)
}

/** The JSON tab's text as a graph, or why it isn't one (with the line when the browser says where). */
export function parseGraphText(text: string): { graph: Graph } | { error: string } {
  let v: unknown
  try {
    v = JSON.parse(text)
  } catch (e) {
    const msg = e instanceof Error ? e.message : 'Not valid JSON'
    const pos = /position (\d+)/.exec(msg)
    if (pos) {
      const line = text.slice(0, Number(pos[1])).split('\n').length
      return { error: `Not valid JSON (line ${line}): ${msg.replace(/^JSON\.parse: /, '')}` }
    }
    return { error: `Not valid JSON: ${msg}` }
  }
  if (!v || typeof v !== 'object' || Array.isArray(v)) return { error: 'The graph must be a JSON object with inputs, nodes and outputs.' }
  const g = v as Graph
  if (g.inputs !== undefined && (typeof g.inputs !== 'object' || g.inputs === null || Array.isArray(g.inputs))) return { error: '“inputs” must be an object.' }
  if (g.nodes !== undefined && !Array.isArray(g.nodes)) return { error: '“nodes” must be a list.' }
  if (g.outputs !== undefined && !Array.isArray(g.outputs)) return { error: '“outputs” must be a list.' }
  return { graph: g }
}

// ---------- validation problems ----------

/** Problems reported exactly at `path`. */
export function problemsAt(problems: readonly Problem[] | null | undefined, path: string): Problem[] {
  return (problems ?? []).filter((p) => p.path === path)
}

/** Where a problem's path points, in the form's words: "Step 1 (resize) › Settings". */
export function describeProblemPath(path: string, g: Graph): string {
  let m = /^inputs\.([^.]+)(?:\.(\w+))?$/.exec(path)
  if (m) return `Made from › ${m[1]}${m[2] ? ` › ${FIELD_WORDS[m[2]] ?? m[2]}` : ''}`
  m = /^nodes\[(\d+)\](?:\.(\w+)(?:\.(.+))?)?$/.exec(path)
  if (m) {
    const n = nodesOf(g)[Number(m[1])]
    const head = `Step ${Number(m[1]) + 1}${n?.id ? ` (${n.id})` : ''}`
    if (!m[2]) return head
    if (m[2] === 'in') return `${head} › ${m[3] ? `input “${m[3]}”` : 'Inputs'}`
    return `${head} › ${FIELD_WORDS[m[2]] ?? m[2]}`
  }
  m = /^outputs\[(\d+)\](?:\.(\w+))?$/.exec(path)
  if (m) return `Output ${Number(m[1]) + 1}${m[2] ? ` › ${FIELD_WORDS[m[2]] ?? m[2]}` : ''}`
  if (path === 'nodes') return 'Steps'
  if (path === 'outputs') return 'Outputs'
  return path || 'Graph'
}

/** The form element a problem path belongs to (ids the form gives its fields). */
export function fieldIdFor(path: string, settingKey?: string | null): string | null {
  let m = /^inputs\.([^.]+)(?:\.(\w+))?$/.exec(path)
  if (m) return `tf-in-${m[1]}-${m[2] === 'match' || !m[2] ? 'match' : m[2]}`
  m = /^nodes\[(\d+)\](?:\.(\w+)(?:\.(.+))?)?$/.exec(path)
  if (m) {
    const i = m[1]
    if (m[2] === 'settings' && (m[3] || settingKey)) return `tf-node-${i}-set-${m[3] || settingKey}`
    if (m[2] === 'in' && m[3]) return `tf-node-${i}-in-${m[3]}`
    if (m[2] === 'each') return `tf-node-${i}-each`
    if (m[2] === 'id') return `tf-node-${i}-id`
    return `tf-node-${i}-op`
  }
  m = /^outputs\[(\d+)\](?:\.(\w+))?$/.exec(path)
  if (m) return `tf-out-${m[1]}-${m[2] === 'from' ? 'from' : m[2] === 'probe' ? 'probe' : 'path'}`
  return null
}

const FIELD_WORDS: Record<string, string> = {
  match: 'Files',
  kind: 'Kind',
  min: 'At least',
  max: 'At most',
  id: 'Name',
  op: 'Operation',
  settings: 'Settings',
  each: 'Runs once per',
  path: 'Path',
  from: 'Made by',
  probe: 'Named by',
}

function escapeRe(s: string) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}
