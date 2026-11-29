import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Graph, GraphNode, Provider } from '../api/transforms'
import {
  addCanvasOutput,
  addStep,
  autoLayout,
  canvasFromGraph,
  checkConnection,
  connect,
  deleteFromCanvas,
  disconnect,
  eachChanges,
  gate,
  setEach,
  wireRef,
  identityOf,
  loadPositions,
  localProblems,
  moveAfterDependency,
  persistKeys,
  positionsKey,
  problemsByNode,
  runsPerFileOf,
  savePositions,
  trackIdentity,
  type Identity,
} from './transformCanvas'
import { moveNode, operationsById, renameNode, renameStepAt } from './transformGraph'
import { remapProblems, whereProblem } from './transformProblems'
import { validateGraph } from './transformValidate'

const obj = { type: 'object', additionalProperties: true }
const providers: Provider[] = [
  {
    id: 'magick',
    available: true,
    digest: 'd1',
    operations: [
      { id: 'magick.resize', inputs: [{ name: 'in', kind: 'image' }], outputs: [{ name: 'out', kind: 'image' }], settings: obj, class: 'inline', timeout_seconds: 30, memory_mb: 4096, deterministic: true },
    ],
  },
  {
    id: 'ffmpeg',
    available: true,
    digest: 'd2',
    operations: [
      { id: 'ffmpeg.transcode', inputs: [{ name: 'in', kind: 'video' }], outputs: [{ name: 'out', kind: 'video' }], settings: obj, class: 'job', timeout_seconds: 1800, memory_mb: 2048, deterministic: true },
      { id: 'ffmpeg.frame_list', inputs: [{ name: 'in', kind: 'video' }], outputs: [{ name: 'list', kind: 'json' }], settings: obj, class: 'inline', timeout_seconds: 30, memory_mb: 2048, deterministic: true },
      { id: 'ffmpeg.frames', inputs: [{ name: 'in', kind: 'video' }], outputs: [{ name: 'frames', kind: 'image', set: true }], settings: obj, class: 'job', timeout_seconds: 1800, memory_mb: 2048, deterministic: true },
      { id: 'ffmpeg.poster', inputs: [{ name: 'in', kind: 'video' }], outputs: [{ name: 'out', kind: 'image' }], settings: obj, class: 'inline', timeout_seconds: 30, memory_mb: 2048, deterministic: true },
      {
        id: 'ffmpeg.overlay',
        inputs: [
          { name: 'base', kind: 'image' },
          { name: 'top', kind: 'image' },
        ],
        outputs: [{ name: 'out', kind: 'image' }],
        settings: obj,
        class: 'inline',
        timeout_seconds: 30,
        memory_mb: 2048,
        deterministic: true,
      },
    ],
  },
  {
    id: 'rosetta',
    available: true,
    digest: 'd3',
    operations: [
      {
        id: 'rosetta.convert',
        inputs: [
          { name: 'in', kind: 'any' },
          { name: 'deps', kind: 'any', set: true },
        ],
        outputs: [{ name: 'out', kind: 'any' }],
        settings: obj,
        class: 'inline',
        timeout_seconds: 240,
        memory_mb: 2048,
        deterministic: true,
      },
    ],
  },
]
const ops = operationsById(providers)

// docs/transforms.md § 12, exactly as written there.
const mapPreviews: Graph = JSON.parse(`{"inputs":{"maps":{"match":"source/maps/*.png","min":1,"kind":"image"}},
 "nodes":[{"id":"resize","op":"magick.resize","settings":{"format":"jpg","max_px":1024},"in":{"in":{"input":"maps"}},"each":"maps"}],
 "outputs":[{"path":"{maps.stem}.jpg","from":{"node":"resize","port":"out"}}]}`)
const web480: Graph = JSON.parse(`{"inputs":{"video":{"match":"source/*.{mp4,mov,mkv,webm}","min":1,"kind":"video"}},
 "nodes":[{"id":"transcode","op":"ffmpeg.transcode","settings":{"crf":28,"container":"mp4","max_height":480,"audio_codec":"aac","video_codec":"h264"},"in":{"in":{"input":"video"}},"each":"video"}],
 "outputs":[{"path":"{video.stem}.mp4","from":{"node":"transcode","port":"out"}}]}`)
const frames: Graph = JSON.parse(`{"inputs":{"src":{"match":"source/*.{mp4,mov,mkv,webm}","min":1,"kind":"video"}},
 "nodes":[{"id":"names","op":"ffmpeg.frame_list","each":"src","settings":{"every_seconds":5,"format":"jpg"},"in":{"in":{"input":"src"}}},
          {"id":"frames","op":"ffmpeg.frames","each":"src","settings":{"every_seconds":5,"format":"jpg","max_px":640},"in":{"in":{"input":"src"}}}],
 "outputs":[{"path":"{src.stem}/","probe":{"node":"names","port":"list"},"from":{"node":"frames","port":"frames"}}]}`)

/** A chain: poster → resize, both per file of `clips`. */
const chain: Graph = {
  inputs: { clips: { match: 'source/*.mp4', min: 1, kind: 'video' } },
  nodes: [
    { id: 'poster', op: 'ffmpeg.poster', settings: {}, in: { in: { input: 'clips' } }, each: 'clips' },
    { id: 'resize', op: 'magick.resize', settings: { format: 'jpg', max_px: 256 }, in: { in: { node: 'poster', port: 'out' } } },
  ],
  outputs: [{ path: '{clips.stem}.jpg', from: { node: 'resize', port: 'out' } }],
}

const images = { match: '*.png', min: 1, kind: 'image' }
/** a runs per file of images; b reads only a's result, so it runs per file of images too (inherited). */
const inherited: Graph = {
  inputs: { images, masks: { match: '*.mask.png', min: 1, kind: 'image' } },
  nodes: [
    { id: 'a', op: 'magick.resize', settings: {}, in: { in: { input: 'images' } }, each: 'images' },
    { id: 'b', op: 'ffmpeg.overlay', settings: {}, in: { base: { node: 'a', port: 'out' } } },
  ],
  outputs: [{ path: '{images.stem}.png', from: { node: 'b', port: 'out' } }],
}

