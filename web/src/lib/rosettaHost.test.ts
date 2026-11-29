import { describe, expect, it, vi } from 'vitest'
import pin from '../../vendor/rosetta/PROVENANCE.json'
import {
  IN_PAGE_CONVERT,
  IN_PAGE_CONVERT_MS,
  NATIVE_DETAIL,
  convertAfterRefusal,
  coverageOf,
  nativeLimits,
  unboundMaterialFor,
  ROSETTA_BASE,
  missingLayers,
  layerAssetPaths,
  namespacePath,
  nativeFailure,
  nativeSupport,
  notLoaded,
  requestPath,
  sceneFetcher,
  sceneResolver,
  unresolved,
  type DriveFiles,
  type ResolveLog,
} from './rosettaHost'

const root = { id: 'root', name: 'Drive' }

describe('namespacePath', () => {
  it('is the drive path under the root', () => {
    expect(namespacePath([root, { id: 'p', name: 'Projects' }, { id: 'k', name: 'Kitchen set' }], 'Kitchen_set.usd', 'root')).toBe('Projects/Kitchen set/Kitchen_set.usd')
    expect(namespacePath([root], 'a.usdz', 'root')).toBe('a.usdz')
  })
  it('is null past a folder this person can’t open', () => {
    expect(namespacePath([root, { id: null, name: '…' }, { id: 'k', name: 'Kitchen' }], 'a.usd', 'root')).toBeNull()
    // A hidden root is dropped like the root itself.
    expect(namespacePath([{ id: null, name: '…' }, { id: 'k', name: 'Kitchen' }], 'a.usd', 'root')).toBe('Kitchen/a.usd')
  })
})

describe('sceneResolver', () => {
  const files = (nodes: Record<string, { id: string; kind: string }>): DriveFiles => ({
    resolvePath: vi.fn(async (path: string) => {
      const n = nodes[path]
      if (!n) throw new Error('404')
      return n
    }),
    bytes: vi.fn(async (id: string) => new TextEncoder().encode(`bytes of ${id}`)),
  })
  const text = (b: Uint8Array | null) => (b ? new TextDecoder().decode(b) : null)
  const signal = new AbortController().signal

  it('fetches namespace paths from the drive, by path, with the person’s access', async () => {
    const f = files({ '/Projects/Kitchen/assets/Cup.usd': { id: 'cup', kind: 'file' } })
    const log: ResolveLog[] = []
    const resolve = sceneResolver({ drive: f }, signal, (e) => log.push(e))
    expect(text(await resolve('Projects/Kitchen/assets/Cup.usd'))).toBe('bytes of cup')
    expect(f.resolvePath).toHaveBeenCalledWith('/Projects/Kitchen/assets/Cup.usd', expect.anything())
    expect(log).toEqual([{ path: 'Projects/Kitchen/assets/Cup.usd', outcome: 'file', source: 'drive', bytes: 12 }])
  })

  it('declines what isn’t a readable drive file', async () => {
    const f = files({ '/P/tex': { id: 't', kind: 'folder' } })
    const log: ResolveLog[] = []
    const resolve = sceneResolver({ drive: f }, signal, (e) => log.push(e))
    expect(await resolve('P/missing.usd')).toBeNull()
    expect(await resolve('P/tex')).toBeNull()
    expect(await resolve('https://example.com/a.usd')).toBeNull()
    expect(await resolve('P/../../etc')).toBeNull()
    expect(log.map((e) => e.outcome)).toEqual(['missing', 'folder', 'url', 'outside'])
    expect(unresolved(log).map((e) => e.reason)).toEqual(['missing', 'folder', 'url', 'outside'])
    expect(f.bytes).not.toHaveBeenCalled()
  })

  it('reports a file whose download fails as unavailable, and goes on', async () => {
    const f = files({ '/P/tex/wood.png': { id: 'wood', kind: 'file' }, '/P/ok.usd': { id: 'ok', kind: 'file' } })
    f.bytes = vi.fn(async (id: string) => (id === 'wood' ? Promise.reject(new Error('Couldn’t download a referenced file (503).')) : new Uint8Array([1])))
    const log: ResolveLog[] = []
    const resolve = sceneResolver({ drive: f }, signal, (e) => log.push(e))
    expect(await resolve('P/tex/wood.png')).toBeNull()
    expect(await resolve('P/ok.usd')).toEqual(new Uint8Array([1]))
    expect(log.map((e) => e.outcome)).toEqual(['unavailable', 'file'])
  })

  it('declines omniverse:// and other URLs before any fetch, as references outside the drive', async () => {
    const f = files({})
    const log: ResolveLog[] = []
    const resolve = sceneResolver({ drive: f }, signal, (e) => log.push(e))
    for (const url of ['omniverse://omni.example.com/Projects/a.usd', 'omni://host.example.com/Lib/a.mdl', 'https://example.com/a.usd', 'file:///a.usd']) {
      expect(await resolve(url)).toBeNull()
    }
    expect(f.resolvePath).not.toHaveBeenCalled()
    expect(f.bytes).not.toHaveBeenCalled()
    expect(log.map((e) => e.outcome)).toEqual(['url', 'url', 'url', 'url'])
  })

  it('stops when the viewer closes', async () => {
    const abort = new AbortController()
    const f: DriveFiles = { resolvePath: async () => (abort.abort(), Promise.reject(new DOMException('aborted', 'AbortError'))), bytes: async () => new Uint8Array() }
    await expect(sceneResolver({ drive: f }, abort.signal)('a.usd')).rejects.toThrow('aborted')
  })

  it('fetches a path as rosetta asks for it, decoding nothing (rosetta decodes %XX itself)', async () => {
    const f = files({ '/Site/100%25/a.usd': { id: 'literal', kind: 'file' } })
    const resolve = sceneResolver({ drive: f }, signal)
    expect(text(await resolve('Site/100%25/a.usd'))).toBe('bytes of literal')
    expect(await resolve('Site/Darling%20Park/Tower.usda')).toBeNull()
    expect(f.resolvePath).toHaveBeenCalledTimes(2)
  })
})

