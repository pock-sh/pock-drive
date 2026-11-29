// The placements of a three BatchedMesh (rosetta's static batches), through
// its public API only: ids up to maxInstanceCount, skipping deleted ones
// (getGeometryIdAt throws for those), until instanceCount live ones are found.

import type { BatchedMesh } from 'three'

export interface Placement {
  instanceId: number
  geometryId: number
  visible: boolean
}

export function batchedPlacements(mesh: BatchedMesh): Placement[] {
  const out: Placement[] = []
  const live = mesh.instanceCount
  for (let id = 0; id < mesh.maxInstanceCount && out.length < live; id++) {
    try {
      out.push({ instanceId: id, geometryId: mesh.getGeometryIdAt(id), visible: mesh.getVisibleAt(id) })
    } catch {
      // A deleted placement.
    }
  }
  return out
}

/** Triangles a BatchedMesh draws: each visible placement's geometry range. */
export function batchedTriangles(mesh: BatchedMesh): number {
  let n = 0
  for (const p of batchedPlacements(mesh)) if (p.visible) n += Math.floor(mesh.getGeometryRangeAt(p.geometryId).count / 3)
  return n
}