const graphOf = (r: { graph: Graph } | { error: string }): Graph => {
  if ('error' in r) throw new Error(r.error)
  return r.graph
}
const errorOf = (r: { graph: Graph } | { error: string }): string => ('error' in r ? r.error : 'connected')
const FAN = /each|input set|fan-out/
const fanProblems = (g: Graph) =>
  validateGraph(g, ops)
    .filter((p) => FAN.test(p.message) && !p.path.endsWith('.path'))
    .map((p) => `${p.path}: ${p.message}`)
const ids = (g: Graph) => g.nodes!.map((n) => n.id)
const step2 = (id: string, reads?: string): GraphNode => ({ id, op: 'magick.resize', settings: {}, in: reads ? { in: { node: reads, port: 'out' } } : {} })

describe('graph → canvas', () => {
  it('draws a node per input, step and output, and a wire per reference', () => {
    const m = canvasFromGraph(frames, ops)
    expect(m.nodes.map((n) => n.id)).toEqual(['in:src', 'step:names', 'step:frames', 'out:0'])
    expect(m.edges.map((e) => `${e.source}.${e.sourceHandle} → ${e.target}.${e.targetHandle}`).sort()).toEqual([
      'in:src.out → step:frames.in:in',
      'in:src.out → step:names.in:in',
      'step:frames.out:frames → out:0.from',
      'step:names.out:list → out:0.probe',
    ])
    const step = m.nodes.find((n) => n.id === 'step:frames')!
    expect(step.ins).toEqual([{ handle: 'in:in', name: 'in', kind: 'video', set: false }])
    expect(step.outs).toEqual([{ handle: 'out:frames', name: 'frames', kind: 'image', set: true }])
    expect(m.nodes[0]!.outs[0]).toMatchObject({ kind: 'video', set: true })
    expect(m.malformed).toEqual([])
  })

  it.each([
    ['Map previews', mapPreviews],
    ['Web 480', web480],
    ['Frames every 5 s', frames],
    ['a chain', chain],
  ])('reads %s without changing it: the nodes hold the graph’s own objects', (_n, g) => {
    const before = JSON.stringify(g)
    const m = canvasFromGraph(g, ops)
    autoLayout(m)
    localProblems(g, ops)
    expect(JSON.stringify(g)).toBe(before)
    for (const n of m.nodes) {
      if (n.kind === 'step') expect(n.data).toBe(g.nodes![n.index])
      if (n.kind === 'output') expect(n.data).toBe(g.outputs![n.index])
    }
  })

  it('shows unknown operations and ports; references to nothing draw no wire', () => {
    const odd: Graph = {
      inputs: { a: { match: '*.png', min: 1, max: 1 } },
      nodes: [
        { id: 's', op: 'nobody.knows', in: { in: { input: 'a' }, extra: { input: 'gone' } } },
        { id: 't', op: 'magick.resize', in: { in: { node: 's', port: 'mystery' }, stray: { node: 'nope', port: 'out' } } },
      ],
      outputs: [{ path: '', from: { node: 't', port: 'out' }, probe: { node: '', port: 'list' } }],
    }
    const m = canvasFromGraph(odd, ops)
    expect(m.nodes.find((n) => n.id === 'step:s')!.ins.map((p) => [p.name, !!p.unknown])).toEqual([
      ['in', true],
      ['extra', true],
    ])
    expect(m.nodes.find((n) => n.id === 'step:s')!.outs).toEqual([{ handle: 'out:mystery', name: 'mystery', kind: '', set: false, unknown: true }])
    expect(m.edges.map((e) => e.id).sort()).toEqual(['out:0|from', 'step:s|in:in', 'step:t|in:in'])
  })

  it('treats wiring it can’t read as absent, lists it, and keeps it', () => {
    const bad = { ...mapPreviews, nodes: [{ ...mapPreviews.nodes![0]!, in: { in: 'maps', extra: { input: 3 } } }] } as unknown as Graph
    const m = canvasFromGraph(bad, ops)
    expect(m.edges.filter((e) => e.target === 'step:resize')).toEqual([])
    expect(m.malformed).toEqual(['nodes[0].in.in', 'nodes[0].in.extra'])
    // Connecting elsewhere neither throws nor touches it.
    const g: Graph = { ...bad, nodes: [...bad.nodes!, { id: 'r2', op: 'magick.resize', settings: {}, in: {} }] }
    const r = graphOf(connect(g, ops, { node: 'step:resize', handle: 'out:out' }, { node: 'step:r2', handle: 'in:in' }))
    expect(r.nodes![0]).toBe(g.nodes![0])
    expect(r.nodes![1]!.in).toEqual({ in: { node: 'resize', port: 'out' } })
    expect(checkConnection(g, ops, { node: 'in:maps', handle: 'out' }, { node: 'step:r2', handle: 'in:in' }).ok).toBe(true)
  })

  it('resolves a repeated step id as the server does (the last wins) and flags the earlier one', () => {
    const g: Graph = {
      inputs: { v: { match: '*.mp4', min: 1, max: 1, kind: 'video' } },
      nodes: [
        { id: 'x', op: 'ffmpeg.poster', in: { in: { input: 'v' } } },
        { id: 'x', op: 'magick.resize', in: {} },
        { id: 'y', op: 'magick.resize', in: { in: { node: 'x', port: 'out' } } },
      ],
      outputs: [],
    }
    const m = canvasFromGraph(g, ops)
    expect(m.nodes.filter((n) => n.kind === 'step').map((n) => [n.id, !!n.shadowed])).toEqual([
      ['step:x#0', true],
      ['step:x', false],
      ['step:y', false],
    ])
    expect(m.edges.find((e) => e.target === 'step:y')!.source).toBe('step:x')
    expect(localProblems(g, ops)).toContainEqual({ path: 'nodes[0].id', message: 'A later step is also called x; wires to x go to that one. Rename one of them.' })
    expect(errorOf(connect(g, ops, { node: 'step:x#0', handle: 'out:out' }, { node: 'step:y', handle: 'in:in' }))).toBe('Another step is also called x: rename one first.')
  })
})

