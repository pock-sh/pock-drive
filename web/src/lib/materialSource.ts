// Reading a library material package (lib/materialPackage.ts) from where the file is, fetching only what's needed:
// its root layer (the first entry), the zip directory at its end, then the textures of the tier being shown. Each is
// a Range request. A server that ignores Range is never read whole: the start of the file is taken from its reply and
// the rest dropped, and anything past that is refused (the file opens in the 3D viewer instead). No three here:
// Preview uses the probe to choose the viewer, so this ships in the main bundle.

import { MAX_ROOT_LAYER, MAX_SIDE_LAYER, PackageError, ZIP_TAIL, checkCentralDirectory, isMaterialPackageLayer, readCentralDirectory, readEndRecord, readLocalHeader, sideLayerOk, sideLayers, type ZipEntry } from './materialPackage'

export interface ByteSource {
  readonly size: number
  /** Bytes [start, end) of the file. */
  read(start: number, end: number, signal?: AbortSignal): Promise<Uint8Array>
  /** Bytes fetched so far (for the viewer's note). */
  readonly fetched: number
}

/** A file at a URL: its reads, and the URL they use (shared with a viewer that opens the file after the probe). */
export interface UrlSource extends ByteSource {
  /** The URL, asked for once and shared (a signed URL is one preview in the drive's audit). */
  href(): Promise<string>
}

/** The most one entry can be (a 2k texture is a few MB; 64 MB is well past any tier this preview reads). */
export const MAX_ENTRY = 64 * 1024 * 1024
/** The most any one read asks for: an entry and its header. */
export const MAX_READ = MAX_ENTRY + 64 * 1024

/** How long asking for the file's (signed) URL may take before it's given up on (and asked again by the next read). */
export const SIGN_TIMEOUT_MS = 10_000

function abortError(): DOMException {
  return new DOMException('Aborted', 'AbortError')
}

/**
 * `run`, given up on after `ms`: its signal aborts and the promise rejects with a PackageError (`code`). `outer`
 * aborting aborts it too (rejecting with an AbortError). The timer goes once it settles.
 */
export function withTimeout<T>(run: (signal: AbortSignal) => Promise<T>, ms: number, outer?: AbortSignal, code = 'package.timeout'): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const abort = new AbortController()
    if (outer?.aborted) return reject(abortError())
    const onOuter = () => {
      abort.abort()
      reject(abortError())
    }
    const timer = setTimeout(() => {
      abort.abort()
      reject(new PackageError(code, `It took more than ${Math.round(ms / 1000)} s to answer.`))
    }, ms)
    outer?.addEventListener('abort', onOuter, { once: true })
    const done = () => {
      clearTimeout(timer)
      outer?.removeEventListener('abort', onOuter)
    }
    let p: Promise<T>
    try {
      p = run(abort.signal)
    } catch (e) {
      done()
      return reject(e)
    }
    p.then(
      (v) => {
        done()
        resolve(v)
      },
      (e) => {
        done()
        reject(e)
      },
    )
  })
}

/** `p`, or an AbortError as soon as `signal` aborts (`p` itself goes on: it may be shared). */
export function abortable<T>(p: Promise<T>, signal?: AbortSignal): Promise<T> {
  if (!signal) return p
  if (signal.aborted) return Promise.reject(abortError())
  return new Promise<T>((resolve, reject) => {
    const onAbort = () => reject(abortError())
    signal.addEventListener('abort', onAbort, { once: true })
    p.then(
      (v) => {
        signal.removeEventListener('abort', onAbort)
        resolve(v)
      },
      (e) => {
        signal.removeEventListener('abort', onAbort)
        reject(e)
      },
    )
  })
}

/** Bytes in memory (a dropped file, tests). */
export function memorySource(bytes: Uint8Array): ByteSource {
  return { size: bytes.length, fetched: 0, read: async (start, end) => bytes.subarray(start, Math.min(end, bytes.length)) }
}

/**
 * A file at a URL, read in ranges. `url` is asked once and shared; a failed ask isn't kept (the next read asks again),
 * and a 401/403 asks again once (a signed URL that expired). An ask taking longer than `signTimeoutMs` is aborted and
 * fails (the next read asks again); a read given up on stops waiting for it. Same-origin credentials, as the 3D viewer
 * fetches; `headers` go with each request.
 */
