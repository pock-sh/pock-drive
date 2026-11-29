// Where a validation problem points, shared by the transform editor and its
// graph view. Kept apart from transformCanvas.ts so the editor doesn't load the
// graph view's model until someone opens it.
import type { Graph, Problem } from '../api/transforms'
import { inputsOf, nodesOf, outputsOf } from './transformGraph'

export type GraphPart = 'input' | 'step' | 'output'

export interface Where {
  kind: GraphPart
  index: number
  /** A port handle (`in:<port>`, `from`, `probe`), when the problem names one. */
  handle?: string
}

/** The input, step or output (and port) a problem path names, if it names one. */
export function whereProblem(path: string, g: Graph): Where | null {
  let m = /^inputs\.([^.]+)(?:\..*)?$/.exec(path)
  if (m) {
    const index = inputsOf(g).findIndex(([k]) => k === m![1])
    return index < 0 ? null : { kind: 'input', index }
  }
  m = /^nodes\[(\d+)\](?:\.(\w+)(?:\.(.+))?)?$/.exec(path)
  if (m) {
    const index = Number(m[1])
    if (index >= nodesOf(g).length) return null
    return m[2] === 'in' && m[3] ? { kind: 'step', index, handle: `in:${m[3]}` } : { kind: 'step', index }
  }
  m = /^outputs\[(\d+)\](?:\.(\w+))?/.exec(path)
  if (m) {
    const index = Number(m[1])
    if (index >= outputsOf(g).length) return null
    return m[2] === 'from' || m[2] === 'probe' ? { kind: 'output', index, handle: m[2] } : { kind: 'output', index }
  }
  return null
}

const isObj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v)

/**
 * Where each item of `before` is in `after`: the same object; else the same
 * key (a step's id, an output's path) counted in order, so the second step
 * called x maps to the second step called x; else (renamed or edited in place)
 * the same position, if what's there now is new. -1: gone.
 */
function follow<T>(before: readonly T[], after: readonly T[], key: (t: T) => unknown): number[] {
  const taken = new Set<number>()
  const out = before.map(() => -1)
  const claim = (i: number, j: number) => {
    out[i] = j
    taken.add(j)
  }
  before.forEach((b, i) => {
    const j = after.indexOf(b)
    if (j >= 0 && !taken.has(j)) claim(i, j)
  })
  const nth = (list: readonly T[], i: number) => list.slice(0, i).filter((x) => key(x) === key(list[i]!)).length
  before.forEach((b, i) => {
    if (out[i] >= 0) return
    const k = nth(before, i)
    let seen = 0
    for (let j = 0; j < after.length; j++) {
      if (key(after[j]!) !== key(b)) continue
      if (seen++ === k) {
        if (!taken.has(j)) claim(i, j)
        break
      }
    }
  })
  const beforeKeys = new Set(before.map(key))
  before.forEach((_b, i) => {
    if (out[i] >= 0 || i >= after.length || taken.has(i)) return
    const there = after[i]!
    if (!before.includes(there) && !beforeKeys.has(key(there))) claim(i, i)
  })
  return out
}

/**
 * Problems the server found in an earlier version of the graph, moved onto the
 * current one: a step's problems follow the step (by object, then by id and
 * which copy of that id it is), an output's follow the output (by object, then
 * path). The same graph text needs no moving, whichever object it is. Problems
 * on steps or outputs that are gone are dropped; the next check reports afresh.
 */
export function remapProblems(problems: readonly Problem[], from: Graph, to: Graph): Problem[] {
  if (from === to || JSON.stringify(from) === JSON.stringify(to)) return problems.slice()
  const steps = follow(nodesOf(from), nodesOf(to), (n) => (isObj(n) ? n.id : undefined))
  const outs = follow(outputsOf(from), outputsOf(to), (o) => (isObj(o) ? o.path : undefined))
  const out: Problem[] = []
  for (const p of problems) {
    let m = /^nodes\[(\d+)\](.*)$/.exec(p.path)
    let map = steps
    let part = 'nodes'
    if (!m) {
      m = /^outputs\[(\d+)\](.*)$/.exec(p.path)
      map = outs
      part = 'outputs'
    }
    if (!m) {
      out.push(p)
      continue
    }
    const i = map[Number(m[1])] ?? -1
    if (i >= 0) out.push(i === Number(m[1]) ? p : { ...p, path: `${part}[${i}]${m[2]}` })
  }
  return out
}
