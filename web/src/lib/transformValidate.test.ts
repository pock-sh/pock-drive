import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, it } from 'vitest'
import type { Graph, Problem, Provider } from '../api/transforms'
import { operationsById } from './transformGraph'
import { decodeIssues, isStructural, validateGraph } from './transformValidate'

// The server's answers for a few hundred graphs, written by the Go test
// api/internal/transform/canvas_parity_test.go from Validate itself.
const fixture = JSON.parse(readFileSync(join(process.cwd(), '../api/internal/transform/testdata/canvas_parity.json'), 'utf8')) as {
  registry: Record<string, Provider>
  cases: { name: string; graph: Graph; problems: Problem[] }[]
}
const ops = operationsById(Object.values(fixture.registry))
const sorted = (ps: readonly Problem[]) => ps.map((p) => `${p.path} | ${p.message}`).sort()

describe('validateGraph matches the server’s Validate', () => {
  it('has the fixture', () => {
    expect(fixture.cases.length).toBeGreaterThan(250)
  })

  it.each(fixture.cases.map((c) => [c.name, c] as const))('%s', (_name, c) => {
    expect(decodeIssues(c.graph)).toEqual([])
    expect(sorted(validateGraph(c.graph, ops))).toEqual(sorted(c.problems.filter(isStructural)))
  })
})

describe('decodeIssues', () => {
  it('finds wiring the server can’t decode, and nothing else', () => {
    const g = {
      nodes: [
        { id: 'a', op: 'x', in: { a: 'imgs', b: { input: 3 }, c: { input: 'imgs', note: 'x' }, d: null, e: { input: 'imgs', node: null } } },
        { id: 'b', op: 'x', in: ['nope'] },
      ],
      outputs: [{ path: '', from: 'a.out', probe: null }],
    } as unknown as Graph
    expect(decodeIssues(g)).toEqual(['nodes[0].in.a', 'nodes[0].in.b', 'nodes[0].in.c', 'nodes[1].in', 'outputs[0].from'])
  })
})
