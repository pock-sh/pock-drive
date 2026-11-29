// rosetta.v1 for JavaScript (browsers, Web Workers, Node).
//
//   import { Rosetta } from "@olsyn/rosetta";
//   const rosetta = await Rosetta.load();                // or Rosetta.load(coreWasmUrl)
//   const outputs = await rosetta.derive(bytes, { tasks: [{ op: "thumbnail", request: {} }] });
//   const doc = await rosetta.open(bytes, { name: "chair.rfa" });
//   const meta = doc.metadata({ tier: "full" });         // rosetta.metadata.v1 object
//   const { bytes: webp, report } = doc.thumbnail();     // 512 px WebP
//   doc.close();
//
// Bytes in, bytes out: browsers have no filesystem, so this wrapper uses the
// component's `list<u8>` functions (`document.open`, `derive`). Node also has
// openFile/deriveFile with an explicit input root and deriveToDir with an
// explicit output-directory preopen. Every `open` and `derive` runs in a fresh component instance
// with an empty WASI sandbox (no preopens, no env, no network): a trap or an
// engine panic loses that one instance, and closing a document releases its
// memory. Compiled modules are cached per `Rosetta`.
//
// Calls are synchronous inside the instance: run large parses in a Web Worker
// (see ./worker.js and ./worker-client.js) so they do not block the page.

const INTERFACE = "olsyn:rosetta/engine@1.0.0";
import { unpackSceneChunk } from "./scene-data.js";
const isNode = typeof process !== "undefined" && !!process.versions?.node;

/** Explicit policy helper; never reads navigator or applies limits by itself.
 * deviceMemory is a caller-provided GiB value. Missing uses a conservative 2 GiB device tier.
 * Half the device memory is available to the component, capped at 3968 MiB;
 * source bytes get one quarter, and triangles scale from 5M at 2 GiB.
 */
export function suggestedLimits({ deviceMemory, budgetModel = "legacy" } = {}) {
  if (deviceMemory !== undefined && (typeof deviceMemory !== "number" || !Number.isFinite(deviceMemory) || deviceMemory <= 0)) {
    throw new RangeError("deviceMemory must be a finite positive GiB value");
  }
  const maxMemoryBytes = Math.floor(Math.min(2 ** 32 - 128 * 2 ** 20, Math.max(128 * 2 ** 20, (deviceMemory ?? 2) * 2 ** 29)) / 65536) * 65536;
  if (!["legacy", "workingSet"].includes(budgetModel)) throw new RangeError("budgetModel must be legacy or workingSet");
  return { ...(budgetModel === "workingSet" ? { maxWorkingSetBytes: maxMemoryBytes, maxEmittedBytes: 256 * 2 ** 20 } : {}), maxMemoryBytes, maxSourceBytes: Math.floor(maxMemoryBytes / 4), maxTriangles: Math.floor(5_000_000 * maxMemoryBytes / 2 ** 31) };
}

/** Entries of a stored (uncompressed) ZIP, as written by `assetsExtract`. */
export function readStoredZip(bytes) {
  const u8 = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
  const view = new DataView(u8.buffer, u8.byteOffset, u8.byteLength);
  const out = new Map();
  const decoder = new TextDecoder();
  let eocd = -1;
  for (let i = u8.length - 22; i >= Math.max(0, u8.length - 22 - 65535); i--) {
    if (view.getUint32(i, true) === 0x06054b50) { eocd = i; break; }
  }
  if (eocd < 0) throw new RangeError("not a ZIP: no end of central directory");
  let count = view.getUint16(eocd + 10, true);
  let offset = view.getUint32(eocd + 16, true);
  if (offset === 0xffffffff || count === 0xffff) {
    const locator = eocd - 20;
    if (locator < 0 || view.getUint32(locator, true) !== 0x07064b50) throw new RangeError("ZIP64 locator missing");
    const end64 = Number(view.getBigUint64(locator + 8, true));
    count = Number(view.getBigUint64(end64 + 32, true));
    offset = Number(view.getBigUint64(end64 + 48, true));
  }
  for (let n = 0; n < count; n++) {
    if (view.getUint32(offset, true) !== 0x02014b50) throw new RangeError("ZIP central directory is corrupt");
    if (view.getUint16(offset + 10, true) !== 0) throw new RangeError("ZIP entry is compressed; only stored entries are read");
    let size = view.getUint32(offset + 24, true);
    const nameLen = view.getUint16(offset + 28, true);
    const extraLen = view.getUint16(offset + 30, true);
    const commentLen = view.getUint16(offset + 32, true);
    let local = view.getUint32(offset + 42, true);
    const name = decoder.decode(u8.subarray(offset + 46, offset + 46 + nameLen));
    const extra = offset + 46 + nameLen;
    for (let e = extra; e + 4 <= extra + extraLen;) {
      const id = view.getUint16(e, true), len = view.getUint16(e + 2, true);
      if (id === 1) {
        let f = e + 4;
        if (size === 0xffffffff) { size = Number(view.getBigUint64(f, true)); f += 8; }
        if (view.getUint32(offset + 20, true) === 0xffffffff) f += 8;
        if (local === 0xffffffff) local = Number(view.getBigUint64(f, true));
      }
      e += 4 + len;
    }
    const data = local + 30 + view.getUint16(local + 26, true) + view.getUint16(local + 28, true);
    out.set(name, u8.slice(data, data + size));
    offset = extra + extraLen + commentLen;
  }
  return out;
}

