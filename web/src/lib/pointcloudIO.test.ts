import { expect, it, vi } from 'vitest'
import { pointCloudIO } from './pointcloudIO'

it('resolves and audits once for many node reads, then re-signs on 403', async () => {
  const auditContent = vi.fn().mockResolvedValue('/signed-object')
  const fetcher = vi.fn<typeof fetch>().mockImplementation(async () => new Response(new Uint8Array(4), { status: 206, headers: { 'Content-Range': 'bytes 0-3/8' } }))
  const io = pointCloudIO({ url: '/content', fileSize: 8, maxBytes: 100, resolveSrc: auditContent, signal: new AbortController().signal, onBytes: vi.fn() }, fetcher)
  await Promise.all(Array.from({ length: 12 }, () => io.read({ offset: 0, length: 4 })))
  expect(auditContent).toHaveBeenCalledTimes(1)
  expect(fetcher.mock.calls.every(([url]) => url === '/signed-object')).toBe(true)
  fetcher.mockResolvedValueOnce(new Response(null, { status: 403 }))
  await io.read({ offset: 0, length: 4 })
  expect(auditContent).toHaveBeenCalledTimes(2)
  expect(fetcher).toHaveBeenCalledTimes(14)
})

function fixture(responses: Response[], fileSize = 8, maxBytes = 100) {
  const fetcher = vi.fn<typeof fetch>()
  for (const response of responses) fetcher.mockResolvedValueOnce(response)
  const onMode = vi.fn(), onBytes = vi.fn()
  return { fetcher, onMode, onBytes, io: pointCloudIO({ url: '/content', fileSize, maxBytes, signal: new AbortController().signal, onBytes, onMode }, fetcher) }
}

it.each([4, 8])('accepts ETag-only CORS 206 with a requested or final body (%i)', async length => {
  const f = fixture([new Response(new Uint8Array(4), { status: 206, headers: { ETag: 'object' } })])
  expect(await f.io.read({ offset: 4, length })).toHaveLength(4)
  expect(f.onMode).toHaveBeenLastCalledWith('range-unverified')
  expect(f.fetcher).toHaveBeenCalledOnce()
  expect(f.onBytes).toHaveBeenCalledWith(4)
})

it.each([
  // A 200 is always no-Range, even when its length equals the requested range.
  [200, 8, undefined], [200, 4, undefined], [206, 3, undefined], [206, 5, undefined], [206, 4, 'bytes 1-4/8'], [206, 5, 'bytes 0-4/8'],
])('falls back once to whole bytes for status %i, length %i, header %s', async (status, length, header) => {
  const f = fixture([new Response(new Uint8Array(length), { status, headers: header ? { 'Content-Range': header } : undefined }), new Response(new Uint8Array(8))])
  expect(await f.io.read({ offset: 0, length: 4 })).toHaveLength(4)
  expect(await f.io.read({ offset: 4, length: 4 })).toHaveLength(4)
  expect(f.io.source).toEqual({ bytes: new Uint8Array(8) })
  expect(f.onMode).toHaveBeenLastCalledWith('whole')
  expect(f.fetcher).toHaveBeenCalledTimes(2)
  expect(f.fetcher.mock.calls[1][1]?.headers).toBeUndefined()
})

it('refuses an over-budget no-Range host without a whole GET', async () => {
  const cancel = vi.fn()
  const f = fixture([new Response(new ReadableStream({ cancel }), { status: 200 })], 500 * 1048576, 384 * 1048576)
  await expect(f.io.read({ offset: 0, length: 4 })).rejects.toThrow('500 MB, over this device’s 384 MB')
  expect(f.onMode).toHaveBeenLastCalledWith('refused')
  expect(f.fetcher).toHaveBeenCalledOnce()
  expect(cancel).toHaveBeenCalledOnce()
})

it('bounds whole bodies even when metadata is stale', async () => {
  const f = fixture([new Response(null), new Response(new Uint8Array(101))])
  await expect(f.io.read({ offset: 0, length: 4 })).rejects.toThrow('preview budget')
  expect(f.onMode).toHaveBeenLastCalledWith('refused')
})

it('accepts an exact requested body even if the recorded size is stale', async () => {
  const f = fixture([new Response(new Uint8Array(8), { status: 206 })])
  expect(await f.io.read({ offset: 4, length: 8 })).toHaveLength(8)
  expect(f.onMode).toHaveBeenLastCalledWith('range-unverified')
  expect(f.fetcher).toHaveBeenCalledOnce()
})

it('does not overwrite whole mode when an earlier parallel range finishes late', async () => {
  const f = fixture([])
  let finish!: (response: Response) => void
  f.fetcher.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
  f.fetcher.mockResolvedValueOnce(new Response(new Uint8Array(8)))
  f.fetcher.mockResolvedValueOnce(new Response(new Uint8Array(8)))
  const first = f.io.read({ offset: 0, length: 4 })
  await f.io.read({ offset: 4, length: 4 })
  finish(new Response(new Uint8Array(4), { status: 206 }))
  await first
  expect(f.onMode).toHaveBeenLastCalledWith('whole')
})
