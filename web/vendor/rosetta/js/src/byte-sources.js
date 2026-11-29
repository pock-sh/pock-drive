import { assetFetchUrl } from "./scene-resolve.js";
// Synchronous byte sources for the worker's read-only wasi:filesystem. Source
// bytes stay in JavaScript (an ArrayBuffer, Blob, OPFS file or HTTP server);
// the component pulls only the ranges it reads. Every source has the shape
// the filesystem adapter calls: `size` and `read(target, {at}) -> count`, with
// short reads only at end of file. `stats()` reports what was actually read.
const MiB = 1024 * 1024;

export class ByteSourceError extends Error {
  constructor(code, message, detail) { super(message); this.name = "ByteSourceError"; this.code = code; this.detail = detail; }
}

function checkedSize(size) {
  if (!Number.isSafeInteger(size) || size < 0) throw new ByteSourceError("source.size", `invalid source size ${size}`);
  return size;
}

// Clamp a request to the file; returns [at, count].
function span(source, target, options) {
  if (!(target instanceof Uint8Array)) throw new TypeError("read target must be a Uint8Array");
  const at = options?.at ?? 0;
  if (!Number.isSafeInteger(at) || at < 0) throw new RangeError(`invalid read offset ${at}`);
  return [at, Math.max(0, Math.min(target.length, source.size - at))];
}

function counters() { return { reads: 0, readBytes: 0 }; }

/** An ArrayBuffer or typed array, read without copying the whole input. */
export function bufferSource(value) {
  const bytes = value instanceof ArrayBuffer ? new Uint8Array(value)
    : ArrayBuffer.isView(value) ? new Uint8Array(value.buffer, value.byteOffset, value.byteLength) : null;
  if (!bytes) throw new TypeError("bufferSource needs an ArrayBuffer or typed array");
  const stat = counters();
  return {
    kind: "buffer", size: bytes.length,
    read(target, options) {
      const [at, count] = span(this, target, options);
      target.set(bytes.subarray(at, at + count));
      stat.reads++; stat.readBytes += count;
      return count;
    },
    stats() { return { ...stat, residentBytes: bytes.length }; },
    close() {},
  };
}

/** A Blob or File, read with FileReaderSync (dedicated workers only). */
export function blobSource(blob, { FileReaderSync: Reader = globalThis.FileReaderSync } = {}) {
  if (typeof blob?.slice !== "function" || !Number.isSafeInteger(blob.size)) throw new TypeError("blobSource needs a Blob");
  if (!Reader) throw new ByteSourceError("source.unsupported", "Blob sources need FileReaderSync, which exists only in dedicated workers");
  const reader = new Reader(), stat = counters();
  return {
    kind: "blob", size: blob.size,
    read(target, options) {
      const [at, count] = span(this, target, options);
      if (!count) return 0;
      let bytes;
      try { bytes = new Uint8Array(reader.readAsArrayBuffer(blob.slice(at, at + count))); }
      catch (error) { throw new ByteSourceError("source.io", `Blob read failed at ${at}: ${error?.message ?? error}`); }
      // A File whose backing changed on disk reads short or fails.
      if (bytes.length !== count) throw new ByteSourceError("source.changed", `Blob returned ${bytes.length} of ${count} bytes at ${at}`);
      target.set(bytes);
      stat.reads++; stat.readBytes += count;
      return count;
    },
    stats() { return { ...stat, residentBytes: 0 }; },
    close() {},
  };
}

/** An OPFS FileSystemSyncAccessHandle. The caller keeps ownership unless
 * `closeHandle` is set. */
export function opfsSource(handle, { closeHandle = false } = {}) {
  if (typeof handle?.read !== "function" || typeof handle?.getSize !== "function") throw new TypeError("opfsSource needs a FileSystemSyncAccessHandle");
  const stat = counters();
  return {
    kind: "opfs", size: checkedSize(handle.getSize()),
    read(target, options) {
      const [at, count] = span(this, target, options);
      let done = 0;
      while (done < count) {
        const got = handle.read(target.subarray(done, count), { at: at + done });
        if (!Number.isSafeInteger(got) || got <= 0) throw new ByteSourceError("source.changed", `OPFS file ended early at ${at + done}`);
        done += got;
      }
      stat.reads++; stat.readBytes += count;
      return count;
    },
    stats() { return { ...stat, residentBytes: 0 }; },
    close() { if (closeHandle) handle.close(); },
  };
}

