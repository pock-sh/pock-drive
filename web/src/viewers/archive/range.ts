import type { MediaSource } from '../source'

// Byte ranges of a drive file, read through its signed content URL (the same
// URL the preview uses, so the same permission check and audit). The archive
// viewer never downloads a whole archive: it asks for the end, the directory,
// and one entry's bytes at a time.

export interface RangeReader {
  /** The file's size in bytes. */
  readonly size: number
  /** Bytes [start, end): exactly end - start of them, or an error. */
  read(start: number, end: number, signal?: AbortSignal): Promise<Uint8Array>
  /** Bytes [start, end) as a stream; never more than end - start of them. */
  stream(start: number, end: number, signal?: AbortSignal): ReadableStream<Uint8Array>
}

export class ReadError extends Error {
  constructor(
    message: string,
    readonly code: 'no-ranges' | 'refused' | 'short' | 'network',
  ) {
    super(message)
    this.name = 'ArchiveReadError'
  }
}

/** A signed URL is good for minutes; past this age a fresh one is asked for before the next read. */
const URL_MAX_AGE_MS = 4 * 60_000

type Fetch = typeof fetch

/**
 * Range reads of a drive file, share-link file or embed. Uses `resolveSrc`
 * (the signed URL, `?redirect=0`) when the source has it, else `src` (the
 * same-origin route that redirects there). A 401/403 (an expired signature)
 * gets one fresh URL and one retry.
 */
export function httpRangeReader(source: Pick<MediaSource, 'size' | 'src' | 'resolveSrc'>, opts: { fetch?: Fetch; now?: () => number } = {}): RangeReader {
  const doFetch: Fetch = opts.fetch ?? ((...a) => fetch(...a))
  const now = opts.now ?? Date.now
  let cached: { url: Promise<string>; at: number } | null = null

  const urlFor = (fresh: boolean, signal?: AbortSignal): Promise<string> => {
    if (!source.resolveSrc) return Promise.resolve(source.src)
    if (fresh || !cached || now() - cached.at > URL_MAX_AGE_MS) {
      const url = source.resolveSrc(signal)
      cached = { url, at: now() }
      // A failed resolve isn't kept.
      url.catch(() => {
        if (cached?.url === url) cached = null
      })
    }
    return cached.url
  }

  const open = async (start: number, end: number, signal?: AbortSignal): Promise<Response> => {
    if (start < 0 || end > source.size || start > end) throw new ReadError(`Asked for bytes ${start}–${end} of a ${source.size}-byte file.`, 'short')
    for (let attempt = 0; ; attempt++) {
      const url = await urlFor(attempt > 0, signal)
      let r: Response
      try {
        r = await doFetch(url, { signal, credentials: url === source.src ? 'same-origin' : 'omit', headers: { Range: `bytes=${start}-${end - 1}` } })
      } catch (e) {
        if ((e as Error).name === 'AbortError') throw e
        throw new ReadError('The archive couldn’t be reached. Check the connection and try again.', 'network')
      }
      if ((r.status === 401 || r.status === 403) && attempt === 0) {
        void r.body?.cancel().catch(() => {})
        continue
      }
      if (r.status === 206) return r
      if (r.status === 200) {
        // The whole file came back: fine when that's what was asked for, never otherwise.
        if (start === 0 && end === source.size) return r
        void r.body?.cancel().catch(() => {})
        throw new ReadError('The storage sent the whole archive instead of a part of it, so it isn’t read here.', 'no-ranges')
      }
      void r.body?.cancel().catch(() => {})
      if (r.status === 416) throw new ReadError('The archive is shorter than the drive says (it may be truncated).', 'short')
      throw new ReadError(r.status === 401 || r.status === 403 || r.status === 404 ? 'The archive can’t be read any more (access may have changed).' : `The archive couldn’t be read (HTTP ${r.status}).`, 'refused')
    }
  }

  const limited = (r: Response, want: number): ReadableStream<Uint8Array> => {
    const body = r.body
    if (!body) {
      return new ReadableStream({
        async start(c) {
          const b = new Uint8Array(await r.arrayBuffer())
          if (b.length < want) return c.error(new ReadError('The archive ended early (it may be truncated).', 'short'))
          c.enqueue(b.subarray(0, want))
          c.close()
        },
      })
    }
    const reader = body.getReader()
    let got = 0
    return new ReadableStream<Uint8Array>({
      async pull(c) {
        if (got >= want) {
          void reader.cancel().catch(() => {})
          return c.close()
        }
        const { done, value } = await reader.read()
        if (done || !value) {
          if (got < want) return c.error(new ReadError('The archive ended early (it may be truncated).', 'short'))
          return c.close()
        }
        const take = Math.min(value.length, want - got)
        got += take
        c.enqueue(take === value.length ? value : value.subarray(0, take))
      },
      cancel(reason) {
        return reader.cancel(reason)
      },
    })
  }

  return {
    size: source.size,
    async read(start, end, signal) {
      const r = await open(start, end, signal)
      const want = end - start
      const out = new Uint8Array(want)
      let at = 0
      const reader = limited(r, want).getReader()
      for (;;) {
        const { done, value } = await reader.read()
        if (done) break
        out.set(value, at)
        at += value.length
      }
      if (at !== want) throw new ReadError('The archive ended early (it may be truncated).', 'short')
      return out
    },
    stream(start, end, signal) {
      let inner: ReadableStreamDefaultReader<Uint8Array> | null = null
      return new ReadableStream<Uint8Array>({
        async pull(c) {
          if (!inner) inner = limited(await open(start, end, signal), end - start).getReader()
          const { done, value } = await inner.read()
          if (done) c.close()
          else c.enqueue(value)
        },
        cancel(reason) {
          return inner?.cancel(reason)
        },
      })
    },
  }
}
