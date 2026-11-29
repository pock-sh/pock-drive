export { openScene, Scene } from "./index.js";
export type { UsdSceneControls, UsdControlIdentifier, SceneOptions, SceneRequest, SceneChunk, SceneSummary, SceneSummaryCounts, SceneTransformAnimation, SceneVisibilityAnimation, SceneNode, SceneMaterial, SceneTextureHandle, SceneProgress, SceneProfile } from "./index.js";
import type { Rosetta, RosettaDocument, SceneOptions } from "./index.js";
/** Resolve dependencies and run an operation; caller must close the returned document. */
export function resolveDependencies<T>(rosetta: Rosetta, bytes: Uint8Array | ArrayBuffer, options?: SceneOptions,
  operation?: (document: RosettaDocument) => T | Promise<T>): Promise<{ document: RosettaDocument; result: T; files: Map<string, Uint8Array> }>;
