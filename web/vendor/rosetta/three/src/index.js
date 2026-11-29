// SPDX-License-Identifier: MIT
// Copyright (c) 2026 Rosetta contributors.
import {
  BufferAttribute, BufferGeometry, Group, InstancedMesh, Matrix4, Mesh,
  MeshStandardMaterial, MeshPhysicalMaterial, Texture, DoubleSide, FrontSide,
  SRGBColorSpace, NoColorSpace, RepeatWrapping, ClampToEdgeWrapping,
  MirroredRepeatWrapping, NearestFilter, LinearFilter, NearestMipmapNearestFilter,
  LinearMipmapNearestFilter, NearestMipmapLinearFilter, LinearMipmapLinearFilter,
} from "three";

import { TransformTracks } from "./animation.js";
import { VisibilityTracks } from "./visibility.js";
import { StaticBatches } from "./batches.js";
export { nodeIdForIntersection } from "./batches.js";

export class SceneAdapterError extends Error {
  constructor(code, message) { super(message); this.name = "SceneAdapterError"; this.code = code; }
}
const fail = (code, message) => { throw new SceneAdapterError(code, message); };
const wrap = new Map([[10497, RepeatWrapping], [33071, ClampToEdgeWrapping], [33648, MirroredRepeatWrapping]]);
const collapsed = new Matrix4().makeScale(0, 0, 0);
const filter = new Map([[9728, NearestFilter], [9729, LinearFilter], [9984, NearestMipmapNearestFilter], [9985, LinearMipmapNearestFilter], [9986, NearestMipmapLinearFilter], [9987, LinearMipmapLinearFilter]]);
function hasShear(matrix) {
  const e = matrix.elements;
  const axes = [[e[0],e[1],e[2]], [e[4],e[5],e[6]], [e[8],e[9],e[10]]];
  for (const [a,b] of [[0,1],[0,2],[1,2]]) {
    const length = Math.hypot(...axes[a]) * Math.hypot(...axes[b]);
    if (length && Math.abs(axes[a].reduce((sum,value,i) => sum + value * axes[b][i], 0)) / length > 1e-6) return true;
  }
  return false;
}
const slots = {
  baseColor: "map", metallic: "metalnessMap", roughness: "roughnessMap", normal: "normalMap",
  emissive: "emissiveMap", opacity: "alphaMap", occlusion: "aoMap", transmission: "transmissionMap",
  clearcoat: "clearcoatMap", clearcoatRoughness: "clearcoatRoughnessMap",
};

/** Decode lazily in the browser. Scalar channels are repacked for three's fixed channel conventions. */
export async function decodeTexture({ bytes, mime }, reference) {
  if (typeof createImageBitmap !== "function") fail("adapter.texture_decoder_unavailable", "Supply textureLoader when ImageBitmap is unavailable.");
  let bitmap = await createImageBitmap(new Blob([bytes], { type: mime }), { premultiplyAlpha: "none", colorSpaceConversion: "none" });
  const channel = reference.channel ?? "rgb";
  if (channel !== "rgb") {
    const channelIndex = { r: 0, g: 1, b: 2, a: 3 }[channel];
    if (channelIndex === undefined) { bitmap.close(); fail("adapter.texture_channel_unsupported", `Unsupported texture channel ${channel}`); }
    const canvas = typeof OffscreenCanvas === "function" ? new OffscreenCanvas(bitmap.width, bitmap.height) : Object.assign(document.createElement("canvas"), { width: bitmap.width, height: bitmap.height });
    const context = canvas.getContext("2d", { willReadFrequently: true });
    context.drawImage(bitmap, 0, 0);
    const pixels = context.getImageData(0, 0, bitmap.width, bitmap.height);
    for (let i = 0; i < pixels.data.length; i += 4) {
      const value = pixels.data[i + channelIndex];
      pixels.data[i] = pixels.data[i + 1] = pixels.data[i + 2] = value;
      pixels.data[i + 3] = 255;
    }
    context.putImageData(pixels, 0, 0);
    bitmap.close();
    bitmap = await createImageBitmap(canvas, { premultiplyAlpha: "none", colorSpaceConversion: "none" });
  }
  const texture = new Texture(bitmap);
  texture.userData.closeImage = () => bitmap.close();
  texture.flipY = false;
  texture.needsUpdate = true;
  return texture;
}

