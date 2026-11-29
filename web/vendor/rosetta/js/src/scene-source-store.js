// Seekable scene sources. Only directory metadata and OPFS sync handles stay in
// JavaScript memory; source bytes live in task-owned files. A resolver still
// returns a whole incoming buffer, whose transient size is reported separately.
const READ_BYTES = 64 * 1024; // default largest single guest read
// Incoming resolver bytes already exist. Larger subarray views reduce OPFS
// calls without allocating another whole-file buffer or changing guest reads.
const WRITE_BYTES = 4 * 1024 * 1024;
const pageWriteQueues = new Map();
const timeZero = { seconds: 0n, nanoseconds: 0 };
const denied = () => { throw "not-permitted"; };
const validStorageKey = value => typeof value === "string" && /^rosetta-scene-[0-9a-f-]{36}$/.test(value);

function relativeParts(path, base = []) {
  if (typeof path !== "string" || path.startsWith("/") || /[\\\0]/.test(path)) throw new TypeError("source path must stay inside its namespace");
  const parts = [...base];
  const floor = parts.length;
  for (const part of path.split("/")) {
    if (!part || part === ".") continue;
    if (part === "..") {
      if (parts.length === floor) throw new TypeError("source path escapes its namespace");
      parts.pop();
    } else parts.push(part);
  }
  return parts;
}

