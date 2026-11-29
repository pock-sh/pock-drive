import { describe, expect, it, vi } from 'vitest'
import { MAX_READ, abortable, memorySource, packageEntries, probeMaterialPackage, readEntry, urlSource, withTimeout } from './materialSource'
import { ZIP_TAIL } from './materialPackage'
import { packageLayer, samplePackage, sampleManifest, usdz } from '../test/usdz'

/** A fetch over these bytes that answers Range (or ignores it), counting requests. */
function server(bytes: Uint8Array, opts: { ranges?: boolean; expireFirst?: boolean } = {}) {
  const calls: { url: string; range: string | null }[] = []
  let expired = !!opts.expireFirst
  const impl = vi.fn(async (url: string | URL | Request, init?: RequestInit) => {
    const range = (init?.headers as Record<string, string> | undefined)?.Range ?? null
    calls.push({ url: String(url), range })
    if (init?.signal?.aborted) throw new DOMException('Aborted', 'AbortError')
    if (expired) {
      expired = false
      return new Response('expired', { status: 403 })
    }
    const m = opts.ranges !== false && range ? /bytes=(\d+)-(\d+)/.exec(range) : null
    if (m) return new Response(bytes.slice(Number(m[1]), Number(m[2]) + 1), { status: 206 })
    return new Response(bytes.slice(), { status: 200 })
  })
  return { impl: impl as unknown as typeof fetch, calls }
}

/** A server that ignores Range and streams the whole file in 64 KiB chunks, counting what is pulled from it. */
function wholeOnly(bytes: Uint8Array) {
  const pulled = { bytes: 0, requests: 0 }
  const impl = (async () => {
    pulled.requests++
    let off = 0
    const body = new ReadableStream<Uint8Array>({
      pull(c) {
        if (off >= bytes.length) return c.close()
        const n = Math.min(65536, bytes.length - off)
        c.enqueue(bytes.slice(off, off + n))
        off += n
        pulled.bytes += n
      },
    })
    return new Response(body, { status: 200 })
  }) as unknown as typeof fetch
  return { impl, pulled }
}

/** A package padded to `mb` MB with a blob after its layers (the directory is at the very end). */
function bigPackage(layer: string, mb: number, more: [string, string][] = []) {
  return usdz([['material.usda', layer], ...more, ['blob.bin', new Uint8Array(mb * 1024 * 1024)]])
}

