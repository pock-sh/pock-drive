import { describe, expect, it } from 'vitest'
import type { Graph, Provider } from '../api/transforms'
import {
  dedicatedProviders,
  describeProblemPath,
  operationsById,
  outputMode,
  outputPathProblem,
  plainProblem,
  probeSources,
  upstreamSetPorts,
  withOutputMode,
} from './transformGraph'

const op = (id: string, cls: string, inputs: Provider['operations'][number]['inputs'], outputs: Provider['operations'][number]['outputs'], deterministic = true) => ({
  id,
  class: cls,
  inputs,
  outputs,
  settings: {},
  timeout_seconds: 1,
  memory_mb: 1,
  deterministic,
})
const providers: Provider[] = [
  {
    id: 'ffmpeg',
    available: true,
    digest: 'd',
    operations: [
      op('ffmpeg.frame_list', 'inline', [{ name: 'in', kind: 'video' }], [{ name: 'list', kind: 'any' }]),
      op('ffmpeg.frames', 'job', [{ name: 'in', kind: 'video' }], [{ name: 'frames', kind: 'image', set: true }]),
    ],
  },
  { id: 'magick', available: true, digest: 'd', operations: [op('magick.resize', 'inline', [{ name: 'in', kind: 'image' }], [{ name: 'out', kind: 'image' }])] },
  { id: 'gpu', available: true, digest: 'd', operations: [op('gpu.splat', 'dedicated', [{ name: 'in', kind: 'any' }], [{ name: 'out', kind: 'any' }])] },
  { id: 'cad', available: true, digest: 'd', operations: [op('cad.mesh', 'dedicated', [{ name: 'in', kind: 'any' }], [{ name: 'out', kind: 'any' }])] },
]
const ops = operationsById(providers)

const frames: Graph = {
  inputs: { src: { match: 'source/*.mp4', kind: 'video' } },
  nodes: [
    { id: 'names', op: 'ffmpeg.frame_list', in: { in: { input: 'src' } }, each: 'src' },
    { id: 'frames', op: 'ffmpeg.frames', in: { in: { input: 'src' } }, each: 'src' },
    { id: 'small', op: 'magick.resize', in: { in: { node: 'frames', port: 'frames' } }, each: 'frames.frames' },
  ],
  outputs: [{ path: '*', from: { node: 'frames', port: 'frames' } }],
}

describe('output modes', () => {
  it('tells declared, open and probed outputs apart', () => {
    expect(outputMode({ path: 'a.jpg' })).toBe('declared')
    expect(outputMode({ path: '*' })).toBe('open')
    expect(outputMode({ path: '{src.stem}/' })).toBe('open')
    expect(outputMode({ path: '', probe: { node: 'names', port: 'list' } })).toBe('probed')
  })

  it('switching mode gives the path that mode needs, a folder per file when it fans out', () => {
    const o = frames.outputs![0]!
    expect(withOutputMode(frames, o, 'open', ops)).toEqual({ path: '{src.stem}/', from: o.from })
    expect(withOutputMode(frames, o, 'probed', ops)).toEqual({ path: '{src.stem}/', from: o.from, probe: { node: 'names', port: 'list' } })
    expect(withOutputMode(frames, { path: '{src.stem}/', from: o.from, probe: { node: 'names', port: 'list' } }, 'declared', ops)).toEqual({ path: '', from: o.from })
    const once: Graph = { ...frames, nodes: frames.nodes!.map((n) => ({ ...n, each: undefined })) }
    expect(withOutputMode(once, o, 'open', ops).path).toBe('*')
  })

  it('offers only inline, deterministic, source-only list ports as probes', () => {
    expect(probeSources(frames, ops).map((s) => s.label)).toEqual(['Step 1 · names → list'])
  })

  it('explains the directory template a fanned-out open or probed output needs', () => {
    expect(outputPathProblem(frames, frames.outputs![0]!)).toMatch(/once per file of src.*ending in \/, like \{src\.stem\}\//)
    expect(outputPathProblem(frames, { path: '{src.stem}/', from: { node: 'frames', port: 'frames' } })).toBeNull()
    expect(outputPathProblem(frames, { path: '{src.stem}.jpg', from: { node: 'names', port: 'list' } })).toBeNull()
    expect(plainProblem('a fanned-out probed or open output requires a directory template ending in /')).toMatch(/its own folder/)
    expect(plainProblem('output requires a template variable for fan-out input "src"')).toBe('Its step runs once per file of src: put {src.stem} or {src.name} in the name.')
    expect(describeProblemPath('outputs[0].probe', frames)).toBe('Output 1 › Named by')
  })
})

describe('each over an upstream set port', () => {
  it('lists the set ports of steps above', () => {
    expect(upstreamSetPorts(frames, 2, ops)).toEqual([{ value: 'frames.frames', label: 'Once per file of step 2 · frames → frames' }])
    expect(upstreamSetPorts(frames, 1, ops)).toEqual([])
  })
})

describe('dedicated providers', () => {
  it('finds more than one as a problem for the steps', () => {
    const two: Graph = { nodes: [{ id: 'a', op: 'gpu.splat' }, { id: 'b', op: 'cad.mesh' }, { id: 'c', op: 'magick.resize' }] }
    expect(dedicatedProviders(two, ops)).toEqual(['gpu', 'cad'])
    expect(dedicatedProviders(frames, ops)).toEqual([])
    expect(plainProblem('a graph can use only one dedicated provider')).toBe('A transform can use only one provider that needs a dedicated worker.')
    expect(describeProblemPath('nodes', two)).toBe('Steps')
  })
})