export function urlSource(
  url: (signal?: AbortSignal) => Promise<string>,
  size: number,
  headers: Record<string, string> = {},
  fetchImpl: typeof fetch = (...a) => fetch(...a),
  signTimeoutMs: number = SIGN_TIMEOUT_MS,
): UrlSource {
  let href: Promise<string> | null = null
  /** The server answers Range (until it shows it doesn't). */
  let ranges = true
  /** What a server that ignores Range gave of the file's start. */
  let prefix: Uint8Array | null = null
  let fetched = 0
  // Not tied to one read's signal: the URL is shared, and a read given up on mustn't spoil it for the next.
  const sign = () => {
    const p = (href ??= withTimeout((s) => url(s), signTimeoutMs, undefined, 'package.url_timeout'))
    p.catch(() => {
      if (href === p) href = null
    })
    return p
  }
  const get = async (range: string, signal?: AbortSignal, retry = true): Promise<Response> => {
    const asked = sign()
    const r = await fetchImpl(await abortable(asked, signal), { signal, credentials: 'same-origin', headers: { ...headers, Range: range } })
    if ((r.status === 401 || r.status === 403) && retry) {
      void r.body?.cancel().catch(() => {})
      if (href === asked) href = null
      return get(range, signal, false)
    }
    if (!r.ok) {
      void r.body?.cancel().catch(() => {})
      throw new PackageError('package.fetch', `Couldn’t download the package (${r.status}).`)
    }
    return r
  }
  const noRanges = () => new PackageError('package.no_ranges', 'The server sends this file only whole, so the material preview can’t read it in parts.')
  return {
    size,
    get fetched() {
      return fetched
    },
    href: sign,
    async read(start, end, signal) {
      end = Math.min(end, size)
      if (end <= start) return new Uint8Array(0)
      if (end - start > MAX_READ) throw new PackageError('package.read_too_big', `A part of the package is too big to read (${end - start} bytes).`)
      if (!ranges) {
        if (prefix && end <= prefix.length) return prefix.subarray(start, end)
        throw noRanges()
      }
      const r = await get(`bytes=${start}-${end - 1}`, signal)
      if (r.status === 206) {
        // At most one byte more than asked: enough to tell a wrong answer without reading it all.
        const b = r.body ? await readPrefix(r.body, end - start + 1) : new Uint8Array(await r.arrayBuffer())
        fetched += b.length
        if (b.length !== end - start) throw new PackageError('package.range', 'The server answered a different range than asked for.')
        return b
      }
      // Range ignored: the whole file is coming. Only the start is taken (the bytes asked for, then the reply is
      // cancelled); a read further in can't be answered without the whole file, which is never fetched.
      ranges = false
      if (start !== 0 || !r.body) {
        void r.body?.cancel().catch(() => {})
        throw noRanges()
      }
      const b = await readPrefix(r.body, end)
      fetched += b.length
      prefix = b.length >= end ? b.subarray(0, end) : b
      if (b.length < end) throw new PackageError('package.range', 'The server sent less of the file than its size.')
      return prefix
    },
  }
}

/** Up to `n` bytes from the start of a body (a chunk's overrun is dropped), then the rest is cancelled. */
async function readPrefix(body: ReadableStream<Uint8Array>, n: number): Promise<Uint8Array> {
  const reader = body.getReader()
  const parts: Uint8Array[] = []
  let got = 0
  try {
    while (got < n) {
      const { done, value } = await reader.read()
      if (done) break
      const take = value.length > n - got ? value.subarray(0, n - got) : value
      parts.push(take)
      got += take.length
    }
  } finally {
    void reader.cancel().catch(() => {})
  }
  const out = new Uint8Array(got)
  let at = 0
  for (const p of parts) {
    out.set(p, at)
    at += p.length
  }
  return out
}

/** The first read: a package's root layer is a few tens of KB at the start of the file. */
const HEAD = 64 * 1024

export interface PackageProbe {
  /** The root layer's name in the package (`material.usda`). */
  root: string
  /** The root layer's text. */
  layer: string
  /** The package's entries, by name (its zip directory). */
  entries: Map<string, ZipEntry>
}

