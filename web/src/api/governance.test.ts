import { afterEach, describe, expect, it, vi } from 'vitest'
import { pollPage } from '../lib/aec'
import { askPage, derivativeUrl, govApi } from './governance'

const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json', ...headers } })

afterEach(() => vi.unstubAllGlobals())

describe('derivatives', () => {
  it('builds derivative URLs for the version', () => {
    expect(derivativeUrl('n1', 'page-3', 'v9')).toBe('/api/v1/nodes/n1/derivatives/page-3?version=v9')
    expect(derivativeUrl('n1', 'preview')).toBe('/api/v1/nodes/n1/derivatives/preview')
  })

  it('reads 202 + Retry-After as pending, 200 as the signed URL, 404 as missing', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(json(202, { status: 'pending' }, { 'Retry-After': '5' }))
      .mockResolvedValueOnce(json(200, { url: 'https://s3/p30.webp' }))
      .mockResolvedValueOnce(json(404, { error: 'not_found' }))
    vi.stubGlobal('fetch', fetch)
    expect(await askPage('n1', 30, 'v1')).toEqual({ status: 'pending', retryAfter: 5 })
    expect(await askPage('n1', 30, 'v1')).toEqual({ status: 'ready', url: 'https://s3/p30.webp' })
    expect(await askPage('n1', 999, 'v1')).toEqual({ status: 'missing' })
    expect(fetch.mock.calls[0]![0]).toBe('/api/v1/nodes/n1/derivatives/page-30?version=v1&redirect=0')
  })

  it('throws other failures as API errors', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(json(422, { error: 'invalid', message: 'unknown derivative' })))
    await expect(askPage('n1', 1)).rejects.toMatchObject({ status: 422, code: 'invalid' })
  })

  it('polls a block that is being drawn until the page arrives', async () => {
    const fetch = vi
      .fn()
      .mockResolvedValueOnce(json(202, { status: 'pending' }, { 'Retry-After': '3' }))
      .mockResolvedValueOnce(json(202, { status: 'pending' }, { 'Retry-After': '3' }))
      .mockResolvedValueOnce(json(200, { url: 'https://s3/p25.webp' }))
    vi.stubGlobal('fetch', fetch)
    const waits: number[] = []
    const url = await pollPage((signal) => askPage('n1', 25, 'v1', signal), { sleep: async (ms) => void waits.push(ms) })
    expect(url).toBe('https://s3/p25.webp')
    expect(waits).toEqual([3000, 4500])
  })

  it('lists derivatives for a version', async () => {
    const fetch = vi.fn().mockResolvedValue(json(200, { version_id: 'v1', items: [], pages: [1, 2], metadata: { format: 'pdf', page_count: 2 } }))
    vi.stubGlobal('fetch', fetch)
    const d = await govApi.derivatives('n1', 'v1')
    expect(d.pages).toEqual([1, 2])
    expect(fetch.mock.calls[0]![0]).toBe('/api/v1/nodes/n1/derivatives?version=v1')
  })
})

describe('governance calls', () => {
  it('sends CSRF and the bodies the contract expects', async () => {
    const fetch = vi.fn().mockImplementation(async () => json(200, {}))
    vi.stubGlobal('fetch', fetch)
    await govApi.placeHold('f1', 'Dispute')
    await govApi.setQuota('f1', null)
    await govApi.updateSettings({ guard: { delete_threshold: 100 } })
    await govApi.bulkRestore({ incident_id: 'i1', dry_run: true })
    await govApi.resolveIncident('i1', 'done', true)
    await govApi.setArchivePolicy('f1', { archive_after_days: 7, deep_archive_after_days: null })
    await govApi.archivePolicy('f1')
    const [url, init] = fetch.mock.calls[0]!
    expect(url).toBe('/api/v1/admin/holds')
    expect(init.method).toBe('POST')
    expect(init.headers['X-Drive-Request']).toBe('1')
    expect(JSON.parse(init.body)).toEqual({ node_id: 'f1', reason: 'Dispute' })
    expect(fetch.mock.calls[1]![1].method).toBe('PUT')
    expect(JSON.parse(fetch.mock.calls[1]![1].body)).toEqual({ bytes: null })
    expect(fetch.mock.calls[2]![1].method).toBe('PATCH')
    expect(JSON.parse(fetch.mock.calls[3]![1].body)).toEqual({ incident_id: 'i1', dry_run: true })
    expect(JSON.parse(fetch.mock.calls[4]![1].body)).toEqual({ note: 'done', resume_writes: true })
    expect(fetch.mock.calls[5]![0]).toBe('/api/v1/nodes/f1/archive-policy')
    expect(fetch.mock.calls[5]![1].method).toBe('PUT')
    expect(JSON.parse(fetch.mock.calls[5]![1].body)).toEqual({ archive_after_days: 7, deep_archive_after_days: null })
    expect(fetch.mock.calls[6]![1].method).toBe('GET')
  })
})