/** A structured rosetta.error.v1 refusal or failure. */
export class RosettaError extends Error {
  constructor(error) {
    super(`${error?.code}: ${error?.message}`);
    this.name = "RosettaError";
    /** rosetta.error.v1 code, e.g. `limit.exceeded`. */
    this.code = error?.code;
    /** The whole rosetta.error.v1 record. */
    this.error = error;
  }
}

/** The WebAssembly instance trapped (engine panic, out of memory). It is discarded. */
export class RosettaTrap extends Error {
  constructor(cause) {
    super(`rosetta component trapped: ${cause?.message ?? cause}`);
    this.name = "RosettaTrap";
    this.cause = cause;
  }
}

// An `err(failure)` result arrives as a thrown value carrying the failure
// record (directly, or in `payload` of jco's ComponentError).
function failureOf(e) {
  const f = e?.json !== undefined ? e : e?.payload;
  if (f && typeof f.json === "string") {
    try {
      return JSON.parse(f.json);
    } catch {
      return { schema: "rosetta.error.v1", code: f.code, message: f.message };
    }
  }
  return null;
}

function rethrow(e) {
  const f = failureOf(e);
  if (f) throw new RosettaError(f);
  throw new RosettaTrap(e);
}

const asJson = (v) => (v === undefined || v === null ? "{}" : typeof v === "string" ? v : JSON.stringify(v, function (key, value) { return this[key] instanceof Uint8Array ? Array.from(this[key]) : value; }));
const asBytes = (b) => (b instanceof Uint8Array ? b : ArrayBuffer.isView(b) ? new Uint8Array(b.buffer, b.byteOffset, b.byteLength) : new Uint8Array(b));
const blob = (b) => ({ mime: b.mime, bytes: b.bytes, report: JSON.parse(b.report) });

async function defaultShim() {
  if (isNode) return (await import("@bytecodealliance/preview2-shim/instantiation")).WASIShim;
  return (await import("../dist/shim/common/instantiation.js")).WASIShim;
}

async function compile(url) {
  if (url.protocol === "file:") {
    const { readFile } = await import("node:fs/promises");
    return WebAssembly.compile(await readFile(url));
  }
  const res = await fetch(url);
  if (!res.ok) throw new Error(`${url}: HTTP ${res.status}`);
  if (WebAssembly.compileStreaming && (res.headers.get("content-type") ?? "").startsWith("application/wasm")) {
    return WebAssembly.compileStreaming(res);
  }
  return WebAssembly.compile(await res.arrayBuffer());
}

/** `{path: bytes}` or a Map -> sorted `[path, Uint8Array][]` (the WIT list). */
function asFiles(files) {
  if (!files) return [];
  const entries = files instanceof Map ? [...files.entries()] : Object.entries(files);
  return entries.map(([k, v]) => [String(k), asBytes(v)]).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
}

// Conservatively reserve two input copies for ABI lowering and retained bytes.
// Seekable readers share retained storage. Refuse before crossing the ABI.
function guardFiles(source, files, options) {
  if (typeof options === "string") { try { options = JSON.parse(options); } catch { options = {}; } }
  const memory = options?.limits?.maxMemoryBytes;
  const working = options?.budgetModel === "workingSet" ? options?.limits?.maxWorkingSetBytes : undefined;
  const configured = Number.isInteger(working) && working >= 0 ? Math.min(working, memory ?? 2 * 2 ** 30) : memory;
  // Malformed limits still belong to the component request validator, but
  // cannot bypass pre-ABI input admission. Use the default until validated.
  const budget = Number.isInteger(configured) && configured >= 0 ? configured : 2 * 2 ** 30;
  const filesBytes = files.reduce((sum, [, bytes]) => sum + bytes.byteLength, 0);
  const requested = 2 * (source.byteLength + filesBytes) + 64 * 2 ** 20;
  const limit = Math.min(budget, 2 ** 32 - 64 * 2 ** 20);
  if (requested > limit) throw new RosettaError({
    schema: "rosetta.error.v1", code: "limit.exceeded", backendCode: "usd.budget_input_bytes",
    message: `Resident input requires ${requested} bytes; limit is ${limit}. Use file-backed openFile with inputRoot, or build 3D Tiles with the native CLI.`,
    detail: { requested, limit, sourceBytes: source.byteLength, filesBytes },
  });
}