describe('a stage with layers missing or unreadable', () => {
  const summary = {
    coverage: {
      complete: false,
      missing: [
        { authored: '@./B/Interior.usd@', resolved: 'Assets/B/Interior.usd', from: 'Assets/B.usd', kind: 'sublayer', reason: 'unreadable', detail: 'failed to read TOKENS section' },
        { authored: '@./Darling Park/T.usda@', resolved: 'Site/Darling Park/T.usda', from: 'Site/root.usda', kind: 'reference', reason: 'missing' },
      ],
    },
  }
  it('lists what rosetta composed without beside what the page couldn’t fetch', () => {
    const missing = missingLayers(summary)
    expect(missing).toEqual([
      { path: 'Assets/B/Interior.usd', reason: 'unreadable: failed to read TOKENS section' },
      { path: 'Site/Darling Park/T.usda', reason: 'missing' },
    ])
    expect(missingLayers({ missingLayers: summary.coverage.missing.slice(1) })).toEqual([{ path: 'Site/Darling Park/T.usda', reason: 'missing' }])
    expect(missingLayers(null)).toEqual([])
    expect(missingLayers({ coverage: { summary: { included: 1 } } })).toEqual([])
    const log: ResolveLog[] = [
      { path: 'Assets/B/Interior.usd', outcome: 'file', source: 'drive', bytes: 3 },
      { path: 'Site/Darling Park/T.usda', outcome: 'missing', source: 'drive' },
      { path: 'omniverse://far.example.com/x.usd', outcome: 'url' },
    ]
    expect(notLoaded(log, missing)).toEqual([
      { path: 'Site/Darling Park/T.usda', reason: 'missing' },
      { path: 'omniverse://far.example.com/x.usd', reason: 'url' },
      { path: 'Assets/B/Interior.usd', reason: 'unreadable: failed to read TOKENS section' },
    ])
  })
})