describe('layout', () => {
  it('runs left to right by depth: inputs, each step after what it reads, outputs last', () => {
    const pos = autoLayout(canvasFromGraph(chain, ops))
    expect(pos['in:clips']!.x).toBeLessThan(pos['step:poster']!.x)
    expect(pos['step:poster']!.x).toBeLessThan(pos['step:resize']!.x)
    expect(pos['step:resize']!.x).toBeLessThan(pos['out:0']!.x)
    const f = autoLayout(canvasFromGraph(frames, ops))
    expect(f['step:names']!.x).toBe(f['step:frames']!.x)
    expect(f['step:names']!.y).not.toBe(f['step:frames']!.y)
  })

  it('survives a loop written in the JSON', () => {
    const loop: Graph = {
      inputs: {},
      nodes: [
        { id: 'a', op: 'magick.resize', in: { in: { node: 'b', port: 'out' } } },
        { id: 'b', op: 'magick.resize', in: { in: { node: 'a', port: 'out' } } },
      ],
      outputs: [],
    }
    expect(Object.keys(autoLayout(canvasFromGraph(loop, ops))).sort()).toEqual(['step:a', 'step:b'])
  })
})

describe('fan-out as the server works it out', () => {
  it('inherits a step’s fan-out through single-file ports', () => {
    const runs = runsPerFileOf(inherited, ops)
    expect(runs.get('a')).toBe('images')
    expect(runs.get('b')).toBe('images')
    expect(fanProblems(inherited)).toEqual([])
    for (const g of [mapPreviews, web480, frames, chain]) expect(fanProblems(g)).toEqual([])
  })

  it('finds what the server finds', () => {
    const two: Graph = { ...inherited, nodes: [inherited.nodes![0]!, { ...inherited.nodes![1]!, each: 'masks', in: { base: { node: 'a', port: 'out' }, top: { input: 'masks' } } }] }
    expect(fanProblems(two)).toEqual(['nodes[1].in.base: cannot combine different each input sets'])
    const unused: Graph = { ...chain, nodes: [chain.nodes![0]!, { ...chain.nodes![1]!, each: 'clips' }] }
    expect(fanProblems(unused)).toEqual([])
    const stale: Graph = { ...mapPreviews, inputs: { ...mapPreviews.inputs, one: { match: 'a.mp4', min: 1, max: 1, kind: 'video' } }, nodes: [{ ...mapPreviews.nodes![0]!, in: {} }] }
    expect(fanProblems(stale)).toEqual(['nodes[0].each: each input must be consumed by the node chain'])
  })
})

