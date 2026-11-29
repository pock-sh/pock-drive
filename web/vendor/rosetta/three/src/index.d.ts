// SPDX-License-Identifier: MIT
import type { AnimationClip, Group, MeshStandardMaterial, Texture, BufferGeometry, Intersection } from "three";
export interface TextureReference {
  id: string; colorSpace?: "srgb" | "raw" | "linear"; channel?: "rgb" | "r" | "g" | "b" | "a";
  texCoord?: number; wrapS?: number; wrapT?: number; minFilter?: number; magFilter?: number;
  transform?: { offset?: [number, number]; scale?: [number, number]; rotation?: number };
  normalConvention?: string;
}
export interface SceneChunk {
  schema: "rosetta.scene-chunk.v1"; sequence: number; kind: "nodes" | "materials" | "mesh" | "instances" | "animation" | "visibility-animation" | "summary";
  [key: string]: unknown;
}
export interface SceneSource {
  stream(): AsyncIterable<SceneChunk>;
  texture(id: string): Promise<{bytes: Uint8Array; mime: string}>;
  cancel?(): void;
  dispose(): void;
}
export interface AdapterDiagnostic {
  code: string; severity: string; message: string;
  /** Texture failures: the handle id, its uri when the source declares one, and the material slot. */
  textureId?: string; uri?: string | null; materialId?: string; role?: string;
}
export interface AdapterProfile { chunksMs: Record<string, number>; chunks: Record<string, number>; }
export interface AdapterOptions {
  /** Batch opaque static placements with identical materials and attributes; default true. */
  batchStatic?: boolean;
  /** Minimum positive, unsheared placements per group for instancing instead of static batching; default 8, integer >= 2. */
  minInstances?: number;
  /** Collect CPU timing counters; default false. */
  profile?: boolean;
  textureLoader?: (payload: {bytes: Uint8Array; mime: string}, reference: TextureReference) => Promise<Texture>;
  /** Return false to skip rosetta's texture for this material slot (e.g. materials an MDL
   * compiler draws: `material => !material.mdlRecord`). Skipped textures are never fetched. */
  textureFilter?: (material: Record<string, unknown>, role: string, reference: TextureReference) => boolean;
  onProgress?: (chunk: SceneChunk) => void;
  onRenderable?: (group: Group) => void;
  onDiagnostic?: (diagnostic: AdapterDiagnostic) => void;
  disposeScene?: boolean;
  /**
   * Material for surfaces with no bound material. "gltf" (default): glTF's default
   * (white, metallic 1, roughness 1). "usd": Hydra's fallback for USD sources
   * (UsdPreviewSurface defaults: metallic 0, roughness 0.5; displayColor and
   * displayOpacity arrive as vertex colours). The host knows the source format.
   */
  unboundMaterial?: "gltf" | "usd";
}
export class SceneAdapterError extends Error { code: string; constructor(code: string, message: string); }
export function decodeTexture(payload: {bytes: Uint8Array; mime: string}, reference: TextureReference): Promise<Texture>;
/** Recover the source node for Mesh, InstancedMesh or BatchedMesh raycast hits. */
export function nodeIdForIntersection(hit: Intersection): string | null;
export class SceneAdapter {
  constructor(options?: AdapterOptions);
  /** Standard clips for AnimationMixer(group); populated after consume. */
  readonly animations: AnimationClip[];
  readonly group: Group;
  readonly nodeTree: Group;
  readonly geometryRoot: Group;
  readonly nodes: Map<string, Group>;
  readonly materialSources: Map<string, Record<string, unknown>>;
  readonly profile: AdapterProfile | null;
  readonly materials: Map<string, MeshStandardMaterial>;
  readonly meshes: Map<string, Array<{geometry: BufferGeometry; materialId?: string; part: number}>>;
  readonly diagnostics: AdapterDiagnostic[];
  readonly summary: SceneChunk | null;
  readonly disposed: boolean;
  /** Settles once every texture is applied (or reported as a diagnostic); set by consume(). */
  readonly texturesReady: Promise<this> | null;
  /** `textures: "background"` returns when the stream ends; textures start only then (see texturesReady). */
  consume(scene: SceneSource, options?: { signal?: AbortSignal; textures?: "await" | "background" }): Promise<this>;
  /** Host visibility for a node's placed geometry (default: with its subtree), across
   * static batches, instanced meshes and meshes; also applied to placements streamed later.
   * Authored-invisible, proxy and guide geometry is not streamed and cannot be shown.
   * Returns the number of draws changed; throws adapter.node_unknown for an unknown id. */
  setNodeVisible(nodeId: string, visible: boolean, options?: { subtree?: boolean }): number;
  /** False when the host hid the node (directly or through an ancestor's subtree). */
  isNodeVisible(nodeId: string): boolean;
  addChunk(chunk: SceneChunk): void;
  dispose(): void;
}
