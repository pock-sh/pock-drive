import { describe, expect, it, vi } from 'vitest'
import { decodedInPage, mayHoldProRes, signedFetch, startSeconds, timecode } from './video'

describe('which player a video gets', () => {
  it('sends ProRes to our player, whatever the case, and nothing else', () => {
    expect(decodedInPage('prores')).toBe(true)
    expect(decodedInPage('ProRes')).toBe(true)
    expect(decodedInPage('h264')).toBe(false)
    expect(decodedInPage('hevc')).toBe(false)
    expect(decodedInPage(undefined)).toBe(false)
    expect(decodedInPage(42)).toBe(false)
  })

  it('waits for the codec only for the containers ProRes comes in', () => {
    expect(mayHoldProRes('overlay.mov', 'video/quicktime')).toBe(true)
    expect(mayHoldProRes('MASTER.MOV', 'application/octet-stream')).toBe(true)
    expect(mayHoldProRes('a.mxf', 'application/mxf')).toBe(true)
    expect(mayHoldProRes('a.mp4', 'video/mp4')).toBe(false)
    expect(mayHoldProRes('a.webm', 'video/webm')).toBe(false)
  })

  it('starts where a passage link points', () => {
    expect(startSeconds('t=83')).toBe(83)
    expect(startSeconds('t=83.5')).toBe(83.5)
    expect(startSeconds('page=3')).toBeNull()
    expect(startSeconds('t=-1')).toBeNull()
    expect(startSeconds(undefined)).toBeNull()
  })
})

describe('timecode', () => {
  it('counts frames within the second', () => {
    expect(timecode(0, 30)).toBe('0:00.00')
    expect(timecode(12 + 4 / 30, 30)).toBe('0:12.04')
    expect(timecode(59 + 29 / 30, 30)).toBe('0:59.29')
    expect(timecode(3725.5, 25)).toBe('1:02:05.12')
  })

  it('is a plain clock when the frame rate is unknown', () => {
    expect(timecode(65, 0)).toBe('1:05')
  })
})

describe('signedFetch', () => {
  const ok = (status = 206) => new Response('x', { status })

  it('fetches the signed URL, whatever it is asked for, and reuses it', async () => {
    const resolve = vi.fn().mockResolvedValue('https://bucket/a?sig=1')
    const fetchImpl = vi.fn().mockResolvedValue(ok())
    const f = signedFetch(resolve, fetchImpl)
    await f('/api/v1/nodes/n/content', { headers: { Range: 'bytes=0-' } })
    await f('/api/v1/nodes/n/content', { headers: { Range: 'bytes=100-' } })
    expect(resolve).toHaveBeenCalledTimes(1)
    expect(fetchImpl.mock.calls.map((c) => c[0])).toEqual(['https://bucket/a?sig=1', 'https://bucket/a?sig=1'])
    expect(fetchImpl.mock.calls[1][1]).toEqual({ headers: { Range: 'bytes=100-' } })
  })

  it('gets a new URL when the bucket refuses the old one, and when it is old', async () => {
    let n = 0
    const resolve = vi.fn(async () => `https://bucket/a?sig=${++n}`)
    const fetchImpl = vi.fn(async (url: RequestInfo | URL) => (String(url).endsWith('sig=1') ? ok(403) : ok()))
    let clock = 0
    const f = signedFetch(resolve, fetchImpl as typeof fetch, () => clock)
    expect((await f('x')).status).toBe(206)
    expect(fetchImpl.mock.calls.map((c) => String(c[0]))).toEqual(['https://bucket/a?sig=1', 'https://bucket/a?sig=2'])
    clock = 46 * 60_000
    await f('x')
    expect(String(fetchImpl.mock.calls.at(-1)![0])).toBe('https://bucket/a?sig=3')
  })

  it('tries again for a URL after failing to get one', async () => {
    const resolve = vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValue('https://bucket/a')
    const fetchImpl = vi.fn().mockResolvedValue(ok())
    const f = signedFetch(resolve, fetchImpl)
    await expect(f('x')).rejects.toThrow('offline')
    await f('x')
    expect(resolve).toHaveBeenCalledTimes(2)
  })
})