describe('connecting', () => {
  const src = { node: 'in:video', handle: 'out' }

  it('refuses ports of incompatible kinds, and leaves the graph alone', () => {
    const g: Graph = { ...web480, nodes: [...web480.nodes!, { id: 'resize', op: 'magick.resize', settings: {}, in: {} }] }
    expect(connect(g, ops, src, { node: 'step:resize', handle: 'in:in' })).toEqual({ error: 'Kind mismatch: input video gives video, resize › in takes image.' })
    expect(checkConnection(g, ops, { node: 'step:transcode', handle: 'out:out' }, { node: 'step:resize', handle: 'in:in' }).ok).toBe(false)
  })

  it('accepts a kind that takes anything, and a set into a set port', () => {
    const g: Graph = { inputs: { model: { match: '*.usd', min: 1, max: 1 }, deps: { match: '**', min: 0, kind: 'usd' } }, nodes: [{ id: 'convert', op: 'rosetta.convert', settings: {}, in: {} }], outputs: [] }
    const a = graphOf(connect(g, ops, { node: 'in:model', handle: 'out' }, { node: 'step:convert', handle: 'in:in' }))
    const b = graphOf(connect(a, ops, { node: 'in:deps', handle: 'out' }, { node: 'step:convert', handle: 'in:deps' }))
    expect(b.nodes![0]).toEqual({ id: 'convert', op: 'rosetta.convert', settings: {}, in: { in: { input: 'model' }, deps: { input: 'deps' } } })
  })

  it('refuses a loop, including a step reading itself', () => {
    const g: Graph = {
      inputs: {},
      nodes: [
        { id: 'a', op: 'magick.resize', in: {} },
        { id: 'b', op: 'magick.resize', in: { in: { node: 'a', port: 'out' } } },
        { id: 'c', op: 'magick.resize', in: { in: { node: 'b', port: 'out' } } },
      ],
      outputs: [],
    }
    expect(errorOf(connect(g, ops, { node: 'step:c', handle: 'out:out' }, { node: 'step:a', handle: 'in:in' }))).toBe('That would make a loop: c already reads from a.')
    expect(errorOf(connect(g, ops, { node: 'step:a', handle: 'out:out' }, { node: 'step:a', handle: 'in:in' }))).toBe('A step can’t read its own result.')
  })

  it('makes a step run once per file when a set reaches a single-file port, and follows a rewire', () => {
    const g: Graph = { inputs: { maps: { match: '*.png', min: 1 }, more: { match: '*.jpg', min: 1 } }, nodes: [{ id: 'resize', op: 'magick.resize', settings: {}, in: {} }], outputs: [] }
    const r = graphOf(connect(g, ops, { node: 'in:maps', handle: 'out' }, { node: 'step:resize', handle: 'in:in' }))
    expect(r.nodes![0]).toEqual({ id: 'resize', op: 'magick.resize', settings: {}, in: { in: { input: 'maps' } }, each: 'maps' })
    expect(graphOf(connect(r, ops, { node: 'in:more', handle: 'out' }, { node: 'step:resize', handle: 'in:in' })).nodes![0]!.each).toBe('more')
  })

  it('refuses a second set on a step that already runs per file of one', () => {
    const two: Graph = { inputs: { maps: { match: '*.png', min: 1 }, more: { match: '*.jpg', min: 1 } }, nodes: [{ id: 'o', op: 'ffmpeg.overlay', settings: {}, in: { base: { input: 'maps' } }, each: 'maps' }], outputs: [] }
    expect(errorOf(connect(two, ops, { node: 'in:more', handle: 'out' }, { node: 'step:o', handle: 'in:top' }))).toBe('o › top: input set requires a set port or each')
    expect(graphOf(connect(two, ops, { node: 'in:maps', handle: 'out' }, { node: 'step:o', handle: 'in:top' })).nodes![0]!.each).toBe('maps')
  })

  it('counts fan-out a step inherits: refuses another set, accepts the same one without adding each', () => {
    const masks = connect(inherited, ops, { node: 'in:masks', handle: 'out' }, { node: 'step:b', handle: 'in:top' })
    expect(errorOf(masks)).toBe('b › top: input set requires a set port or each')
    const same = graphOf(connect(inherited, ops, { node: 'in:images', handle: 'out' }, { node: 'step:b', handle: 'in:top' }))
    expect(same.nodes![1]).toEqual({ id: 'b', op: 'ffmpeg.overlay', settings: {}, in: { base: { node: 'a', port: 'out' }, top: { input: 'images' } } })
    expect(fanProblems(same)).toEqual([])
  })

  it('keeps an each a step uses only through what it inherits, rather than overwriting it', () => {
    const g: Graph = { ...inherited, nodes: [inherited.nodes![0]!, { id: 'b', op: 'ffmpeg.overlay', settings: {}, in: { base: { node: 'a', port: 'out' }, top: { input: 'images' } }, each: 'images' }] }
    expect(fanProblems(g)).toEqual([])
    expect('error' in connect(g, ops, { node: 'in:masks', handle: 'out' }, { node: 'step:b', handle: 'in:top' })).toBe(true)
    expect(g.nodes![1]!.each).toBe('images')
  })

  it('clears an each the new wire leaves unused', () => {
    const g: Graph = {
      inputs: { maps: { match: '*.png', min: 1, kind: 'image' }, clip: { match: 'a.mp4', min: 1, max: 1, kind: 'video' } },
      nodes: [
        { id: 'poster', op: 'ffmpeg.poster', settings: {}, in: { in: { input: 'clip' } } },
        { id: 'resize', op: 'magick.resize', settings: {}, in: { in: { input: 'maps' } }, each: 'maps' },
      ],
      outputs: [{ path: 'p.jpg', from: { node: 'resize', port: 'out' } }],
    }
    const r = graphOf(connect(g, ops, { node: 'step:poster', handle: 'out:out' }, { node: 'step:resize', handle: 'in:in' }))
    expect(r.nodes![1]).toEqual({ id: 'resize', op: 'magick.resize', settings: {}, in: { in: { node: 'poster', port: 'out' } } })
    expect(fanProblems(r)).toEqual([])
  })

  it('wires outputs only from steps; a probe only from a quick JSON list step', () => {
    const g: Graph = { ...frames, outputs: [{ path: '{src.stem}/' }] }
    expect(errorOf(connect(g, ops, { node: 'in:src', handle: 'out' }, { node: 'out:0', handle: 'from' }))).toBe('An output is made by a step: connect a step’s result, not an input.')
    expect('error' in connect(g, ops, { node: 'step:frames', handle: 'out:frames' }, { node: 'out:0', handle: 'probe' })).toBe(true)
    const a = graphOf(connect(g, ops, { node: 'step:frames', handle: 'out:frames' }, { node: 'out:0', handle: 'from' }))
    expect(graphOf(connect(a, ops, { node: 'step:names', handle: 'out:list' }, { node: 'out:0', handle: 'probe' }))).toEqual(frames)
  })

  it('refuses a probe that runs a different number of times from the step making the files', () => {
    const g: Graph = {
      inputs: { src: frames.inputs!.src!, one: { match: 'a.mp4', min: 1, max: 1, kind: 'video' } },
      nodes: [{ id: 'names', op: 'ffmpeg.frame_list', settings: {}, in: { in: { input: 'one' } } }, frames.nodes![1]!],
      outputs: [{ path: '{src.stem}/', from: { node: 'frames', port: 'frames' } }],
    }
    expect(errorOf(connect(g, ops, { node: 'step:names', handle: 'out:list' }, { node: 'out:0', handle: 'probe' }))).toBe(
      'output {src.stem}/ › names from: The probe and the step it names must run the same number of times.',
    )
  })

  it('refuses a probe on an output made by a single-file port, in either order', () => {
    const g: Graph = {
      inputs: { src: frames.inputs!.src! },
      nodes: [frames.nodes![0]!, { id: 'poster', op: 'ffmpeg.poster', settings: {}, in: { in: { input: 'src' } }, each: 'src' }],
      outputs: [{ path: '{src.stem}/', from: { node: 'poster', port: 'out' } }],
    }
    const why = 'output {src.stem}/ › made by: A probed output must be made by a step that makes many files.'
    expect(errorOf(connect(g, ops, { node: 'step:names', handle: 'out:list' }, { node: 'out:0', handle: 'probe' }))).toBe(why)
    const probed: Graph = { ...g, outputs: [{ path: '{src.stem}/', probe: { node: 'names', port: 'list' } }] }
    expect(errorOf(connect(probed, ops, { node: 'step:poster', handle: 'out:out' }, { node: 'out:0', handle: 'from' }))).toBe(why)
  })

  it('replaces the wire a port already reads', () => {
    const g: Graph = { ...chain, inputs: { ...chain.inputs, stills: { match: '*.png', min: 1, max: 1, kind: 'image' } } }
    expect(graphOf(connect(g, ops, { node: 'in:stills', handle: 'out' }, { node: 'step:resize', handle: 'in:in' })).nodes![1]!.in).toEqual({ in: { input: 'stills' } })
  })
})