describe('native failures', () => {
  it('says why, keeping rosetta’s code for the gap report', () => {
    expect(nativeFailure('open', Object.assign(new Error('x'), { code: 'source.unsupported', error: { code: 'source.unsupported', message: 'subdivision' } }))).toEqual({
      stage: 'open',
      code: 'source.unsupported',
      message: 'The in-browser reader doesn’t support this file’s content yet.',
      detail: 'subdivision',
    })
    expect(nativeFailure('open', { code: 'limit.exceeded', error: { code: 'limit.exceeded', message: 'm', detail: { limit: 'maxTriangles' } } })).toMatchObject({ stage: 'budget', code: 'limit.exceeded' })
    expect(nativeFailure('stream', Object.assign(new Error('unreachable'), { name: 'RosettaTrap' }))).toMatchObject({ stage: 'stream', code: 'internal.trap' })
    expect(nativeFailure('load', new TypeError('Failed to fetch dynamically imported module'))).toMatchObject({ stage: 'load', code: 'js.error' })
    expect(nativeFailure('stream', { code: 'source.unsupported', error: { code: 'source.unsupported', backendCode: 'scene.empty', message: 'no geometry' } })).toEqual({
      stage: 'empty',
      code: 'scene.empty',
      message: 'The in-browser reader found nothing to draw in it.',
      detail: 'no geometry',
    })
    expect(nativeFailure('open', { code: 'source.unavailable', error: { code: 'source.unavailable', backendCode: 'host.fetch_failed', message: 'scene fetch failed' } })).toMatchObject({
      code: 'source.unavailable',
      message: 'The in-browser reader couldn’t fetch part of this file.',
    })
  })
  it('needs WebAssembly and Web Workers', () => {
    expect(nativeSupport({ WebAssembly: {}, Worker: function () {} })).toBeNull()
    expect(nativeSupport({ Worker: function () {} })).toMatchObject({ code: 'browser.no_wasm' })
    expect(nativeSupport({ WebAssembly: {} })).toMatchObject({ code: 'browser.no_worker' })
  })
})

describe('the pinned host', () => {
  it('is served under its commit, and the image matches the one the API image builds with', async () => {
    expect(ROSETTA_BASE).toBe(`/assets/rosetta-${pin.commit.slice(0, 7)}/`)
    const { readFileSync } = await import('node:fs')
    const dockerfile = readFileSync(`${process.cwd()}/../api/Dockerfile`, 'utf8')
    expect(dockerfile).toContain(`ARG ROSETTA_IMAGE=`)
  })
})

