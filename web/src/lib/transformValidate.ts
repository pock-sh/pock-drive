// The server's structural check of a transform graph, in the browser: a
// faithful port of api/internal/transform Validate (validate.go analyzeGraph,
// referencePort, nodeOrder; probe.go fanDomains, validateProbe; contract.go
// templateVars, outputPaths). The graph view runs every edit through it, so the
// canvas never makes a graph the server rejects without saying so.
//
// Not ported (the server stays the authority for these, and the canvas never
// changes them): registry problems, input `match` selector syntax, and step
// settings against their schema. Problem paths and messages are the server's,
// word for word; api/internal/transform/testdata/canvas_parity.json holds
// graphs with the server's answers, checked against both implementations.
//
// The graph is read the way Go's encoding/json reads it: a missing or null
// string is "", a missing reference is the zero Ref, and so on. Wiring that
// Go can't decode at all (see decodeIssues) makes the server refuse the whole
// graph; here it reads as the zero Ref.
import type { Graph, GraphNode, Problem } from '../api/transforms'
import type { OpInfo } from './transformGraph'

/** Go's transform.Ref: every field a string, "" when absent. */
export interface Ref {
  input: string
  node: string
  port: string
}
export const ZERO: Ref = { input: '', node: '', port: '' }

const isObj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v)
const str = (v: unknown): string => (typeof v === 'string' ? v : '')
const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? Math.trunc(v) : 0)

/** A reference as Go decodes it. */
export function asRef(v: unknown): Ref {
  if (!isObj(v)) return ZERO
  return { input: str(v.input), node: str(v.node), port: str(v.port) }
}
export const refEq = (a: Ref, b: Ref) => a.input === b.input && a.node === b.node && a.port === b.port
export const isZero = (r: Ref) => refEq(r, ZERO)
/** `images` or `extract.files`: what `each` says for a set. */
export const domainName = (r: Ref) => (r.node !== '' ? `${r.node}.${r.port}` : r.input)

const REF_KEYS = new Set(['input', 'node', 'port'])
/**
 * Where the graph's wiring isn't something the server can read at all (it
 * refuses the whole graph with "Check the graph format."): a reference that
 * isn't an object or null, a field that isn't a string, a field Ref doesn't
 * have; an `in` that isn't an object.
 */
export function decodeIssues(g: Graph): string[] {
  const out: string[] = []
  const ref = (v: unknown, path: string) => {
    if (v === null || v === undefined) return
    if (!isObj(v)) return void out.push(path)
    for (const [k, x] of Object.entries(v)) if (!REF_KEYS.has(k) || (x !== null && typeof x !== 'string')) return void out.push(path)
  }
  ;(Array.isArray(g.nodes) ? g.nodes : []).forEach((n, i) => {
    if (!isObj(n)) return
    if (n.in !== undefined && n.in !== null && !isObj(n.in)) return void out.push(`nodes[${i}].in`)
    for (const [k, v] of Object.entries(isObj(n.in) ? n.in : {})) ref(v, `nodes[${i}].in.${k}`)
  })
  ;(Array.isArray(g.outputs) ? g.outputs : []).forEach((o, i) => {
    if (!isObj(o)) return
    ref(o.from, `outputs[${i}].from`)
    ref(o.probe, `outputs[${i}].probe`)
  })
  return out
}

interface Port {
  name: string
  kind: string
  set: boolean
}
interface Node {
  id: string
  op: string
  in: Map<string, Ref>
  each: string
  raw: GraphNode
}

const goQuote = (s: string) => JSON.stringify(s)
const sortedKeys = (keys: Iterable<string>) => [...keys].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))

function readNode(n: unknown): Node {
  const o = isObj(n) ? n : {}
  const ins = new Map<string, Ref>()
  if (isObj(o.in)) for (const [k, v] of Object.entries(o.in)) ins.set(k, asRef(v))
  return { id: str(o.id), op: str(o.op), in: ins, each: str(o.each), raw: o as GraphNode }
}

function inputSpec(g: Graph, name: string): { kind: string; set: boolean; min: number; max: number | null } | undefined {
  const inputs = isObj(g.inputs) ? g.inputs : {}
  if (!Object.prototype.hasOwnProperty.call(inputs, name)) return undefined
  const s = isObj(inputs[name]) ? (inputs[name] as Record<string, unknown>) : {}
  const max = s.max === undefined || s.max === null ? null : num(s.max)
  return { kind: str(s.kind), set: max === null || max > 1, min: num(s.min), max }
}