describe('keeping steps after what they read, moving as little as possible', () => {
  const step = step2

  it('moves the reader after its new source when that’s fewer moves', () => {
    const g: Graph = { inputs: { v: { match: '*.mp4', min: 1, max: 1, kind: 'video' } }, nodes: [step('resize'), step('x'), { id: 'poster', op: 'ffmpeg.poster', settings: {}, in: { in: { input: 'v' } } }], outputs: [] }
    expect(ids(graphOf(connect(g, ops, { node: 'step:poster', handle: 'out:out' }, { node: 'step:resize', handle: 'in:in' })))).toEqual(['x', 'poster', 'resize'])
  })

  it('moves the source up instead when the reader has steps reading it: [t, x(t), y, s], s → t', () => {
    const g: Graph = { inputs: {}, nodes: [step('t'), step('x', 't'), step('y'), step('s')], outputs: [] }
    const r = graphOf(connect(g, ops, { node: 'step:s', handle: 'out:out' }, { node: 'step:t', handle: 'in:in' }))
    expect(ids(r)).toEqual(['s', 't', 'x', 'y'])
    expect(r.nodes![1]).toEqual(step('t', 's'))
    for (const k of [1, 2]) expect(r.nodes!.find((n) => n.id === g.nodes![k]!.id)).toBe(g.nodes![k])
  })

  it('leaves unrelated steps where they are: [p(q), q, u, v], v → u', () => {
    const g: Graph = { inputs: {}, nodes: [step('p', 'q'), step('q'), step('u'), step('v')], outputs: [] }
    const r = graphOf(connect(g, ops, { node: 'step:v', handle: 'out:out' }, { node: 'step:u', handle: 'in:in' }))
    expect(ids(r)).toEqual(['p', 'q', 'v', 'u'])
    expect(r.nodes![0]).toBe(g.nodes![0])
    expect(r.nodes![1]).toBe(g.nodes![1])
  })

  it('does nothing when the order is already right', () => {
    const list = [step('a'), step('b', 'a')]
    expect(moveAfterDependency(list, 0, 1)).toBe(list)
  })
})

describe('disconnecting and deleting', () => {
  it('disconnects a wire by id; an each left unread stays, flagged, when clearing it wouldn’t leave fewer problems', () => {
    expect(disconnect(frames, ops, 'out:0|probe').outputs![0]).toEqual({ path: '{src.stem}/', from: { node: 'frames', port: 'frames' } })
    expect(disconnect(chain, ops, 'step:resize|in:in').nodes![1]!.in).toEqual({})
    const cut = disconnect(mapPreviews, ops, 'step:resize|in:in')
    expect(cut.nodes![0]).toEqual({ id: 'resize', op: 'magick.resize', settings: { format: 'jpg', max_px: 1024 }, in: {}, each: 'maps' })
    expect(localProblems(cut, ops)).toContainEqual({ path: 'nodes[0].each', message: 'each input must be consumed by the node chain' })
  })

  it('removes a step with its wires; the output it made stays, flagged', () => {
    const g = deleteFromCanvas(chain, ops, { nodes: ['step:poster'], edges: ['step:resize|in:in'] })
    expect(g.nodes).toEqual([{ id: 'resize', op: 'magick.resize', settings: { format: 'jpg', max_px: 256 }, in: {} }])
    expect(localProblems(g, ops)).toContainEqual({ path: 'nodes[0].in.in', message: 'missing input port' })
    const h = deleteFromCanvas(chain, ops, { nodes: ['step:resize'] })
    expect(h.outputs).toEqual([{ path: '{clips.stem}.jpg' }])
    const where = (p: string) => whereProblem(p, h)
    expect(problemsByNode(canvasFromGraph(h, ops), localProblems(h, ops), where).get('out:0')!.byHandle.from).toHaveLength(1)
  })

  it('removes an input with its wires, and the each that named it', () => {
    const g = deleteFromCanvas(frames, ops, { nodes: ['in:src', 'step:names'] })
    expect(g.inputs).toEqual({})
    expect(g.nodes).toEqual([{ id: 'frames', op: 'ffmpeg.frames', settings: { every_seconds: 5, format: 'jpg', max_px: 640 }, in: {} }])
    expect(g.outputs).toEqual([{ path: '{src.stem}/', from: { node: 'frames', port: 'frames' } }])
    expect(fanProblems(g)).toEqual([])
  })

  it('keeps an each the server already objected to (the canvas didn’t cause it)', () => {
    const g: Graph = { ...chain, nodes: [chain.nodes![0]!, { ...chain.nodes![1]!, each: 'nothing' }] }
    expect(deleteFromCanvas(g, ops, { edges: ['out:0|from'] }).nodes![1]!.each).toBe('nothing')
  })

  it('removes an output, or just a wire', () => {
    expect(deleteFromCanvas(frames, ops, { nodes: ['out:0'] }).outputs).toEqual([])
    expect(deleteFromCanvas(frames, ops, { edges: ['out:0|from'] }).outputs).toEqual([{ path: '{src.stem}/', probe: { node: 'names', port: 'list' } }])
  })

  it('deletes the earlier of two steps sharing an id without cutting the later one’s wires', () => {
    const g: Graph = { inputs: {}, nodes: [step2('x'), step2('x'), step2('y', 'x')], outputs: [] }
    const r = deleteFromCanvas(g, ops, { nodes: ['step:x#0'] })
    expect(r.nodes).toEqual([step2('x'), step2('y', 'x')])
  })
})

describe('adding', () => {
  it('adds an unwired step with a unique id, and an output', () => {
    const r = addStep(mapPreviews, ops.get('magick.resize')!)
    expect(r.index).toBe(1)
    expect(r.graph.nodes![1]).toEqual({ id: 'resize2', op: 'magick.resize', settings: {}, in: {} })
    expect(addCanvasOutput(mapPreviews)).toEqual({ graph: { ...mapPreviews, outputs: [...mapPreviews.outputs!, { path: '' }] }, index: 1 })
  })
})