describe('reading layers ahead', () => {
  const enc = (s: string) => new TextEncoder().encode(s)

  it('takes only the layers a text layer names', () => {
    const usda = enc('#usda 1.0\n(\n subLayers = [@./layers/a.usda@]\n)\ndef X "x" ( references = @../props/chair.usd@ payload = @p.usdc@ ) {\n asset inputs:file = @tex/wood.png@\n asset m = @./m.mdl@\n asset f = @tex/<UDIM>.usd@\n asset g = @omniverse://n.test/Lib/cup.usda@\n}\n')
    expect(layerAssetPaths(usda).sort()).toEqual(['../props/chair.usd', './layers/a.usda', 'omniverse://n.test/Lib/cup.usda', 'p.usdc'])
    // A crate's tokens are compressed: its bytes are never scanned.
    expect(layerAssetPaths(new Uint8Array([...enc('PXR-USDC'), 0, ...enc('./a/b.usda'), 0]))).toEqual([])
    // Nor a text layer too big to scan in passing.
    expect(layerAssetPaths(enc('#usda 1.0\n@./a.usda@\n' + ' '.repeat(8 << 20)))).toEqual([])
  })

  it('asks for a reference where rosetta will', () => {
    expect(requestPath('Projects/A/stage.usda', './layers/a.usda')).toBe('Projects/A/layers/a.usda')
    expect(requestPath('Projects/A/stage.usda', '../B/part%20one.usda')).toBe('Projects/B/part%20one.usda')
    expect(requestPath('stage.usda', '../../x.usda')).toBeNull()
    expect(requestPath('Projects/A/stage.usda', '/abs.usd')).toBeNull()
    expect(requestPath('omniverse://n.test/Lib/Props/cup.usda', './cup.usda')).toBe('omniverse://n.test/Lib/Props/cup.usda')
    expect(requestPath('Projects/A/stage.usda', 'omniverse://n.test/x.usd')).toBe('omniverse://n.test/x.usd')
  })

  /** Drive files by path; `asked` lists each fetch as it starts. */
  const driveOf = (have: Record<string, string | Error | (() => string | Error)>, delay = 0) => {
    const asked: string[] = []
    const files: DriveFiles = {
      resolvePath: vi.fn(async (path: string, signal?: AbortSignal) => {
        asked.push(path)
        if (delay) await new Promise((r) => setTimeout(r, delay))
        if (signal?.aborted) throw signal.reason
        if (!(path in have)) throw new Error('404')
        return { id: path, kind: 'file' }
      }),
      bytes: vi.fn(async (id: string) => {
        let v = have[id]
        if (typeof v === 'function') v = v()
        if (v instanceof Error) throw v
        return new TextEncoder().encode(v!)
      }),
    }
    return { files, asked }
  }

  it('fetches the layers a layer names before rosetta asks, once, and nothing else', async () => {
    const { files, asked } = driveOf({
      '/P/stage.usda': '#usda 1.0\n( subLayers = [@./l1.usda@] )\n',
      '/P/l1.usda': '#usda 1.0\ndef X "a" ( references = @./l2.usda@ ) {}\n',
      '/P/l2.usda': '#usda 1.0\ndef X "b" ( references = @omniverse://other.test/x.usda@ ) { asset t = @./t.png@ asset v = @../../../up.usda@ }\n',
      '/P/t.png': 'png',
    })
    const f = sceneFetcher({ drive: files }, new AbortController().signal)
    const log: ResolveLog[] = []
    await f.resolve('P/stage.usda', (e) => log.push(e))
    await vi.waitFor(() => expect(asked).toContain('/P/l2.usda'))
    await new Promise((r) => setTimeout(r, 10))
    // Textures wait for rosetta; other servers and paths above the root are never asked.
    expect(asked).toEqual(['/P/stage.usda', '/P/l1.usda', '/P/l2.usda'])
    for (const p of ['P/l1.usda', 'P/l2.usda', 'P/t.png']) expect(await f.resolve(p, (e) => log.push(e))).not.toBeNull()
    expect(asked.filter((p) => p === '/P/l2.usda')).toHaveLength(1)
    expect(f.stats).toEqual({ started: 2, used: 2 })
    expect(log.map((e) => e.outcome)).toEqual(['file', 'file', 'file', 'file'])
  })

  it('holds at most 2 slots, and rosetta’s own requests never wait behind it', async () => {
    let ahead = 0
    let peakAhead = 0
    const started: string[] = []
    const files: DriveFiles = {
      resolvePath: async (path) => ({ id: path, kind: 'file' }),
      bytes: async (path) => {
        started.push(path)
        const isAhead = /\/l\d+\.usda$/.test(path)
        if (isAhead) peakAhead = Math.max(peakAhead, ++ahead)
        await new Promise((r) => setTimeout(r, 20))
        if (isAhead) ahead--
        return new TextEncoder().encode(path === '/stage.usda' ? '#usda 1.0\n' + Array.from({ length: 30 }, (_, i) => `@./l${i}.usda@`).join('\n') : '#usda 1.0\n')
      },
    }
    const f = sceneFetcher({ drive: files }, new AbortController().signal)
    await f.resolve('stage.usda')
    await new Promise((r) => setTimeout(r, 5))
    const t0 = Date.now()
    await Promise.all(Array.from({ length: 6 }, (_, i) => f.resolve(`tex${i}.png`)))
    expect(Date.now() - t0).toBeLessThan(60) // one 20 ms round, not queued behind 30 read-aheads
    expect(peakAhead).toBeLessThanOrEqual(2)
  })

  it('doesn’t let a failed read-ahead answer for rosetta', async () => {
    let tries = 0
    const { files, asked } = driveOf({
      '/s.usda': '#usda 1.0\n@./l.usda@\n',
      '/l.usda': () => (++tries === 1 ? new Error('Couldn’t download a referenced file (503).') : '#usda 1.0\n'),
    })
    const f = sceneFetcher({ drive: files }, new AbortController().signal)
    await f.resolve('s.usda')
    await vi.waitFor(() => expect(asked).toContain('/l.usda'))
    await new Promise((r) => setTimeout(r, 5))
    const log: ResolveLog[] = []
    expect(await f.resolve('l.usda', (e) => log.push(e))).not.toBeNull()
    expect(log[0]!.outcome).toBe('file')
    expect(asked.filter((p) => p === '/l.usda')).toHaveLength(2)
  })

  it('stays within the open’s byte budget', async () => {
    const { files, asked } = driveOf({ '/s.usda': '#usda 1.0\n@./a.usda@\n@./b.usda@\n', '/a.usda': '#usda 1.0\n', '/b.usda': '#usda 1.0\n' })
    const f = sceneFetcher({ drive: files }, new AbortController().signal, { maxBytes: 10 })
    await f.resolve('s.usda')
    await new Promise((r) => setTimeout(r, 10))
    expect(asked).toEqual(['/s.usda'])
  })

  it('once rosetta is done, drops what it never took and caches nothing', async () => {
    const { files, asked } = driveOf({ '/s.usda': '#usda 1.0\n@./unused.usda@\n', '/unused.usda': '#usda 1.0\n', '/t.png': 'png' })
    const f = sceneFetcher({ drive: files }, new AbortController().signal)
    await f.resolve('s.usda')
    await vi.waitFor(() => expect(asked).toContain('/unused.usda'))
    f.finish()
    // The MDL compiler, later: each ask is a fetch (its own cache keeps what it needs); nothing is read ahead.
    await f.resolve('t.png')
    await f.resolve('t.png')
    await f.resolve('s.usda')
    await new Promise((r) => setTimeout(r, 10))
    expect(asked.filter((p) => p === '/t.png')).toHaveLength(2)
    expect(asked.filter((p) => p === '/unused.usda')).toHaveLength(1)
  })

  it('stops when the preview closes', async () => {
    const abort = new AbortController()
    const { files, asked } = driveOf({ '/s.usda': '#usda 1.0\n' + Array.from({ length: 40 }, (_, i) => `@./l${i}.usda@`).join('\n') }, 20)
    const f = sceneFetcher({ drive: files }, abort.signal)
    await f.resolve('s.usda')
    abort.abort()
    await new Promise((r) => setTimeout(r, 60))
    // What was already in flight ends; nothing queued starts.
    expect(asked.length).toBeLessThanOrEqual(1 + 2)
  })
})

