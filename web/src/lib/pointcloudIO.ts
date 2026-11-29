import { signedFetch } from './video'

export type RangeMode = 'range' | 'range-unverified' | 'whole' | 'refused'
type Range = { offset: number; length: number }

/** Drive validates S3's single ranges even before Content-Range is exposed by CORS.
 * The fallback is bounded here, rather than weakening the library's URL reader. */
export function pointCloudIO(options: {
  url: string
  resolveSrc?: (signal?: AbortSignal) => Promise<string>
  fileSize: number
  maxBytes: number
  signal: AbortSignal
  onBytes: (bytes: number) => void
  onMode?: (mode: RangeMode) => void
}, fetchImpl: typeof fetch = fetch) {
  const request = signedFetch(() => options.resolveSrc?.(options.signal) ?? Promise.resolve(options.url), fetchImpl)
  let whole: Promise<Uint8Array> | undefined, cached: Uint8Array | undefined
  let mode: RangeMode | undefined
  const mark = (next: RangeMode) => {
    if ((next === 'range' || next === 'range-unverified') && (mode === 'whole' || mode === 'refused')) return
    if (next === 'range' && mode === 'range-unverified') return
    options.onMode?.(mode = next)
  }
  const refused = () => {
    mark('refused')
    return new Error(`This server can’t stream it yet; it’s ${Math.ceil(options.fileSize / 1048576)} MB, over this device’s ${Math.floor(options.maxBytes / 1048576)} MB preview budget.`)
  }
  const get = async (range?: Range) => {
    const response = await request(options.url, {
      signal: options.signal, credentials: 'same-origin',
      headers: range ? { Range: `bytes=${range.offset}-${range.offset + range.length - 1}` } : undefined,
    })
    if (!response.ok) { await response.body?.cancel(); throw new Error(`This file couldn’t be opened (HTTP ${response.status}).`) }
    return response
  }
  const body = async (response: Response, limit: number) => {
    const reader = response.body!.getReader(), parts: Uint8Array[] = []
    let length = 0
    try {
      while (true) {
        const { done, value } = await reader.read()
        if (done) break
        options.onBytes(value.length); length += value.length
        if (length > limit) return undefined
        parts.push(value)
      }
    } finally { await reader.cancel() }
    const result = new Uint8Array(length)
    let at = 0
    for (const part of parts) { result.set(part, at); at += part.length }
    return result
  }
  const readWhole = (limit = options.maxBytes) => {
    if (options.fileSize > limit) return Promise.reject(refused())
    return whole ??= (async () => {
      mark('whole')
      const result = await body(await get(), limit)
      if (!result) throw refused()
      return cached = result
    })()
  }
  const slice = (bytes: Uint8Array, range: Range) => bytes.subarray(range.offset, range.offset + range.length)
  const read = async (range: Range): Promise<Uint8Array> => {
    options.signal.throwIfAborted()
    if (range.offset < 0 || range.length <= 0 || range.offset >= options.fileSize) throw new RangeError('Read outside this file.')
    if (whole) return slice(await whole, range)
    const response = await get(range)
    if (response.status === 206) {
      const remaining = options.fileSize - range.offset
      const result = await body(response, range.length)
      const validLength = result && (result.length === range.length || (range.length > remaining && result.length === remaining))
      const header = response.headers.get('Content-Range')
      const match = header?.match(/^bytes (\d+)-(\d+)\/(\d+|\*)$/)
      const validHeader = result && match && Number(match[1]) === range.offset && Number(match[2]) === range.offset + result.length - 1
      if (validLength && (header === null || validHeader)) {
        mark(header === null ? 'range-unverified' : 'range')
        return result
      }
    } else await response.body?.cancel()
    return slice(await readWhole(), range)
  }
  return {
    read, readWhole,
    // Once a header read discovers no Range support, give the library bytes directly.
    get source() { return cached ? { bytes: cached } : { path: options.url, resolve: (_path: string, range?: Range) => range ? read(range) : readWhole() } },
  }
}