/** What a step reads, as the server works it out, shared by the checks below. */
export interface Analysis {
  nodes: Map<string, Node>
  indexes: Map<string, number>
  /** Steps in the server's order (after what they read); partial when there's a loop. */
  order: Node[]
  domains: Map<string, Ref>
  problems: Problem[]
}

function referencePort(ref: Ref, g: Graph, nodes: Map<string, Node>, ops: Map<string, OpInfo>): Port | string {
  if (ref.input !== '') {
    if (ref.node !== '' || ref.port !== '') return 'reference must name either an input or a node port'
    const s = inputSpec(g, ref.input)
    if (!s) return `unknown input ${goQuote(ref.input)}`
    return { name: ref.input, kind: s.kind, set: s.set }
  }
  if (ref.node === '' || ref.port === '') return 'reference requires a node and port'
  const n = nodes.get(ref.node)
  if (!n) return `unknown node ${goQuote(ref.node)}`
  for (const p of ops.get(n.op)?.outputs ?? []) if (p.name === ref.port) return { name: p.name, kind: p.kind ?? '', set: !!p.set }
  return `unknown output port ${goQuote(ref.port)}`
}
const portOf = (r: Port | string): Port => (typeof r === 'string' ? { name: '', kind: '', set: false } : r)

function nodeOrder(nodes: Map<string, Node>): { order: Node[]; cycle: string } {
  const state = new Map<string, number>()
  const order: Node[] = []
  const visit = (id: string): string => {
    if (state.get(id) === 1) return id
    if (state.get(id) === 2) return ''
    const n = nodes.get(id)
    if (!n) return ''
    state.set(id, 1)
    for (const name of sortedKeys(n.in.keys())) {
      const ref = n.in.get(name)!
      if (ref.node !== '') {
        const cycle = visit(ref.node)
        if (cycle !== '') return cycle
      }
    }
    state.set(id, 2)
    order.push(n)
    return ''
  }
  for (const id of sortedKeys(nodes.keys())) {
    const cycle = visit(id)
    if (cycle !== '') return { order, cycle }
  }
  return { order, cycle: '' }
}

function fan(g: Graph, ops: Map<string, OpInfo>, order: Node[], nodes: Map<string, Node>, indexes: Map<string, number>): { domains: Map<string, Ref>; problems: Problem[] } {
  const sets = new Map<string, Ref>()
  for (const n of order) {
    for (const port of ops.get(n.op)?.outputs ?? []) {
      if (!port.set) continue
      let ref: Ref = { input: '', node: n.id, port: port.name }
      const name = domainName(ref)
      if (sets.has(name)) ref = ZERO
      sets.set(name, ref)
    }
  }
  const domains = new Map<string, Ref>()
  const dom = (id: string) => domains.get(id) ?? ZERO
  const ps: Problem[] = []
  for (const n of order) {
    const p = `nodes[${indexes.get(n.id)}]`
    let domain = ZERO
    if (n.each !== '') {
      const s = inputSpec(g, n.each)
      if (s) {
        domain = { input: n.each, node: '', port: '' }
        if (!s.set) ps.push({ path: `${p}.each`, message: 'each requires an input set' })
      } else {
        domain = sets.get(n.each) ?? ZERO
        if (domain.node === '') ps.push({ path: `${p}.each`, message: 'each requires a known, unambiguous input set or upstream set port' })
      }
    }
    const inputs = ops.get(n.op)?.inputs ?? []
    for (const port of inputs) {
      const ref = n.in.get(port.name) ?? ZERO
      const parent = dom(ref.node)
      if (port.set || isZero(parent)) continue
      // A set reaching a scalar port must itself be the selected set.
      if (portOf(referencePort(ref, g, nodes, ops)).set) continue
      if (!isZero(domain) && !refEq(domain, parent)) ps.push({ path: `${p}.in.${port.name}`, message: 'cannot combine different each input sets' })
      else domain = parent
    }
    domains.set(n.id, domain)
    let used = false
    for (const port of inputs) {
      const ref = n.in.get(port.name) ?? ZERO
      used = used || refEq(ref, domain) || refEq(dom(ref.node), domain)
      const source = referencePort(ref, g, nodes, ops)
      if (typeof source !== 'string' && source.set && !port.set && !refEq(ref, domain)) ps.push({ path: `${p}.in.${port.name}`, message: 'input set requires a set port or each' })
    }
    if (n.each !== '' && !used) ps.push({ path: `${p}.each`, message: 'each input must be consumed by the node chain' })
  }
  return { domains, problems: ps }
}

