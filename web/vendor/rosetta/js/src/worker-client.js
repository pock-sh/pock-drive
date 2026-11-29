// Main-thread client for ./worker.js: the same calls as `Rosetta`, run in a
// module Web Worker so large parses do not block the page.
//
//   import { RosettaWorker } from "@pock-sh/rosetta/worker-client";
//   const rosetta = await RosettaWorker.create();
//   const [thumb] = await rosetta.derive(file, { tasks: [{ op: "thumbnail", request: {} }] });
//   img.src = URL.createObjectURL(new Blob([thumb.bytes], { type: thumb.mime }));
//   rosetta.terminate();
import { RosettaError, RosettaTrap } from "./index.js";

export class RosettaWorker {
  #worker;
  #next = 0;
  #pending = new Map();
  #documents = new FinalizationRegistry((document) => {
    this.#call("closeDocument", { document }).catch(() => {});
  });

  constructor(worker) {
    this.#worker = worker;
    worker.onmessage = ({ data }) => {
      const p = this.#pending.get(data.id);
      if (!p) return;
      this.#pending.delete(data.id);
      if (data.ok) p.resolve(data.value);
      else if (data.error.kind === "RosettaError") p.reject(new RosettaError(data.error.error));
      else if (data.error.kind === "RosettaTrap") p.reject(new RosettaTrap(data.error.message));
      else p.reject(new Error(data.error.message));
    };
    worker.onerror = (e) => {
      for (const p of this.#pending.values()) p.reject(new Error(e.message ?? "worker error"));
      this.#pending.clear();
    };
  }

  /**
   * @param {string | URL} [wasmUrl] URL of `rosetta.core.wasm` (default: this package's dist/).
   * @param {{ workerUrl?: string | URL }} [options] where ./worker.js is served.
   */
  static async create(wasmUrl, options = {}) {
    const url = options.workerUrl ?? new URL("./worker.js", import.meta.url);
    const w = new RosettaWorker(new Worker(url, { type: "module" }));
    const resolved = wasmUrl ? new URL(wasmUrl, globalThis.location?.href).href : undefined;
    await w.#call("load", { wasmUrl: resolved });
    return w;
  }

  #call(type, args = {}, transfer = []) {
    const id = this.#next++;
    return new Promise((resolve, reject) => {
      this.#pending.set(id, { resolve, reject });
      this.#worker.postMessage({ id, type, ...args }, transfer);
    });
  }

  about() {
    return this.#call("about");
  }
  detect(name, head) {
    return this.#call("detect", { name, head: new Uint8Array(head).slice(0, 4096) });
  }
  capabilities(format) {
    return this.#call("capabilities", { format });
  }
  /** As `Rosetta.encodeKtx2`; `image` is copied, the KTX2 bytes are transferred back. */
  encodeKtx2(image, request) {
    return this.#call("encodeKtx2", { image: new Uint8Array(image), request });
  }
  /**
   * As `Rosetta.derive`. `source` is bytes (copied, or transferred with
   * `{transfer: true}`, which detaches the caller's buffer) or a `Blob`/`File`.
   * `files`: as `Rosetta.derive` (copied).
   */
  async derive(source, request, { transfer = false, files } = {}) {
    let bytes = source instanceof Blob ? new Uint8Array(await source.arrayBuffer()) : source;
    bytes = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
    return this.#call("derive", { bytes, request, files }, transfer || source instanceof Blob ? [bytes.buffer] : []);
  }
  /**
   * As `Rosetta.inspect` (rosetta.inspect.v1, no 3D open). `source` is bytes
   * (copied, or transferred with `{transfer: true}`) or a `Blob`/`File`.
   */
  async inspect(source, request = {}, { transfer = false, files } = {}) {
    let bytes = source instanceof Blob ? new Uint8Array(await source.arrayBuffer()) : source;
    bytes = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
    return this.#call("inspect", { bytes, request, files }, transfer || source instanceof Blob ? [bytes.buffer] : []);
  }
  /** Open a retained USD document for browser authoring. */
  async open(source, options = {}, files) {
    const bytes = source instanceof Blob ? new Uint8Array(await source.arrayBuffer()) : source instanceof Uint8Array ? source : new Uint8Array(source);
    const id = await this.#call("open", { bytes, options, files });
    let closed = false;
    const handle = {
      edit: async () => {
        if (closed) throw new Error("document is closed");
        const editor = await this.#call("edit", { document: id });
        let editorClosed = false;
        const call = (type, args = {}) => {
          if (closed || editorClosed) return Promise.reject(new Error("editor is closed"));
          return this.#call(type, { editor, ...args });
        };
        return {
          apply: (ops) => call("applyEdit", { ops }),
          layer: () => call("editLayer"),
          close: async () => { if (!closed && !editorClosed) { editorClosed = true; await this.#call("closeEditor", { editor }); } },
        };
      },
      close: async () => {
        if (!closed) { closed = true; this.#documents.unregister(handle); await this.#call("closeDocument", { document: id }); }
      },
    };
    // A handle dropped without close() releases its worker-side document when collected.
    this.#documents.register(handle, id, handle);
    return handle;
  }
  terminate() {
    this.#worker.terminate();
    for (const p of this.#pending.values()) p.reject(new Error("worker terminated"));
    this.#pending.clear();
  }
}
