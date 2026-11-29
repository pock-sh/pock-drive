import { BatchedMesh, BoxGeometry, MeshBasicMaterial, PlaneGeometry } from 'three'
import { describe, expect, it } from 'vitest'
import { batchedPlacements, batchedTriangles } from './batched'

describe('batchedPlacements', () => {
  it('lists live placements by the public API, skipping deleted and counting only visible triangles', () => {
    const box = new BoxGeometry() // 12 triangles
    const plane = new PlaneGeometry() // 2
    const m = new BatchedMesh(8, 200, 400, new MeshBasicMaterial())
    const b = m.addGeometry(box)
    const p = m.addGeometry(plane)
    const ids = [m.addInstance(b), m.addInstance(p), m.addInstance(b), m.addInstance(p)]
    m.deleteInstance(ids[1]!)
    m.setVisibleAt(ids[3]!, false)
    expect(batchedPlacements(m).map((x) => [x.instanceId, x.geometryId, x.visible])).toEqual([
      [ids[0], b, true],
      [ids[2], b, true],
      [ids[3], p, false],
    ])
    expect(batchedTriangles(m)).toBe(24)
  })
})