/** A window [offset, offset + length) of another source, e.g. a stored USDZ
 * entry. Closing it leaves the parent open. */
export function subrangeSource(parent, offset, length) {
  if (!Number.isSafeInteger(offset) || !Number.isSafeInteger(length) || offset < 0 || length < 0 || offset + length > parent.size)
    throw new RangeError(`subrange ${offset}+${length} outside a ${parent.size}-byte source`);
  const stat = counters();
  return {
    kind: "subrange", size: length, parent, offset,
    read(target, options) {
      const [at, count] = span(this, target, options);
      const got = count ? parent.read(target.subarray(0, count), { at: offset + at }) : 0;
      stat.reads++; stat.readBytes += got;
      return got;
    },
    stats() { return { ...stat, residentBytes: 0 }; },
    close() {},
  };
}

/** A source of `size` bytes whose reads come from `fetchRange(start, end)`
 * (end exclusive, returning exactly those bytes), through an LRU cache of
 * aligned blocks. Missing neighbouring blocks are fetched in one request, and
 * reads too big for the cache bypass it. */
export function cachedRangeSource({ size, fetchRange, blockBytes = MiB, cacheBytes = 32 * MiB, readAheadBlocks = 0, kind = "range", firstBlock }) {
  checkedSize(size);
  if (!Number.isSafeInteger(blockBytes) || blockBytes < 4096) throw new RangeError("blockBytes must be an integer of at least 4096");
  if (!Number.isSafeInteger(cacheBytes) || cacheBytes < 2 * blockBytes) throw new RangeError("cacheBytes must hold at least two blocks");
  const capacity = Math.floor(cacheBytes / blockBytes);
  const blocks = new Map(); // index -> Uint8Array; Map order is LRU order
  const stat = { ...counters(), requests: 0, fetchedBytes: 0, hits: 0, misses: 0, evictions: 0, cachedBytes: 0, peakCachedBytes: 0 };
  const blockEnd = index => Math.min(size, (index + 1) * blockBytes);
  const fetchExact = (start, end) => {
    const bytes = fetchRange(start, end);
    if (!(bytes instanceof Uint8Array) || bytes.length !== end - start)
      throw new ByteSourceError("source.io", `range ${start}-${end - 1} returned ${bytes?.length} bytes`);
    stat.requests++; stat.fetchedBytes += bytes.length;
    return bytes;
  };
  const remember = (index, bytes) => {
    blocks.set(index, bytes); stat.cachedBytes += bytes.length;
    while (blocks.size > capacity) {
      const [oldest, old] = blocks.entries().next().value;
      blocks.delete(oldest); stat.cachedBytes -= old.length; stat.evictions++;
    }
    stat.peakCachedBytes = Math.max(stat.peakCachedBytes, stat.cachedBytes);
  };
  // A probe that already read the first block seeds the cache with it.
  if (firstBlock?.length === blockEnd(0)) remember(0, firstBlock);
  return {
    kind, size,
    read(target, options) {
      const [at, count] = span(this, target, options);
      if (!count) return 0;
      const first = Math.floor(at / blockBytes), last = Math.floor((at + count - 1) / blockBytes);
      if (last - first + 1 > capacity / 2) {
        // A read larger than half the cache would evict the working set.
        target.set(fetchExact(at, at + count));
      } else {
        for (let index = first; index <= last;) {
          if (blocks.has(index)) { stat.hits++; const hit = blocks.get(index); blocks.delete(index); blocks.set(index, hit); index++; continue; }
          let run = index;
          while (run + 1 <= last && !blocks.has(run + 1)) run++;
          // Read ahead only past the end of the request, never into cached blocks.
          let ahead = run;
          if (run === last) while (ahead - run < readAheadBlocks && (ahead + 1) * blockBytes < size && !blocks.has(ahead + 1) && ahead - index + 1 < capacity / 2) ahead++;
          const start = index * blockBytes, bytes = fetchExact(start, blockEnd(ahead));
          for (let i = index; i <= ahead; i++) remember(i, bytes.slice(i * blockBytes - start, blockEnd(i) - start));
          stat.misses += run - index + 1;
          index = run + 1;
        }
        for (let index = first; index <= last; index++) {
          const block = blocks.get(index), base = index * blockBytes;
          const from = Math.max(at, base), to = Math.min(at + count, base + block.length);
          target.set(block.subarray(from - base, to - base), from - at);
        }
      }
      stat.reads++; stat.readBytes += count;
      return count;
    },
    stats() { return { ...stat, residentBytes: stat.cachedBytes }; },
    close() { blocks.clear(); stat.cachedBytes = 0; },
  };
}

