import { detectFormat, HEAD_BYTES } from './detect'
import { zipHandle } from './extract'
import { ASK_ABOVE_BYTES, cachedListing, gzHandle, listGz, listTarGz, tarGzHandle } from './gzip'
import type { RangeReader } from './range'
import { listTar, tarHandle } from './tar'
import { ArchiveError, type ArchiveHandle } from './types'
import { withHead } from './window'
import { readZipIndex, TAIL_BYTES } from './zip'

// Opening an archive of any format: read the first bytes, tell the format,
// list it the cheapest way that format allows. 7z and RAR load their decoder
// (sevenzip/) only here, the first time one is opened.

export type OpenResult = { handle: ArchiveHandle } | { confirm: { bytes: number; label: string } }

export type SevenZipOpener = (reader: RangeReader, format: '7z' | 'rar', head: Uint8Array, opts: { signal?: AbortSignal; name: string }) => Promise<ArchiveHandle>

export interface OpenOptions {
  /** The file's name (the format is told by its bytes first, then its name). */
  name: string
  /** Identifies the file version, for listings kept for the session. */
  key: string
  signal?: AbortSignal
  /** The person said to read all of a large .tar.gz to list it. */
  confirmed?: boolean
  onScan?: (read: number, total: number) => void
  /** Tests hand in their own (the real one loads a WebAssembly decoder in a worker). */
  sevenZip?: SevenZipOpener
}

const loadSevenZip: SevenZipOpener = async (...args) => (await import('./sevenzip/archive')).openSevenZip(...args)

export async function openArchive(reader: RangeReader, opts: OpenOptions): Promise<OpenResult> {
  const { signal } = opts
  // A small file is read whole at once (the zip reader's tail read is then answered from memory).
  const headLen = Math.min(reader.size, reader.size <= TAIL_BYTES ? reader.size : HEAD_BYTES)
  const head = headLen > 0 ? await reader.read(0, headLen, signal) : new Uint8Array(0)
  const r = withHead(reader, head)
  const found = detectFormat(head, opts.name)
  if (!found) throw new ArchiveError('not-archive', 'This file isn’t an archive this viewer can read (zip, 7z, RAR, tar or gzip).')
  if ('unsupported' in found) throw new ArchiveError('unsupported', `${found.reason} Download the archive to open it on your computer.`)
  switch (found.format) {
    case 'zip':
      return { handle: zipHandle(r, await readZipIndex(r, { signal })) }
    case 'tar': {
      const t = await listTar(r, { signal })
      return { handle: tarHandle(r, t.entries, t.totalSize) }
    }
    case 'tar.gz': {
      const hit = cachedListing(opts.key)
      // A kept listing is used only for bytes of the size it was made from (the key names the version; this also catches a key that doesn't).
      if (hit && hit.fileSize === reader.size) return { handle: tarGzHandle(r, hit) }
      if (reader.size > ASK_ABOVE_BYTES && !opts.confirmed) return { confirm: { bytes: reader.size, label: 'TAR.GZ' } }
      try {
        return { handle: tarGzHandle(r, await listTarGz(r, { key: opts.key, signal, onScan: opts.onScan })) }
      } catch (x) {
        // Gzip, but not a tar inside: one compressed file.
        if (!(x instanceof ArchiveError && x.code === 'not-archive')) throw x
      }
      return { handle: gzHandle(r, await listGz(r, head, opts.name, { signal })) }
    }
    case 'gz':
      return { handle: gzHandle(r, await listGz(r, head, opts.name, { signal })) }
    case '7z':
    case 'rar':
      return { handle: await (opts.sevenZip ?? loadSevenZip)(r, found.format, head, { signal, name: opts.name }) }
  }
}
