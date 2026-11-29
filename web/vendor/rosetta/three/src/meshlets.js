// SPDX-License-Identifier: MIT
// Explicitly pinned to three 0.187.0's PRIVATE cluster cache contract.
import { REVISION, Vector4 } from 'three/webgpu';

const EXT = 'ROSETTA_meshlets';
function fail(message) { throw new Error(`meshlets.adapter: ${message}`); }

/** Attach precomputed clusters after GLTFLoader.parseAsync/loadAsync.
 * No welding, clustering or simplification occurs here. r187 selects one
 * complete level per primitive instance; it does not traverse the stored DAG.
 */
export async function installMeshlets(gltf, pipeline) {
  if (REVISION !== '187' || typeof pipeline._getClusters !== 'function') fail('requires three 0.187.0');
  const parser = gltf.parser;
  const objects = [];
  gltf.scene.traverse(object => { if (object.isMesh) objects.push(object); });
  const installed = new WeakSet();
  const summary = { primitives: 0, sourceTriangles: 0, clusters: 0, levels: [], runtimeClusterBuilds: 0 };
  // Refuse a missing/invalidated record instead of silently rebuilding at runtime.
  pipeline._getClusters = function(geometry, group = null) {
    if (group !== null) fail('material groups must be separate GLB primitives');
    this._updateGeometry(geometry);
    const value = this._clusters.get(geometry);
    if (!value) fail('missing or modified precomputed geometry');
    return value;
  };
  pipeline._hasClusters = function(geometry, group = null) { return !!this._getClusters(geometry, group); };
  for (const object of objects) {
    const geometry = object.geometry;
    if (installed.has(geometry)) continue;
    const association = parser.associations.get(object);
    const primitive = parser.json.meshes?.[association?.meshes]?.primitives?.[association?.primitives ?? 0];
    const ext = primitive?.extensions?.[EXT];
    if (!ext || ext.version !== 1 || ext.maxTriangles !== 64 || ext.maxVertices !== 192) fail('ROSETTA_meshlets v1 required on every primitive');
    if (!geometry.attributes.position || !geometry.attributes.normal || geometry.morphAttributes.position) fail('static positions and normals required');
    const read = async (id, Type, length) => {
      if (!Number.isSafeInteger(id) || id < 0) fail('invalid bufferView');
      const buffer = await parser.getDependency('bufferView', id);
      if (buffer.byteLength !== length * 4) fail('bufferView length mismatch');
      return new Type(buffer);
    };
    const n = ext.clusterCount;
    if (!Number.isSafeInteger(n) || n < 1 || !Array.isArray(ext.levels) || ext.levels.length < 1 || ext.levels.length > 6) fail('invalid cluster count or levels');
    const indexArray = await read(ext.indices, Uint32Array, n * 192);
    const bounds = await read(ext.bounds, Float32Array, n * 8);
    const records = await read(ext.clusters, Uint32Array, n * 4);
    const vertexCount = geometry.attributes.position.count;
    for (const index of indexArray) if (index >= vertexCount) fail('index outside vertex array');
    const chunkArray = new Float32Array(n * 8);
    for (let i = 0; i < n; i++) {
      if (records[i*4] < 1 || records[i*4] > 64 || !Number.isFinite(bounds[i*8+3]) || bounds[i*8+3] < 0) fail('invalid cluster');
      chunkArray.set(bounds.subarray(i*8, i*8+4), i*8);
      chunkArray[i*8+7] = 1; // conservative: normal-cone culling disabled
    }
    let end = 0, previousError = 0;
    const lodOffsetValues = ext.levels.map((level, l) => {
      if (level.firstCluster !== end || !Number.isSafeInteger(level.clusterCount) || level.clusterCount < 1 || level.clusterCount > ext.levels[0].clusterCount || !Number.isFinite(level.error) || level.error < previousError) fail('invalid LOD range/error');
      end += level.clusterCount;
      if (end > n) fail('LOD exceeds cluster buffer');
      for (let i = level.firstCluster; i < end; i++) if (records[i*4+1] !== l) fail('cluster level mismatch');
      previousError = level.error;
      return new Vector4(level.firstCluster * 64, level.clusterCount * 64, level.firstCluster, level.error);
    });
    if (end !== n || ext.levels[0].error !== 0) fail('incomplete levels');
    const extras = Object.entries(geometry.attributes).filter(([name, attr]) => !['position','normal','uv'].includes(name) && !attr.isInstancedBufferAttribute);
    if (extras.some(([,attr]) => attr.itemSize > 4)) fail('attribute wider than vec4');
    const stride = 2 + extras.length;
    const vertexArray = new Float32Array(vertexCount * stride * 4);
    const {position, normal, uv} = geometry.attributes;
    for (let i = 0; i < vertexCount; i++) {
      const at = i * stride * 4;
      vertexArray.set([position.getX(i),position.getY(i),position.getZ(i),uv?.getX(i) ?? 0,normal.getX(i),normal.getY(i),normal.getZ(i),uv?.getY(i) ?? 0],at);
      extras.forEach(([,attr], e) => { for (let k = 0; k < attr.itemSize; k++) vertexArray[at + (e+2)*4+k] = attr.getComponent(i,k); });
    }
    const attributeLayout = new Map(extras.map(([name,attr], e) => [name,{offset:2+e,itemSize:attr.itemSize}]));
    const instancedAttributes = Object.entries(geometry.attributes).filter(([,a]) => a.isInstancedBufferAttribute).map(([name,a]) => ({name,itemSize:a.itemSize}));
    geometry.computeBoundingBox(); geometry.computeBoundingSphere();
    const clusters = {
      vertexArray, stride, indexArray, chunkArray, chunkCount: n,
      lodOffsetValues, lodCount: ext.levels.length,
      lodTriangleEnds: lodOffsetValues.map(v => v.x+v.y), maxChunks: ext.levels[0].clusterCount,
      attributeLayout, instancedAttributes,
      layoutKey: extras.map(([name,a])=>`${name}:${a.itemSize}`).join(',')+'|'+instancedAttributes.map(a=>`${a.name}:${a.itemSize}`).join(','),
      geometry, boundingBox: geometry.boundingBox.clone(), boundingSphere: geometry.boundingSphere.clone(),
    };
    pipeline._updateGeometry(geometry);
    pipeline._clusters.set(geometry,clusters);
    geometry.addEventListener('dispose',pipeline._onGeometryDispose);
    installed.add(geometry);
    summary.primitives++;
    summary.sourceTriangles += ext.levels[0].triangleCount;
    summary.clusters += n;
    summary.levels.push(ext.levels.map(l => ({triangles:l.triangleCount,error:l.error})));
  }
  if (!summary.primitives) fail('no precomputed primitives');
  return summary;
}
