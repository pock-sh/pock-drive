// SPDX-License-Identifier: MIT
import { BatchedMesh, Box3, Matrix4, Sphere } from "three";

// Bound each allocation independently of scene size. Attribute layouts are
// part of the key: an absent UV/color must never borrow another mesh's data.
const MAX_VERTICES = 1048576, MAX_INDICES = 3145728, MAX_COUNT = 1024;
const grow = (current, required, limit) => Math.min(limit, Math.max(required, current * 2));
const box = new Box3(), sphere = new Sphere(), storedMatrix = new Matrix4();
export class StaticBatches {
  constructor(root, objects) {
    this.root = root; this.objects = objects; this.buckets = new Map(); this.planned = new Map();
  }
  key(geometry, material) {
    const layout = Object.entries(geometry.attributes).sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0)
      .map(([name, attribute]) => [name, attribute.itemSize, attribute.normalized, attribute.array.constructor.name]);
    return JSON.stringify([material.uuid, layout]);
  }
  reserve(part, material) {
    const key = this.key(part.geometry, material);
    const plan = this.planned.get(key) ?? { vertices: 0, indices: 0, count: 0 };
    plan.vertices += part.geometry.attributes.position.count;
    plan.indices += part.geometry.index.count; plan.count++;
    this.planned.set(key, plan);
  }
  add(part, material, matrix, identity) {
    const geometry = part.geometry, key = this.key(geometry, material), plan = this.planned.get(key);
    const vertices = geometry.attributes.position.count, indices = geometry.index.count;
    let bucket = this.buckets.get(key);
    let geometryId = bucket?.geometryIds.get(geometry);
    const extraVertices = geometryId === undefined ? vertices : 0, extraIndices = geometryId === undefined ? indices : 0;
    // A reserve is a hint about meshes received so far, never a final capacity.
    // Revit interleaves mesh/instances records, so most initial plans contain
    // only one part. Grow the same object geometrically as more parts arrive.
    if (bucket && bucket.vertices + extraVertices <= MAX_VERTICES && bucket.indices + extraIndices <= MAX_INDICES && bucket.count < MAX_COUNT) {
      const maxVertices = grow(bucket.maxVertices, bucket.vertices + extraVertices, MAX_VERTICES);
      const maxIndices = grow(bucket.maxIndices, bucket.indices + extraIndices, MAX_INDICES);
      if (bucket.vertices + extraVertices > bucket.maxVertices || bucket.indices + extraIndices > bucket.maxIndices) {
        bucket.object.setGeometrySize(maxVertices, maxIndices);
        bucket.maxVertices = maxVertices; bucket.maxIndices = maxIndices;
      }
      if (bucket.count === bucket.maxCount) {
        bucket.maxCount = grow(bucket.maxCount, bucket.count + 1, MAX_COUNT);
        bucket.object.setInstanceCount(bucket.maxCount);
      }
    }
    if (!bucket || bucket.vertices + extraVertices > bucket.maxVertices || bucket.indices + extraIndices > bucket.maxIndices || bucket.count === bucket.maxCount) {
      const maxVertices = Math.max(vertices, Math.min(MAX_VERTICES, Math.max(1024, plan?.vertices ?? 1024)));
      const maxIndices = Math.max(indices, Math.min(MAX_INDICES, Math.max(3072, plan?.indices ?? 3072)));
      const maxCount = Math.max(1, Math.min(MAX_COUNT, plan?.count ?? 16));
      const object = new BatchedMesh(maxCount, maxVertices, maxIndices, material);
      object.name = "Static batch";
      object.userData.batches = [];
      object.boundingBox = new Box3(); object.boundingSphere = new Sphere();
      // Static opaque surfaces need no per-part sorting; retain frustum culling.
      object.sortObjects = false;
      this.root.add(object); this.objects.add(object);
      bucket = { object, vertices: 0, indices: 0, count: 0, maxVertices, maxIndices, maxCount, geometryIds: new Map() };
      this.buckets.set(key, bucket);
      geometryId = undefined;
    }
    if (geometryId === undefined) {
      geometryId = bucket.object.addGeometry(geometry);
      bucket.geometryIds.set(geometry, geometryId);
      bucket.vertices += vertices; bucket.indices += indices;
      if (plan) { plan.vertices = Math.max(0, plan.vertices - vertices); plan.indices = Math.max(0, plan.indices - indices); }
    }
    const instanceId = bucket.object.addInstance(geometryId);
    bucket.object.setMatrixAt(instanceId, matrix);
    bucket.object.userData.batches[instanceId] = { ...identity, geometryId };
    if (plan) plan.count = Math.max(0, plan.count - 1);
    bucket.count++;
    // Append the same bounds three would recompute over all instances. Viewers
    // can fit/raycast after every placement without an O(n²) bounds rescan.
    // Read back the stored matrix so bounds match its float32 GPU precision.
    bucket.object.getMatrixAt(instanceId, storedMatrix);
    bucket.object.getBoundingBoxAt(geometryId, box).applyMatrix4(storedMatrix);
    bucket.object.getBoundingSphereAt(geometryId, sphere).applyMatrix4(storedMatrix);
    bucket.object.boundingBox.union(box); bucket.object.boundingSphere.union(sphere);
    return { object: bucket.object, instanceId };
  }
  clear() { this.buckets.clear(); this.planned.clear(); }
}

/** Source node identity from a three Raycaster hit on any adapter draw object. */
export function nodeIdForIntersection(hit) {
  const data = hit.object.userData;
  if (hit.object.isBatchedMesh) return data.batches?.[hit.batchId]?.nodeId ?? null;
  if (hit.object.isInstancedMesh) return data.nodeIds?.[hit.instanceId] ?? null;
  return data.nodeId ?? data.nodeIds?.[0] ?? null;
}