/** An incremental adapter. Add `group` to your scene before awaiting consume(). */
export class SceneAdapter {
  constructor({ textureLoader = decodeTexture, textureFilter, onProgress, onRenderable, onDiagnostic, disposeScene = true, profile = false, batchStatic = true, minInstances = 8, unboundMaterial = "gltf" } = {}) {
    if (textureFilter !== undefined && typeof textureFilter !== "function") fail("adapter.options_invalid", "textureFilter must be a function (material, role, reference) => boolean");
    this.textureFilter = textureFilter;
    if (unboundMaterial !== "gltf" && unboundMaterial !== "usd") fail("adapter.options_invalid", `unboundMaterial must be "gltf" or "usd"`);
    if (!Number.isSafeInteger(minInstances) || minInstances < 2) fail("adapter.options_invalid", "minInstances must be an integer of at least 2");
    this.minInstances = minInstances;
    this.unboundMaterial = unboundMaterial;
    this.profile = profile ? { chunksMs: {}, chunks: {} } : null;
    this.group = new Group(); this.group.name = "Rosetta scene";
    this.nodeTree = new Group(); this.nodeTree.name = "Node tree";
    this.geometryRoot = new Group(); this.geometryRoot.name = "Geometry";
    this.group.add(this.nodeTree, this.geometryRoot);
    this.batchStatic = batchStatic;
    this.materialSources = new Map(); this._materialCache = new Map();
    // Content problems (a bad track, mesh, material reference, placement)
    // degrade that item and are reported; they never abort consume().
    const report = (code, message) => this._diagnostic(code, message);
    this.animations = []; this._animationTracks = new TransformTracks(report);
    this._visibilityTracks = new VisibilityTracks(report);
    this.nodes = new Map(); this.materials = new Map(); this.meshes = new Map();
    this.diagnostics = []; this.summary = null; this.disposed = false;
    this.textureLoader = textureLoader; this.onProgress = onProgress; this.onRenderable = onRenderable;
    this.onDiagnostic = onDiagnostic; this.disposeScene = disposeScene;
    this._textures = new Map(); this._materialVariants = new Map(); this._textureTasks = []; this._geometries = new Set(); this._objects = new Set();
    this._textureReady = new Promise(resolve => { this._startTextures = resolve; });
    this.texturesReady = null;
    this._staticBatches = new StaticBatches(this.geometryRoot, this._objects);
    this._parentIds = new Map(); this._childrenByParent = new Map(); this._instanceBatches = new Map(); this._fallback = null; this._nextSequence = 0;
    // Host visibility: draws by source node, and the nodes a host has hidden
    // (applied to placements that stream in later as well).
    this._draws = new Map(); this._hidden = new Set();
  }
  /** Show or hide the geometry placed for a node (and, by default, its subtree)
   * across static batches, instanced meshes and plain meshes. Host state only:
   * authored visibility is the node's `visible` / `authoredVisible`; geometry the
   * source does not draw (invisible, proxy, guide) is not streamed and cannot be
   * shown. Returns the number of draws changed. */
  setNodeVisible(nodeId, visible, { subtree = true } = {}) {
    if (this.disposed) fail("adapter.disposed", "The adapter is disposed.");
    if (!this.nodes.has(nodeId)) fail("adapter.node_unknown", `Unknown node ${nodeId}`);
    const ids = [nodeId];
    if (subtree) for (let i = 0; i < ids.length; i++) for (const child of this._childrenByParent.get(ids[i]) ?? []) ids.push(child);
    let changed = 0;
    for (const id of ids) {
      if (visible === !this._hidden.has(id)) continue;
      if (visible) this._hidden.delete(id); else this._hidden.add(id);
      for (const draw of this._draws.get(id) ?? []) changed += this._applyVisible(draw, visible);
    }
    if (changed) this.onRenderable?.(this.group);
    return changed;
  }
  /** False when a host hid the node with setNodeVisible (directly or through an ancestor's subtree). */
  isNodeVisible(nodeId) { return !this._hidden.has(nodeId); }
  _register(nodeId, draw) {
    if (nodeId == null) return;
    const draws = this._draws.get(nodeId) ?? []; draws.push(draw); this._draws.set(nodeId, draws);
    if (this._hidden.has(nodeId)) this._applyVisible(draw, false);
  }
  _applyVisible(draw, visible) {
    if (draw.batch) { draw.batch.setVisibleAt(draw.instanceId, visible); return 1; }
    if (draw.instanced) {
      // InstancedMesh has no per-instance visibility: collapse the matrix, restore it on show.
      const object = draw.instanced;
      if (visible) { if (!draw.saved) return 0; object.setMatrixAt(draw.index, draw.saved); draw.saved = null; }
      else { if (draw.saved) return 0; draw.saved = new Matrix4(); object.getMatrixAt(draw.index, draw.saved); object.setMatrixAt(draw.index, collapsed); }
      object.instanceMatrix.needsUpdate = true; return 1;
    }
    if (draw.object.visible === visible) return 0;
    draw.object.visible = visible; return 1;
  }
  _diagnostic(code, message, severity = "warning", detail) {
    const diagnostic = { code, severity, message, ...detail };
    this.diagnostics.push(diagnostic); this.onDiagnostic?.(diagnostic);
  }
  /** Streams the scene into `group`. By default textures start loading at first paint and
   * consume() waits for them. With `textures: "background"` they start only after the
   * stream ends (so they never compete with it) and consume() returns at once;
   * `texturesReady` settles when they are applied (failures are diagnostics). */
  async consume(scene, { signal, textures = "await" } = {}) {
    if (textures !== "await" && textures !== "background") fail("adapter.options_invalid", `textures must be "await" or "background"`);
    if (this.disposed || this._scene) fail("adapter.invalid_state", "An adapter can consume one scene; create a new adapter after reopening.");
    this._scene = scene; this._texturesAfterStream = textures === "background";
    try {
      for await (const chunk of scene.stream()) {
        if (signal?.aborted) { scene.cancel?.(); throw signal.reason ?? new DOMException("Aborted", "AbortError"); }
        this.addChunk(chunk);
      }
      if (!this.summary) fail("adapter.stream_incomplete", "The stream ended without a summary.");
      this.texturesReady = Promise.all(this._textureTasks).then(() => this);
      if (textures === "await") await this.texturesReady;
      if (this.disposed) fail("adapter.disposed", "The adapter is disposed.");
      return this;
    } catch (error) { this.dispose(); throw error; }
  }
  addChunk(chunk) {
    if (this.disposed) fail("adapter.disposed", "The adapter is disposed.");
    if (chunk.schema !== "rosetta.scene-chunk.v1") fail("adapter.schema_unsupported", `Unsupported scene chunk schema ${chunk.schema}`);
    if (chunk.sequence !== this._nextSequence++) fail("adapter.sequence_invalid", "Scene chunks must be supplied in sequence.");
    const start = this.profile ? performance.now() : 0;
    switch (chunk.kind) {
      case "nodes": this._nodes(chunk); break;
      case "animation": this._animationTracks.add(chunk, this.nodes); break;
      case "visibility-animation": this._visibilityTracks.add(chunk, this.nodes); break;
      case "materials": for (const material of chunk.materials) this._material(material); break;
      case "mesh": this._mesh(chunk); break;
      case "instances": this._instances(chunk); break;
      case "summary": this.animations = this._animationTracks.finish(this._visibilityTracks.finish()); this.summary = chunk; this.group.updateMatrixWorld(true); this._startTextures(); break;
      default: this._diagnostic("adapter.chunk_unsupported", `Unsupported scene chunk kind ${chunk.kind}; skipped`);
    }
    if (this.profile) {
      this.profile.chunksMs[chunk.kind] = (this.profile.chunksMs[chunk.kind] ?? 0) + performance.now() - start;
      this.profile.chunks[chunk.kind] = (this.profile.chunks[chunk.kind] ?? 0) + 1;
    }
    this.onProgress?.(chunk);
  }
  _nodes(chunk) {
    const units = chunk.scene;
    if (units) {
      if (units.metersPerUnit > 0) this.group.scale.setScalar(units.metersPerUnit);
      else this._diagnostic("adapter.units_invalid", "metersPerUnit must be positive; drawn in meters");
      this.group.rotation.set(units.upAxis === "Z" ? -Math.PI / 2 : 0, 0, 0);
      this.group.userData.scene = units;
    }
    for (const node of chunk.nodes) {
      this.nodes.get(node.id)?.removeFromParent();
      this._childrenByParent.get(this._parentIds.get(node.id))?.delete(node.id);
      const object = new Group(); object.name = node.name ?? node.path;
      object.matrixAutoUpdate = false; object.matrix.fromArray(node.localTransform);
      object.userData = { ...node };
      this.nodes.set(node.id, object); this._parentIds.set(node.id, node.parent);
      const children = this._childrenByParent.get(node.parent) ?? new Set();
      children.add(node.id); this._childrenByParent.set(node.parent, children);
    }
    // Link only new nodes and children waiting for one of these parents.
    // Revisiting the entire scene per element makes progressive RVT opens O(n²).
    const relink = new Set(chunk.nodes.map(node => node.id));
    for (const node of chunk.nodes) for (const child of this._childrenByParent.get(node.id) ?? []) relink.add(child);
    for (const id of relink) this._linkNode(id);
  }
  _linkNode(id) {
    const object = this.nodes.get(id), animated = this.group.userData.scene?.animated;
    const parent = animated && object.userData.resetTransform ? this.nodeTree : this.nodes.get(this._parentIds.get(id)) ?? this.nodeTree;
    if (object.parent !== parent) parent.add(object);
    if (!animated && object.userData.resetTransform && object.userData.worldTransform) {
      object.matrix.fromArray(object.userData.worldTransform);
      if (parent !== this.nodeTree && parent.userData.worldTransform) {
        object.matrix.premultiply(new Matrix4().fromArray(parent.userData.worldTransform).invert());
      }
    }
  }
  _material(source) {
    this.materialSources.set(source.id, source);
    const key = JSON.stringify(Object.fromEntries(Object.entries(source).filter(([name]) => name !== "id" && name !== "name").sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0)));
    const cached = this._materialCache.get(key);
    if (cached) { this.materials.set(source.id, cached); return; }
    const physical = source.transmissionFactor != null || source.ior != null || source.clearcoatFactor != null;
    const material = physical ? new MeshPhysicalMaterial() : new MeshStandardMaterial();
    material.name = source.name ?? source.id;
    const color = source.baseColorFactor ?? [1, 1, 1, 1];
    material.color.fromArray(color); material.opacity = (color[3] ?? 1) * (source.opacityFactor ?? 1);
    material.metalness = source.metallicFactor ?? 1; material.roughness = source.roughnessFactor ?? 1;
    material.emissive.fromArray(source.emissiveFactor ?? [0, 0, 0]);
    material.side = source.doubleSided ? DoubleSide : FrontSide;
    material.transparent = source.alphaMode === "BLEND" || source.alphaMode === "blend";
    material.alphaTest = source.alphaMode?.toUpperCase() === "MASK" ? source.alphaCutoff ?? 0.5 : 0;
    material.depthWrite = !material.transparent;
    material.normalScale.setScalar(source.normalScale ?? 1);
    material.aoMapIntensity = source.occlusionStrength ?? 1;
    if (physical) {
      material.ior = source.ior ?? 1.5; material.transmission = source.transmissionFactor ?? 0;
      material.clearcoat = source.clearcoatFactor ?? 0; material.clearcoatRoughness = source.clearcoatRoughnessFactor ?? 0;
    }
    material.userData.source = source; this.materials.set(source.id, material); this._materialCache.set(key, material);
    if (source.unlit) this._diagnostic("adapter.unlit_as_lit", `Material ${source.id} requests unlit shading; this PBR adapter draws it lit.`);
    for (const [role, reference] of Object.entries(source.textures ?? {})) {
      // A host that draws this material another way (e.g. an MDL compiler for
      // materials with an mdlRecord) skips rosetta's texture for it.
      if (this.textureFilter && !this.textureFilter(source, role, reference)) continue;
      const property = slots[role];
      if (!property) { this._diagnostic("adapter.texture_role_unsupported", `Unsupported texture role ${role}`); continue; }
      if (!this._scene) fail("adapter.texture_source_unavailable", "Use consume(scene) to load texture handles.");
      const key = JSON.stringify(reference);
      if (!this._textures.has(key)) {
        const promise = this._textureReady.then(() => this.disposed ? null : this._scene.texture(reference.id))
          .then(async (payload) => {
            if (!payload) return null;
            const texture = await this.textureLoader(payload, reference);
            if (texture) texture.colorSpace = (payload.report?.colorSpace ?? reference.colorSpace) === "srgb" ? SRGBColorSpace : NoColorSpace;
            return texture;
          }).then((texture) => {
          if (!texture) return null;
          texture.channel = reference.texCoord ?? 0;
          texture.wrapS = wrap.get(reference.wrapS ?? 10497) ?? RepeatWrapping;
          texture.wrapT = wrap.get(reference.wrapT ?? 10497) ?? RepeatWrapping;
          if (reference.magFilter != null) texture.magFilter = filter.get(reference.magFilter) ?? LinearFilter;
          if (reference.minFilter != null) texture.minFilter = filter.get(reference.minFilter) ?? LinearMipmapLinearFilter;
          if (reference.transform) {
            texture.offset.fromArray(reference.transform.offset ?? [0, 0]);
            texture.repeat.fromArray(reference.transform.scale ?? [1, 1]);
            texture.rotation = reference.transform.rotation ?? 0;
            // Match glTF T * R * S, including nonuniform scale (three defaults to T * S * R).
            const c = Math.cos(texture.rotation), s = Math.sin(texture.rotation);
            texture.matrix.set(texture.repeat.x * c, texture.repeat.y * s, texture.offset.x,
              -texture.repeat.x * s, texture.repeat.y * c, texture.offset.y, 0, 0, 1);
            texture.matrixAutoUpdate = false;
          }
          if (this.disposed) { texture.dispose(); texture.userData.closeImage?.(); return null; }
          texture.needsUpdate = true; return texture;
        });
        this._textures.set(key, promise);
      }
      this._textureTasks.push(this._textures.get(key).then((texture) => {
        if (!texture || this.disposed) return;
        material[property] = texture;
        if (role === "normal" && reference.normalConvention === "direct_x") material.normalScale.y *= -1;
        material.needsUpdate = true;
        for (const variant of this._materialVariants.values()) if (variant.base === material) {
          variant.material[property] = texture;
          variant.material.normalScale.copy(material.normalScale);
          variant.material.needsUpdate = true;
        }
        this.onRenderable?.(this.group);
      }).catch((error) => this._diagnostic(error.code ?? "adapter.texture_failed", error.message, "warning",
        { textureId: reference.id, uri: reference.uri ?? null, materialId: source.id, role })));
    }
  }
  _mesh(chunk) {
    const arrays = chunk.arrays;
    if (!arrays?.positions || !arrays.indices) { this._diagnostic("adapter.geometry_invalid", `${chunk.meshId}: mesh chunk without positions or indices; skipped`); return; }
    let positions = arrays.positions;
    if (positions instanceof Uint16Array) {
      const decode = chunk.decode?.positions;
      if (!decode) { this._diagnostic("adapter.quantization_missing", `${chunk.meshId}: quantized positions without offset and scale; skipped`); return; }
      positions = Float32Array.from(positions, (value, i) => value * decode.scale[i % 3] + decode.offset[i % 3]);
    }
    const geometry = new BufferGeometry(); this._geometries.add(geometry);
    geometry.setAttribute("position", new BufferAttribute(positions, 3));
    if (arrays.normals?.length) geometry.setAttribute("normal", new BufferAttribute(arrays.normals, 3, !(arrays.normals instanceof Float32Array)));
    for (const [key, array] of Object.entries(arrays)) {
      if (/^uv\d+$/.test(key) && array.length) geometry.setAttribute(key === "uv0" ? "uv" : key, new BufferAttribute(array, 2));
    }
    if (arrays.colors?.length) geometry.setAttribute("color", new BufferAttribute(arrays.colors, arrays.colors.length / (positions.length / 3), !(arrays.colors instanceof Float32Array)));
    if (arrays.tangents?.length) geometry.setAttribute("tangent", new BufferAttribute(arrays.tangents, 4));
    geometry.setIndex(new BufferAttribute(arrays.indices, 1));
    if (!geometry.getAttribute("normal")) geometry.computeVertexNormals();
    geometry.computeBoundingBox(); geometry.computeBoundingSphere();
    const part = { geometry, materialId: chunk.materialId, part: chunk.part, doubleSided: chunk.doubleSided };
    if (this.batchStatic && !this.group.userData.scene?.animated) this._staticBatches.reserve(part, this._materialFor(part));
    const parts = this.meshes.get(chunk.meshId) ?? []; parts.push(part); this.meshes.set(chunk.meshId, parts);
    for (const batch of this._instanceBatches.get(chunk.meshId) ?? []) this._place(chunk.meshId, part, batch);
  }
  _instances(chunk) {
    if (!chunk.arrays?.matrices || chunk.arrays.matrices.length % 16) { this._diagnostic("adapter.instances_invalid", `${chunk.meshId}: instance matrices must have 16 components each; batch skipped`); return; }
    const batches = this._instanceBatches.get(chunk.meshId) ?? []; batches.push(chunk); this._instanceBatches.set(chunk.meshId, batches);
    for (const part of this.meshes.get(chunk.meshId) ?? []) this._place(chunk.meshId, part, chunk);
  }
  _materialFor(part) {
    let material = part.materialId != null ? this.materials.get(part.materialId) : null;
    if (part.materialId != null && !material) {
      // Drawn with the unbound default; reported once per material id.
      this._missingMaterials ??= new Set();
      if (!this._missingMaterials.has(part.materialId)) { this._missingMaterials.add(part.materialId); this._diagnostic("adapter.material_missing", `Missing material ${part.materialId}; drawn with the default material`); }
    }
    if (!material) {
      // A genuinely unbound surface: glTF's defined default material, or for USD
      // sources Hydra's fallback (UsdPreviewSurface defaults: metallic 0,
      // roughness 0.5, diffuse from displayColor vertex colours).
      if (!this._fallback) {
        this._fallback = this.unboundMaterial === "usd"
          ? new MeshStandardMaterial({ color: 0xffffff, metalness: 0, roughness: 0.5 })
          : new MeshStandardMaterial({ color: 0xffffff, metalness: 1, roughness: 1 });
        this._diagnostic("adapter.unbound_material", "An unbound surface uses the renderer's white PBR fallback; no source material was authored.", "info");
      }
      material = this._fallback;
    }
    const side = part.doubleSided ? DoubleSide : material.side;
    const colorAttribute = part.geometry.getAttribute("color");
    const vertexColors = !!colorAttribute;
    const displayAlpha = part.materialId == null && colorAttribute?.itemSize === 4
      && colorAttribute.array.some((value, index) => index % 4 === 3 && value < 1);
    if (material.side !== side || material.vertexColors !== vertexColors || displayAlpha && !material.transparent) {
      const key = `${material.uuid}:${side}:${vertexColors}:${!!displayAlpha}`;
      if (!this._materialVariants.has(key)) {
        const copy = material.clone(); copy.side = side; copy.vertexColors = vertexColors;
        if (displayAlpha) { copy.transparent = true; copy.depthWrite = false; }
        this._materialVariants.set(key, { base: material, material: copy });
      }
      material = this._materialVariants.get(key).material;
    }
    return material;
  }
  _place(meshId, part, batch) {
    const material = this._materialFor(part);
    const array = batch.arrays.matrices; const count = array.length / 16;
    const animatedTargets = this.group.userData.scene?.animated && batch.nodeIds?.length === count;
    if (this.group.userData.scene?.animated && !animatedTargets) this._diagnostic("adapter.animation_target", `${meshId}: animated placements need one node ID per matrix; placed statically`);
    if (animatedTargets) {
      for (const id of batch.nodeIds) {
        const parent = this._visibilityTracks.wrappers.get(id) ?? this.nodes.get(id);
        if (!parent) { this._diagnostic("adapter.animation_target", `${meshId}: missing animated placement node ${id}; that placement is skipped`); continue; }
        const object = new Mesh(part.geometry, material);
        object.name = meshId; object.userData = { meshId, part: part.part, nodeIds: [id] };
        parent.add(object); this._objects.add(object); this._register(id, { object });
      }
      if (count) { if (!this._texturesAfterStream) this._startTextures(); this.onRenderable?.(this.group); }
      return;
    }
    const normal = []; const mirrored = []; const matrix = new Matrix4();
    for (let i = 0; i < count; i++) {
      matrix.fromArray(array, i * 16);
      const shear = hasShear(matrix);
      if (shear && !this._shearReported) {
        this._shearReported = true;
        this._diagnostic("adapter.sheared_instance", "Sheared placements use Mesh so normal transforms retain the full inverse transpose.", "info");
      }
      (matrix.determinant() < 0 || shear ? mirrored : normal).push(i);
    }
    if (normal.length < this.minInstances && this.batchStatic && !material.transparent && !material.transmission) {
      for (const index of normal) {
        const nodeId = batch.nodeIds?.[index] ?? null;
        const slot = this._staticBatches.add(part, material, matrix.fromArray(array, index * 16), { meshId, part: part.part, nodeId });
        this._register(nodeId, { batch: slot.object, instanceId: slot.instanceId });
      }
    } else if (normal.length) {
      const object = new InstancedMesh(part.geometry, material, normal.length);
      object.name = meshId; object.userData = { meshId, part: part.part, nodeIds: normal.map((i) => batch.nodeIds?.[i] ?? null) };
      normal.forEach((index, i) => object.setMatrixAt(i, matrix.fromArray(array, index * 16)));
      object.instanceMatrix.needsUpdate = true; object.computeBoundingBox(); object.computeBoundingSphere();
      this.geometryRoot.add(object); this._objects.add(object);
      normal.forEach((index, i) => this._register(batch.nodeIds?.[index] ?? null, { instanced: object, index: i }));
    }
    // Mesh preserves reflected winding and uses the full normal matrix for shear.
    for (const index of mirrored) {
      const object = new Mesh(part.geometry, material); object.matrixAutoUpdate = false; object.matrix.fromArray(array, index * 16);
      object.name = meshId; object.userData = { meshId, part: part.part, nodeIds: [batch.nodeIds?.[index] ?? null] };
      this.geometryRoot.add(object); this._objects.add(object); this._register(batch.nodeIds?.[index] ?? null, { object });
    }
    if (count) { if (!this._texturesAfterStream) this._startTextures(); this.onRenderable?.(this.group); }
  }
  dispose() {
    if (this.disposed) return; this.disposed = true;
    this._startTextures();
    this._animationTracks.clear(); this.animations.length = 0;
    this._visibilityTracks.clear();
    for (const object of this._objects) object.dispose?.();
    for (const geometry of this._geometries) geometry.dispose();
    for (const material of new Set(this.materials.values())) material.dispose();
    this._materialCache.clear(); this.materialSources.clear(); this._staticBatches.clear();
    for (const variant of this._materialVariants.values()) variant.material.dispose(); this._materialVariants.clear(); this._fallback?.dispose();
    for (const task of this._textures.values()) task.then((texture) => { if (texture) { texture.dispose(); texture.userData.closeImage?.(); } }).catch(() => {});
    this._textures.clear(); this._fallback = null;
    this.group.removeFromParent(); this.group.clear(); this.nodeTree.clear(); this.geometryRoot.clear(); this.nodes.clear(); this.materials.clear(); this.meshes.clear();
    this._draws.clear(); this._hidden.clear();
    this._geometries.clear(); this._objects.clear(); this._instanceBatches.clear(); this._parentIds.clear(); this._childrenByParent.clear(); this._textureTasks.length = 0;
    if (this.disposeScene) this._scene?.dispose(); this._scene = null;
  }
  [Symbol.dispose]() { this.dispose(); }
}