/** Like cachedRangeSource, but every fetched block is written once to a
 * region of `spool` (an OPFS file, see store.spool()) and all reads come
 * from there: a source read many times (a Revit catalog walk) costs one
 * download and no JS or wasm memory. Space is taken as blocks arrive, so
 * the spool grows by what was downloaded, not by the source's size.
 * `spool`: {allocate(size) -> offset, write(bytes, at), read(target, at) -> count}. */
export function spooledRangeSource({ size, fetchRange, spool, blockBytes = MiB, maxRunBytes = 8 * MiB, hotBytes = 4 * MiB, firstBlock, kind = "spooled" }) {
  checkedSize(size);
  if (!Number.isSafeInteger(blockBytes) || blockBytes < 4096) throw new RangeError("blockBytes must be an integer of at least 4096");
  // Where each block sits in the spool; -1 until it is downloaded.
  const at = new Float64Array(Math.ceil(size / blockBytes)).fill(-1);
  // Recently used blocks stay in memory (an LRU in Map order), so small
  // reads close together never touch OPFS; the spool serves the rest.
  const hot = new Map();
  let hotUsed = 0;
  const stat = { ...counters(), requests: 0, fetchedBytes: 0, spooledBytes: 0, spoolReads: 0, hits: 0 };
  const blockEnd = index => Math.min(size, (index + 1) * blockBytes);
  const remember = (index, bytes) => {
    if (hotBytes < blockBytes) return;
    hot.delete(index);
    hot.set(index, bytes);
    hotUsed += bytes.length;
    while (hotUsed > hotBytes) {
      const [oldest, old] = hot.entries().next().value;
      hot.delete(oldest); hotUsed -= old.length;
    }
  };
  const keep = (start, bytes) => {
    // A run of whole blocks; appended to the spool in one write.
    const offset = spool.allocate(bytes.length);
    spool.write(bytes, offset);
    stat.spooledBytes += bytes.length;
    for (let i = start / blockBytes, end = start + bytes.length; i * blockBytes < end; i++) {
      at[i] = offset + i * blockBytes - start;
      remember(i, bytes.slice(i * blockBytes - start, blockEnd(i) - start));
    }
  };
  // Each block's part of a read: from the hot cache, else just that part
  // from the spool. A miss never loads a whole block (a small read of a big
  // spooled file would otherwise move a block per read through OPFS).
  const copyOut = (target, from, count, first, last) => {
    for (let index = first, done = 0; index <= last; index++) {
      const skip = Math.max(from, index * blockBytes) - index * blockBytes;
      const n = Math.min(blockEnd(index) - index * blockBytes - skip, count - done);
      const cached = hot.get(index);
      if (cached) {
        stat.hits++; hot.delete(index); hot.set(index, cached);
        target.set(cached.subarray(skip, skip + n), done);
      } else {
        const part = target.subarray(done, done + n);
        for (let got = 0; got < n;) {
          const read = spool.read(part.subarray(got), at[index] + skip + got);
          if (!Number.isSafeInteger(read) || read <= 0) throw new ByteSourceError("source.io", `spool read ended in block ${index}`);
          got += read;
        }
        stat.spoolReads++;
      }
      done += n;
    }
  };

  if (firstBlock?.length === blockEnd(0)) keep(0, firstBlock);
  const source = {
    kind, size,
    read(target, options) {
      const [from, count] = span(this, target, options);
      if (!count) return 0;
      const first = Math.floor(from / blockBytes), last = Math.floor((from + count - 1) / blockBytes);
      for (let index = first; index <= last;) {
        if (at[index] >= 0) { index++; continue; }
        let run = index;
        while (run + 1 <= last && at[run + 1] < 0 && (run + 2 - index) * blockBytes <= maxRunBytes) run++;
        const start = index * blockBytes, bytes = fetchRange(start, blockEnd(run));
        if (!(bytes instanceof Uint8Array) || bytes.length !== blockEnd(run) - start)
          throw new ByteSourceError("source.io", `range ${start}-${blockEnd(run) - 1} returned ${bytes?.length} bytes`);
        stat.requests++; stat.fetchedBytes += bytes.length;
        keep(start, bytes);
        index = run + 1;
      }
      copyOut(target, from, count, first, last);
      stat.reads++; stat.readBytes += count;
      return count;
    },
    stats() { return { ...stat, residentBytes: hotUsed }; },
    close() { hot.clear(); hotUsed = 0; },
    // A whole download: spooled at once, then dropped.
    fill(bytes) { keep(0, bytes); },
  };
  return source;
}

