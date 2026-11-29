// Renderer-independent retained scene. Sources and dependencies remain inside
// one dedicated browser worker; every pull transfers a bounded chunk.
import { Rosetta, RosettaError } from "./index.js";
import { redirectSceneUrl, resolveSceneFiles, resolverConcurrency, assetFetchUrl, decodeRootUrl } from "./scene-resolve.js";

const isNode = typeof process !== "undefined" && !!process.versions?.node;
const requestKeys = ["maxChunkBytes", "quantize", "includeAttributes", "allowPartial", "detail"];
export const cancelled = () => new RosettaError({ schema: "rosetta.error.v1", code: "cancelled", message: "scene operation cancelled" });
const asBytes = (value) => value instanceof Uint8Array ? value : new Uint8Array(value);
const hasScheme = (path) => /^[A-Za-z][A-Za-z0-9+.-]*:/.test(path);
const requestOf = (options) => ({ ...Object.fromEntries(requestKeys.filter((k) => options[k] !== undefined).map((k) => [k, options[k]])), ...options.request });
function yieldBetweenPulls() {
  if (isNode) return new Promise((resolve) => setImmediate(resolve));
  // A dedicated worker receives each pull in a separate message task.
  if (typeof document === "undefined") return Promise.resolve();
  if (globalThis.scheduler?.yield) return globalThis.scheduler.yield();
  return new Promise((resolve) => setTimeout(resolve, 0));
}

function openOptions(options, declined) {
  const hostKeys = new Set(["open", "request", "files", "resolve", "signal", "onProgress", "wasmUrl", "workerUrl", "worker", "rosetta", "profile", "resolveConcurrency", "sourceStoreKey", "sourceResolver", "_rootUrl", "_fileRoot", "_omittedInstancers", "_retainedSceneSources", ...requestKeys]);
  return { ...Object.fromEntries(Object.entries(options).filter(([key]) => !hostKeys.has(key))), ...options.open,
    ...(declined?.size ? { declinedUrls: [...declined].sort() } : {}) };
}

function missingPaths(value, textures = true) {
  const detail = value instanceof RosettaError ? value.error.detail : value?.usd?.coverage;
  // A static (uncomposed) layer has no coverage; its unsupplied sidecar
  // textures are listed on the usd section instead.
  const staticTextures = !textures || value instanceof RosettaError ? [] : value?.usd?.missingTextures ?? [];
  if (!detail) return [...new Set(staticTextures.filter((p) => typeof p === "string" && p.length))].sort();
  return [...new Set([
    ...staticTextures,
    // A reference that climbs out of the source's directory / namespace is
    // never read, so its host resolver is not asked for it.
    ...(detail.missing ?? []).filter((m) => typeof m === "string" || (m.reason !== "outside_root" && (textures || m.kind !== "texture"))).map((m) => typeof m === "string" ? m : m.url ?? m.resolved),
    ...(textures ? detail.missingTextures ?? [] : []),
    ...(value instanceof RosettaError && value.code === "source.incomplete" && detail.path ? [detail.path] : []),
  ].filter((p) => typeof p === "string" && p.length))].sort();
}

const IMAGE = /\.(png|jpe?g|webp|ktx2|exr|hdr|tga|bmp|tiff?|gif)$/i;
/** Textures degrade, never refuse: when an open fails on a byte or memory
 * budget while sidecar images are supplied, withhold the largest of them
 * (they stay in `attempted`, so they are not requested again) and reopen.
 * Withholds at least the reported overshoot (requested - limit); without
 * numbers, half the remaining image bytes per round. Returns false when no
 * supplied image is left to withhold, so the caller rethrows: geometry alone
 * exceeding a budget still refuses, exactly as before textures were fetched. */