// Keep the source inside the caller's input capability, including symlinks.
// The guest sees the root at /in, preserving sublayer ../ anchors.
async function fileInput(sourcePath, inputRoot) {
  if (!isNode) throw new Error("file input requires Node and a filesystem input directory");
  const { realpath } = await import("node:fs/promises");
  const { dirname, isAbsolute, relative, sep } = await import("node:path");
  const source = await realpath(sourcePath);
  const root = inputRoot === undefined ? dirname(source) : await realpath(inputRoot);
  const path = relative(root, source);
  if (!path || path === ".." || path.startsWith(`..${sep}`) || isAbsolute(path)) {
    throw new RangeError("sourcePath must name a file inside inputRoot");
  }
  return { root, path: `/in/${path.split(sep).join("/")}` };
}

export class Rosetta {
  #instantiate;
  #getCoreModule;
  #WASIShim;
  #engine = null;
  #memories = new WeakMap();
  #wasmUrl;

  constructor(instantiate, getCoreModule, WASIShim) {
    this.#instantiate = instantiate;
    this.#getCoreModule = getCoreModule;
    this.#WASIShim = WASIShim;
  }

  /**
   * Load and compile the component once.
   * @param {string | URL} [wasmUrl] URL of `rosetta.core.wasm` from the
   *   package's `dist/component/`; its sibling modules and `rosetta.js` are
   *   resolved next to it. Defaults to this package's own `dist/`.
   * @param {{ WASIShim?: any }} [options] a preview2-shim `WASIShim` class,
   *   for bundlers that resolve the shim themselves.
   */
  static async load(wasmUrl, options = {}) {
    const core = new URL(wasmUrl ?? "../dist/component/rosetta.core.wasm", wasmUrl ? globalThis.location?.href ?? import.meta.url : import.meta.url);
    const { instantiate } = await import(new URL("rosetta.js", core).href);
    const WASIShim = options.WASIShim ?? (await defaultShim());
    const modules = new Map();
    const getCoreModule = (name) => {
      if (!modules.has(name)) modules.set(name, compile(new URL(name, core)));
      return modules.get(name);
    };
    const rosetta = new Rosetta(instantiate, getCoreModule, WASIShim);
    rosetta.#wasmUrl = core.href;
    await getCoreModule("rosetta.core.wasm");
    return rosetta;
  }