describe('problems on the canvas', () => {
  it('places a problem on the node and port its path names', () => {
    expect(whereProblem('nodes[1].in.in', frames)).toEqual({ kind: 'step', index: 1, handle: 'in:in' })
    expect(whereProblem('nodes[0].settings.max_px', frames)).toEqual({ kind: 'step', index: 0 })
    expect(whereProblem('outputs[0].probe', frames)).toEqual({ kind: 'output', index: 0, handle: 'probe' })
    expect(whereProblem('inputs.src.match', frames)).toEqual({ kind: 'input', index: 0 })
    expect(whereProblem('nodes', frames)).toBeNull()
    expect(whereProblem('nodes[5]', frames)).toBeNull()
    const by = problemsByNode(
      canvasFromGraph(frames, ops),
      [
        { path: 'nodes[1].in.in', message: 'kind mismatch: video to image' },
        { path: 'outputs[0].path', message: 'bad' },
      ],
      (p) => whereProblem(p, frames),
    )
    expect(by.get('step:frames')!.byHandle['in:in']![0]!.message).toBe('kind mismatch: video to image')
    expect(by.get('out:0')!.all).toHaveLength(1)
  })

  it('moves the server’s problems with their steps when the canvas reorders them', () => {
    const g: Graph = { inputs: {}, nodes: [step2('t'), step2('x', 't'), step2('y'), step2('s')], outputs: [{ path: 'a' }, { path: 'b' }] }
    const r = graphOf(connect(g, ops, { node: 'step:s', handle: 'out:out' }, { node: 'step:t', handle: 'in:in' }))
    const found = [
      { path: 'nodes[2].settings', message: 'y’s' },
      { path: 'nodes[3].in.in', message: 's’s' },
      { path: 'outputs[1].path', message: 'b’s' },
      { path: 'nodes', message: 'graph' },
    ]
    expect(remapProblems(found, g, r)).toEqual([
      { path: 'nodes[3].settings', message: 'y’s' },
      { path: 'nodes[0].in.in', message: 's’s' },
      { path: 'outputs[1].path', message: 'b’s' },
      { path: 'nodes', message: 'graph' },
    ])
    // Gone with what they were on.
    const fewer = deleteFromCanvas(g, ops, { nodes: ['step:y', 'out:0'] })
    expect(remapProblems(found, g, fewer)).toEqual([
      { path: 'nodes[2].in.in', message: 's’s' },
      { path: 'outputs[0].path', message: 'b’s' },
      { path: 'nodes', message: 'graph' },
    ])
  })
})

describe('identity across edits', () => {
  let n = 0
  const mint = (k: string) => `${k}-${++n}`
  const track = (prev: { graph: Graph; ids: Identity } | null, g: Graph) => ({ graph: g, ids: trackIdentity(prev, g, mint) })

  it('follows a step through Move up/down, a rename, and a reorder on connect', () => {
    const g: Graph = { inputs: {}, nodes: [step2('t'), step2('x', 't'), step2('y'), step2('s')], outputs: [] }
    const a = track(null, g)
    const sId = identityOf(a.ids, { kind: 'step', index: 3 })!
    const moved = track(a, moveNode(g, 3, -1))
    expect(identityOf(moved.ids, { kind: 'step', index: 2 })).toBe(sId)
    const renamed = track(moved, renameNode(moved.graph, 's', 'source'))
    expect(identityOf(renamed.ids, { kind: 'step', index: 2 })).toBe(sId)
    const connected = track(renamed, graphOf(connect(renamed.graph, ops, { node: 'step:source', handle: 'out:out' }, { node: 'step:t', handle: 'in:in' })))
    expect(connected.graph.nodes![0]!.id).toBe('source')
    expect(identityOf(connected.ids, { kind: 'step', index: 0 })).toBe(sId)
  })

  it('follows an input through a rename and an output through a path edit and an earlier output’s removal', () => {
    const a = track(null, chain)
    const inId = identityOf(a.ids, { kind: 'input', index: 0 })
    const b = track(a, { ...chain, inputs: { films: chain.inputs!.clips! } })
    expect(identityOf(b.ids, { kind: 'input', index: 0 })).toBe(inId)
    const two = track(b, { ...b.graph, outputs: [{ path: 'one' }, { path: 'two' }] })
    const second = identityOf(two.ids, { kind: 'output', index: 1 })
    const edited = track(two, { ...two.graph, outputs: [two.graph.outputs![0]!, { path: 'two!' }] })
    expect(identityOf(edited.ids, { kind: 'output', index: 1 })).toBe(second)
    const dropped = track(edited, deleteFromCanvas(edited.graph, ops, { nodes: ['out:0'] }))
    expect(identityOf(dropped.ids, { kind: 'output', index: 0 })).toBe(second)
  })
})

describe('remembered positions', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('keeps them per transform in this browser, never in the graph', () => {
    savePositions('t1', { 'step:a': { x: 10, y: 20 } })
    expect(loadPositions('t1')).toEqual({ 'step:a': { x: 10, y: 20 } })
    expect(loadPositions('t2')).toEqual({})
    expect(loadPositions(null)).toEqual({})
    savePositions('t1', {})
    expect(localStorage.getItem(positionsKey('t1'))).toBeNull()
  })

  it('stores an output under its path (repeats counted in order), so removing or reordering others doesn’t move it', () => {
    const g: Graph = { ...chain, outputs: [{ path: 'a' }, { path: 'b' }, { path: '' }, { path: 'b' }] }
    expect([...persistKeys(canvasFromGraph(g, ops)).values()]).toEqual(['in:clips', 'step:poster', 'step:resize', 'out:a', 'out:b', 'out:', 'out:b#2'])
  })

  it('ignores a broken or unavailable store', () => {
    localStorage.setItem(positionsKey('t1'), '{not json')
    expect(loadPositions('t1')).toEqual({})
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied')
    })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('denied')
    })
    expect(loadPositions('t1')).toEqual({})
    expect(() => savePositions('t1', { a: { x: 1, y: 1 } })).not.toThrow()
  })
})

// ---------- round 2: one gate for every edit ----------