function validateProbe(ref: Ref, g: Graph, nodes: Map<string, Node>, ops: Map<string, OpInfo>): string | null {
  const port = referencePort(ref, g, nodes, ops)
  if (typeof port === 'string') return port
  const compatibleJSON = port.kind === 'json' || port.kind === '' || port.kind === 'any'
  if (ref.node === '' || port.set || !compatibleJSON) return 'probe requires a scalar JSON list output port'
  const n = nodes.get(ref.node)!
  const op = ops.get(n.op)
  if (op?.class !== 'inline' || !op.deterministic) return 'probe must be inline and deterministic'
  for (const input of n.in.values()) if (input.node !== '') return 'probe must be runnable from source inputs alone'
  return null
}

const KINDS = new Set(['', 'image', 'image-set', 'usd', 'glb', 'video', 'audio', 'any', 'json'])
export const compatible = (s: string, d: string) => s === d || s === '' || s === 'any' || d === '' || d === 'any'

function safeRelative(p: string): boolean {
  if (p === '') return false
  if (p.includes('\\') || /[\u0000-\u001f\u007f-\u009f]/.test(p)) return false
  return p.split('/').every((s) => s !== '' && s !== '.' && s !== '..')
}

/** contract.go templateVars: the inputs a path's `{x.stem|name|ext}` name, or why the path is invalid. */
export function templateVars(p: string): string[] | Error {
  if (p === '*') return []
  if (!safeRelative(p) || /[*?[\]]/.test(p)) return new Error('invalid output path')
  const vars: string[] = []
  let rest = p
  while (rest !== '') {
    const i = rest.search(/[{}]/)
    if (i < 0) break
    if (rest[i] !== '{') return new Error('unmatched template brace')
    const end = rest.slice(i).indexOf('}')
    if (end < 0) return new Error('unmatched template brace')
    const variable = rest.slice(i + 1, i + end)
    const dot = variable.lastIndexOf('.')
    if (dot < 1 || /[{}/]/.test(variable)) return new Error(`invalid template variable ${goQuote(variable)}`)
    if (!['stem', 'name', 'ext'].includes(variable.slice(dot + 1))) return new Error(`unknown template variable ${goQuote(variable)}`)
    vars.push(variable.slice(0, dot))
    rest = rest.slice(i + end + 1)
  }
  return vars
}

function addPath(paths: Map<string, boolean>, name: string): string | null {
  if (paths.has(name)) return paths.get(name) ? `duplicate output path ${goQuote(name)}` : `output path ${goQuote(name)} is both a file and a folder`
  for (let i = 0; i < name.length; i++) {
    if (name[i] !== '/') continue
    const parent = name.slice(0, i)
    if (paths.get(parent)) return `output path ${goQuote(parent)} is both a file and a folder`
    paths.set(parent, false)
  }
  paths.set(name, true)
  return null
}