describe('probing a .usdz', () => {
  it('finds a material package from its root layer and directory; a small one comes whole with the first read', async () => {
    const z = samplePackage()
    const { impl, calls } = server(z)
    const src = urlSource(async () => 'https://store.example/pkg.usdz', z.length, {}, impl)
    const probe = await probeMaterialPackage(src)
    expect(probe?.root).toBe('material.usda')
    expect(probe?.layer).toContain('olsyn_manifestJson')
    expect(probe?.entries.size).toBe(9)
    expect(calls.map((c) => c.range)).toEqual([`bytes=0-${z.length - 1}`])
  })

  it('a big package: the start, then the directory at the end', async () => {
    const z = bigPackage(packageLayer(), 2)
    const { impl, calls } = server(z)
    const src = urlSource(async () => 'u', z.length, {}, impl)
    expect(await probeMaterialPackage(src)).not.toBeNull()
    expect(calls.map((c) => c.range)).toEqual(['bytes=0-65535', `bytes=${z.length - 22 - 0xffff}-${z.length - 1}`])
    expect(src.fetched).toBeLessThan(160 * 1024)
  })

  it('says model for a stage with geometry, a usdc root, or anything that isn’t a zip', async () => {
    expect(await probeMaterialPackage(memorySource(samplePackage({ geometry: true })))).toBeNull()
    expect(await probeMaterialPackage(memorySource(usdz([['scene.usdc', 'PXR-USDC']])))).toBeNull()
    expect(await probeMaterialPackage(memorySource(new TextEncoder().encode('#usda 1.0\n')))).toBeNull()
  })

  it('says model when the root brings in another layer (where geometry could be)', async () => {
    for (const arc of ['subLayers = [@./geo.usdc@]', 'references = @./geo.usda@', 'payload = @geo.usdz@</World>']) {
      const layer = packageLayer().replace('(\n', `(\n    ${arc}\n`)
      expect(await probeMaterialPackage(memorySource(usdz([['material.usda', layer]]))), arc).toBeNull()
    }
    const ref = packageLayer().replace('def Scope "Materials"\n{', 'def Scope "Materials" (\n    references = @./geo.usda@\n)\n{')
    expect(await probeMaterialPackage(memorySource(usdz([['material.usda', ref]])))).toBeNull()
  })

  it('a side layer (provenance) is read and must draw nothing; a binary, big or extra layer makes it a model', async () => {
    const ok = usdz([['material.usda', packageLayer()], ['provenance/provenance.usda', '#usda 1.0\n(\n customLayerData = { string source = "opal" }\n)\n']])
    expect(await probeMaterialPackage(memorySource(ok))).not.toBeNull()
    const geo = usdz([['material.usda', packageLayer()], ['extra.usda', '#usda 1.0\ndef Mesh "m" {}\n']])
    expect(await probeMaterialPackage(memorySource(geo))).toBeNull()
    const composes = usdz([['material.usda', packageLayer()], ['extra.usda', '#usda 1.0\n(\n subLayers = [@x.usdc@]\n)\n']])
    expect(await probeMaterialPackage(memorySource(composes))).toBeNull()
    const binary = usdz([['material.usda', packageLayer()], ['geo.usdc', 'PXR-USDC']])
    expect(await probeMaterialPackage(memorySource(binary))).toBeNull()
    const many = usdz([['material.usda', packageLayer()], ...[1, 2, 3, 4, 5].map((i): [string, string] => [`p${i}.usda`, '#usda 1.0\n'])])
    expect(await probeMaterialPackage(memorySource(many))).toBeNull()
  })

  it('reads a root layer bigger than the first range with one more read', async () => {
    const layer = `#usda 1.0\n(\n defaultPrim = "Materials"\n string olsyn_manifestJson = "{}"\n ${'doc = """' + 'x'.repeat(70_000) + '"""'}\n)\n`
    const big = bigPackage(layer, 1)
    const { impl, calls } = server(big)
    const probe = await probeMaterialPackage(urlSource(async () => 'u', big.length, {}, impl))
    expect(probe).not.toBeNull()
    // The start, the whole root layer, the directory.
    expect(calls).toHaveLength(3)
  })

  it('stops after the first read when that already shows a stage', async () => {
    const layer = `#usda 1.0\n(\n defaultPrim = "World"\n)\ndef Mesh "m" {}\n${'# pad\n'.repeat(40_000)}`
    const z = bigPackage(layer, 1)
    const { impl, calls } = server(z)
    expect(await probeMaterialPackage(urlSource(async () => 'u', z.length, {}, impl))).toBeNull()
    expect(calls).toHaveLength(1)
  })

  it('says model, never reading the file whole, when the server ignores Range', async () => {
    // A 50 MB geometry usdz with a 200 KB text root, and a 50 MB material package: only the start is pulled.
    const stage = bigPackage(`#usda 1.0\n(\n defaultPrim = "Materials"\n string olsyn_manifestJson = "{}"\n)\n${'# pad\n'.repeat(200_000 / 6)}`, 50)
    const pkg = bigPackage(packageLayer(), 50)
    for (const z of [stage, pkg]) {
      const { impl, pulled } = wholeOnly(z)
      const src = urlSource(async () => 'u', z.length, {}, impl)
      expect(await probeMaterialPackage(src)).toBeNull()
      expect(pulled.requests).toBe(1)
      // The 64 KiB asked for, and at most the chunk in flight when the reply is cancelled.
      expect(pulled.bytes).toBeLessThanOrEqual(3 * 65536)
      expect(src.fetched).toBeLessThanOrEqual(65536)
    }
  })

  it('a small package from a server that ignores Range still opens: the start held all of it', async () => {
    const z = samplePackage()
    const { impl, pulled } = wholeOnly(z)
    const src = urlSource(async () => 'u', z.length, {}, impl)
    expect(await probeMaterialPackage(src)).not.toBeNull()
    expect(pulled.requests).toBe(1)
    const e = [...(await packageEntries(src)).values()][1]!
    expect((await readEntry(src, e)).length).toBe(4)
    expect(pulled.requests).toBe(1)
  })

  it('asks for the URL again once when it has expired', async () => {
    const z = samplePackage()
    const { impl } = server(z, { expireFirst: true })
    const url = vi.fn(async () => 'signed')
    const src = urlSource(url, z.length, { 'X-Scene-Open': 'o1' }, impl)
    expect(await probeMaterialPackage(src)).not.toBeNull()
    expect(url).toHaveBeenCalledTimes(2)
    expect((impl as unknown as { mock: { calls: [string, RequestInit][] } }).mock.calls[1]![1].headers).toMatchObject({ 'X-Scene-Open': 'o1' })
  })

  it('a failed download is model to the probe and plain words to a read', async () => {
    const src = urlSource(async () => 'u', 10, {}, (async () => new Response('', { status: 500 })) as unknown as typeof fetch)
    expect(await probeMaterialPackage(src)).toBeNull()
    await expect(src.read(0, 10)).rejects.toThrow(/Couldn’t download the package \(500\)/)
  })
})

