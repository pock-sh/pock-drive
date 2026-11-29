import { describe, expect, it } from 'vitest'
import type { Graph, Provider } from '../api/transforms'
import {
  addNode,
  addOutput,
  changeOp,
  describeProblemPath,
  fieldIdFor,
  graphText,
  moveNode,
  operationsById,
  parseGraphText,
  parseRefKey,
  problemsAt,
  refKey,
  renameInput,
  renameNode,
  setInput,
  setNode,
  sourcesFor,
  stepsSummary,
  templateVariables,
} from './transformGraph'

const providers: Provider[] = [
  {
    id: 'magick',
    available: true,
    digest: 'abc',
    operations: [
      {
        id: 'magick.resize',
        inputs: [{ name: 'in', kind: 'image' }],
        outputs: [{ name: 'out', kind: 'image' }],
        settings: { type: 'object', properties: { max_px: { type: 'integer' }, format: { type: 'string', enum: ['jpg', 'png'] } }, additionalProperties: false },
        class: 'inline',
        timeout_seconds: 30,
        memory_mb: 4096,
        deterministic: true,
      },
      {
        id: 'magick.convert',
        inputs: [{ name: 'in', kind: 'image' }],
        outputs: [{ name: 'out', kind: 'image' }],
        settings: { type: 'object', properties: { format: { type: 'string' } }, additionalProperties: false },
        class: 'inline',
        timeout_seconds: 30,
        memory_mb: 4096,
        deterministic: true,
      },
    ],
  },
]
const ops = operationsById(providers)

// Shaped like the live "Texture previews" transform, plus fields the form doesn't know.
const graph: Graph = {
  inputs: { images: { match: 'source/maps/*.{png,jpg}', min: 1, kind: 'image', note: 'kept' } },
  nodes: [
    { id: 'resize', op: 'magick.resize', settings: { max_px: 512, format: 'jpg' }, in: { in: { input: 'images' } }, each: 'images', x_custom: { a: 1 } },
    { id: 'again', op: 'magick.convert', settings: {}, in: { in: { node: 'resize', port: 'out' } } },
  ],
  outputs: [{ path: '{images.stem}.jpg', from: { node: 'again', port: 'out' }, x_note: true }],
  layout: { zoom: 2 },
}

describe('wiring', () => {
  it('encodes port references for a select', () => {
    expect(refKey({ input: 'images' })).toBe('input:images')
    expect(refKey({ node: 'a:b', port: 'out' })).toBe('node:a:b:out')
    expect(parseRefKey('node:a:b:out')).toEqual({ node: 'a:b', port: 'out' })
    expect(parseRefKey('input:images')).toEqual({ input: 'images' })
    expect(parseRefKey('')).toBeUndefined()
  })

  it('offers inputs and only the steps above', () => {
    expect(sourcesFor(graph, 0, ops).map((s) => s.label)).toEqual(['images (files)'])
    expect(sourcesFor(graph, 1, ops).map((s) => s.key)).toEqual(['input:images', 'node:resize:out'])
  })

  it('lists template variables of the input an output fans out over, through upstream steps', () => {
    const t = templateVariables(graph, graph.outputs![0]!)
    expect(t.input).toBe('images')
    expect(t.vars.map((v) => v.token)).toEqual(['{images.stem}', '{images.name}', '{images.ext}'])
    expect(templateVariables({ ...graph, nodes: [{ id: 'x', op: 'magick.resize' }] }, { path: 'a.jpg', from: { node: 'x', port: 'out' } }).vars).toEqual([])
  })
})