function header(xhr, name) { return xhr.getResponseHeader(name) ?? undefined; }

/** Blocks the worker for `ms`: Atomics.wait where shared memory exists,
 * otherwise a clock loop (only between retries). */
function sleepSync(ms) {
  try { Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms); return; } catch {}
  for (const end = Date.now() + ms; Date.now() < end;);
}

/** `true`/"include" send cookies cross-origin; "same-origin" (cookies on
 * same-origin requests, the XHR default) and false do not. */
const withCredentials = credentials => credentials === true || credentials === "include";

/** Sends a synchronous request from `make()`, retrying 429 and 503 with
 * exponential backoff (Retry-After honoured, at most 8 s per wait). */
function sendSync(make, detail, { retries = 5, sleep = sleepSync } = {}) {
  for (let attempt = 0; ; attempt++) {
    const xhr = make();
    try { xhr.send(); }
    catch (error) { throw new ByteSourceError("source.io", `request failed: ${error?.message ?? error}`, detail); }
    if ((xhr.status !== 429 && xhr.status !== 503) || attempt >= retries) return xhr;
    const after = Number(header(xhr, "Retry-After"));
    sleep(Math.min(8000, Number.isFinite(after) && after >= 0 ? after * 1000 : 250 * 2 ** attempt));
  }
}

function totalFromContentRange(value) {
  const match = /^bytes\s+(?:\d+-\d+|\*)\/(\d+)$/i.exec(value ?? "");
  return match ? Number(match[1]) : undefined;
}

/** An HTTP(S) resource read with synchronous Range requests (dedicated workers
 * only: sync XHR with an arraybuffer response is forbidden on the main
 * thread). The size comes from `size` or a one-byte probe. Every response
 * must be 206 with the requested Content-Range and the same validator
 * (ETag/Last-Modified) as the probe, so a file replaced mid-read fails
 * instead of mixing versions. `credentials` sets withCredentials. */
export function httpRangeSource(url, { size, headers = {}, credentials = false, retry, XMLHttpRequest: Xhr = globalThis.XMLHttpRequest, ...cache } = {}) {
  if (!Xhr) throw new ByteSourceError("source.unsupported", "HTTP range sources need XMLHttpRequest in a dedicated worker");
  let validator;
  // `clamped`: the size probe asks for a whole first block, which the server
  // shortens to the file.
  const request = (start, end, clamped = false) => {
    // If-Range takes only a strong ETag; a mismatch answers 200 with the whole file.
    const ifRange = validator?.etag && !validator.etag.startsWith("W/");
    const xhr = sendSync(() => {
      const xhr = new Xhr();
      xhr.open("GET", url, false);
      xhr.responseType = "arraybuffer";
      xhr.withCredentials = withCredentials(credentials);
      for (const [name, value] of Object.entries(headers)) xhr.setRequestHeader(name, value);
      xhr.setRequestHeader("Range", `bytes=${start}-${end - 1}`);
      if (ifRange) xhr.setRequestHeader("If-Range", validator.etag);
      return xhr;
    }, { url, start, end }, retry);
    if (xhr.status === 200 && ifRange) throw new ByteSourceError("source.changed", "the remote file changed while it was being read", { url, before: validator });
    if (xhr.status === 200) throw new ByteSourceError("source.range_unsupported", "server ignored the Range request (200, not 206); fetch the file whole into a buffer or OPFS source instead", { url, status: 200 });
    if (xhr.status !== 206) throw new ByteSourceError("source.io", `range request returned HTTP ${xhr.status}`, { url, status: xhr.status, start, end });
    const range = header(xhr, "Content-Range"), total = totalFromContentRange(range);
    const expected = new RegExp(`^bytes\\s+${start}-${clamped ? "\\d+" : end - 1}/`, "i");
    if (!expected.test(range ?? "")) throw new ByteSourceError("source.io", `server answered ${range ?? "no Content-Range"} for bytes ${start}-${end - 1}`, { url });
    const seen = { etag: header(xhr, "ETag"), modified: header(xhr, "Last-Modified"), total };
    if (!validator) validator = seen;
    else if ((validator.etag && seen.etag !== validator.etag) || (!validator.etag && validator.modified && seen.modified !== validator.modified) || (total !== undefined && validator.total !== undefined && total !== validator.total))
      throw new ByteSourceError("source.changed", "the remote file changed while it was being read", { url, before: validator, after: seen });
    return { bytes: new Uint8Array(xhr.response), total };
  };
  let firstBlock;
  if (size === undefined) {
    // One request learns the size and reads the first block (small layers
    // then need no other request).
    const probe = request(0, cache.blockBytes ?? MiB, true);
    if (probe.total === undefined) throw new ByteSourceError("source.size", "server did not report the file size in Content-Range", { url });
    size = probe.total;
    firstBlock = probe.bytes;
  } else if (size === 0) validator = {};
  const fetchRange = (start, end) => request(start, end).bytes;
  const source = cache.spool
    ? spooledRangeSource({ ...cache, kind: "http-spooled", size: checkedSize(size), firstBlock, fetchRange })
    : cachedRangeSource({ ...cache, kind: "http", size: checkedSize(size), firstBlock, fetchRange });
  source.url = url;
  return source;
}

