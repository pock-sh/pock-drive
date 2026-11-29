// The 7-Zip decoder (sevenzip-wasm: 7-Zip compiled to WebAssembly), driven
// for one job: list an archive, or unpack one entry. Runs inside the decoder
// worker (worker.ts) or, in tests, in Node. It never touches the network:
//
// - The archive is a sparse file in the decoder's memory file system. Only
//   the byte ranges handed in (regions) exist; a read anywhere else stops the
//   run with NeedBytes, the host fetches that range, and the run starts again
//   in a fresh instance (the decoder can't wait for the network: its reads
//   are synchronous). Output already sent is not sent twice.
// - Output files are never stored: each write to /out goes straight back to
//   the page, and past `maxOut` bytes the run stops (an archive bomb).
// - The WebAssembly heap can't grow past `maxHeap` (the module's own limit is
//   2 GiB); a decoder that wants more fails cleanly as "memory".
// - No password is ever asked for: stdin is empty, so a prompt ends the run.

export interface Region {
  start: number
  bytes: Uint8Array
}

export interface SzJob {
  op: 'list' | 'extract'
  ext: '7z' | 'rar'
  /** The archive's size (the sparse file's). */
  size: number
  /** extract: the entry's path, as the listing printed it. */
  path?: string
  /** extract: stop past this many bytes of output. */
  maxOut: number
  /** Largest WebAssembly heap allowed, in bytes. */
  maxHeap: number
  /** Fresh starts allowed for missing bytes. */
  maxAttempts?: number
}

export interface SzResult {
  exitCode: number
  out: string[]
  err: string[]
  written: number
}

export type SzErrorCode = 'need-loop' | 'memory' | 'bomb' | 'password' | 'crashed'

export class SzError extends Error {
  constructor(
    readonly code: SzErrorCode,
    message: string,
  ) {
    super(message)
    this.name = 'SzError'
  }
}

export class NeedBytes extends Error {
  constructor(
    readonly start: number,
    readonly end: number,
  ) {
    super(`bytes ${start}-${end} are not here`)
    this.name = 'NeedBytes'
  }
}

/** The parts of the archive that exist, sorted by start. */
export class Regions {
  private list: Region[] = []
  total = 0

  constructor(initial: Region[] = []) {
    for (const r of initial) this.add(r)
  }

  add(r: Region) {
    if (r.bytes.length === 0) return
    this.list.push(r)
    this.list.sort((a, b) => a.start - b.start)
    this.total += r.bytes.length
  }

  /** Copies what is here from `position` into `into`; throws NeedBytes when the first byte isn't. */
  read(position: number, length: number, size: number, into: Uint8Array, offset: number): number {
    if (position >= size || length === 0) return 0
    const end = Math.min(size, position + length)
    let best: Region | null = null
    for (const r of this.list) {
      if (r.start <= position && position < r.start + r.bytes.length && (!best || r.start + r.bytes.length > best.start + best.bytes.length)) best = r
    }
    if (!best) {
      // Ask for the whole gap up to the next region we have.
      let gapEnd = end
      for (const r of this.list) if (r.start > position) gapEnd = Math.max(end, Math.min(gapEnd, r.start))
      throw new NeedBytes(position, gapEnd)
    }
    const n = Math.min(end, best.start + best.bytes.length) - position
    into.set(best.bytes.subarray(position - best.start, position - best.start + n), offset)
    return n
  }
}

/** What runSevenZip needs from sevenzip-wasm. */
export interface SzModule {
  FS: {
    mkdir(p: string): void
    writeFile(p: string, data: Uint8Array | string): void
    lookupPath(p: string): { node: SzNode }
    getPath(node: SzNode): string
    write: (stream: { path?: string }, buffer: Uint8Array, offset: number, length: number, position?: number, canOwn?: boolean) => number
    doTruncate?: (stream: { path?: string } | null, node: SzNode, len: number) => void
  }
  callMain(args: string[]): number
}
interface SzNode {
  usedBytes: number
  stream_ops: Record<string, unknown>
}

export type SzFactory = (opts: Record<string, unknown>) => Promise<SzModule>

export interface SzIo {
  /** Bytes [start, end) are missing: resolves with regions that hold at least `start`. */
  need(start: number, end: number): Promise<Region[]>
  out(chunk: Uint8Array): void
}

const enc = new TextEncoder()