describe('the URL', () => {
  it('a failed ask isn’t kept: the next read asks again', async () => {
    const z = samplePackage()
    const { impl } = server(z)
    let n = 0
    const url = vi.fn(async () => {
      if (++n === 1) throw new Error('offline')
      return 'signed'
    })
    const src = urlSource(url, z.length, {}, impl)
    await expect(src.read(0, 4)).rejects.toThrow('offline')
    expect((await src.read(0, 4)).length).toBe(4)
    expect(await src.href()).toBe('signed')
    expect(url).toHaveBeenCalledTimes(2)
  })

  it('a read given up on doesn’t spoil the URL for the next', async () => {
    const z = samplePackage()
    const { impl } = server(z)
    const url = vi.fn(async () => 'signed')
    const src = urlSource(url, z.length, {}, impl)
    const abort = new AbortController()
    abort.abort()
    await expect(src.read(0, 4, abort.signal)).rejects.toThrow()
    expect((await src.read(0, 4)).length).toBe(4)
    expect(url).toHaveBeenCalledTimes(1)
  })
})

describe('reading a package in ranges', () => {
  it('reads the directory from the end, then only the entries asked for', async () => {
    const z = samplePackage()
    const { impl, calls } = server(z)
    const src = urlSource(async () => 'u', z.length, {}, impl)
    const entries = await packageEntries(src)
    expect([...entries.keys()].filter((n) => n.startsWith('textures/'))).toHaveLength(8)
    const e = [...entries.values()].find((x) => x.name.endsWith('1.png'))!
    const before = src.fetched
    expect((await readEntry(src, e)).length).toBe(4)
    expect(calls).toHaveLength(2)
    // One entry: its header, a little slack and its 4 bytes.
    expect(src.fetched - before).toBeLessThan(30 + e.name.length + 128 + 4 + 1)
    expect(calls[1]!.range).toBe(`bytes=${e.offset}-${e.offset + 30 + e.name.length + 128 + 4 - 1}`)
  })

  it('refuses an entry over its budget, or one that says it runs past the file, before fetching it', async () => {
    const z = samplePackage()
    const { impl, calls } = server(z)
    const src = urlSource(async () => 'u', z.length, {}, impl)
    const e = [...(await packageEntries(memorySource(z))).values()][1]!
    await expect(readEntry(src, e, undefined, 3)).rejects.toMatchObject({ code: 'package.entry_too_big' })
    await expect(readEntry(src, { ...e, compressedSize: 0xfffffff0 })).rejects.toMatchObject({ code: 'package.entry_too_big' })
    expect(calls).toHaveLength(0)
  })

  it('refuses any one read over MAX_READ without fetching', async () => {
    const { impl, calls } = server(new Uint8Array(4))
    const src = urlSource(async () => 'u', MAX_READ * 2, {}, impl)
    await expect(src.read(0, MAX_READ + 1)).rejects.toMatchObject({ code: 'package.read_too_big' })
    expect(calls).toHaveLength(0)
  })

  it('a server that sends more than the range asked for is refused, without reading on', async () => {
    const z = samplePackage()
    const impl = (async () => new Response(z.slice(), { status: 206 })) as unknown as typeof fetch
    const src = urlSource(async () => 'u', z.length, {}, impl)
    await expect(src.read(0, 10)).rejects.toMatchObject({ code: 'package.range' })
    expect(src.fetched).toBe(11)
  })

  it('the manifest the probe read is the sample’s', async () => {
    const probe = await probeMaterialPackage(memorySource(samplePackage()))
    expect(probe?.layer).toContain(sampleManifest().materials[0]!.id)
  })

  it('an absurd zip directory is refused after the tail, never fetched (and the probe says model)', async () => {
    // 64 bytes ending in an end record that claims a directory past MAX_CENTRAL_DIRECTORY.
    const z = new Uint8Array(64)
    const v = new DataView(z.buffer)
    v.setUint32(42, 0x06054b50, true)
    v.setUint16(50, 10, true)
    v.setUint32(54, 32 * 1024 * 1024, true)
    v.setUint32(58, 0, true)
    const { impl, calls } = server(z)
    const src = urlSource(async () => 'u', z.length, {}, impl)
    await expect(packageEntries(src)).rejects.toMatchObject({ code: 'package.directory_too_big' })
    expect(calls).toHaveLength(1)
    // In a big file the directory would be a read of its own: it's refused before that read.
    const big = 64 * 1024 * 1024
    const reads: [number, number][] = []
    const tailOnly = {
      size: big,
      fetched: 0,
      read: async (s: number, e: number) => {
        reads.push([s, e])
        const out = new Uint8Array(e - s)
        out.set(z, out.length - z.length)
        return out
      },
    }
    await expect(packageEntries(tailOnly)).rejects.toMatchObject({ code: 'package.directory_too_big' })
    expect(reads).toEqual([[big - ZIP_TAIL, big]])
  })
})