function logicalPath(path) {
  if (typeof path !== "string" || /[\\\0]/.test(path)) throw new TypeError("invalid source path");
  const uri = /^([A-Za-z][A-Za-z0-9+.-]*):\/\/([^/?#]*)([^?#]*)(.*)$/.exec(path);
  if (uri) {
    if (uri[1].length === 1) throw new TypeError("source path must not be a drive path");
    if (uri[4]) throw new TypeError("query/fragment URLs require exact in-memory URL keys");
    const decode = part => {
      // The composer already decoded the authored identifier once.
      const decoded = part;
      if (decoded === "." || decoded === ".." || /[/\\\0]/.test(decoded)) throw new TypeError("URL segment escapes its namespace");
      return decoded;
    };
    // Match the core's RFC3986 dot removal on resolved URL segments. An
    // absolute URL path cannot climb above its authority's namespace.
    const parts = [];
    for (const part of uri[3].split("/")) {
      if (!part || part === ".") continue;
      if (part === "..") parts.pop();
      else parts.push(decode(part));
    }
    return ["@urls", uri[1].toLowerCase(), uri[2] ? decode(uri[2]) : "_", ...parts].join("/");
  }
  if (/^[A-Za-z][A-Za-z0-9+.-]*:/.test(path)) throw new TypeError("source URL must be hierarchical");
  const parts = relativeParts(path);
  if (!parts.length) throw new TypeError("source path must name a file");
  return parts.join("/");
}

/** A logical path back to the path or URL a resolver was given. */
function sourceOf(mapped) {
  const parts = mapped.split("/");
  if (parts[0] !== "@urls") return mapped;
  const [, scheme, host, ...rest] = parts;
  return `${scheme}://${host === "_" ? "" : host}/${rest.join("/")}`;
}

function bytesOf(bytes) {
  if (bytes instanceof Uint8Array) return bytes;
  if (bytes instanceof ArrayBuffer) return new Uint8Array(bytes);
  if (ArrayBuffer.isView(bytes)) return new Uint8Array(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  throw new TypeError("source bytes must be an ArrayBuffer or typed array");
}

function checkedNumber(value) {
  if ((typeof value !== "bigint" && typeof value !== "number") || value < 0 || value > Number.MAX_SAFE_INTEGER || !Number.isSafeInteger(Number(value))) throw "invalid";
  return Number(value);
}

/** Spool a page-owned resolver buffer without copying or transferring ownership
 * of it. The worker adopts this private file using only its checked token. */
export async function writeSceneSource(storageKey, path, value) {
  if (!validStorageKey(storageKey)) throw new TypeError("invalid source storage key");
  const mapped = logicalPath(path), bytes = bytesOf(value);
  const task = (pageWriteQueues.get(storageKey) ?? Promise.resolve()).then(async () => {
    const root = await navigator.storage.getDirectory();
    // Cancellation must never recreate a removed worker-owned namespace.
    const directory = await root.getDirectoryHandle(storageKey);
    const parts = mapped.split("/"), leaf = parts.pop();
    let parent = directory;
    for (const part of parts) parent = await parent.getDirectoryHandle(part, { create: true });
    try {
      await parent.getFileHandle(leaf);
      throw new TypeError("source path already exists");
    } catch (error) { if (error.name !== "NotFoundError") throw error; }
    const file = await parent.getFileHandle(leaf, { create: true });
    let writer;
    try {
      writer = await file.createWritable({ keepExistingData: false });
      for (let at = 0; at < bytes.length; at += WRITE_BYTES) {
        await writer.write({ type: "write", position: at, data: bytes.subarray(at, Math.min(at + WRITE_BYTES, bytes.length)) });
      }
      await writer.close();
      return { sceneStoredSource: true, storageKey, path: mapped, size: bytes.length };
    } catch (error) {
      try { await writer?.abort(); } catch {}
      try { await parent.removeEntry(leaf); } catch {}
      throw error;
    }
  });
  const queued = task.catch(() => {});
  pageWriteQueues.set(storageKey, queued);
  try { return await task; }
  finally { if (pageWriteQueues.get(storageKey) === queued) pageWriteQueues.delete(storageKey); }
}

function browserAdapter(state, inputStreamCreate, readBytes = READ_BYTES) {
  let nextId = 1n;
  const root = { children: new Map(), id: nextId++, parts: [] };
  const check = () => { if (state.disposed) throw "bad-descriptor"; };
  const walk = (entry, path) => {
    const stack = [entry];
    const parts = path.split("/");
    for (let i = 0; i < parts.length; i++) {
      const part = parts[i];
      if (!entry.children) throw "not-directory";
      if (!part || part === ".") continue;
      if (part === "..") {
        if (stack.length === 1) throw "not-permitted";
        stack.pop(); entry = stack[stack.length - 1]; continue;
      }
      const next = entry.children.get(part);
      // The namespace path this lookup names, for a lazily mounted file.
      if (!next) return { missing: [...entry.parts, part, ...parts.slice(i + 1)] };
      entry = next;
      stack.push(entry);
    }
    return { entry };
  };
  const find = (entry, path) => {
    check();
    if (!entry.children) throw "not-directory";
    if (typeof path !== "string" || path.startsWith("/") || /[\\\0]/.test(path)) throw "not-permitted";
    let found = walk(entry, path);
    if (found.missing && state.lazy) {
      // Normalize the remainder; a lazily mounted path never climbs out.
      const parts = [];
      for (const part of found.missing) {
        if (!part || part === ".") continue;
        if (part === "..") { if (!parts.length) throw "not-permitted"; parts.pop(); } else parts.push(part);
      }
      let added = false;
      // The guest sees a filesystem error; the reason stays on the store.
      try { added = parts.length > 0 && state.lazy(parts.join("/")); }
      catch (error) { state.lazyError = { path: parts.join("/"), message: String(error?.message ?? error) }; throw "io"; }
      if (added) found = walk(entry, path);
    }
    if (!found.entry) throw "no-entry";
    return found.entry;
  };
  const stat = entry => ({ type: entry.children ? "directory" : "regular-file", linkCount: 1n, size: BigInt(entry.size ?? 0), dataAccessTimestamp: timeZero, dataModificationTimestamp: timeZero, statusChangeTimestamp: timeZero });
  const hash = entry => ({ lower: entry.id, upper: 0n });
  const entries = new WeakMap();
  function descriptor(entry) {
    const read = (length, offset) => {
      check();
      if (entry.children) throw "is-directory";
      const at = checkedNumber(offset), requested = checkedNumber(length);
      const count = Math.min(requested, readBytes, Math.max(0, entry.size - at));
      if (!count) return [new Uint8Array(), at >= entry.size];
      const bytes = new Uint8Array(count);
      let got;
      try { got = entry.handle.read(bytes, { at }); } catch { throw "io"; }
      if (!Number.isSafeInteger(got) || got < 0 || got > count) throw "io";
      state.peakReadBufferBytes = Math.max(state.peakReadBufferBytes, count);
      state.sourceReadBytes += got;
      return [bytes.subarray(0, got), at + got >= entry.size];
    };
    const object = {
      read,
      readViaStream(offset) {
        check();
        if (entry.children) throw "is-directory";
        let at = checkedNumber(offset);
        const consume = length => {
          if (at >= entry.size) throw { tag: "closed" };
          const [bytes] = read(length, at); at += bytes.length; return bytes;
        };
        const skip = length => {
          check();
          if (at >= entry.size) throw { tag: "closed" };
          const count = Math.min(checkedNumber(length), entry.size - at); at += count; return BigInt(count);
        };
        return inputStreamCreate({ read: consume, blockingRead: consume, skip, blockingSkip: skip });
      },
      getFlags() { check(); return { read: true, write: false, mutateDirectory: false }; },
      getType() { check(); return stat(entry).type; },
      stat() { check(); return stat(entry); },
      statAt(_flags, path) { return stat(find(entry, path)); },
      openAt(_pathFlags, path, openFlags = {}, flags = {}) {
        check();
        if (openFlags.create || openFlags.exclusive || openFlags.truncate || flags.write || flags.mutateDirectory) denied();
        const child = find(entry, path);
        if (openFlags.directory && !child.children) throw "not-directory";
        return descriptor(child);
      },
      readDirectory() {
        check();
        if (!entry.children) throw "not-directory";
        const children = [...entry.children].sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0);
        let at = 0;
        return { readDirectoryEntry() { check(); const child = children[at++]; return child ? { name: child[0], type: stat(child[1]).type } : undefined; } };
      },
      advise() { check(); },
      sync() { check(); },
      syncData() { check(); },
      isSameObject(other) { check(); return entries.get(other) === entry; },
      metadataHash() { check(); return hash(entry); },
      metadataHashAt(_flags, path) { return hash(find(entry, path)); },
      readlinkAt(path) { find(entry, path); throw "invalid"; },
      lockShared() { check(); },
      tryLockShared() { check(); return true; },
      unlock() { check(); },
      tryLockExclusive() { return false; },
      lockExclusive: denied,
      writeViaStream: denied, appendViaStream: denied, write: denied,
      setSize: denied, setTimes: denied, setTimesAt: denied,
      createDirectoryAt: denied, removeDirectoryAt: denied, unlinkFileAt: denied,
      linkAt: denied, renameAt: denied, symlinkAt: denied,
    };
    entries.set(object, entry);
    return object;
  }
  return {
    capability: root,
    adapter: {
      getRoot(capability) { check(); if (capability !== root) throw "not-permitted"; return descriptor(root); },
      // Each document instance may dispose its own shim while the source store
      // remains available for another instance. The store owns handle lifetime.
      dispose() {},
    },
    add(path, handle, size) {
      const parts = path.split("/"), leaf = parts.pop();
      let entry = root;
      for (const part of parts) {
        if (!entry.children.has(part)) entry.children.set(part, { children: new Map(), id: nextId++, parts: [...entry.parts, part] });
        entry = entry.children.get(part);
        if (!entry.children) throw new TypeError("source directory conflicts with a file");
      }
      if (entry.children.has(leaf)) throw new TypeError("source path already exists");
      entry.children.set(leaf, { handle, size, id: nextId++, parts: [...entry.parts, leaf] });
    },
    clear() { root.children.clear(); },
  };
}

/** Create a private, immutable source namespace. Files must be added before a
 * component starts reading them; concurrent put calls are serialized. Browser
 * use requires OPFS SyncAccessHandle support in a dedicated worker. */
export async function createSceneSourceStore({ storageKey: reservedKey, readBytes = READ_BYTES, inputRoot } = {}) {
  if (!Number.isSafeInteger(readBytes) || readBytes < 4096 || readBytes > 16 << 20) throw new RangeError("readBytes must be 4 KiB to 16 MiB");
  if (reservedKey !== undefined && !validStorageKey(reservedKey)) throw new TypeError("invalid source storage key");
  const state = { disposed: false, logicalSourceBytes: 0, incomingSourceBytes: 0, peakIncomingSourceBytes: 0, peakReadBufferBytes: 0, sourceReadBytes: 0 };
  const sizes = new Map();
  let queue = Promise.resolve(), write, adopt, mountSource, openSpool, options, cleanup, storageKey, onDisk = () => false;
  let spoolBytes = 0;
  const mounted = new Set();
  const isNode = typeof process !== "undefined" && !!process.versions?.node;
  if (isNode && inputRoot !== undefined) {
    // A native directory read in place (read-only): the component resolves
    // the files under it itself, so nothing is copied and nothing is put.
    const sync = await import("node:fs");
    const { join } = await import("node:path");
    options = () => ({ sandbox: { preopens: { "/in": inputRoot } } });
    write = async () => { throw new TypeError("the input root is read-only"); };
    onDisk = (path) => { try { return sync.statSync(join(inputRoot, path)).isFile(); } catch { return false; } };
    cleanup = () => {};
  } else if (isNode) {
    const fs = await import("node:fs/promises");
    const sync = await import("node:fs");
    const { join, resolve } = await import("node:path");
    const { tmpdir } = await import("node:os");
    const directory = await fs.mkdtemp(join(resolve(process.env.TMPDIR || tmpdir()), "rosetta-scene-"));
    const directories = new Set([directory]);
    await fs.chmod(directory, 0o500);
    options = () => ({ sandbox: { preopens: { "/in": directory } } });
    write = async (path, bytes) => {
      // Guest reads occur between writes. Keep directories/files read-only in
      // the native preopen; only the host temporarily enables directory writes.
      for (const dir of directories) await fs.chmod(dir, 0o700);
      try {
        const target = join(directory, path);
        const parts = path.split("/").slice(0, -1);
        let parent = directory;
        for (const part of parts) { parent = join(parent, part); await fs.mkdir(parent, { recursive: true, mode: 0o700 }); directories.add(parent); }
        await fs.writeFile(target, bytes, { flag: "wx", mode: 0o400 });
      } finally {
        for (const dir of directories) await fs.chmod(dir, 0o500);
      }
    };
    cleanup = () => {
      for (const dir of directories) { try { sync.chmodSync(dir, 0o700); } catch {} }
      sync.rmSync(directory, { recursive: true, force: true });
    };
  } else {
    if (!globalThis.navigator?.storage?.getDirectory) throw new Error("seekable scene sources require OPFS in a dedicated worker");
    const { inputStreamCreate } = await import("../dist/shim/browser/io.js");
    const root = await navigator.storage.getDirectory();
    const name = reservedKey ?? `rosetta-scene-${crypto.randomUUID()}`;
    const directory = await root.getDirectoryHandle(name, { create: true });
    storageKey = name;
    const handles = new Set();
    // One OPFS file beside the namespace holds spooled source blocks.
    let spool = null;
    openSpool = async () => {
      if (spool) return spool;
      const file = await root.getFileHandle(`${name}.spool`, { create: true });
      const handle = await file.createSyncAccessHandle();
      handle.truncate(0);
      handles.add(handle);
      spool = {
        allocate(size) { const base = spoolBytes; spoolBytes += size; return base; },
        write(bytes, at) {
          for (let done = 0; done < bytes.length;) {
            const n = handle.write(bytes.subarray(done), { at: at + done });
            if (!Number.isSafeInteger(n) || n <= 0) throw new Error("spool write made no progress");
            done += n;
          }
        },
        read(target, at) { return handle.read(target, { at }); },
      };
      return spool;
    };
    const browser = browserAdapter(state, inputStreamCreate, readBytes);
    options = () => ({ browserFilesystem: { adapter: browser.adapter, preopens: { "/in": browser.capability } } });
    write = async (path, bytes) => {
      const parts = path.split("/"), leaf = parts.pop();
      let parent = directory;
      for (const part of parts) parent = await parent.getDirectoryHandle(part, { create: true });
      const file = await parent.getFileHandle(leaf, { create: true });
      if (!file.createSyncAccessHandle) throw new Error("seekable scene sources require OPFS SyncAccessHandle support in a dedicated worker");
      const handle = await file.createSyncAccessHandle();
      try {
        handle.truncate(0);
        for (let at = 0; at < bytes.length;) {
          const length = Math.min(WRITE_BYTES, bytes.length - at);
          const written = handle.write(bytes.subarray(at, at + length), { at });
          if (!Number.isSafeInteger(written) || written <= 0 || written > length) throw new Error("OPFS source write made no progress");
          at += written;
        }
        handle.flush();
        browser.add(path, handle, bytes.length);
        handles.add(handle);
      } catch (error) { handle.close(); throw error; }
    };
    adopt = async (path, size) => {
      const parts = path.split("/"), leaf = parts.pop();
      let parent = directory;
      for (const part of parts) parent = await parent.getDirectoryHandle(part);
      const file = await parent.getFileHandle(leaf);
      const handle = await file.createSyncAccessHandle();
      try {
        if (handle.getSize() !== size) throw new TypeError("stored source size does not match its token");
        browser.add(path, handle, size);
        handles.add(handle);
      } catch (error) { handle.close(); throw error; }
    };
    // A mounted source is read in place: no OPFS copy; its bytes stay where
    // the source keeps them (Blob, OPFS file, HTTP server, buffer).
    mountSource = (path, source) => browser.add(path, source, source.size);
    cleanup = () => {
      state.lazy = null;
      for (const source of mounted) { try { source.close(); } catch {} }
      mounted.clear();
      for (const handle of handles) { try { handle.close(); } catch {} }
      handles.clear(); browser.clear();
      // Namespace removal is asynchronous in OPFS; descriptors are invalidated
      // and all sync handles closed synchronously before dispose returns.
      void root.removeEntry(name, { recursive: true }).catch(() => {});
      void root.removeEntry(`${name}.spool`).catch(() => {});
    };
  }
  const check = () => { if (state.disposed) throw new Error("scene source store is disposed"); };
  return {
    // Lets the owning page remove only this private namespace after forcibly
    // terminating its worker, when the worker cannot run dispose itself.
    storageKey,
    async put(path, value) {
      check();
      const mapped = logicalPath(path), stored = value?.sceneStoredSource === true;
      if (stored && (!adopt || value.storageKey !== storageKey || value.path !== mapped || logicalPath(value.path) !== value.path || !Number.isSafeInteger(value.size) || value.size < 0)) throw new TypeError("invalid stored source token");
      const bytes = stored ? null : bytesOf(value), size = stored ? value.size : bytes.byteLength;
      const incoming = bytes?.byteLength ?? 0;
      const pagePeak = stored ? value.peakIncomingSourceBytes ?? size : 0;
      if (!Number.isSafeInteger(pagePeak) || pagePeak < 0) throw new TypeError("invalid stored source peak size");
      state.incomingSourceBytes += incoming;
      state.peakIncomingSourceBytes = Math.max(state.peakIncomingSourceBytes, state.incomingSourceBytes, size, pagePeak);
      const task = queue.then(async () => {
        check();
        if (sizes.has(mapped)) throw new TypeError("source path already exists");
        if (stored) await adopt(mapped, size);
        else await write(mapped, bytes);
        if (state.disposed) { cleanup(); throw new Error("scene source store is disposed"); }
        sizes.set(mapped, size);
        state.logicalSourceBytes += size;
      });
      queue = task.catch(() => {});
      try { await task; } finally { state.incomingSourceBytes -= incoming; }
    },
    /** Adds a file read in place from a byte source (see byte-sources.js):
     * bytes, a Blob, an OPFS sync handle, {url, headers} for HTTP Range, or a
     * source. Browser workers only; Node reads its native preopen. */
    async mount(path, value) {
      check();
      if (!mountSource) throw new Error("mounted byte sources need the browser worker filesystem");
      const { toByteSource } = await import("./byte-sources.js");
      const mapped = logicalPath(path), source = toByteSource(value);
      const task = queue.then(() => {
        check();
        if (sizes.has(mapped)) throw new TypeError("source path already exists");
        mountSource(mapped, source);
        mounted.add(source);
        sizes.set(mapped, source.size);
        state.logicalSourceBytes += source.size;
      });
      queue = task.catch(() => {});
      await task;
    },
    /** Mounts files on first use: when the component opens a path the store
     * does not hold, `resolve(path)` is called synchronously with the source
     * path (a URL for URL-mapped paths) and returns what mount() accepts, or
     * null when the file does not exist. Answers are kept, misses included,
     * so composition reaches every dependency in one open, with no resolve
     * passes. Browser workers only; sync XHR and FileReaderSync make
     * synchronous sources possible there. */
    async mountResolver(resolve) {
      check();
      if (typeof resolve !== "function") throw new TypeError("mountResolver needs a function");
      if (!mountSource) throw new Error("mounted byte sources need the browser worker filesystem");
      const { toByteSource } = await import("./byte-sources.js");
      const missing = new Set();
      state.lazy = mapped => {
        if (state.disposed || missing.has(mapped) || sizes.has(mapped)) return false;
        const value = resolve(sourceOf(mapped));
        if (value && typeof value.then === "function") throw new TypeError("mountResolver needs a synchronous resolver");
        if (value == null) { missing.add(mapped); return false; }
        const source = toByteSource(value);
        mountSource(mapped, source);
        mounted.add(source);
        sizes.set(mapped, source.size);
        state.logicalSourceBytes += source.size;
        state.lazyMounts = (state.lazyMounts ?? 0) + 1;
        return true;
      };
    },
    /** An OPFS spool for byte sources (see spooledRangeSource): blocks are
     * written once and re-read from disk. Browser workers only; null in Node. */
    async spool() { check(); return openSpool ? openSpool() : null; },
    /** The last mountResolver failure ({path, message}), if any. */
    resolverError() { return state.lazyError ?? null; },
    has(path) { check(); const mapped = logicalPath(path); return sizes.has(mapped) || onDisk(mapped); },
    /** True for a native input root: put() refuses; the files are already there. */
    readOnly: isNode && inputRoot !== undefined,
    sourcePath(path) { check(); return `/in/${logicalPath(path)}`; },
    instanceOptions() { check(); return options(); },
    memoryUsage() { return { residentSourceBytes: [...mounted].reduce((sum, source) => sum + source.stats().residentBytes, 0), logicalSourceBytes: state.logicalSourceBytes, incomingSourceBytes: state.incomingSourceBytes, peakIncomingSourceBytes: state.peakIncomingSourceBytes, ...(!isNode ? { lazyMounts: state.lazyMounts ?? 0, spooledBytes: spoolBytes, peakReadBufferBytes: state.peakReadBufferBytes, sourceReadBytes: state.sourceReadBytes } : {}) }; },
    dispose() {
      if (state.disposed) return;
      state.disposed = true;
      // A pending host write may still hold a sync handle; schedule a second
      // cleanup after queued work settles, while rejecting all guest access now.
      cleanup(); void queue.then(cleanup);
      sizes.clear(); state.logicalSourceBytes = 0;
    },
  };
}