/** Already not a package: geometry, or a default prim other than Materials, in the part of the layer read so far. */
const NOT_A_PACKAGE = /\bdefaultPrim\s*=\s*"(?!Materials")|\bdef\s+(?:Mesh|Points|BasisCurves|PointInstancer)\b/

/**
 * Is this `.usdz` a library material package? Reads its first entry (64 KB, more only for a bigger root layer up to
 * MAX_ROOT_LAYER), its zip directory (the end of the file) and any small side layer: a root layer that is a package's
 * and nothing in the zip that draws. null: open it as a model, as before (a stage, a usdc root, a server that won't
 * read in parts…).
 */
export async function probeMaterialPackage(src: ByteSource, signal?: AbortSignal): Promise<PackageProbe | null> {
  try {
    let head = await src.read(0, Math.min(HEAD, src.size), signal)
    const local = readLocalHeader(head)
    if (!local || local.method !== 0 || !/\.usda$/i.test(local.name)) return null
    if (local.compressedSize > MAX_ROOT_LAYER) return null
    if (NOT_A_PACKAGE.test(new TextDecoder().decode(head.subarray(local.dataStart, Math.min(local.dataEnd, head.length))))) return null
    if (local.dataEnd > head.length) head = await src.read(0, local.dataEnd, signal)
    if (head.length < local.dataEnd) return null
    const layer = new TextDecoder().decode(head.subarray(local.dataStart, local.dataEnd))
    if (!isMaterialPackageLayer(layer)) return null
    // Nothing else in the zip may draw: the root composes no other layer, and any other USD layer (provenance) is
    // read and must hold no geometry or composition either.
    // A small package came whole with the first read: nothing more is fetched for it.
    const rest = head.length >= src.size ? memorySource(head) : src
    const entries = await packageEntries(rest, signal)
    const side = sideLayers(entries.values(), local.name)
    if (!side) return null
    const texts = await Promise.all(side.map(async (e) => new TextDecoder().decode(await readEntry(rest, e, signal, MAX_SIDE_LAYER))))
    return texts.every(sideLayerOk) ? { root: local.name, layer, entries } : null
  } catch (e) {
    if (e instanceof PackageError) return null
    throw e
  }
}

/** A package's entries, by name (its zip directory, read from the end of the file). */
export async function packageEntries(src: ByteSource, signal?: AbortSignal): Promise<Map<string, ZipEntry>> {
  const tailStart = Math.max(0, src.size - ZIP_TAIL)
  const tail = await src.read(tailStart, src.size, signal)
  const end = readEndRecord(tail)
  // Bounded before anything is fetched or allocated for it.
  checkCentralDirectory(end, src.size)
  const cd = end.cdOffset >= tailStart ? tail.subarray(end.cdOffset - tailStart, end.cdOffset - tailStart + end.cdSize) : await src.read(end.cdOffset, end.cdOffset + end.cdSize, signal)
  return new Map(readCentralDirectory(cd).map((e) => [e.name, e]))
}

/** One entry's bytes (stored entries only, as a usdz requires), refused before any fetch when over `maxBytes`. */
export async function readEntry(src: ByteSource, e: ZipEntry, signal?: AbortSignal, maxBytes: number = MAX_ENTRY): Promise<Uint8Array> {
  if (e.method !== 0) throw new PackageError('package.compressed', `${e.name} is compressed inside the package; a USDZ stores its files uncompressed.`)
  if (e.compressedSize > maxBytes || e.offset + e.compressedSize > src.size) {
    throw new PackageError('package.entry_too_big', `${e.name} is ${e.compressedSize} bytes, more than this preview reads for it.`)
  }
  // The local header's extra field (a usdz's alignment padding) can differ from the directory's: read some slack.
  const guess = 30 + new TextEncoder().encode(e.name).length + 128
  let b = await src.read(e.offset, e.offset + guess + e.compressedSize, signal)
  let h = readLocalHeader(b)
  if (!h) throw new PackageError('package.entry', `${e.name} can’t be read from the package.`)
  if (h.dataStart + e.compressedSize > b.length) {
    b = await src.read(e.offset, e.offset + h.dataStart + e.compressedSize, signal)
    h = readLocalHeader(b)!
  }
  return b.subarray(h.dataStart, h.dataStart + e.compressedSize)
}