const R2: Provider[] = [
  {
    id: 'm',
    available: true,
    digest: 'd',
    operations: [
      { id: 'm.resize', inputs: [{ name: 'in', kind: 'image' }], outputs: [{ name: 'out', kind: 'image' }], settings: obj, class: 'inline', timeout_seconds: 30, memory_mb: 512, deterministic: true },
      { id: 'm.overlay', inputs: [{ name: 'base', kind: 'image' }, { name: 'top', kind: 'image' }], outputs: [{ name: 'out', kind: 'image' }], settings: obj, class: 'inline', timeout_seconds: 30, memory_mb: 512, deterministic: true },
      { id: 'm.split', inputs: [{ name: 'in', kind: 'image' }], outputs: [{ name: 'parts', kind: 'image', set: true }], settings: obj, class: 'inline', timeout_seconds: 30, memory_mb: 512, deterministic: true },
      { id: 'm.names', inputs: [{ name: 'in', kind: 'image' }], outputs: [{ name: 'list', kind: 'json' }], settings: obj, class: 'inline', timeout_seconds: 30, memory_mb: 512, deterministic: true },
    ],
  },
]
const ops2 = operationsById(R2)
const sets2 = { imgs: { match: '*.png', min: 1, kind: 'image' }, masks: { match: '*.m.png', min: 1, kind: 'image' }, logo: { match: 'logo.png', min: 1, max: 1, kind: 'image' } }
/** s2 runs per file of imgs only through s1 (inherited fan-out). */
const fanned: Graph = {
  inputs: sets2,
  nodes: [
    { id: 's1', op: 'm.resize', settings: {}, in: { in: { input: 'imgs' } }, each: 'imgs' },
    { id: 's2', op: 'm.overlay', settings: {}, in: { base: { node: 's1', port: 'out' }, top: { input: 'imgs' } } },
  ],
  outputs: [{ path: '{imgs.stem}.png', from: { node: 's2', port: 'out' } }],
}
/** A probed output: names lists, split makes, both per file of imgs. */
const probed: Graph = {
  inputs: sets2,
  nodes: [
    { id: 'pre', op: 'm.resize', settings: {}, in: { in: { input: 'imgs' } }, each: 'imgs' },
    { id: 'names', op: 'm.names', settings: {}, in: { in: { input: 'imgs' } }, each: 'imgs' },
    { id: 'split', op: 'm.split', settings: {}, in: { in: { input: 'imgs' } }, each: 'imgs' },
  ],
  outputs: [
    { path: '{imgs.stem}/', from: { node: 'split', port: 'parts' }, probe: { node: 'names', port: 'list' } },
    { path: 'more/{imgs.stem}/', from: { node: 'split', port: 'parts' } },
  ],
}

describe('the gate', () => {
  it('refuses probe edits the server would reject, in its words, on the port they’re about', () => {
    expect(validateGraph(probed, ops2)).toEqual([])
    // Kept per file of imgs, names would read none of them; run once, it would no longer match split. Either way, no.
    expect(errorOf(connect(probed, ops2, { node: 'in:logo', handle: 'out' }, { node: 'step:names', handle: 'in:in' }))).toBe('names › runs: each input must be consumed by the node chain')
    expect(errorOf(connect(probed, ops2, { node: 'step:pre', handle: 'out:out' }, { node: 'step:names', handle: 'in:in' }))).toMatch(/^output \{imgs.stem\}\/ › names from: /)
    expect(errorOf(connect(probed, ops2, { node: 'step:names', handle: 'out:list' }, { node: 'out:1', handle: 'probe' }))).toMatch(/^output more\/\{imgs.stem\}\/ › made by: /)
  })

  it('keeps inherited fan-out when a wire replaces the step it came through', () => {
    const r = graphOf(connect(fanned, ops2, { node: 'in:logo', handle: 'out' }, { node: 'step:s2', handle: 'in:base' }))
    expect(r.nodes![1]).toEqual({ id: 's2', op: 'm.overlay', settings: {}, in: { base: { input: 'logo' }, top: { input: 'imgs' } }, each: 'imgs' })
    expect(validateGraph(r, ops2)).toEqual([])
    expect(eachChanges(fanned, r, ops2)).toEqual(['s2 now says it runs per file of imgs (it already did, through what it reads).'])
  })

  it('lets a removal through and leaves nothing but the cut wire to fix', () => {
    for (const g of [disconnect(fanned, ops2, 'step:s2|in:base'), deleteFromCanvas(fanned, ops2, { nodes: ['step:s1'] })]) {
      expect(g.nodes!.find((n) => n.id === 's2')!.each).toBe('imgs')
      expect(validateGraph(g, ops2)).toEqual([{ path: `nodes[${g.nodes!.length - 1}].in.base`, message: 'missing input port' }])
    }
  })

  it('flags at once a problem a removal leaves that no each fixes', () => {
    const g = deleteFromCanvas(probed, ops2, { nodes: ['step:split'] })
    expect(localProblems(g, ops2).map((p) => p.message)).toContain('reference requires a node and port')
  })

  it('says how a step’s running changed, plainly', () => {
    const two: Graph = { ...mapPreviews, inputs: { ...mapPreviews.inputs, one: { match: 'a.png', min: 1, max: 1, kind: 'image' }, masks: { match: '*.m.png', min: 1 } } }
    const r = graphOf(connect(two, ops, { node: 'in:one', handle: 'out' }, { node: 'step:resize', handle: 'in:in' }))
    expect(r.nodes![0]!.each).toBeUndefined()
    expect(eachChanges(two, r, ops)).toEqual(['resize now runs once, not per file of maps.'])
    const m = graphOf(connect(two, ops, { node: 'in:masks', handle: 'out' }, { node: 'step:resize', handle: 'in:in' }))
    expect(eachChanges(two, m, ops)).toEqual(['resize now runs per file of masks, not of maps.'])
  })

  it('never draws an unknown result as a source', () => {
    const g: Graph = { inputs: {}, nodes: [{ id: 's', op: 'm.resize', settings: {}, in: {} }, { id: 't', op: 'm.resize', settings: {}, in: { in: { node: 's', port: 'mystery' } } }, { id: 'u', op: 'm.resize', settings: {}, in: {} }], outputs: [] }
    expect(errorOf(connect(g, ops2, { node: 'step:s', handle: 'out:mystery' }, { node: 'step:u', handle: 'in:in' }))).toBe('s has no result called mystery: the JSON names it, but nothing can read from it.')
  })

  it('counts a problem on a port that read nothing as the new wire’s', () => {
    const g: Graph = { ...probed, outputs: [{ path: '{imgs.stem}/', probe: { node: 'names', port: 'list' } }] }
    expect(gate(g, { ...g, outputs: [{ ...g.outputs![0]!, from: { node: 'pre', port: 'out' } }] }, ops2)).toEqual([])
    expect(errorOf(connect(g, ops2, { node: 'step:pre', handle: 'out:out' }, { node: 'out:0', handle: 'from' }))).toBe('output {imgs.stem}/ › made by: A probed output must be made by a step that makes many files.')
  })

  it('wires the panel’s choices through the same gate', () => {
    expect(errorOf(wireRef(probed, ops2, { node: 'step:names', handle: 'in:in' }, { input: 'logo' }))).toBe('names › runs: each input must be consumed by the node chain')
    expect(graphOf(wireRef(fanned, ops2, { node: 'step:s2', handle: 'in:base' }, { input: 'logo' })).nodes![1]!.each).toBe('imgs')
    expect(graphOf(wireRef(fanned, ops2, { node: 'step:s2', handle: 'in:base' }, null)).nodes![1]!.in).toEqual({ top: { input: 'imgs' } })
    expect(errorOf(setEach(fanned, ops2, 1, 'masks'))).toBe('s2 › base: cannot combine different each input sets')
    expect('graph' in setEach(fanned, ops2, 1, 'imgs')).toBe(true)
  })
})