/** A whole HTTP(S) resource fetched with one synchronous GET (dedicated
 * workers only), for servers without Range support. The bytes stay in JS. */
export function httpWholeSource(url, { headers = {}, credentials = false, retry, spool, XMLHttpRequest: Xhr = globalThis.XMLHttpRequest } = {}) {
  if (!Xhr) throw new ByteSourceError("source.unsupported", "HTTP sources need XMLHttpRequest in a dedicated worker");
  const xhr = sendSync(() => {
    const xhr = new Xhr();
    xhr.open("GET", url, false);
    xhr.responseType = "arraybuffer";
    xhr.withCredentials = withCredentials(credentials);
    for (const [name, value] of Object.entries(headers)) xhr.setRequestHeader(name, value);
    return xhr;
  }, { url }, retry);
  if (xhr.status !== 200) throw new ByteSourceError("source.io", `request returned HTTP ${xhr.status}`, { url, status: xhr.status });
  const bytes = new Uint8Array(xhr.response);
  let source;
  if (spool) {
    // The download goes to disk; the JS buffer is garbage after this call.
    source = spooledRangeSource({ size: bytes.length, spool, fetchRange() { throw new ByteSourceError("source.io", "spooled whole file is incomplete"); } });
    source.fill(bytes);
  } else source = bufferSource(bytes);
  source.kind = spool ? "http-whole-spooled" : "http-whole";
  source.url = url;
  return source;
}

/** A synchronous resolver for store.mountResolver(). Inputs are already decoded
 * logical asset names; remaining percent text is literal. A namespace path maps
 * to a URL in one of two ways:
 * - `urlTemplate` (drive): `{path}` becomes encodeURIComponent of the
 *   absolute path, `root` joined with the namespace path (root "/" by
 *   default), e.g. "/api/v1/nucleus/content?path={path}&for=view". URL
 *   dependencies (omniverse://host/a/b.usd) map to their path only when
 *   `hosts` lists their host. A relative template resolves against `origin`
 *   (default: the worker's location).
 * - `baseUrl`: baseUrl + path, each segment URL-encoded (drive's
 *   /api/v1/files/{folderId}/ or /api/v1/nucleus/files/<scene folder>/).
 *   `hosts` may map a URL dependency's host to the base URL of its absolute
 *   paths: {"nucleus.example.com": "/api/v1/nucleus/files/"}.
 * Redirects are followed (drive's 302 to presigned storage keeps Range);
 * cookies never go to another origin and custom headers are not sent, so
 * same-origin cookie auth does not leak across the redirect.
 * `range` (default) reads by HTTP Range and falls back to one whole GET when
 * the server ignores Range; `range: false` always fetches whole. 404/410
 * answer "missing"; 429/503 are retried with backoff (`retry: {retries}`).
 * Requests go only to the template's or baseUrl's origin; anything else is
 * left to the caller's own resolver (answered as missing here). `credentials`:
 * "same-origin" (cookies on same-origin requests), "include" or false. */