export function withholdTextures(error, files, withheld) {
  if (!(error instanceof RosettaError) || error.code !== "limit.exceeded") return false;
  const images = [...files].filter(([path]) => IMAGE.test(path.split(/[?#]/)[0])).map(([path, bytes]) => ({ path, bytes: bytes.byteLength }))
    .sort((a, b) => b.bytes - a.bytes || (a.path < b.path ? -1 : 1));
  if (!images.length) return false;
  const detail = error.error?.detail ?? {};
  const requested = detail.requested, limit = Number.isFinite(detail.maximum) ? detail.maximum : detail.limit;
  const total = images.reduce((n, i) => n + i.bytes, 0);
  const target = Number.isFinite(requested) && Number.isFinite(limit) && requested > limit ? requested - limit : Math.ceil(total / 2);
  let freed = 0;
  for (const image of images) {
    if (freed >= target) break;
    files.delete(image.path);
    freed += image.bytes;
    withheld.push({ path: image.path, bytes: image.bytes, reason: error.error?.backendCode ?? error.code,
      ...(Number.isFinite(requested) ? { requested } : {}), ...(Number.isFinite(limit) ? { limit } : {}) });
  }
  return true;
}
/** The component's `usd.budget_source_bytes` refusal, raised host-side. */
function refuseSourceBytes(source, files, limits) {
  const maximum = limits?.maxSourceBytes ?? 2 ** 30;
  if (!Number.isInteger(maximum) || maximum < 0) return;
  let requested = source?.byteLength ?? 0;
  for (const bytes of files.values()) requested += bytes?.byteLength ?? bytes?.size ?? 0;
  if (requested > maximum) throw new RosettaError({
    schema: "rosetta.error.v1", code: "limit.exceeded", backendCode: "usd.budget_source_bytes",
    message: `source and files are ${requested} bytes; maxSourceBytes is ${maximum}`,
    detail: { limit: "maxSourceBytes", requested, maximum },
  });
}
/** `material.texture_withheld` diagnostics for a summary chunk (host-side; not in the chunk's json). */
export function withheldDiagnostics(withheld) {
  return withheld.map((w) => ({ code: "material.texture_withheld", severity: "warning", path: w.path,
    message: `texture withheld to fit ${w.reason}: ${w.bytes} bytes${w.limit !== undefined ? ` (requested ${w.requested} > limit ${w.limit})` : ""}`, bytes: w.bytes, reason: w.reason }));
}

/** Apply host-side summary additions (withheld textures) to an unpacked chunk. */
export function mergeHostFields(chunk, host) {
  if (!host) return chunk;
  chunk.diagnostics = [...(chunk.diagnostics ?? []), ...(host.diagnostics ?? [])];
  if (host.withheldTextures?.length) { chunk.withheldTextures = host.withheldTextures; chunk.complete = false; }
  // Layers the stream could not draw (not supplied or unreadable), as the
  // document reports them: {authored, resolved, reason, ...}.
  if (host.missingLayers?.length) { chunk.missingLayers = host.missingLayers; chunk.complete = false; }
  return chunk;
}

/** Resolve composition dependencies, then run an operation on the retained
 * document. Used to compare conversion and streaming with the same resolver.
 * The caller owns `document.close()`. No scene stream is constructed here. */
export async function resolveDependencies(rosetta, bytes, options = {}, operation = (doc) => doc.metadata("quick")) {
  const files = new Map(options.files instanceof Map ? options.files : Object.entries(options.files ?? {}));
  const declined = new Set(options.open?.declinedUrls ?? options.declinedUrls ?? []);
  const attempted = new Set(declined);
  const concurrency = resolverConcurrency(options.resolveConcurrency);
  const withheld = [];
  const resolve = async (paths) => {
    const before = declined.size;
    const supplied = await resolveSceneFiles(paths, {
      files, attempted, resolve: options.resolve, concurrency,
      check: () => { if (options.signal?.aborted) throw cancelled(); },
      onDependency: (path) => options.onProgress?.({ phase: "dependency", path, chunks: 0, bytes: 0, wasmMemoryBytes: 0 }),
      onDeclined: (path) => { if (hasScheme(path)) declined.add(path); },
    });
    return supplied || declined.size !== before;
  };
  for (;;) {
    if (options.signal?.aborted) throw cancelled();
    let document;
    try {
      document = await rosetta.open(bytes, openOptions(options, declined), files);
      if (await resolve(missingPaths(document.metadata("quick")))) { document.close(); continue; }
      const result = await operation(document);
      return { document, result, files, withheld };
    } catch (error) {
      document?.close();
      if (options.signal?.aborted) throw cancelled();
      if (error instanceof RosettaError && error.code === "source.incomplete" && await resolve(missingPaths(error))) continue;
      if (withholdTextures(error, files, withheld)) continue;
      throw error;
    }
  }
}

// The head of a lazily mounted root: format detection.
const ROOT_HEAD_BYTES = 256 * 1024;

/** A whole response body within maxSourceBytes: refused from Content-Length
 * before reading, or, without one, as soon as the bytes read pass the
 * budget; never a silent whole download past it. A network failure is a
 * RosettaError, not a bare TypeError. */
async function wholeBody(response, url, options, failed) {
  const limit = (options.open?.limits ?? options.limits)?.maxSourceBytes;
  const tooLarge = (requested, read) => new RosettaError({ schema: "rosetta.error.v1", code: "limit.exceeded", backendCode: "rosetta.source_too_large",
    message: read ? `source exceeds maxSourceBytes (${limit}) after ${requested} bytes; the server sent no Content-Length` : `source is ${requested} bytes; maxSourceBytes is ${limit}`,
    detail: { limit: "maxSourceBytes", requested, maximum: limit, url: url.href } });
  const length = Number(response.headers.get("Content-Length") ?? NaN);
  if (limit !== undefined && Number.isFinite(length) && length > limit) {
    try { await response.body?.cancel(); } catch {}
    throw tooLarge(length, false);
  }
  try {
    if (limit === undefined || Number.isFinite(length) || !response.body) return new Uint8Array(await response.arrayBuffer());
    const reader = response.body.getReader(), parts = [];
    let total = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      total += value.length;
      if (total > limit) { try { await reader.cancel(); } catch {} throw tooLarge(total, true); }
      parts.push(value);
    }
    const bytes = new Uint8Array(total);
    let at = 0;
    for (const part of parts) { bytes.set(part, at); at += part.length; }
    return bytes;
  } catch (error) {
    if (error instanceof RosettaError) throw error;
    throw failed(error);
  }
}

async function sourceBytes(source, options) {
  if (typeof source === "string" || source instanceof URL) {
    const url = new URL(source, globalThis.location?.href);
    const aliases = options.open?.urlHosts ?? options.open?.hostAliases ?? options.urlHosts ?? options.hostAliases;
    const fileBase = isNode && url.protocol === "file:" ? new URL(".", url) : undefined;
    if (!options.name && !options.open?.name) options.name = url.protocol === "file:" ? decodeURIComponent(url.pathname.split("/").pop()) : url.href;
    // A Node file: root with the default resolver (and no host aliases) can be
    // read in place: its directory is the component's input root.
    if (isNode && url.protocol === "file:" && !options.resolve && !aliases) options._fileRoot = url;
    if (!options.resolve) options.resolve = async (path) => {
      if (isNode && url.protocol === "file:") {
        const { readFile } = await import("node:fs/promises");
        // Dependencies are decoded logical identifiers, including file URLs.
        const mapped = redirectSceneUrl(path, aliases, fileBase);
        const dependency = new URL(mapped !== path && mapped.startsWith("file:")
          ? mapped : assetFetchUrl(mapped), url);
        if (dependency.protocol !== "file:" || !dependency.pathname.startsWith(new URL(".", url).pathname)) return null;
        try { return new Uint8Array(await readFile(dependency)); }
        catch (error) { if (error.code === "ENOENT") return null; throw error; }
      }
      const dependency = hasScheme(path)
        ? assetFetchUrl(redirectSceneUrl(path, aliases))
        : new URL(assetFetchUrl(path), url).href;
      const response = await fetch(dependency, { signal: options.signal });
      if (response.status === 404) return null;
      if (!response.ok) throw new Error(`dependency HTTP ${response.status}: ${path}`);
      return new Uint8Array(await response.arrayBuffer());
    };
    if (isNode && url.protocol === "file:") {
      const { readFile } = await import("node:fs/promises");
      return new Uint8Array(await readFile(url));
    }
    const target = redirectSceneUrl(url.href, aliases);
    const failed = error => {
      if (options.signal?.aborted) return error;
      return new RosettaError({ schema: "rosetta.error.v1", code: "source.unavailable", backendCode: "host.fetch_failed", message: `scene fetch failed: ${error?.message ?? error}`, detail: { url: url.href } });
    };
    // A lazy (sourceResolver) root is mounted as a range source later: only
    // its head is fetched here, for detection.
    if (options.sourceResolver && /^https?:$/.test(url.protocol)) {
      let head;
      try { head = await fetch(target, { signal: options.signal, headers: { Range: `bytes=0-${ROOT_HEAD_BYTES - 1}` } }); }
      catch (error) { throw failed(error); }
      if (head.status === 206) {
        options._rootUrl = target;
        try { return new Uint8Array(await head.arrayBuffer()); }
        catch (error) { throw failed(error); }
      }
      if (!head.ok) throw new Error(`scene HTTP ${head.status}: ${url}`);
      // No Range support: the whole root, within the source budget.
      return wholeBody(head, url, options, failed);
    }
    let response;
    try { response = await fetch(target, { signal: options.signal }); }
    catch (error) { throw failed(error); }
    if (!response.ok) throw new Error(`scene HTTP ${response.status}: ${url}`);
    return wholeBody(response, url, options, failed);
  }
  if (typeof Blob !== "undefined" && source instanceof Blob) {
    options.name ??= source.name;
    return new Uint8Array(await source.arrayBuffer());
  }
  return asBytes(source);
}

/** `openScene(bytes | url, { resolve })`; browsers always use a worker by default. */
export async function openScene(source, options = {}) {
  options = { ...options };
  resolverConcurrency(options.resolveConcurrency);
  if (options.signal?.aborted) throw cancelled();
  if (!isNode && options.worker !== false) {
    const { openWorkerScene } = await import("./scene-worker-client.js");
    return openWorkerScene(source, options);
  }
  return openLocalScene(source, options);
}

/** Internal worker entry; also used by Node, where calls run in process. */
// The many-small-layers fallback (Scene #passDone): 8 consecutive passes that
// each resolved a single file, under 32 MiB in all. A large first view
// resolves several files per pass (46ms-L01: 4, 7, 3, 1, 4 files; 1.1 GiB by
// the third) and a small stage (the 7-layer kitchenette fixture) finishes
// first, so both stay progressive and keep deferred textures. Pinned by
// test/scene-many-layers.mjs and test/scene-progressive.mjs.
const MANY_LAYER_PASSES = 8;
/** Complete-projection budgets a progressive open does not have. */
const PROJECTION_BUDGET = /^usd\.budget_(projection_memory_bytes|projection_bytes|points|faces|corners)$/;
const MANY_LAYER_BYTES = 32 * 2 ** 20;

export async function openLocalScene(source, options = {}) {
  options = { ...options };
  resolverConcurrency(options.resolveConcurrency);
  let bytes;
  try { bytes = await sourceBytes(source, options); }
  catch (error) { if (options.signal?.aborted) throw cancelled(); throw error; }
  const rosetta = options.rosetta ?? await Rosetta.load(options.wasmUrl);
  // Explicit partial-view source budgets opt into bounded USD composition.
  // Low-level document opens and ordinary complete streams keep their ordering.
  const usd = /^(?:usd[acz]?)$/i.test(options.open?.format ?? options.format ?? "") ||
    /\.(?:usd[acz]?)(?:[?#].*)?$/i.test(options.open?.name ?? options.name ?? "") ||
    new TextDecoder().decode(bytes.subarray(0, 8)).startsWith("PXR-USDC") ||
    new TextDecoder().decode(bytes.subarray(0, 5)) === "#usda";
  if (usd && options.deferTextures === undefined && options.open?.deferTextures === undefined) {
    options.open = { ...options.open, deferTextures: true };
  }
  const open = openOptions(options);
  // With a resolve() callback each progressive pass surfaces one missing
  // layer (composition stops at the first so a first view fetches only what
  // it needs), so a stage of N small referenced layers would take N full
  // reopens (Kitchen_set: 229 vs 4). An automatic upgrade therefore falls back
  // to complete composition on that pattern (Scene #passDone); large first
  // views (46ms) resolve big layers early and stay progressive.
  const automatic = usd && options.progressive === undefined && options.open?.progressive === undefined &&
      open.time == null && open.frame == null && !(open.subdivision?.level > 0) &&
      requestOf(options).allowPartial && (options.open?.limits ?? options.limits)?.maxSourceBytes !== undefined;
  if (automatic) options.open = { ...options.open, progressive: true };
  const scene = new Scene(rosetta, bytes, options, automatic);
  try { await scene._prepare(); return scene; }
  catch (error) {
    scene.dispose();
    if (options.signal?.aborted) throw cancelled();
    // Profiles that require complete projection (for example PointInstancer)
    // retain their existing implementation. Explicit progressive requests keep
    // the precise refusal, and missing/corrupt data never takes this fallback.
    if (automatic && error instanceof RosettaError && error.error.backendCode === "usd.progressive_profile") {
      try {
        return await openLocalScene(bytes, { ...options, progressive: false, open: { ...options.open, progressive: false } });
      } catch (eager) {
        // The complete projection (which can place PointInstancers) does not fit:
        // a progressive first view without the instancers, never a refusal on
        // the estimate. Reported in the summary (usd.point_instancer_omitted).
        // Also when the "complete" reopen is progressive anyway (working-set and
        // lazy sourceResolver opens always are) and refuses the same profile.
        const budget = eager instanceof RosettaError && eager.code === "limit.exceeded" && PROJECTION_BUDGET.test(eager.error?.backendCode ?? "");
        const profile = eager instanceof RosettaError && eager.error?.backendCode === "usd.progressive_profile";
        if (!(requestOf(options).allowPartial && (budget || profile))) throw eager;
        return openLocalScene(bytes, { ...options, progressive: true, open: { ...options.open, progressive: true, omitPointInstancers: true },
          _omittedInstancers: { first: error.message, budget: eager.error.backendCode } });
      }
    }
    throw error;
  }
}

export class Scene {
  #rosetta;
  #bytes;
  #options;
  #files;
  #attempted = new Set();
  #declined;
  #doc = null;
  #raw = null;
  #disposed = false;
  #cancelled = false;
  #streaming = false;
  #consumed = false;
  #paths = new Set();
  #abort;
  #profile;
  #chunks = 0;
  #transferredBytes = 0;
  #store = null;
  #storeOwners = null;
  #storePath;
  #lazyTextures = new Map();
  /** In-flight or finished store puts of deferred texture sources, by uri. */
  #texturePuts = new Map();
  /** Tail of the serialized texture reads (see #readTexture). */
  #textureReads = Promise.resolve();
  /** In-flight resolve() calls for deferred texture sources, by uri. */
  #textureFetches = new Map();
  #componentSourceBytes = 0;
  /** Layers the composed document reports missing (coverage.missing), for the summary. */
  #missingLayers = [];
  /** The lazy URL resolver (a sourceResolver spec or function). */
  #lazyResolver = null;
  /** Files resolved since the document was last opened or extended. */
  #added = new Map();
  #openedDeclined = 0;
  #priorReadBytes = 0;
  #automaticProgressive;
  /** Set while the many-small-layers fallback has turned progressive off. */
  #progressiveFallback = false;
  /** Resolve passes and bytes resolved, for the many-small-layers fallback. */
  #singleFilePasses = 0;
  #passFiles = 0;
  #resolvedBytes = 0;
  #withheld = [];

  constructor(rosetta, bytes, options, automaticProgressive = false) {
    this.#profile = options.profile ? { componentMs: 0, unpackMs: 0 } : undefined;
    this.#rosetta = rosetta;
    this.#bytes = bytes;
    this.#options = options;
    this.#automaticProgressive = automaticProgressive;
    this.#declined = new Set(options.open?.declinedUrls ?? options.declinedUrls ?? []);
    this.#attempted = new Set(this.#declined);
    this.#files = new Map(options.files instanceof Map ? options.files : Object.entries(options.files ?? {}));
    if (options._retainedSceneSources) {
      const retained = options._retainedSceneSources;
      this.#storeOwners = retained.owners;
      this.#store = retained.owners.store;
      this.#storeOwners.count++;
      this.#storePath = retained.path;
      this.#lazyResolver = retained.resolver;
    }
    this.#abort = () => this.cancel();
    options.signal?.addEventListener("abort", this.#abort, { once: true });
  }
  #check() {
    if (this.#cancelled || this.#options.signal?.aborted) throw cancelled();
    if (this.#disposed) throw new Error("scene is disposed");
  }
  #progress(phase, extra = {}) {
    this.#options.onProgress?.({ phase, chunks: this.#chunks, bytes: this.#transferredBytes, ...this.memoryUsage(), ...extra });
  }
  async #resolve(paths) {
    // Files under a read-only input root are already there (budget-deferred
    // layers are reported again): only the rest needs supplying.
    if (this.#store) paths = paths.filter((path) => !this.#store.has(path));
    if (this.#store?.readOnly && paths.length) {
      // Not under the input root (e.g. an authored file:// URL elsewhere):
      // continue with a private copy namespace, as for any other source.
      // The open document keeps reading the root's directory until the loop
      // closes it (disposing a read-only root removes nothing).
      const { createSceneSourceStore } = await import("./scene-source-store.js");
      this.#releaseStore();
      this.#store = await createSceneSourceStore({ storageKey: this.#options.sourceStoreKey, readBytes: 1 << 20 });
      await this.#store.put(this.#storePath, this.#bytes);
    }
    const before = this.#declined.size;
    const known = new Set(this.#files.keys());
    const supplied = await resolveSceneFiles(paths, {
      files: this.#files, attempted: this.#attempted,
      resolve: this.#options.resolve && (async path => {
        const value = await this.#options.resolve(path, this.#store?.storageKey ? { sourceStoreKey: this.#store.storageKey } : undefined);
        if (value != null) this.#passFiles++;
        this.#resolvedBytes += value?.byteLength ?? value?.length ?? value?.size ?? 0;
        return value;
      }),
      concurrency: this.#options.resolveConcurrency, check: () => this.#check(),
      onDependency: (path) => this.#progress("dependency", { path }),
      onDeclined: (path) => { if (hasScheme(path)) this.#declined.add(path); },
      accept: this.#store ? (path, bytes) => this.#store.put(path, bytes) : undefined,
    });
    for (const [path, bytes] of this.#files) if (!known.has(path) && bytes != null) this.#added.set(path, bytes);
    return supplied || this.#declined.size !== before;
  }
  #releaseStore() {
    if (this.#storeOwners) {
      if (--this.#storeOwners.count === 0) this.#storeOwners.store.dispose();
      this.#storeOwners = null;
    } else this.#store?.dispose();
    this.#store = null;
  }
  async _prepare() {
    const lazy = this.#options.sourceResolver;
    if (lazy && (isNode || typeof document !== "undefined")) throw new TypeError("sourceResolver mounts files in the scene worker's filesystem; use the worker (or a dedicated worker) in a browser");
    if ((openOptions(this.#options).progressive || openOptions(this.#options).deferTextures || openOptions(this.#options).budgetModel === "workingSet" || lazy) && !this.#store && (isNode || typeof document === "undefined")) {
      const { createSceneSourceStore } = await import("./scene-source-store.js");
      const fileRoot = !lazy && !this.#files.size && !this.#options.open?.sourcePath && !this.#options.sourcePath ? this.#options._fileRoot : undefined;
      if (fileRoot) {
        // Dependencies under the root's directory are read in place by the
        // component, in one open: no copies and no resolve passes (each pass
        // reopens the stage and reads every layer again).
        const { fileURLToPath } = await import("node:url");
        const { dirname, basename } = await import("node:path");
        const file = fileURLToPath(fileRoot);
        this.#store = await createSceneSourceStore({ inputRoot: dirname(file) });
        this.#storePath = basename(file);
      } else this.#store = await createSceneSourceStore({ storageKey: this.#options.sourceStoreKey, readBytes: 1 << 20 });
      if (this.#store.storageKey) this.#progress("source-storage", { storageKey: this.#store.storageKey });
      if (!this.#store.readOnly) this.#storePath = this.#options.open?.sourcePath ?? this.#options.sourcePath ?? this.#options.open?.name ?? this.#options.name ?? "model.usd";
      if (!this.#store.readOnly && hasScheme(this.#storePath)) this.#storePath = decodeRootUrl(this.#storePath);
      if (!this.#store.readOnly && !this.#options.open?.sourcePath && !this.#options.sourcePath && hasScheme(this.#storePath) && /[?#]/.test(this.#storePath)) {
        // Keep the authored URL in options.name for anchoring. A root with an
        // access token needs only an opaque private storage filename.
        const extension = new URL(this.#storePath).pathname.match(/\.usd[acz]?$/i)?.[0] ?? ".usd";
        this.#storePath = `__rosetta_source${extension}`;
      }
      if (lazy) {
        // Dependencies mount on first read, in the one open below: no
        // resolve passes for files the resolver can reach. A layer it cannot
        // reach is final at once, so allowPartial composes past it.
        if (requestOf(this.#options).allowPartial) this.#options = { ...this.#options, open: { ...this.#options.open, missingLayersFinal: true } };
        const { urlResolver } = await import("./byte-sources.js");
        // HTTP blocks spool to OPFS by default, so a source read many times
        // (a Revit catalog walk) is downloaded once and kept out of memory.
        const spool = typeof lazy === "object" && lazy.spool !== false ? await this.#store.spool() : null;
        this.#lazyResolver = typeof lazy === "function" ? lazy : urlResolver({ ...lazy, spool: spool ?? undefined });
        await this.#store.mountResolver(this.#lazyResolver);
      }
      const rootUrl = this.#options._rootUrl;
      if (rootUrl) {
        // The root reads in ranges like its dependencies (spooled); the
        // resolver's headers and credentials go only to its own origin.
        const { httpRangeSource } = await import("./byte-sources.js");
        const same = typeof lazy === "object" && this.#lazyResolver?.origin === new URL(rootUrl).origin;
        await this.#store.mount(this.#storePath, httpRangeSource(rootUrl, {
          ...(same ? { headers: lazy.headers, credentials: lazy.credentials } : {}), spool: this.#lazyResolver?.spool,
          blockBytes: lazy?.blockBytes ?? 2 ** 20, cacheBytes: lazy?.cacheBytes ?? 32 * 2 ** 20,
        }));
      } else if (!this.#store.readOnly) await this.#store.put(this.#storePath, this.#bytes);
      for (const [path, bytes] of this.#files) {
        await this.#store.put(path, asBytes(bytes));
        this.#files.set(path, null);
      }
    }
    for (;;) {
      this.#check();
      this.#progress("opening");
      this.#raw = null;
      // Declined URLs are open options, so a new decline needs a full open.
      const declined = openOptions(this.#options, this.#declined).declinedUrls?.length ?? 0;
      // Working-set opens charge each open's reads, so they always reopen.
      const workingSet = openOptions(this.#options).budgetModel === "workingSet";
      const extend = !workingSet && !this.#store && this.#doc?.canAddFiles && this.#added.size > 0 && declined === this.#openedDeclined;
      if (!extend) {
        if (this.#doc && workingSet) {
          const metadata = this.#doc.metadata("quick");
          this.#priorReadBytes += metadata.usd?.readUsage?.sourceBytesRead ?? metadata.gltf?.readUsage?.bytesRead ?? 0;
        }
        this.#doc?.close();
        this.#doc = null;
      }
      try {
        const options = openOptions(this.#options, this.#declined);
        // Refuse an over-budget namespace before its bytes cross into the
        // component (the component's own check runs after the copy-in).
        if (!this.#store && options.budgetModel !== "workingSet") refuseSourceBytes(this.#bytes, this.#files, options.limits);
        if (extend) {
          // Only the newly resolved files cross into the component.
          try { this.#doc.addFiles(this.#added); }
          catch (error) { this.#doc = null; throw error; }
        } else {
          if (options.budgetModel === "workingSet") {
            options.limits = { ...options.limits, maxSourceBytes: Math.max(0, (options.limits?.maxSourceBytes ?? 2 ** 30) - this.#priorReadBytes) };
          }
          this.#doc = this.#store
            ? await this.#rosetta._openSceneStore(this.#store, this.#storePath, options)
            : await this.#rosetta.open(this.#bytes, options, this.#files);
          this.#openedDeclined = declined;
        }
        this.#added = new Map();
        this.#check();
        const metadata = this.#doc.metadata("quick");
        this.#componentSourceBytes = metadata?.usd?.coverage?.residentSourceBytes ?? 0;
        this.#missingLayers = metadata?.usd?.coverage?.missing ?? [];
        if (await this.#resolve(this.#namespaced(missingPaths(metadata, !openOptions(this.#options).deferTextures && !openOptions(this.#options).progressive)))) { this.#passDone(); continue; }
        // Resolve passes added nothing, yet layers are still missing: they are
        // final. A progressive open waits for missing layers, so with allowPartial
        // it reopens once composing past them (they stay in coverage.missing).
        if (openOptions(this.#options).progressive && requestOf(this.#options).allowPartial && !openOptions(this.#options).missingLayersFinal
            && (metadata?.usd?.coverage?.missing?.length ?? 0) > 0) {
          this.#options = { ...this.#options, open: { ...this.#options.open, missingLayersFinal: true } };
          continue;
        }
        this.#raw = this.#doc.sceneStream(requestOf(this.#options));
        this.#progress("ready");
        return;
      } catch (error) {
        this.#progress("opening");
        if (error instanceof RosettaError && error.code === "source.incomplete" && await this.#resolve(this.#namespaced(missingPaths(error, false)))) { this.#passDone(); continue; }
        // The many-small-layers fallback opened without progressive, and the
        // whole-stage projection does not fit: go back to progressive, which
        // admits meshes within the budget (moreAvailable). The layers already
        // fetched stay in the store, so no extra passes are needed.
        if (this.#progressiveFallback && error instanceof RosettaError && error.code === "limit.exceeded"
            && PROJECTION_BUDGET.test(error.error?.backendCode ?? "")) {
          this.#progressiveFallback = false;
          this.#options = { ...this.#options, open: { ...this.#options.open, progressive: true } };
          this.#progress("progressive-restored", { backendCode: error.error.backendCode });
          continue;
        }
        if (withholdTextures(error, this.#files, this.#withheld)) {
          // A host-side refusal leaves the document open: never extend it with a withheld file.
          for (const { path } of this.#withheld) this.#added.delete(path);
          this.#progress("dependency", { withheld: this.#withheld.length });
          continue;
        }
        throw error;
      }
    }
  }
  /** Store opens read files below the /in preopen. Complete (non-progressive)
   * composition reports dependency paths with that root; the resolver and
   * the store take them relative to the namespace, as progressive opens
   * report them. */
  #namespaced(paths) {
    return this.#store ? paths.map(p => p.startsWith("/in/") ? p.slice(4) : p) : paths;
  }
  /** An automatic progressive open that keeps resolving one small layer per
   * pass is a stage of many small layers, not a large first view: after
   * MANY_LAYER_PASSES consecutive single-file passes under MANY_LAYER_BYTES it
   * reopens once with complete composition, which asks for a whole level of
   * layers per pass.
   * Files already resolved stay where they are. Explicit progressive: true
   * never falls back. */
  #passDone() {
    this.#singleFilePasses = this.#passFiles <= 1 ? this.#singleFilePasses + 1 : 0;
    this.#passFiles = 0;
    if (!this.#automaticProgressive || this.#singleFilePasses < MANY_LAYER_PASSES || this.#resolvedBytes >= MANY_LAYER_BYTES) return;
    this.#automaticProgressive = false;
    this.#progressiveFallback = true;
    this.#options = { ...this.#options, open: { ...this.#options.open, progressive: false } };
    this.#progress("progressive-fallback", { passes: this.#singleFilePasses, resolvedBytes: this.#resolvedBytes });
  }
  /** One pull stream per scene; keep this scene alive for subsequent texture reads. */
  async *stream() {
    this.#check();
    if (this.#streaming || this.#consumed) throw new Error("scene stream has already been consumed; reopen to stream again");
    this.#streaming = true;
    this.#consumed = true;
    try {
      for (;;) {
        this.#check();
        let chunk;
        try { chunk = this.#raw.nextChunk(this.#profile); }
        catch (error) {
          // A ranged glTF reader discovers its first buffer demand on pull.
          // Reopen before emitting anything, retaining the cumulative read ledger.
          if (openOptions(this.#options).budgetModel === "workingSet" && this.#chunks === 0 &&
              error instanceof RosettaError && error.code === "source.incomplete" && await this.#resolve(this.#namespaced(missingPaths(error, false)))) {
            await this._prepare();
            continue;
          }
          throw error;
        }
        if (!chunk) return;
        for (const node of chunk.nodes ?? []) this.#paths.add(node.path);
        for (const material of chunk.materials ?? []) for (const texture of Object.values(material.textures ?? {})) {
          if (texture.uri) this.#lazyTextures.set(texture.id, texture);
        }
        const omitted = this.#options._omittedInstancers;
        if (chunk.kind === "summary" && (this.#withheld.length || this.#missingLayers.length || omitted)) {
          // Host additions travel beside the engine's json (kept byte-exact for
          // hashing); worker clients merge `host` back with mergeHostFields.
          // `host` stays readable for the worker batcher but non-enumerable, so a
          // Node summary equals the one a worker client merges.
          const instancerDiagnostics = omitted ? [{ code: "usd.point_instancer_omitted", severity: "warning", path: "/",
            message: `PointInstancers are left out of this first view: ${omitted.budget === "usd.progressive_profile" ? "this open streams progressively only (working set / lazy sources)" : `the complete projection exceeds its budget (${omitted.budget})`}; ${omitted.first}` }] : [];
          Object.defineProperty(chunk, "host", { value: { diagnostics: [...withheldDiagnostics(this.#withheld), ...instancerDiagnostics], withheldTextures: this.#withheld.map((w) => ({ ...w })),
            missingLayers: this.#missingLayers.map((m) => ({ ...m })) }, enumerable: false, configurable: true, writable: true });
          mergeHostFields(chunk, chunk.host);
        }
        this.#chunks++;
        this.#transferredBytes += new TextEncoder().encode(chunk.json).byteLength + chunk.data.byteLength;
        this.#progress(chunk.kind === "summary" ? "complete" : "streaming", { kind: chunk.kind, sequence: chunk.sequence });
        yield chunk;
        // A host can cancel between chunks; a synchronous wasm call is a
        // noninterruptible unit in Node, while browsers can terminate its worker.
        await yieldBetweenPulls();
      }
    } finally { this.#streaming = false; }
  }
  /** Fetch encoded texture bytes on demand, in bounded WIT reads. */
  async texture(handle) {
    this.#check();
    const id = typeof handle === "object" ? handle.id : handle;
    const deferred = this.#lazyTextures.get(id);
    // Prefer the stage's seekable source (including stored USDZ entries). A
    // bytes-only callback is invoked only after the texture handle is requested.
    if (deferred) {
      try { return await this.#readTexture(id); }
      catch (error) {
        if (!(error instanceof RosettaError) || error.error.backendCode !== "usd.texture_missing") throw error;
      }
      const files = this.#options.files;
      const supplied = files instanceof Map ? files.get(deferred.uri) : files?.[deferred.uri];
      let value;
      try {
        if (supplied != null) value = supplied;
        else {
          // Concurrent requests for one image share its fetch (settled fetches
          // are dropped: the stored source answers later requests).
          let fetching = this.#textureFetches.get(deferred.uri);
          if (!fetching) {
            fetching = Promise.resolve().then(() => this.#options.resolve?.(deferred.uri));
            this.#textureFetches.set(deferred.uri, fetching);
            fetching.then(() => this.#textureFetches.delete(deferred.uri), () => this.#textureFetches.delete(deferred.uri));
          }
          value = await fetching;
        }
      }
      catch (error) {
        this.#check();
        throw new RosettaError({ schema: "rosetta.error.v1", code: "source.incomplete", backendCode: "usd.texture_read", message: String(error?.message ?? error), detail: { path: deferred.uri, texture: id } });
      }
      this.#check();
      if (value == null) throw new RosettaError({ schema: "rosetta.error.v1", code: "source.incomplete", backendCode: "usd.texture_missing", message: "Texture source is unavailable", detail: { path: deferred.uri, texture: id } });
      const bytes = asBytes(value);
      const limits = this.#options.open?.limits ?? this.#options.limits;
      const limit = Math.min(limits?.maxSourceBytes ?? 2 ** 30, limits?.maxOutputBytes ?? 256 * 2 ** 20);
      const requested = bytes.byteLength;
      if (requested > limit) throw new RosettaError({ schema: "rosetta.error.v1", code: "limit.exceeded", backendCode: "usd.texture_budget", message: "Encoded texture exceeds the source or output budget", detail: { requested, limit, texture: id } });
      if (this.#store?.readOnly) throw new RosettaError({ schema: "rosetta.error.v1", code: "source.incomplete", backendCode: "usd.texture_missing", message: "Texture source is outside the scene's input directory", detail: { path: deferred.uri, texture: id } });
      if (this.#store) {
        // Handles sharing one image may be requested concurrently: one put per uri.
        let stored = this.#texturePuts.get(deferred.uri);
        if (!stored) {
          stored = this.#store.has(deferred.uri) ? Promise.resolve() : this.#store.put(deferred.uri, bytes);
          this.#texturePuts.set(deferred.uri, stored);
          stored.catch(() => this.#texturePuts.delete(deferred.uri));
        }
        await stored;
        this.#check();
        return this.#readTexture(id);
      }
      if (deferred.contentSha256) {
        const digest = [...new Uint8Array(await crypto.subtle.digest("SHA-256", bytes))].map(b => b.toString(16).padStart(2, "0")).join("");
        if (digest !== deferred.contentSha256) throw new RosettaError({ schema: "rosetta.error.v1", code: "source.corrupt", backendCode: "usd.texture_integrity", message: "Image bytes do not match the authored manifest digest", detail: { path: deferred.uri, texture: id } });
      }
      if (deferred.processing || /\.dds(?:[?#]|$)/i.test(deferred.uri)) throw new RosettaError({ schema: "rosetta.error.v1", code: "source.unsupported", backendCode: "usd.texture_processing", message: "Deferred image processing requires a seekable source in a worker", detail: { path: deferred.uri, texture: id } });
      return { mime: deferred.mediaType, bytes, report: { id, totalBytes: bytes.byteLength, offset: 0, complete: true } };
    }
    return this.#readTexture(id);
  }
  /** Chunked texture reads run one at a time: the component retains a single
   * texture reader and processed image, so interleaved pulls of different ids
   * would re-read or re-process the image on every chunk. */
  #readTexture(id) {
    const read = this.#textureReads.then(() => this.#pullTexture(id));
    this.#textureReads = read.catch(() => {});
    return read;
  }
  async #pullTexture(id) {
    const parts = [];
    let offset = 0;
    let value;
    for (;;) {
      this.#check();
      value = this.#raw.texture(id, offset, Math.min(requestOf(this.#options).maxChunkBytes ?? 262144, 1048576));
      parts.push(value.bytes);
      offset += value.bytes.length;
      if (value.report.complete) break;
      if (!value.bytes.length) throw new Error("texture stream made no progress");
      await yieldBetweenPulls();
    }
    const bytes = new Uint8Array(offset);
    let position = 0;
    for (const part of parts) { bytes.set(part, position); position += part.length; }
    return { mime: value.mime, bytes, report: { ...value.report, offset: 0, complete: true } };
  }
  /** The existing convert path, useful for comparison on the same resolved input. */
  async convert(request) {
    this.#check();
    if (openOptions(this.#options).progressive || openOptions(this.#options).deferTextures) {
      // A whole artifact must resolve its own complete material/source closure.
      // Never export the temporary factors used while stream textures are pending.
      // A lazily mounted root is read whole only for an explicit conversion.
      const root = this.#options._rootUrl ? await sourceBytes(this.#options._rootUrl, { ...this.#options, sourceResolver: undefined }) : this.#bytes;
      const { document, result } = await resolveDependencies(this.#rosetta, root, {
        ...this.#options, progressive: false, deferTextures: false, open: { ...this.#options.open, progressive: false, deferTextures: false },
        files: this.#options.files,
      }, doc => doc.convert(request));
      document.close();
      return result;
    }
    return this.#doc.convert(request);
  }
  /** Sidecar textures withheld to fit a budget (path, bytes, reason, requested, limit). */
  get withheldTextures() { return this.#withheld.map((w) => ({ ...w })); }
  memoryUsage() {
    const stored = this.#store?.memoryUsage();
    if (stored) {
      const files = this.#options.files instanceof Map ? this.#options.files.values() : Object.values(this.#options.files ?? {});
      // Caller-supplied bytes stay available for reopen/convert. Do not describe
      // the zero-copy disk backing as zero total host residency.
      stored.retainedHostSourceBytes = (this.#bytes?.byteLength ?? 0) + [...files].reduce((sum, bytes) => sum + asBytes(bytes).byteLength, 0);
      stored.componentSourceBytes = this.#componentSourceBytes;
      stored.residentSourceBytes += stored.retainedHostSourceBytes + this.#componentSourceBytes;
    }
    const usage = this.#doc && openOptions(this.#options).budgetModel === "workingSet"
      ? this.#doc.metadata("quick") : null;
    const currentUsage = usage?.usd?.readUsage ?? usage?.gltf?.readUsage;
    const readUsage = currentUsage ? { ...currentUsage } : undefined;
    if (readUsage?.sourceBytesRead !== undefined) readUsage.sourceBytesRead += this.#priorReadBytes;
    if (readUsage?.bytesRead !== undefined) readUsage.bytesRead += this.#priorReadBytes;
    return { ...(this.#doc?.memoryUsage() ?? { wasmMemoryBytes: 0 }), ...stored, ...(readUsage ? { readUsage } : {}), ...(this.#profile ? { profile: { ...this.#profile } } : {}) };
  }
  /** Composition control discovery uses quick metadata, with no mesh projection. */
  async controls() {
    this.#check();
    return this.#doc.metadata("quick").usd?.controls ?? null;
  }
  /** Full reopen with shared immutable resolved sources; emits no deltas. */
  async reopen(options = {}) {
    this.#check();
    const previousOpen = { ...this.#options.open };
    if (this.#automaticProgressive) delete previousOpen.progressive;
    if (this.#store && !this.#storeOwners) this.#storeOwners = { store: this.#store, count: 1 };
    const retained = this.#storeOwners ? { owners: this.#storeOwners, path: this.#storePath, resolver: this.#lazyResolver } : undefined;
    const reopen = async () => {
      this.#check();
      return openLocalScene(this.#bytes, { ...this.#options, ...options, _retainedSceneSources: retained,
      open: { ...previousOpen, ...openOptions(options) },
      request: { ...requestOf(this.#options), ...requestOf(options) }, files: this.#files, rosetta: this.#rosetta });
    };
    // Reopens sharing a store serialize admission, so simultaneous control
    // changes cannot fetch and write the same new layer twice.
    const pending = retained ? (retained.owners.reopenTail ?? Promise.resolve()).then(reopen) : reopen();
    if (retained) retained.owners.reopenTail = pending.then(() => {}, () => {});
    const next = await pending;
    // Path comparison is available after nodes have arrived from both streams.
    return { scene: next, diff: () => pathDiff(this.#paths, next.#paths) };
  }
  cancel() {
    if (this.#cancelled || this.#disposed) return;
    this.#cancelled = true;
    this.#raw?.cancel();
    this.#progress("cancelled");
  }
  dispose() {
    if (this.#disposed) return;
    this.#disposed = true;
    this.#options.signal?.removeEventListener("abort", this.#abort);
    this.#doc?.close();
    this.#doc = null;
    this.#raw = null;
    this.#releaseStore();
    this.#bytes = null;
    this.#files.clear();
    this.#lazyTextures.clear();
    this.#options = {};
    this.#rosetta = null;
  }
  [Symbol.dispose]() { this.dispose(); }
}

export function pathDiff(before, after) {
  return { added: [...after].filter((p) => !before.has(p)).sort(), removed: [...before].filter((p) => !after.has(p)).sort(),
    retained: [...after].filter((p) => before.has(p)).sort() };
}