/** validate.go analyzeGraph, without the parts listed at the top. */
export function analyzeGraph(g: Graph, ops: Map<string, OpInfo>): Analysis {
  const problems: Problem[] = []
  const add = (path: string, message: string) => problems.push({ path, message })
  const rawNodes: unknown[] = Array.isArray(g.nodes) ? g.nodes : []
  const rawOutputs: unknown[] = Array.isArray(g.outputs) ? g.outputs : []
  if (rawNodes.length === 0) add('nodes', 'Add at least one step.')
  if (rawOutputs.length === 0) add('outputs', 'Choose at least one output.')
  for (const name of sortedKeys(Object.keys(isObj(g.inputs) ? g.inputs : {}))) {
    const s = inputSpec(g, name)!
    const p = `inputs.${name}`
    if (name === '') add(p, 'input name is empty')
    if (s.min < 0 || (s.max !== null && (s.max < 0 || s.max < s.min))) add(p, 'invalid min/max bounds')
    const raw = (g.inputs as Record<string, unknown>)[name]
    if (!KINDS.has(str(isObj(raw) ? raw.kind : undefined))) add(`${p}.kind`, 'unknown kind')
  }
  const nodes = new Map<string, Node>()
  const indexes = new Map<string, number>()
  const list = rawNodes.map(readNode)
  list.forEach((n, i) => {
    const p = `nodes[${i}]`
    if (n.id === '') add(`${p}.id`, 'node id is empty')
    if (nodes.has(n.id)) add(`${p}.id`, 'duplicate node id')
    nodes.set(n.id, n)
    indexes.set(n.id, i)
  })
  list.forEach((n, i) => {
    const p = `nodes[${i}]`
    const op = ops.get(n.op)
    if (!op) return add(`${p}.op`, `unknown operation ${n.op}`)
    if (op.class !== 'inline' && op.class !== 'job' && op.class !== 'dedicated') add(`${p}.op`, 'unknown operation class')
    const ports = new Map<string, Port>()
    for (const port of op.inputs) {
      ports.set(port.name, { name: port.name, kind: port.kind ?? '', set: !!port.set })
      if (!n.in.has(port.name)) add(`${p}.in.${port.name}`, 'missing input port')
    }
    for (const name of sortedKeys(n.in.keys())) {
      const at = `${p}.in.${name}`
      const dest = ports.get(name)
      if (!dest) add(at, 'unknown input port')
      const source = referencePort(n.in.get(name)!, g, nodes, ops)
      if (typeof source === 'string') add(at, source)
      else if (dest && !compatible(source.kind, dest.kind)) add(at, `kind mismatch: ${source.kind} to ${dest.kind}`)
    }
  })
  const { order, cycle } = nodeOrder(nodes)
  if (cycle !== '') add(`nodes[${indexes.get(cycle)}].in`, 'cycle in graph')
  const { domains, problems: fanProblems } = fan(g, ops, order, nodes, indexes)
  problems.push(...fanProblems)
  const dom = (id: string) => domains.get(id) ?? ZERO
  const probed: Ref[] = []
  const listPorts = new Map<string, string>()
  const paths = new Map<string, boolean>()
  rawOutputs.forEach((raw, i) => {
    const o = isObj(raw) ? raw : {}
    const p = `outputs[${i}]`
    const path = str(o.path)
    const fromRef = asRef(o.from)
    const fromR = referencePort(fromRef, g, nodes, ops)
    if (typeof fromR === 'string') add(`${p}.from`, fromR)
    else if (fromRef.node === '') add(`${p}.from`, 'output reference must name a node port')
    const from = portOf(fromR)
    const hasProbe = o.probe !== undefined && o.probe !== null
    if (hasProbe) {
      const probe = asRef(o.probe)
      if (!from.set || fromRef.node === '') add(`${p}.from`, 'a probed output requires a set output port')
      const bad = validateProbe(probe, g, nodes, ops)
      if (bad) add(`${p}.probe`, bad)
      if (!refEq(dom(probe.node), dom(fromRef.node))) add(`${p}.probe`, 'probe and producer must have the same fan-out')
      if (probed.some((r) => refEq(r, fromRef))) add(`${p}.from`, 'duplicate probed output port')
      const port = listPorts.get(probe.node)
      if (port !== undefined && port !== probe.port) add(`${p}.probe`, 'a probe step key identifies one list port')
      probed.push(fromRef)
      listPorts.set(probe.node, probe.port)
    }
    const domain = dom(fromRef.node)
    const directory = path.endsWith('/')
    const dynamic = hasProbe || directory || path === '*'
    if (from.set && !dynamic) add(`${p}.path`, 'a set output requires a probed or open member path')
    if (dynamic && !isZero(domain) && !directory) add(`${p}.path`, 'a fanned-out probed or open output requires a directory template ending in /')
    if (hasProbe && !directory && path !== '') add(`${p}.path`, 'a probed path must be a directory template')
    if (hasProbe && path === '') return
    const tmpl = directory ? path.slice(0, -1) : path
    const vars = templateVars(tmpl)
    if (vars instanceof Error || (directory && tmpl === '*')) return add(`${p}.path`, 'invalid output path or directory template')
    const required = new Map<string, boolean>()
    for (let d = domain; !isZero(d); d = dom(d.node)) {
      const name = domainName(d)
      if (required.has(name)) break
      required.set(name, false)
      if (d.node === '') break
    }
    for (const input of vars) {
      if (!required.has(input)) add(`${p}.path`, `template variable requires each over input ${input}`)
      required.set(input, true)
    }
    for (const name of sortedKeys(required.keys())) {
      if (!required.get(name) && (dynamic || vars.length === 0)) add(`${p}.path`, `output requires a template variable for fan-out input ${goQuote(name)}`)
    }
    if (!directory) {
      const err = addPath(paths, path)
      if (err) add(`${p}.path`, err)
    }
  })
  return { nodes, indexes, order, domains, problems }
}

/** The server's structural problems for a graph (see the top of this file for what's left to the server). */
export function validateGraph(g: Graph, ops: Map<string, OpInfo>): Problem[] {
  return analyzeGraph(g, ops).problems
}

/** Whether a server problem is one validateGraph also reports (for comparing the two). */
export function isStructural(p: Problem): boolean {
  if (p.path.startsWith('registry.')) return false
  if (/^nodes\[\d+\]\.settings(\.|$)/.test(p.path)) return false
  if (/^inputs\..*\.match$/.test(p.path) && p.message.startsWith('invalid match: ')) return false
  return true
}