export async function runSevenZip(factory: SzFactory, compiled: () => Promise<WebAssembly.Module>, job: SzJob, regions: Regions, io: SzIo): Promise<SzResult> {
  const maxAttempts = job.maxAttempts ?? 32
  // Output already handed on (a run that restarts produces the same bytes again; they aren't sent twice).
  let sent = 0
  for (let attempt = 0; ; attempt++) {
    try {
      return await once()
    } catch (x) {
      if (!(x instanceof NeedBytes)) throw x
      if (attempt + 1 >= maxAttempts) throw new SzError('need-loop', 'The decoder kept asking for more of the archive.')
      for (const r of await io.need(x.start, x.end)) regions.add(r)
    }
  }

  async function once(): Promise<SzResult> {
    const out: string[] = []
    const err: string[] = []
    let heapRefused = false
    let pos = 0
    const mod = await factory({
      print: (l: string) => out.push(l),
      printErr: (l: string) => err.push(l),
      stdin: () => null,
      instantiateWasm(imports: Record<string, Record<string, unknown>>, done: (i: WebAssembly.Instance) => void) {
        // The heap's ceiling: the import that grows memory is wrapped (found by its name in the glue).
        for (const ns of Object.values(imports)) {
          for (const [k, f] of Object.entries(ns)) {
            if (typeof f === 'function' && f.name === '_emscripten_resize_heap') {
              ns[k] = (requested: number) => {
                if (requested >>> 0 > job.maxHeap) {
                  heapRefused = true
                  return false
                }
                return (f as (n: number) => boolean)(requested)
              }
            }
          }
        }
        compiled()
          .then((m) => WebAssembly.instantiate(m, imports as WebAssembly.Imports))
          .then(done)
        return {}
      },
    })
    const FS = mod.FS
    FS.mkdir('/w')
    FS.mkdir('/out')
    const archive = `/w/archive.${job.ext}`
    FS.writeFile(archive, new Uint8Array(0))
    const node = FS.lookupPath(archive).node
    node.usedBytes = job.size
    node.stream_ops = {
      ...node.stream_ops,
      read: (_s: unknown, buffer: Uint8Array, offset: number, length: number, position: number) => regions.read(position, length, job.size, buffer, offset),
    }
    const write = FS.write
    FS.write = (stream, buffer, offset, length, position, canOwn) => {
      if (!stream.path?.startsWith('/out/')) return write.call(FS, stream, buffer, offset, length, position, canOwn)
      if (pos + length > job.maxOut) throw new SzError('bomb', 'The entry unpacked to more than it declares.')
      // Only bytes beyond what an earlier run already sent.
      const from = Math.max(0, sent - pos)
      if (from < length) {
        // The heap view may be signed (HEAP8): copy the bytes out as they are.
        const start = buffer.byteOffset + offset + from
        io.out(new Uint8Array(buffer.buffer.slice(start, start + length - from)))
        sent = pos + length
      }
      pos += length
      return length
    }
    const truncate = FS.doTruncate
    if (truncate) FS.doTruncate = (stream, n, len) => (FS.getPath(n).startsWith('/out/') ? undefined : truncate.call(FS, stream, n, len))

    let args: string[]
    if (job.op === 'list') args = ['l', '-slt', '-sccUTF-8', '-bd', '-y', archive]
    else {
      // A list file: the name is taken literally (-spd: no wildcards), whatever it starts with.
      FS.writeFile('/w/names.txt', enc.encode(`${job.path ?? ''}\n`))
      args = ['e', '-o/out', '-spd', '-y', '-bd', '-sccUTF-8', '-scsUTF-8', archive, '@/w/names.txt']
    }
    let exitCode: number
    try {
      exitCode = mod.callMain(args)
    } catch (x) {
      if (x instanceof NeedBytes || x instanceof SzError) throw x
      if (heapRefused) throw new SzError('memory', `Unpacking this needs more memory than the ${Math.round(job.maxHeap / 1048576)} MB this viewer allows.`)
      if (out.some((l) => /Enter password/i.test(l)) || err.some((l) => /Enter password/i.test(l))) throw new SzError('password', 'This needs a password.')
      throw new SzError('crashed', [...err.slice(-3), String((x as Error)?.message ?? x)].join(' ').slice(0, 300))
    }
    // A refused allocation the decoder recovered from is fine; one it failed on is the memory limit.
    if (heapRefused && exitCode !== 0) throw new SzError('memory', `Unpacking this needs more memory than the ${Math.round(job.maxHeap / 1048576)} MB this viewer allows.`)
    return { exitCode, out, err, written: pos }
  }
}
