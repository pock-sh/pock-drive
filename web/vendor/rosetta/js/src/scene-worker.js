// One retained scene per dedicated module worker. Resolver callbacks stay on
// the owning thread; source geometry and textures leave as transferables.
import { openLocalScene } from "./scene.js";
import { RosettaError } from "./index.js";
import { SceneBatcher } from "./scene-batch.js";

const scenes = new Map();
let nextSceneId = 1;
let resolverId = 0;
const resolvers = new Map();
const errorRecord = (e) => e instanceof RosettaError ? { kind: "RosettaError", error: e.error } : { kind: e?.name ?? "Error", message: String(e?.message ?? e) };

self.onmessage = async ({ data }) => {
  if (data.type === "resolved") {
    const pending = resolvers.get(data.resolveId);
    resolvers.delete(data.resolveId);
    if (pending) data.error ? pending.reject(new Error(data.error)) : pending.resolve(data.bytes);
    return;
  }
  const { id, type } = data;
  try {
    let value;
    const entry = scenes.get(data.sceneId ?? 0);
    const scene = entry?.scene;
    const batcher = entry?.batcher;
    if (type === "open") {
      const resolve = data.hasResolver ? (path, context) => new Promise((resolve, reject) => {
        const resolveId = resolverId++;
        resolvers.set(resolveId, { resolve, reject });
        self.postMessage({ type: "resolve", resolveId, path, sourceStoreKey: context?.sourceStoreKey });
      }) : undefined;
      const opened = { progress: null };
      opened.scene = await openLocalScene(data.source, { ...data.options, resolve,
        onProgress: (event) => {
          if (event.phase === "streaming" || event.phase === "complete") opened.progress = event;
          else self.postMessage({ type: "progress", progress: event });
        } });
      opened.batcher = new SceneBatcher(opened.scene.stream()[Symbol.asyncIterator]());
      scenes.set(0, opened);
      value = true;
    } else if (type === "next") {
      value = await batcher.next();
      if (entry.progress) { self.postMessage({ type: "progress", sceneId: data.sceneId ?? 0, progress: entry.progress }); entry.progress = null; }
    } else if (type === "controls") {
      value = await scene.controls();
    } else if (type === "reopen") {
      const sceneId = nextSceneId++;
      const next = await scene.reopen({ ...data.options,
        onProgress: progress => self.postMessage({ type: "progress", sceneId, progress }) });
      scenes.set(sceneId, { scene: next.scene, batcher: new SceneBatcher(next.scene.stream()[Symbol.asyncIterator]()), progress: null });
      value = sceneId;
    } else if (type === "texture") {
      value = await scene.texture(data.handle);
    } else if (type === "convert") {
      value = await scene.convert(data.request);
    } else if (type === "memoryUsage") {
      value = scene.memoryUsage();
    } else if (type === "dispose") {
      scene?.dispose();
      scenes.delete(data.sceneId ?? 0);
      value = true;
    } else throw new Error(`unknown scene message: ${type}`);
    const buffers = new Set();
    for (const item of value?.items ?? []) buffers.add(item.data.buffer);
    if (value?.bytes) buffers.add(value.bytes.buffer);
    self.postMessage({ id, ok: true, value }, [...buffers]);
  } catch (error) { self.postMessage({ id, ok: false, error: errorRecord(error) }); }
};
