import { afterEach, describe, expect, it, vi } from 'vitest'
import { forgetSignatures, parseSignature, sniffSignature } from './signature'
import type { MediaSource } from './source'
import { sqliteHead } from './testing'

describe('parseSignature', () => {
  it('reads a project file: OPRJ, schema level 1.0', () => {
    expect(parseSignature(sqliteHead(0x4f50524a, 10000))).toEqual({ format: 'sqlite', application_id: 1330664010, app: 'OPRJ', user_version: 10000 })
  })
  it('gives no app name for id 0 or unprintable bytes', () => {
    expect(parseSignature(sqliteHead(0, 0))).toEqual({ format: 'sqlite', application_id: 0, user_version: 0 })
    expect(parseSignature(sqliteHead(0x01020304, 5))?.app).toBeUndefined()
  })
  it('says nothing for short files and other formats', () => {
    expect(parseSignature(sqliteHead(0x4f50524a, 10000, 99))).toBeNull()
    const png = new Uint8Array(100)
    png.set([0x89, 0x50, 0x4e, 0x47])
    expect(parseSignature(png)).toBeNull()
  })
})

describe('sniffSignature', () => {
  const source = (id: string): MediaSource => ({ id, name: 'p.sqlite', mime: 'application/vnd.sqlite3', size: 4096, kind: 'file', src: '/content', resolveSrc: async () => 'https://bucket.test/obj?sig=1', textKey: [id] })
  afterEach(() => {
    vi.unstubAllGlobals()
    forgetSignatures()
  })

  it('reads the first 100 bytes through the signed URL once per version', async () => {
    const fetchMock = vi.fn(async (_u: string, init?: RequestInit) => {
      expect((init?.headers as Record<string, string>).Range).toBe('bytes=0-99')
      return new Response(sqliteHead(0x4f50524a, 10100), { status: 206 })
    })
    vi.stubGlobal('fetch', fetchMock)
    expect((await sniffSignature(source('a:v1')))?.app).toBe('OPRJ')
    expect((await sniffSignature(source('a:v1')))?.user_version).toBe(10100)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock.mock.calls[0]![0]).toBe('https://bucket.test/obj?sig=1')
  })

  it('treats a refusal or an error as nothing recognised', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('no', { status: 403 })))
    expect(await sniffSignature(source('b:v1'))).toBeNull()
    vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new Error('offline'))))
    expect(await sniffSignature(source('c:v1'))).toBeNull()
  })

  it('reads only the first bytes when the server ignores the range', async () => {
    const big = new Uint8Array(1 << 20)
    big.set(sqliteHead(0x4f50524a, 10000))
    vi.stubGlobal('fetch', vi.fn(async () => new Response(big, { status: 200 })))
    expect((await sniffSignature(source('d:v1')))?.app).toBe('OPRJ')
  })
})