describe('edits', () => {
  it('renames an input everywhere it is used and keeps unknown fields', () => {
    const g = renameInput(graph, 'images', 'maps')
    expect(Object.keys(g.inputs!)).toEqual(['maps'])
    expect(g.inputs!.maps!.note).toBe('kept')
    expect(g.nodes![0]!.in).toEqual({ in: { input: 'maps' } })
    expect(g.nodes![0]!.each).toBe('maps')
    expect(g.nodes![0]!.x_custom).toEqual({ a: 1 })
    expect(g.outputs![0]!.path).toBe('{maps.stem}.jpg')
    expect(g.outputs![0]!.x_note).toBe(true)
    expect(g.layout).toEqual({ zoom: 2 })
    // Taken names and no-ops leave the graph alone.
    expect(renameInput(setInput(graph, 'maps', { match: '*' }), 'images', 'maps').inputs!.images).toBeDefined()
    expect(renameInput(graph, 'images', 'images')).toBe(graph)
  })

  it('renames a step and the steps and outputs that read it', () => {
    const g = renameNode(graph, 'resize', 'shrink')
    expect(g.nodes![0]!.id).toBe('shrink')
    expect(g.nodes![1]!.in).toEqual({ in: { node: 'shrink', port: 'out' } })
    expect(renameNode(graph, 'resize', 'again')).toBe(graph)
    expect(renameNode(graph, 'again', 'last').outputs![0]!.from).toEqual({ node: 'last', port: 'out' })
  })

  it('adds a step wired to the one above, with a free id', () => {
    const g = addNode(graph, ops.get('magick.resize'), ops)
    expect(g.nodes![2]).toEqual({ id: 'resize2', op: 'magick.resize', settings: {}, in: { in: { node: 'again', port: 'out' } } })
    const first = addNode({ inputs: graph.inputs }, ops.get('magick.resize'), ops)
    expect(first.nodes![0]).toMatchObject({ in: { in: { input: 'images' } }, each: 'images' })
  })

  it('keeps settings and wiring the new operation still has', () => {
    const n = changeOp(graph.nodes![0]!, ops.get('magick.convert'))
    expect(n.op).toBe('magick.convert')
    expect(n.settings).toEqual({ format: 'jpg' })
    expect(n.in).toEqual({ in: { input: 'images' } })
    expect(n.x_custom).toEqual({ a: 1 })
  })

  it('moves steps and adds outputs from the last step', () => {
    expect(moveNode(graph, 0, 1).nodes!.map((n) => n.id)).toEqual(['again', 'resize'])
    expect(moveNode(graph, 0, -1)).toBe(graph)
    expect(addOutput(graph, ops).outputs![1]).toEqual({ path: '', from: { node: 'again', port: 'out' } })
  })

  it('summarises steps', () => {
    expect(stepsSummary(graph)).toBe('magick.resize per images → magick.convert')
    expect(stepsSummary({})).toBe('No steps')
  })
})

describe('JSON tab round trip', () => {
  it('form edits survive JSON and back with unknown fields intact', () => {
    const edited = setNode(graph, 0, { ...graph.nodes![0]!, settings: { max_px: 1024, format: 'png' } })
    const back = parseGraphText(graphText(edited))
    expect('graph' in back && back.graph).toEqual(edited)
    if (!('graph' in back)) return
    expect(back.graph.layout).toEqual({ zoom: 2 })
    expect(back.graph.nodes![0]!.x_custom).toEqual({ a: 1 })
    expect(back.graph.inputs!.images!.note).toBe('kept')
  })

  it('says why text is not a graph', () => {
    const bad = parseGraphText('{\n  "inputs": {,\n}')
    expect('error' in bad && bad.error).toMatch(/^Not valid JSON/)
    expect(parseGraphText('[]')).toEqual({ error: 'The graph must be a JSON object with inputs, nodes and outputs.' })
    expect(parseGraphText('{"nodes": {}}')).toEqual({ error: '“nodes” must be a list.' })
    expect(parseGraphText('{"inputs": []}')).toEqual({ error: '“inputs” must be an object.' })
    expect(parseGraphText('{"outputs": 1}')).toEqual({ error: '“outputs” must be a list.' })
  })
})

describe('problem placement', () => {
  it('maps a problem path to the field the form gives it', () => {
    expect(fieldIdFor('inputs.images')).toBe('tf-in-images-match')
    expect(fieldIdFor('inputs.images.match')).toBe('tf-in-images-match')
    expect(fieldIdFor('inputs.images.kind')).toBe('tf-in-images-kind')
    expect(fieldIdFor('nodes[0].settings', 'max_px')).toBe('tf-node-0-set-max_px')
    expect(fieldIdFor('nodes[0].settings')).toBe('tf-node-0-op')
    expect(fieldIdFor('nodes[1].in.in')).toBe('tf-node-1-in-in')
    expect(fieldIdFor('nodes[1].each')).toBe('tf-node-1-each')
    expect(fieldIdFor('nodes[1].id')).toBe('tf-node-1-id')
    expect(fieldIdFor('nodes[1].op')).toBe('tf-node-1-op')
    expect(fieldIdFor('outputs[0].path')).toBe('tf-out-0-path')
    expect(fieldIdFor('outputs[0].from')).toBe('tf-out-0-from')
    expect(fieldIdFor('plan')).toBeNull()
  })

  it('names where a problem is in the form’s words', () => {
    expect(describeProblemPath('nodes[0].settings', graph)).toBe('Step 1 (resize) › Settings')
    expect(describeProblemPath('nodes[1].in.in', graph)).toBe('Step 2 (again) › input “in”')
    expect(describeProblemPath('inputs.images.match', graph)).toBe('Made from › images › Files')
    expect(describeProblemPath('outputs[0].from', graph)).toBe('Output 1 › Made by')
    expect(describeProblemPath('', graph)).toBe('Graph')
  })

  it('picks problems at one path', () => {
    const ps = [
      { path: 'nodes[0].settings', message: 'a' },
      { path: 'nodes[0].settings.x', message: 'b' },
    ]
    expect(problemsAt(ps, 'nodes[0].settings')).toEqual([ps[0]])
    expect(problemsAt(null, 'x')).toEqual([])
  })
})
