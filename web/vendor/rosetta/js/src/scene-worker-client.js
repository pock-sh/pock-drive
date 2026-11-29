import { RosettaError, RosettaTrap } from "./index.js";
import { cancelled, mergeHostFields, pathDiff } from "./scene.js";
import { unpackSceneChunk } from "./scene-data.js";

export async function openWorkerScene(source, options) {
  const scene = new WorkerScene(source, options);
  try { await scene._open(); return scene; }
  catch (error) { scene.dispose(); throw error; }
}

class WorkerScene {
  #worker;
  #owner;
  #clients = new Set();
  #sceneId = 0;
  #source;
  #options;
  #pending = new Map();
  #next = 0;
  #closed = false;
  #cancelled = false;
  #consumed = false;
  #paths = new Set();
  #storageKeys = new Set();
  #incomingSourceBytes = 0;
  #peakIncomingSourceBytes = 0;
  #abort;
  #profile = { pullRoundTripMs: 0, workerProduceMs: 0, receiveUnpackMs: 0, pulls: 0 };

  constructor(source, options, owner = null, sceneId = 0) {
    this.#source = source;
    this.#options = options;
    this.#owner = owner ?? this;
    this.#sceneId = sceneId;
    this.#owner.#clients.add(this);
    if (owner) {
      this.#abort = () => this.cancel();
      options.signal?.addEventListener("abort", this.#abort, { once: true });
      return;
    }
    this.#worker = new Worker(options.workerUrl ?? new URL("./scene-worker.js", import.meta.url), { type: "module" });
    this.#abort = () => this.cancel();
    options.signal?.addEventListener("abort", this.#abort, { once: true });
    this.#worker.onmessage = async ({ data }) => {
      if (data.type === "progress") {
        if (data.progress.phase === "source-storage") { this.#storageKeys.add(data.progress.storageKey); return; }
        const client = [...this.#clients].find(client => client.#sceneId === (data.sceneId ?? 0));
        client?.#options.onProgress?.(data.progress);
        return;
      }
      if (data.type === "resolve") {
        try {
          const resolved = await options.resolve(data.path);
          if (!this.#worker) return;
          if (resolved != null && data.sourceStoreKey) {
            if (!this.#storageKeys.has(data.sourceStoreKey)) throw new Error("unknown scene source store");
            const bytes = resolved instanceof Uint8Array ? resolved : new Uint8Array(resolved);
            this.#incomingSourceBytes += bytes.byteLength;
            this.#peakIncomingSourceBytes = Math.max(this.#peakIncomingSourceBytes, this.#incomingSourceBytes);
            try {
              // Spool on the callback's thread. Transferring a second whole-file
              // copy would double transient memory for large source layers.
              const { writeSceneSource } = await import("./scene-source-store.js");
              const stored = await writeSceneSource(data.sourceStoreKey, data.path, bytes);
              stored.peakIncomingSourceBytes = this.#peakIncomingSourceBytes;
              if (this.#worker) this.#worker.postMessage({ type: "resolved", resolveId: data.resolveId, bytes: stored });
            } finally {
              this.#incomingSourceBytes -= bytes.byteLength;
              if (!this.#worker) {
                // A write can outlive hard worker cancellation. Its completion
                // releases the final writable handle, making cleanup possible.
                void navigator.storage.getDirectory().then(root => root.removeEntry(data.sourceStoreKey, { recursive: true })).catch(() => {});
              }
            }
            return;
          }
          // The callback retains ownership of its bytes; copy once before transfer.
          const bytes = resolved == null ? null : (resolved instanceof Uint8Array ? resolved : new Uint8Array(resolved)).slice();
          this.#worker.postMessage({ type: "resolved", resolveId: data.resolveId, bytes }, bytes ? [bytes.buffer] : []);
        } catch (error) {
          if (this.#worker) this.#worker.postMessage({ type: "resolved", resolveId: data.resolveId, error: String(error?.message ?? error) });
        }
        return;
      }
      const pending = this.#pending.get(data.id);
      if (!pending) return;
      this.#pending.delete(data.id);
      if (data.ok) pending.resolve(data.value);
      else if (data.error.kind === "RosettaError") pending.reject(new RosettaError(data.error.error));
      else if (data.error.kind === "RosettaTrap") pending.reject(new RosettaTrap(data.error.message));
      else pending.reject(new Error(data.error.message));
    };
    this.#worker.onerror = (event) => {
      const error = new Error(event.message ?? "scene worker failed");
      for (const client of [...this.#clients]) client.#terminate(error);
    };
  }
  #call(type, args = {}) {
    if (this.#cancelled) return Promise.reject(cancelled());
    if (this.#closed) return Promise.reject(new Error("scene is disposed"));
    return this.#owner.#dispatch(type, args, this.#sceneId);
  }
  #dispatch(type, args, sceneId) {
    const id = this.#next++;
    return new Promise((resolve, reject) => {
      this.#pending.set(id, { resolve, reject, sceneId });
      try { this.#worker.postMessage({ id, type, sceneId, ...args }); }
      catch (error) { this.#pending.delete(id); reject(error); }
    });
  }
  async _open() {
    const { resolve, signal, onProgress, rosetta, workerUrl, worker, ...options } = this.#options;
    if (signal?.aborted) throw cancelled();
    if (options.wasmUrl) options.wasmUrl = new URL(options.wasmUrl, globalThis.location.href).href;
    if (typeof options.sourceResolver === "function") throw new TypeError("sourceResolver crosses to the scene worker: pass {baseUrl, headers, range} (see urlResolver), not a function");
    if (options.sourceResolver?.baseUrl) options.sourceResolver = { ...options.sourceResolver, baseUrl: new URL(options.sourceResolver.baseUrl, globalThis.location.href).href };
    // A relative URL template means the page's origin, not the worker script's.
    if (options.sourceResolver?.urlTemplate) options.sourceResolver = { origin: globalThis.location.href, ...options.sourceResolver };
    // Reserve cleanup ownership before the worker can create any source files,
    // including cancellation before its first progress message is delivered.
    options.sourceStoreKey = `rosetta-scene-${crypto.randomUUID()}`;
    this.#storageKeys.add(options.sourceStoreKey);
    let source = this.#source;
    if (source instanceof URL || typeof source === "string") source = new URL(source, globalThis.location.href).href;
    await this.#call("open", { source, options, hasResolver: !!resolve });
  }
  async *stream() {
    if (this.#consumed) throw new Error("scene stream has already been consumed; reopen to stream again");
    this.#consumed = true;
    // One envelope of lookahead overlaps worker production with main-thread
    // geometry upload/rendering. Catch immediately so early consumer return or
    // cancellation never leaves an unhandled rejected prefetch.
    const pull = async () => {
      const start = performance.now();
      const batch = await this.#call("next");
      this.#profile.pullRoundTripMs += performance.now() - start; this.#profile.pulls++;
      this.#profile.workerProduceMs += batch.produceMs;
      return batch;
    };
    const prefetch = () => pull().then(value => ({ value }), error => ({ error }));
    let pending = prefetch();
    for (;;) {
      const result = await pending;
      if (result.error) throw result.error;
      const batch = result.value;
      if (!batch.done) pending = prefetch();
      for (const raw of batch.items) {
        if (this.#cancelled) throw cancelled();
        if (this.#closed) throw new Error("scene is disposed");
        const start = performance.now(), chunk = mergeHostFields(unpackSceneChunk(raw), raw.host);
        this.#profile.receiveUnpackMs += performance.now() - start;
        for (const node of chunk.nodes ?? []) this.#paths.add(node.path);
        yield chunk;
      }
      if (batch.done) return;
    }
  }
  controls() { return this.#call("controls"); }
  texture(handle) { return this.#call("texture", { handle }); }
  convert(request) { return this.#call("convert", { request }); }
  async memoryUsage() {
    const value = await this.#call("memoryUsage");
    if (value.residentSourceBytes !== undefined) {
      const files = this.#options.files instanceof Map ? this.#options.files.values() : Object.values(this.#options.files ?? {});
      value.retainedPageSourceBytes = (this.#source?.byteLength ?? 0) + [...files].reduce((sum, bytes) => sum + (bytes?.byteLength ?? 0), 0);
      value.residentSourceBytes += value.retainedPageSourceBytes;
    }
    return this.#options.profile ? { ...value, profile: { ...value.profile, ...this.#profile } } : value;
  }
  async reopen(options = {}) {
    if (this.#cancelled) throw cancelled();
    if (this.#closed) throw new Error("scene is disposed");
    const { resolve, signal, onProgress, rosetta, ...serializable } = options;
    if (resolve || rosetta || options.sourceResolver) {
      const next = await openWorkerScene(this.#source, { ...this.#options, ...options,
        open: { ...this.#options.open, ...options.open }, request: { ...this.#options.request, ...options.request } });
      return { scene: next, diff: () => pathDiff(this.#paths, next.#paths) };
    }
    const sceneId = await this.#call("reopen", { options: serializable });
    const next = new WorkerScene(this.#source, { ...this.#options, ...options }, this.#owner, sceneId);
    return { scene: next, diff: () => pathDiff(this.#paths, next.#paths) };
  }
  #terminate(error) {
    if (this.#closed) return;
    this.#closed = true;
    this.#options.signal?.removeEventListener("abort", this.#abort);
    const owner = this.#owner;
    owner.#clients.delete(this);
    for (const [id, pending] of owner.#pending) if (pending.sceneId === this.#sceneId) {
      pending.reject(error); owner.#pending.delete(id);
    }
    if (owner.#clients.size) {
      void owner.#dispatch("dispose", {}, this.#sceneId).catch(() => {});
      this.#source = null;
      return;
    }
    owner.#shutdown(error);
  }
  #shutdown(error) {
    this.#worker.terminate();
    // Hard cancellation interrupts synchronous WASM. Remove only this worker's
    // private source directories after termination releases its file handles.
    const keys = [...this.#storageKeys];
    this.#storageKeys.clear();
    if (keys.length) void (async () => {
      const root = await navigator.storage.getDirectory();
      for (const key of keys) for (let attempt = 0; attempt < 4; attempt++) {
        try { await root.removeEntry(key, { recursive: true }); break; }
        catch (e) {
          if (e.name === "NotFoundError") break;
          if (attempt < 3) await new Promise(resolve => setTimeout(resolve, 50));
        }
      }
    })().catch(() => {});
    this.#worker.onmessage = null;
    this.#worker.onerror = null;
    this.#worker = null;
    for (const pending of this.#pending.values()) pending.reject(error);
    this.#pending.clear();
    this.#source = null;
    this.#options = {};
  }
  cancel() {
    this.#cancelled = true;
    this.#terminate(cancelled());
  }
  dispose() { this.#terminate(new Error("scene is disposed")); }
  [Symbol.dispose]() { this.dispose(); }
}