describe('repeated step ids', () => {
  const dup: Graph = { inputs: {}, nodes: [step2('x'), { ...step2('x'), op: 'm.resize' }, step2('y', 'x')], outputs: [{ path: 'y.png', from: { node: 'x', port: 'out' } }] }

  it('renames one copy: the hidden one alone, the winner with the references it owns', () => {
    const a = renameStepAt(dup, 0, 'w')
    expect(ids(a)).toEqual(['w', 'x', 'y'])
    expect(a.nodes![2]!.in).toEqual({ in: { node: 'x', port: 'out' } })
    const b = renameStepAt(dup, 1, 'z')
    expect(ids(b)).toEqual(['x', 'z', 'y'])
    expect(b.nodes![2]!.in).toEqual({ in: { node: 'z', port: 'out' } })
    expect(b.outputs![0]!.from).toEqual({ node: 'z', port: 'out' })
    expect(renameStepAt(dup, 1, 'y')).toBe(dup)
  })

  it('deleting the winner cuts its wires rather than handing them to the hidden copy', () => {
    const r = deleteFromCanvas(dup, ops, { nodes: ['step:x'] })
    expect(r.nodes).toEqual([step2('x'), { id: 'y', op: 'magick.resize', settings: {}, in: {} }])
    expect(r.outputs).toEqual([{ path: 'y.png' }])
  })

  it('moves the later copy’s problems with the later copy, whichever graph object the answer came with', () => {
    const answered = structuredClone(dup)
    const found = [{ path: 'nodes[1]', message: 'duplicate node id' }]
    expect(remapProblems(found, answered, dup)).toEqual(found)
    const moved: Graph = { ...dup, nodes: [step2('first'), ...dup.nodes!] }
    expect(remapProblems(found, answered, moved)).toEqual([{ path: 'nodes[2]', message: 'duplicate node id' }])
  })
})

describe('references as the server reads them', () => {
  it('draws {input, node: ""} as an input, and nothing for a mix', () => {
    const g: Graph = {
      inputs: { maps: { match: '*.png', min: 1, kind: 'image' } },
      nodes: [
        { id: 'a', op: 'magick.resize', settings: {}, in: { in: { input: 'maps', node: '' } as never } },
        { id: 'b', op: 'ffmpeg.overlay', settings: {}, in: { base: { input: 'maps', node: 'a', port: 'out' } as never, top: { input: 'maps', port: '' } as never } },
      ],
      outputs: [],
    }
    const m = canvasFromGraph(g, ops)
    expect(m.edges.map((e) => `${e.source} → ${e.id}`).sort()).toEqual(['in:maps → step:a|in:in', 'in:maps → step:b|in:top'])
    expect(m.malformed).toEqual([])
    expect(validateGraph(g, ops)).toContainEqual({ path: 'nodes[1].in.base', message: 'reference must name either an input or a node port' })
  })

  it('lists extra keys and non-string fields as wiring it can’t show', () => {
    const g = { ...mapPreviews, nodes: [{ ...mapPreviews.nodes![0]!, in: { in: { input: 'maps', note: 'x' } } }], outputs: [{ path: 'a', from: { node: 'resize', port: 7 } }] } as unknown as Graph
    expect(canvasFromGraph(g, ops).malformed).toEqual(['nodes[0].in.in', 'outputs[0].from'])
  })
})

describe('outputs keep who they are by path', () => {
  let n = 0
  const mint = (k: string) => `${k}-r2-${++n}`
  it('through a reorder in the JSON, repeats in order', () => {
    const g: Graph = { ...chain, outputs: [{ path: 'a' }, { path: 'b' }, { path: 'b' }] }
    const ids0 = trackIdentity(null, g, mint)
    const flipped: Graph = { ...g, outputs: [{ path: 'b' }, { path: 'a' }, { path: 'b' }] }
    const ids1 = trackIdentity({ graph: g, ids: ids0 }, flipped, mint)
    expect(ids1.outputs).toEqual([ids0.outputs[1], ids0.outputs[0], ids0.outputs[2]])
  })
})