export function urlResolver({ baseUrl, urlTemplate, root = "/", hosts = [], origin = globalThis.location?.href, headers = {}, credentials = false, range = true, retry, XMLHttpRequest: Xhr = globalThis.XMLHttpRequest, ...cache }) {
  if (!baseUrl === !urlTemplate) throw new TypeError("urlResolver needs exactly one of baseUrl and urlTemplate");
  const base = urlTemplate ? new URL(urlTemplate.replaceAll("{path}", ""), origin) : new URL(baseUrl);
  if (!/^https?:$/.test(base.protocol)) throw new TypeError("urlResolver needs an http(s) URL");
  if (urlTemplate && !urlTemplate.includes("{path}")) throw new TypeError("urlTemplate needs a {path} placeholder");
  if (urlTemplate && !root.startsWith("/")) throw new TypeError("urlResolver root must be an absolute path");
  const http = { headers, credentials, retry, spool: cache.spool, XMLHttpRequest: Xhr };
  // Joins and normalizes; null when a path climbs above "/".
  const absolute = (from, path) => {
    const parts = [];
    for (const part of `${from}/${path}`.split("/")) {
      if (!part || part === ".") continue;
      if (part === "..") { if (!parts.length) return null; parts.pop(); } else parts.push(part);
    }
    return "/" + parts.join("/");
  };
  const fromTemplate = path => path && new URL(urlTemplate.replaceAll("{path}", encodeURIComponent(path)), origin);
  const target = path => {
    if (/^[a-z][a-z0-9+.-]*:\/\//i.test(path)) {
      const url = new URL(assetFetchUrl(path));
      // Read the logical pathname from the identifier, before URL serialization
      // escapes spaces and literal percent signs for HTTP transport.
      const pathname = /^[a-z][a-z0-9+.-]*:\/\/[^/?#]*([^?#]*)/i.exec(path)[1];
      if (!urlTemplate) {
        const prefix = Array.isArray(hosts) ? null : hosts?.[url.host];
        if (prefix != null) {
          const path = absolute("/", pathname);
          return path && new URL(path.slice(1).split("/").map(encodeURIComponent).join("/"), new URL(prefix, origin ?? base));
        }
        return url.origin === base.origin ? url : null;
      }
      return (Array.isArray(hosts) ? hosts.includes(url.host) : url.host in hosts) ? fromTemplate(absolute("/", pathname)) : null;
    }
    if (!urlTemplate) return new URL(path.split("/").map(encodeURIComponent).join("/"), base);
    return fromTemplate(absolute(root, path));
  };
  const resolve = path => {
    const url = target(path);
    if (!url || url.origin !== base.origin) return null;
    const missing = error => error instanceof ByteSourceError && [404, 410].includes(error.detail?.status);
    try {
      if (!range) return httpWholeSource(url.href, http);
      try { return httpRangeSource(url.href, { ...http, ...cache }); }
      catch (error) { if (error.code === "source.range_unsupported") return httpWholeSource(url.href, http); throw error; }
    } catch (error) { if (missing(error)) return null; throw error; }
  };
  // For a root mounted beside the resolver's files: its spool, and the
  // origin its headers and credentials may go to.
  resolve.origin = base.origin;
  resolve.spool = cache.spool;
  return resolve;
}

/** Wraps any value a resolver or caller may hand over as a source: an
 * existing source, bytes, a Blob, an OPFS handle, or {url, ...options}. */
export function toByteSource(value, options = {}) {
  if (value && typeof value.read === "function" && Number.isSafeInteger(value.size) && typeof value.stats === "function") return value;
  if (value instanceof ArrayBuffer || ArrayBuffer.isView(value)) return bufferSource(value);
  if (typeof Blob !== "undefined" && value instanceof Blob) return blobSource(value, options);
  if (value && typeof value.getSize === "function" && typeof value.read === "function") return opfsSource(value, options);
  if (value && typeof value.url === "string") { const { url, ...rest } = value; return httpRangeSource(url, { ...options, ...rest }); }
  throw new TypeError("not a byte source: expected bytes, a Blob, an OPFS sync handle, {url} or a source");
}