  /** A fresh instance with only the requested preopens; no env or network. */
  async #instance(preopens = {}, filesystemOptions = {}) {
    const shim = new this.#WASIShim({ ...filesystemOptions, sandbox: { preopens, env: {}, args: ["rosetta"], enableNetwork: false } });
    if (Object.keys(preopens).length || filesystemOptions.browserFilesystem) {
      // preview2-shim 0.30 rejects wasi-libc's file open flag. Directory
      // mutation remains confined to the explicitly provided preopen.
      const Descriptor = shim.getImportObject()["wasi:filesystem/types"].Descriptor;
      if (!Descriptor.prototype.openAt.rosettaFileWrites) {
        const openAt = Descriptor.prototype.openAt;
        const patched = function (pathFlags, path, openFlags, flags) {
          const f = flags.mutateDirectory && !openFlags.directory ? { ...flags, mutateDirectory: false } : flags;
          return openAt.call(this, pathFlags, path, openFlags, f);
        };
        patched.rosettaFileWrites = true;
        Descriptor.prototype.openAt = patched;
      }
    }
    const imports = { ...shim.getImportObject(), ...shim.getImportObject({ asVersion: "0.2.9" }) };
    const memories = new Set();
    const root = await this.#instantiate(this.#getCoreModule, imports, async (module, bindings) => {
      const instance = await WebAssembly.instantiate(module, bindings);
      for (const value of Object.values((instance.instance ?? instance).exports)) {
        if (value instanceof WebAssembly.Memory) memories.add(value);
      }
      return instance;
    });
    const engine = root.engine ?? root[INTERFACE];
    this.#memories.set(engine, () => [...memories].reduce((n, m) => n + m.buffer.byteLength, 0));
    return engine;
  }

  async #shared() {
    this.#engine ??= await this.#instance();
    return this.#engine;
  }

  /** Node directory output, including target 3dtiles. The caller supplies only
   * an output directory preopen; input and sidecars cross as bytes. */
  async deriveToDir(source, request, outDir, files) {
    if (!isNode) throw new Error("deriveToDir requires Node and a filesystem output directory");
    const bytes = source instanceof Blob ? new Uint8Array(await source.arrayBuffer()) : asBytes(source);
    const list = asFiles(files);
    guardFiles(bytes, list, request?.open);
    const { mkdir } = await import("node:fs/promises");
    const { resolve } = await import("node:path");
    await mkdir(outDir, { recursive: true });
    const engine = await this.#instance({ "/out": resolve(outDir) });
    try {
      return JSON.parse(engine.deriveToDir(bytes, list, asJson(request), "/out"));
    } catch (e) { rethrow(e); }
  }

  /** Node file input/output. inputRoot defaults to the source directory;
   * pass the mirror root to preserve deep relative USD dependencies. */
  async deriveFile(sourcePath, request, outDir, { inputRoot } = {}) {
    const input = await fileInput(sourcePath, inputRoot);
    const { mkdir } = await import("node:fs/promises");
    const { resolve } = await import("node:path");
    await mkdir(outDir, { recursive: true });
    const engine = await this.#instance({ "/in": input.root, "/out": resolve(outDir) });
    try {
      return JSON.parse(engine.deriveFile(input.path, asJson(request), "/out"));
    } catch (e) { rethrow(e); }
  }

  /** rosetta.about.v1. */
  async about() {
    return JSON.parse((await this.#shared()).about());
  }

  /** rosetta.detection.v1 from a file name and the first bytes (4 KiB is enough). */
  async detect(name, head) {
    return JSON.parse((await this.#shared()).detect(name ?? undefined, asBytes(head).subarray(0, 4096)));
  }

  /**
   * One image (PNG, JPEG, ...) to a standalone KTX2 file, byte-identical to the
   * image a GLB `textures: {format: "ktx2"}` conversion writes for the same
   * options and colour role. Stateless. `request.colorSpace` is required:
   * "srgb" (colour) or "linear" (data). Resolves to `{mime, bytes, report}`
   * (rosetta.ktx2-report.v1); rejects with RosettaError (`gltf.ktx2_*`).
   */
  async encodeKtx2(image, request) {
    const engine = await this.#shared();
    try {
      return blob(engine.encodeKtx2(asBytes(image), asJson(request)));
    } catch (e) {
      rethrow(e);
    }
  }

  /** rosetta.capabilities.v1 for one format (`rvt`, `glb`, ...) or all. */
  async capabilities(format) {
    try {
      return JSON.parse((await this.#shared()).capabilities(format ?? undefined));
    } catch (e) {
      rethrow(e);
    }
  }

  /**
   * One-shot: open, run every task of a rosetta.derive.v1 request, drop.
   * Resolves to one entry per task: `{op, ok: true, mime, bytes, report}` or
   * `{op, ok: false, error}` (rosetta.error.v1). JSON tasks (metadata, prims,
   * embeddingText) also carry their JSON as `report`; `bytes` is the UTF-8 file
   * a drive would store. Rejects with RosettaError only when the source cannot
   * be opened.
   *
   * `files`: the files a USD source references (sublayers, references,
   * payloads, textures), `{"assets/chair.usd": Uint8Array, ...}` or a Map,
   * keyed by paths relative to the source's directory or verbatim authored URLs.
   */
  async derive(bytes, request, files) {
    bytes = asBytes(bytes);
    const list = asFiles(files);
    guardFiles(bytes, list, request?.open);
    const engine = await this.#instance();
    let results;
    try {
      results = list.length ? engine.deriveWithFiles(asBytes(bytes), list, asJson(request)) : engine.derive(asBytes(bytes), asJson(request));
    } catch (e) {
      rethrow(e);
    }
    return results.map(({ op, output }) =>
      output.tag === "ok"
        ? { op, ok: true, ...blob(output.val) }
        : { op, ok: false, error: JSON.parse(output.val.json) },
    );
  }

  /**
   * rosetta.assets.v1: the assets a USD scene places (model-hierarchy
   * components, or `assetPaths`), copies grouped by content hash.
   * `request`: `{open?, assetPaths?, allowPartial?}`. `files` as for `derive`.
   * Rejects with RosettaError on a refusal (e.g. `usd.no_asset_model_hierarchy`).
   */
  async assets(bytes, request = {}, files) {
    const { open, ...task } = request;
    const [out] = await this.derive(bytes, { open, tasks: [{ op: "assets", request: task }] }, files);
    if (!out.ok) throw new RosettaError(out.error);
    return out.report;
  }

  /**
   * Each unique asset of a USD scene as one file at its local origin, proven
   * by read-back. `request`: `{open?, assetPaths?, allowPartial?, format?:
   * "usdz" | "usda" | "glb"}`. Resolves to `{manifest, files}`: the
   * rosetta.assets-manifest.v1 manifest and a Map of file name to bytes.
   * Runs entirely in the page (browser) or process (Node).
   */
  async extractAssets(bytes, request = {}, files) {
    const { open, ...task } = request;
    const [out] = await this.derive(bytes, { open, tasks: [{ op: "assetsExtract", request: task }] }, files);
    if (!out.ok) throw new RosettaError(out.error);
    const entries = readStoredZip(out.bytes);
    entries.delete("manifest.json");
    return { manifest: out.report, files: entries };
  }

  /**
   * rosetta.inspect.v1: what a source holds (summary and paged sections:
   * layers, prims, materials, levels, families, ...) without a 3D open.
   * `source`: bytes, a Blob, or (Node) `{path, inputRoot?}` for a file read
   * through the preopen. `request`: `{open?, sections?, page?: {sectionId,
   * size, after}, pageSize?, limits?}` (`limits` is shorthand for
   * `open.limits`). `files` as for `derive`. Rejects with RosettaError
   * only when the source cannot be read at all.
   */
  async inspect(source, request = {}, files) {
    const { limits, ...rest } = request;
    const call = limits ? { ...rest, open: { ...(rest.open ?? {}), limits } } : rest;
    if (source && typeof source === "object" && typeof source.path === "string" && !(source instanceof Uint8Array)) {
      return this.inspectFile(source.path, call, { inputRoot: source.inputRoot });
    }
    const bytes = source instanceof Blob ? new Uint8Array(await source.arrayBuffer()) : asBytes(source);
    const list = asFiles(files);
    guardFiles(bytes, list, call.open);
    const engine = await this.#instance();
    try {
      return JSON.parse(list.length ? engine.inspectWithFiles(bytes, list, asJson(call)) : engine.inspect(bytes, asJson(call)));
    } catch (e) {
      rethrow(e);
    }
  }

  /** Node: `inspect` of a file; inputRoot (default: its directory) is /in,
   * and `request.open.resolveDependencies` reads the files it references. */
  async inspectFile(sourcePath, request = {}, { inputRoot } = {}) {
    const input = await fileInput(sourcePath, inputRoot);
    const engine = await this.#instance({ "/in": input.root });
    try {
      return JSON.parse(engine.inspectFile(input.path, asJson(request)));
    } catch (e) { rethrow(e); }
  }

  /**
   * Open a document with rosetta.open.v1 options in its
   * own instance. `files` as for `derive`.
   */
  async open(bytes, options = {}, files) {
    bytes = asBytes(bytes);
    const list = asFiles(files);
    guardFiles(bytes, list, options);
    const engine = await this.#instance();
    try {
      // A files argument, even an empty one, keeps a namespace that
      // addFiles() can extend.
      const withFiles = files != null;
      const doc = new RosettaDocument(
        withFiles
          ? engine.Document.openWithFiles(asBytes(bytes), list, asJson(options))
          : engine.Document.open(asBytes(bytes), asJson(options)),
        this.#memories.get(engine), options,
      );
      doc.canAddFiles = withFiles;
      return doc;
    } catch (e) {
      rethrow(e);
    }
  }

  /** Internal retained scene source capability. Browser workers use seekable
   * OPFS descriptors; no dependency byte lists cross the component ABI. */
  async _openSceneStore(store, path, options) {
    const config = store.instanceOptions();
    const engine = await this.#instance(config.sandbox?.preopens ?? config.browserFilesystem?.preopens ?? {}, config);
    try {
      return new RosettaDocument(engine.Document.openFile(store.sourcePath(path), asJson({ ...options, resolveDependencies: true, sourceImmutable: true })), this.#memories.get(engine), options);
    } catch (e) { rethrow(e); }
  }

  /** Node retained file input. The component sees inputRoot (default: source
   * directory) as /in; options.resolveDependencies enables dependency reads. */
  async openFile(sourcePath, options = {}, { inputRoot } = {}) {
    const input = await fileInput(sourcePath, inputRoot);
    const engine = await this.#instance({ "/in": input.root });
    try {
      return new RosettaDocument(engine.Document.openFile(input.path, asJson(options)), this.#memories.get(engine), options);
    } catch (e) { rethrow(e); }
  }

  /** Generate a stable editable plan; pass it to rfaBuild as options.plan. */
  async rfaPlan(source, options = {}) {
    const engine = await this.#instance();
    try { return JSON.parse(source?.files ? engine.rfaPlanFiles(source.entry, asFiles(source.files), asJson(options)) : engine.rfaPlan(asBytes(source), asJson(options))); }
    catch (e) { rethrow(e); }
  }

  /** Build bytes or {entry, files} natively; refusals carry canonical reports. */
  async rfaBuild(source, options = {}) {
    const engine = await this.#instance();
    let out;
    try {
      const config = asJson({ ...options, ...(options.seed === undefined ? {} : { seed: Array.from(asBytes(options.seed)) }), ...(options.revit2024Schemas === undefined ? {} : { revit2024Schemas: Array.from(asBytes(options.revit2024Schemas)) }) });
      out = source?.files ? engine.rfaBuildFiles(source.entry, asFiles(source.files), config) : engine.rfaBuild(asBytes(source), config);
    }
    catch (e) { rethrow(e); }
    const reportBytes = out.reportBytes;
    const report = JSON.parse(new TextDecoder().decode(reportBytes));
    if (report.error) {
      const e = new RosettaError({ schema: "rosetta.error.v1", code: report.error.code, message: report.message, detail: report.validationErrors ? { ...report.error, validationErrors: report.validationErrors } : report.error });
      e.report = report;
      e.reportBytes = reportBytes;
      throw e;
    }
    return { bytes: out.bytes, report, reportBytes };
  }

  /** Build a deterministic rosetta.rfa-organized.v1 plan from an rfa-scene package. */
  async organizeRfa(target, options = {}) {
    const sceneJson = typeof target?.sceneJson === "string" ? new TextEncoder().encode(target.sceneJson) : asBytes(target?.sceneJson);
    const engine = await this.#instance();
    try { return JSON.parse(engine.organizeRfa(sceneJson, asBytes(target?.buffers), asJson(options))); }
    catch (e) { rethrow(e); }
  }

  /**
   * Open an rfabuild reproduction session (rosetta.rfabuild.session.v1) in its own instance.
   * `target`: an rfa-scene.v1 package `{sceneJson: Uint8Array|string, buffers: Uint8Array}`.
   * `options`: `{name?, requirements?, session?}`; `session` resumes an exported session.
   */
  async openRfaSession(target, options = {}) {
    const sceneJson = typeof target?.sceneJson === "string" ? new TextEncoder().encode(target.sceneJson) : asBytes(target?.sceneJson);
    const engine = await this.#instance();
    try {
      return new RfaSession(engine.RfaSession.open(sceneJson, asBytes(target?.buffers), asJson(options)));
    } catch (e) { rethrow(e); }
  }

  /** Open a dependency-resolved scene. Browser calls use a dedicated worker. */
  async openScene(source, options = {}) {
    const { openScene } = await import("./scene.js");
    return openScene(source, { wasmUrl: this.#wasmUrl, ...options, rosetta: this });
  }
}

export class RosettaDocument {
  #doc;
  #memoryBytes;
  #streams = new Set();
  #editors = new Set();
  #largeOutputs;

  constructor(doc, memoryBytes = () => 0, options = {}) {
    if (typeof options === "string") { try { options = JSON.parse(options); } catch { options = {}; } }
    this.#largeOutputs = options?.limits?.maxOutputBytes > 2 ** 28;
    this.#doc = doc;
    this.#memoryBytes = memoryBytes;
  }

  #call(f) {
    if (!this.#doc) throw new Error("document is closed");
    try {
      return f(this.#doc);
    } catch (e) {
      if (!failureOf(e)) this.close(); // a trap leaves the instance unusable
      rethrow(e);
    }
  }

  /** Opened with files: addFiles() can extend them. */
  canAddFiles = false;
  /** Adds files (as for open) to a document opened with files and composes
   * it again; only these files cross into the component. A path already
   * given is refused. On failure the document is closed. */
  addFiles(files) {
    const list = asFiles(files);
    if (!list.length) return;
    try { this.#call((d) => d.addFiles(list)); }
    catch (e) { this.close(); throw e; }
  }

  /** `{format, family, sourceSha256, name}`. */
  describe() {
    return this.#call((d) => JSON.parse(d.describe()));
  }
  /** rosetta.metadata.v1. `request`: `{tier: "quick" | "full"}` or the tier as a string. */
  metadata(request = {}) {
    const r = typeof request === "string" ? { tier: request } : request;
    return this.#call((d) => JSON.parse(d.metadata(asJson(r))));
  }
  /** `{mime, bytes, report}` (rosetta.image-report.v1); 512 px WebP by default. */
  thumbnail(request = {}) {
    return this.#call((d) => blob(d.thumbnail(asJson(request))));
  }
  /** As thumbnail, 2048 px by default. */
  preview(request = {}) {
    return this.#call((d) => blob(d.preview(asJson(request))));
  }
  /** rosetta.text.v1 (`.text` is the embedding text). */
  embeddingText(request = {}) {
    return this.#call((d) => JSON.parse(d.embeddingText(asJson(request))));
  }
  /** `{mime, bytes, report}` (rosetta.file-report.v1). `request`: `{target}` or the target as a string. */
  convert(request) {
    const r = typeof request === "string" ? { target: request } : request;
    return this.#call((d) => {
      if (!this.#largeOutputs || !d.convertBuffer) return blob(d.convert(asJson(r)));
      const transfer = d.convertBuffer(asJson(r));
      try {
        const { mime, bytes: length, report } = JSON.parse(transfer.describe());
        const bytes = new Uint8Array(length);
        for (let offset = 0; offset < length; offset += 8 * 2 ** 20) {
          const part = transfer.read(BigInt(offset), Math.min(8 * 2 ** 20, length - offset));
          bytes.set(part, offset);
        }
        return { mime, bytes, report };
      } finally { transfer[Symbol.dispose]?.(); }
    });
  }
  /**
   * rosetta.prims.v1: one page of composed USD prims with their authored
   * properties, e.g. `{root: "/Project", where: {attributePrefix: ["olsyn:"]}}`.
   * Pass `nextPage.after` back as `page.after` for the next page.
   */
  prims(request = {}) {
    return this.#call((d) => JSON.parse(d.prims(asJson(request))));
  }
  /**
   * rosetta.inspect.v1 of this document: `{sections?, page?: {sectionId,
   * size, after}, pageSize?}`. Pass a section's `nextPage.after` back as
   * `page.after` (with its `sectionId`) for its next page.
   */
  inspect(request = {}) {
    return this.#call((d) => JSON.parse(d.inspect(asJson(request))));
  }
  /** Evaluate a USD camera at a time code: {path, time | frame, interpolation?}. */
  cameraFrame(request) {
    return this.#call((d) => JSON.parse(d.cameraFrame(asJson(request))));
  }
  /** Every page of `prims(request)`, concatenated. */
  allPrims(request = {}) {
    const out = [];
    let r = request;
    for (;;) {
      const page = this.prims(r);
      out.push(...page.prims);
      if (!page.nextPage) return out;
      r = { ...r, page: { ...(r.page ?? {}), after: page.nextPage.after } };
    }
  }
  /** Start a separate sparse USD opinion layer. */
  edit() {
    const raw = this.#call((d) => d.edit());
    const editor = new RosettaEditor(raw, () => this.#editors.delete(editor), () => this.close());
    this.#editors.add(editor);
    return editor;
  }
  /** Pull bounded scene chunks directly from this document. */
  sceneStream(request = {}) {
    const raw = this.#call((d) => d.sceneStream(asJson(request)));
    const stream = new RosettaSceneStream(raw, () => this.#streams.delete(stream), request?.maxChunkBytes ?? 262144);
    this.#streams.add(stream);
    return stream;
  }
  /** Current allocated wasm linear memory (not an estimate of live allocations). */
  memoryUsage() {
    return { wasmMemoryBytes: this.#doc ? this.#memoryBytes() : 0 };
  }
  /** Release the document and its instance's memory. */
  close() {
    for (const editor of this.#editors) editor.close();
    for (const stream of this.#streams) stream.dispose();
    const d = this.#doc;
    this.#doc = null;
    this.#memoryBytes = () => 0;
    try {
      d?.[Symbol.dispose]?.();
    } catch {
      // the instance may already have trapped
    }
  }
  [Symbol.dispose]() {
    this.close();
  }
}

/** Low-level retained WIT scene-stream. Keep it alive while requesting textures. */
export class RosettaSceneStream {
  #stream;
  #onDispose;
  #maxChunkBytes;
  constructor(stream, onDispose = () => {}, maxChunkBytes = 262144) {
    this.#stream = stream;
    this.#onDispose = onDispose;
    this.#maxChunkBytes = maxChunkBytes;
  }
  #call(fn) {
    if (!this.#stream) throw new Error("scene stream is disposed");
    try { return fn(this.#stream); } catch (e) { rethrow(e); }
  }
  nextChunk(profile) {
    const start = profile ? performance.now() : 0;
    const chunk = this.#call((s) => s.nextChunk());
    const lifted = profile ? performance.now() : 0;
    const result = chunk == null ? null : unpackSceneChunk(chunk);
    if (profile) {
      profile.componentMs += lifted - start;
      profile.unpackMs += performance.now() - lifted;
    }
    return result;
  }
  texture(id, offset = 0, length = this.#maxChunkBytes) {
    return this.#call((s) => blob(s.texture(String(id), BigInt(offset), length)));
  }
  cancel() {
    if (this.#stream) this.#call((s) => s.cancel());
  }
  dispose() {
    const stream = this.#stream;
    this.#stream = null;
    try { stream?.[Symbol.dispose]?.(); } catch { /* a trapped instance may already be unusable */ }
    finally { this.#onDispose(); this.#onDispose = () => {}; }
  }
  *[Symbol.iterator]() {
    for (;;) { const chunk = this.nextChunk(); if (!chunk) return; yield chunk; }
  }
  [Symbol.dispose]() { this.dispose(); }
}

export { openScene, Scene } from "./scene.js";

/** An anonymous USD edit layer. apply() is atomic; layer() only returns bytes. */
/**
 * The rfabuild reproduction session: the same API for agents and people. Every method takes and returns plain
 * JSON values; failures throw RosettaError whose `error` is rosetta.error.v1 (`path`: a JSON pointer into ops,
 * `revision`: the current revision). Preview mesh ids are ops.v1 op ids; target parts are `parts/<i>`.
 */
export class RfaSession {
  #raw;
  constructor(raw) { this.#raw = raw; }
  #call(method, args) {
    if (!this.#raw) throw new Error("session is closed");
    try { return JSON.parse(this.#raw.call(method, asJson(args))); } catch (e) { rethrow(e); }
  }
  /** Internal (cross-host identity gates): the core's raw JSON result string for `method`. */
  _callRaw(method, argsJson) {
    if (!this.#raw) throw new Error("session is closed");
    try { return this.#raw.call(method, argsJson); } catch (e) { rethrow(e); }
  }
  inspect(args = {}) { return this.#call("inspect", args); }
  ops() { return this.#call("ops", {}); }
  /** `{baseRevision, patch (RFC 6902 against the ops document), author: {kind: "agent"|"human", id}, note?, at?}` */
  apply(args) { return this.#call("apply", args); }
  undo(args = {}) { return this.#call("undo", args); }
  redo(args = {}) { return this.#call("redo", args); }
  history() { return this.#call("history", {}); }
  diff(args = {}) { return this.#call("diff", args); }
  /** `{revision?, type?, target?: true to include target part meshes}` → meshes per op id + per-op errors (feet). */
  preview(args = {}) { return this.#call("preview", args); }
  /** `{revision?, type?, samples?, heatmap?}` → rosetta.fit.v1 + heatmap {built, target} per id (metres). */
  fit(args = {}) { return this.#call("fit", args); }
  render(args = {}) { return this.#call("render", args); }
  plan(args = {}) { return this.#call("plan", args); }
  build(args = {}) { return this.#call("build", args); }
  export() { return this.#call("export", {}); }
  close() {
    const raw = this.#raw; this.#raw = null;
    try { raw?.[Symbol.dispose]?.(); } catch { /* A trapped instance may reject disposal. */ }
  }
  [Symbol.dispose]() { this.close(); }
}

export class RosettaEditor {
  #raw;
  #onClose;
  #onTrap;
  constructor(raw, onClose = () => {}, onTrap = () => {}) { this.#raw = raw; this.#onClose = onClose; this.#onTrap = onTrap; }
  #call(fn) {
    if (!this.#raw) throw new Error("editor is closed");
    try { return fn(this.#raw); } catch (e) { if (!failureOf(e)) this.#onTrap(); rethrow(e); }
  }
  apply(ops) { return this.#call((e) => JSON.parse(e.apply(asJson(ops)))); }
  layer() { return this.#call((e) => e.layer()); }
  close() {
    const raw = this.#raw; this.#raw = null;
    try { raw?.[Symbol.dispose]?.(); } catch { /* A trapped instance may reject disposal. */ } finally { this.#onClose(); }
  }
  [Symbol.dispose]() { this.close(); }
}