describe('timeouts and giving up', () => {
  it('withTimeout aborts the work and rejects with a PackageError when it runs long', async () => {
    let seen: AbortSignal | undefined
    const p = withTimeout((s) => ((seen = s), new Promise<never>(() => {})), 20, undefined, 'package.url_timeout')
    await expect(p).rejects.toMatchObject({ code: 'package.url_timeout' })
    expect(seen?.aborted).toBe(true)
    expect(await withTimeout(async () => 'fast', 1000)).toBe('fast')
    await expect(withTimeout(async () => Promise.reject(new Error('boom')), 1000)).rejects.toThrow('boom')
  })

  it('withTimeout follows an outer abort', async () => {
    const outer = new AbortController()
    let seen: AbortSignal | undefined
    const p = withTimeout((s) => ((seen = s), new Promise<never>(() => {})), 10_000, outer.signal)
    outer.abort()
    await expect(p).rejects.toMatchObject({ name: 'AbortError' })
    expect(seen?.aborted).toBe(true)
    await expect(withTimeout(async () => 1, 10_000, outer.signal)).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('abortable stops waiting on abort, and passes results and errors through', async () => {
    const a = new AbortController()
    const p = abortable(new Promise<never>(() => {}), a.signal)
    a.abort()
    await expect(p).rejects.toMatchObject({ name: 'AbortError' })
    expect(await abortable(Promise.resolve(3), new AbortController().signal)).toBe(3)
    await expect(abortable(Promise.reject(new Error('x')))).rejects.toThrow('x')
  })

  it('a signed-URL ask that hangs times out (aborting it), and the next read asks again', async () => {
    const z = samplePackage()
    const { impl, calls } = server(z)
    const signals: (AbortSignal | undefined)[] = []
    let n = 0
    const url = vi.fn((signal?: AbortSignal) => {
      signals.push(signal)
      return ++n === 1 ? new Promise<string>(() => {}) : Promise.resolve('signed')
    })
    const src = urlSource(url, z.length, {}, impl, 20)
    await expect(src.read(0, 4)).rejects.toMatchObject({ code: 'package.url_timeout' })
    expect(signals[0]?.aborted).toBe(true)
    expect(calls).toHaveLength(0)
    expect((await src.read(0, 4)).length).toBe(4)
    expect(url).toHaveBeenCalledTimes(2)
  })

  it('a hung ask times the probe out to “model” rather than hanging it', async () => {
    const z = samplePackage()
    const src = urlSource(() => new Promise<string>(() => {}), z.length, {}, server(z).impl, 20)
    expect(await probeMaterialPackage(src)).toBeNull()
  })

  it('a read given up on stops waiting for a slow ask (which goes on for the next read)', async () => {
    const z = samplePackage()
    const { impl } = server(z)
    let release!: (u: string) => void
    const url = vi.fn(() => new Promise<string>((r) => (release = r)))
    const src = urlSource(url, z.length, {}, impl)
    const abort = new AbortController()
    const first = src.read(0, 4, abort.signal)
    abort.abort()
    await expect(first).rejects.toMatchObject({ name: 'AbortError' })
    const second = src.read(0, 4)
    release('signed')
    expect((await second).length).toBe(4)
    expect(url).toHaveBeenCalledTimes(1)
  })
})
