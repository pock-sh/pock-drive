import type { GLTF } from 'three/addons/loaders/GLTFLoader.js';
import type { MeshletDrawingPipeline } from 'three/addons/pipelines/MeshletDrawingPipeline.js';
export interface MeshletSummary {
  primitives: number;
  sourceTriangles: number;
  clusters: number;
  levels: Array<Array<{ triangles: number; error: number }>>;
  runtimeClusterBuilds: 0;
}
/** Experimental, private three 0.187.0 contract. No runtime cluster building.
 * The renderer chooses complete primitive levels, not adaptive DAG cuts.
 */
export function installMeshlets(gltf: GLTF, pipeline: MeshletDrawingPipeline): Promise<MeshletSummary>;