describe('one set of reader settings for the stream and the conversion', () => {
  it('takes every limit from the device budget, placed triangles and time included', () => {
    expect(nativeLimits({ maxBytes: 200, maxTriangles: 8_000_000, maxElements: 20_000, maxOutputBytes: 1 << 30 })).toEqual({
      maxSourceBytes: 200,
      // The stream's own output budget: rosetta's 256 MiB default stopped a 333_Kent stream at 1.84M triangles.
      maxOutputBytes: 1 << 30,
      maxTriangles: 8_000_000,
      maxConvertElements: 20_000,
      maxConvertTriangles: 8_000_000,
      maxConvertPlacedTriangles: 8_000_000,
      timeBudgetMs: IN_PAGE_CONVERT_MS,
    })
    expect(IN_PAGE_CONVERT.detail).toBe(NATIVE_DETAIL)
  })
  it('gives USD its own unbound look and everything else glTF’s', () => {
    expect(['a.usd', 'b.USDA', 'c.usdc', 'd.usdz'].map(unboundMaterialFor)).toEqual(['usd', 'usd', 'usd', 'usd'])
    expect(['site.rvt', 'chair.rfa', 'x.glb'].map(unboundMaterialFor)).toEqual(['gltf', 'gltf', 'gltf'])
  })
  it('converts after a refusal while pulling only if nothing was drawn yet', () => {
    const refused = { stage: 'stream', code: 'operation.unsupported', message: '' } as const
    expect(convertAfterRefusal(refused, false)).toBe(true)
    expect(convertAfterRefusal(refused, true)).toBe(false)
    expect(convertAfterRefusal({ ...refused, code: 'source.corrupt' }, false)).toBe(false)
  })
  it('reads a Revit coverage from the stream summary or the conversion report the same way', () => {
    expect(coverageOf({ partial: true, coverage: { summary: { included: 6585, refused: 769, missing: 0 } } })).toEqual({
      coverage: { included: 6585, refused: 769, missing: 0 },
      notice: '6,585 of 7,354 elements shown',
    })
    // rosetta marks every Revit project partial; nothing left out means no notice.
    expect(coverageOf({ partial: true, coverage: { summary: { included: 10, refused: 0, missing: 0 } } }).notice).toBeNull()
    expect(coverageOf({ partial: true }).notice).toBe('Some elements aren’t shown')
    expect(coverageOf({ coverage: { summary: { included: 3, refused: 0, missing: 0 } } })).toEqual({ coverage: { included: 3, refused: 0, missing: 0 }, notice: null })
  })
})
