import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, api, buildUrl, contentUrl, errorMessage, onManagedRefusal, onUnauthenticated, publicApi, streamCopy } from './client'
import type { ManagedRefusal } from './client'

function mockFetch(status: number, body?: unknown) {
  const fn = vi.fn(async (_url: string, _init?: RequestInit) => new Response(body === undefined ? null : JSON.stringify(body), { status }))
  vi.stubGlobal('fetch', fn)
  return fn
}

afterEach(() => {
  vi.unstubAllGlobals()
  onUnauthenticated(null)
  onManagedRefusal(null)
})

describe('api client', () => {
  it('starts generated builds and retries runs, and reads a generated file’s refusals', async () => {
    const f = mockFetch(202, {})
    await api.buildGenerated('item 1', 'preview/a b.jpg')
    expect(f.mock.calls[0]![0]).toBe('/api/v1/transforms/items/item%201/build?path=preview%2Fa+b.jpg')
    expect(f.mock.calls[0]![1]!.method).toBe('POST')
    await api.buildGenerated('item')
    expect(f.mock.calls[1]![0]).toBe('/api/v1/transforms/items/item/build')
    await api.retryTransformRun('r1')
    expect(f.mock.calls[2]![0]).toBe('/api/v1/transforms/runs/r1/retry')
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ error: 'building', message: 'Being generated' }), { status: 503, headers: { 'Retry-After': '3' } })))
    const busy = (await api.node('g').catch((e: unknown) => e)) as ApiError
    expect(busy.status).toBe(503)
    expect(busy.retryAfter).toBe(3)
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ step: 'magick.resize', error: 'no decode delegate' }), { status: 502 })))
    const failed = (await api.node('g').catch((e: unknown) => e)) as ApiError
    expect(failed.code).toBe('build_failed')
    expect(failed.step).toBe('magick.resize')
    expect(failed.message).toBe('no decode delegate')
  })

  it('sends the CSRF header on non-GET requests only', async () => {
    const f = mockFetch(200, { id: 'n' })
    await api.node('abc')
    expect((f.mock.calls[0]![1]!.headers as Record<string, string>)['X-Drive-Request']).toBeUndefined()
    await api.updateNode('abc', { name: 'x' })
    const init = f.mock.calls[1]![1]!
    expect(init.method).toBe('PATCH')
    expect((init.headers as Record<string, string>)['X-Drive-Request']).toBe('1')
    expect(init.body).toBe(JSON.stringify({ name: 'x' }))
    expect(init.credentials).toBe('same-origin')
  })

  it('tags many nodes in one request, and repeats tag filters on facets', async () => {
    const f = mockFetch(200, { items: [], hints: [] })
    await api.applyTags(['a', 'b'], { add: ['maker:Herman Miller'], remove: ['status:draft'] })
    expect(f.mock.calls[0]![0]).toBe('/api/v1/tags/apply')
    expect(JSON.parse(f.mock.calls[0]![1]!.body as string)).toEqual({ ids: ['a', 'b'], add: ['maker:Herman Miller'], remove: ['status:draft'] })
    await api.tagFacets({ folder_id: 'f', tag: ['ref:a&b=c', 'model.category'] })
    const url = new URL(f.mock.calls[1]![0], 'http://x')
    expect(url.pathname).toBe('/api/v1/tags/facets')
    expect(url.searchParams.get('folder_id')).toBe('f')
    expect(url.searchParams.getAll('tag')).toEqual(['ref:a&b=c', 'model.category'])
  })

  it('carries the server\'s hints on a strict refusal', async () => {
    const hints = [{ tag: 'model.chiar', did_you_mean: ['model.chair'], reason: 'similar_name' }]
    mockFetch(409, { error: 'similar_tag_exists', message: 'looks like model.chair', hints })
    const err = await api.applyTags(['a'], { add: ['model.chiar'], strict: true }).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).code).toBe('similar_tag_exists')
    expect((err as ApiError).hints).toEqual(hints)
  })

  it('asks once on a managed refusal and resends with force', async () => {
    const by = { kind: 'service', name: 'Compliance publisher', owner: { id: 'u', name: 'Compliance publisher' }, since: '2026-11-09T00:00:00Z', yours: false }
    const fn = vi.fn(async (url: string, _init?: RequestInit) =>
      url.includes('force=true')
        ? new Response(JSON.stringify({ id: 'n', name: 'x.pdf' }), { status: 200 })
        : new Response(JSON.stringify({ error: 'managed', message: 'managed by the service', managed_by: by, item: 'SOC 2.pdf' }), { status: 423 }),
    )
    vi.stubGlobal('fetch', fn)
    const ask = vi.fn(async (_r: ManagedRefusal) => true)
    onManagedRefusal(ask)
    await expect(api.updateNode('n', { name: 'x.pdf' })).resolves.toMatchObject({ name: 'x.pdf' })
    expect(ask).toHaveBeenCalledTimes(1)
    expect(ask.mock.calls[0]![0]).toMatchObject({ item: 'SOC 2.pdf', managedBy: { name: 'Compliance publisher' } })
    expect(fn.mock.calls[1]![0]).toContain('force=true')

    ask.mockResolvedValueOnce(false)
    const e = await api.updateNode('n', { name: 'y.pdf' }).catch((x) => x)
    expect(e).toBeInstanceOf(ApiError)
    expect(e.status).toBe(423)
    expect(e.managedBy).toMatchObject({ kind: 'service' })
  })

  it('asks to override a managed folder only when the caller may', async () => {
    const by = { kind: 'service', name: 'Library service', owner: { id: 's', name: 'Library service' }, since: '2026-11-24T00:00:00Z', yours: false }
    const tree = (canForce: boolean) => ({ folder: { id: 'm', name: 'Materials' }, root: false, managed_by: by, message: 'Use ingest.', yours: false, can_force: canForce })
    const refuse = (canForce: boolean) =>
      new Response(JSON.stringify({ error: 'managed', message: 'managed', managed_by: by, managed_tree: tree(canForce), item: 'New', action: 'added here' }), { status: 423 })
    const ask = vi.fn(async (_r: ManagedRefusal) => true)
    onManagedRefusal(ask)

    // A plain editor: the refusal is the answer, nobody is asked.
    vi.stubGlobal('fetch', vi.fn(async () => refuse(false)))
    const e = await api.createFolder('m', 'New').catch((x) => x)
    expect(e).toBeInstanceOf(ApiError)
    expect(e.status).toBe(423)
    expect(ask).not.toHaveBeenCalled()

    // The folder's manager: asked once, with the folder and action, then forced.
    const fn = vi.fn(async (url: string) => (url.includes('force=true') ? new Response(JSON.stringify({ id: 'n', name: 'New' }), { status: 201 }) : refuse(true)))
    vi.stubGlobal('fetch', fn)
    await expect(api.createFolder('m', 'New')).resolves.toMatchObject({ name: 'New' })
    expect(ask).toHaveBeenCalledTimes(1)
    expect(ask.mock.calls[0]![0]).toMatchObject({ item: 'New', action: 'added here', tree: { folder: { name: 'Materials' }, can_force: true } })
    expect(fn.mock.calls[1]![0]).toContain('force=true')
  })

  it('returns undefined for 204', async () => {
    mockFetch(204)
    await expect(api.trashNode('a')).resolves.toBeUndefined()
  })

  it('parses error bodies into ApiError', async () => {
    mockFetch(409, { error: 'name_conflict', message: 'Plans.pdf already exists' })
    const e = await api.createFolder('p', 'Plans.pdf').catch((x) => x)
    expect(e).toBeInstanceOf(ApiError)
    expect(e.status).toBe(409)
    expect(e.isConflict).toBe(true)
    expect(e.message).toBe('Plans.pdf already exists')
  })

  it('tells a deep-archived original from a name conflict', async () => {
    mockFetch(409, { error: 'archived', message: '“Plan.pdf” is in deep archive. Restore it to open the original.', tier: 'deep', restore_status: null, restore_expires_at: null })
    const e = await api.node('a').catch((x) => x)
    expect(e).toBeInstanceOf(ApiError)
    expect(e.status).toBe(409)
    expect(e.isArchived).toBe(true)
    expect(e.isConflict).toBe(false)
    mockFetch(409, { error: 'name_conflict', message: 'x' })
    const c = await api.createFolder('p', 'x').catch((x) => x)
    expect(c.isArchived).toBe(false)
    expect(c.isConflict).toBe(true)
  })

  it('treats 404 as not found or no access', async () => {
    mockFetch(404, { error: 'not_found', message: 'nope' })
    const e = await api.node('x').catch((x) => x)
    expect(errorMessage(e)).toMatch(/doesn’t exist, or you don’t have access/)
  })

  it('calls the sign-in handler on 401 from the private API', async () => {
    const h = vi.fn()
    onUnauthenticated(h)
    mockFetch(401, { error: 'unauthenticated', message: 'sign in' })
    await api.me().catch(() => {})
    expect(h).toHaveBeenCalledOnce()
  })

  it('does not prompt sign-in for public link endpoints or link passwords', async () => {
    const h = vi.fn()
    onUnauthenticated(h)
    mockFetch(401, { error: 'link_password_required', message: 'password' })
    const e = await publicApi.info('tok').catch((x) => x)
    expect(e.code).toBe('link_password_required')
    expect(h).not.toHaveBeenCalled()
  })

  it('reports network failures in plain words', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        throw new TypeError('Failed to fetch')
      }),
    )
    const e = await api.me().catch((x) => x)
    expect(e.code).toBe('network')
  })

  it('builds query strings, skipping empty values', () => {
    expect(buildUrl('/x', { a: 1, b: '', c: undefined, d: null, e: false })).toBe('/x?a=1&e=false')
    expect(contentUrl('id 1', { disposition: 'attachment' })).toBe('/api/v1/nodes/id%201/content?disposition=attachment')
  })
})

describe('streamCopy', () => {
  function streamed(chunks: string[]) {
    const enc = new TextEncoder()
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        for (const x of chunks) c.enqueue(enc.encode(x))
        c.close()
      },
    })
    const fn = vi.fn(async (_url: string, _init?: RequestInit) => new Response(body, { status: 200, headers: { 'Content-Type': 'application/x-ndjson' } }))
    vi.stubGlobal('fetch', fn)
    return fn
  }
  const result = { node: { id: 'c', name: 'Src' }, folders: 1, files: 2, shortcuts: 0, bytes: 9 }

  it('reports progress and returns the result, sending the idempotency key', async () => {
    const f = streamed(['{"type":"start","items":3,"files":2,"bytes":9}\n{"type":"progr', 'ess","files":1,"bytes":4}\n', JSON.stringify({ type: 'done', result })])
    const seen: unknown[] = []
    const res = await streamCopy('s', 'd', { idempotencyKey: 'k1', onProgress: (p) => seen.push(p) })
    expect(res).toEqual(result)
    expect(seen).toEqual([{ files: 0, bytes: 0, totalFiles: 2, totalBytes: 9 }, { files: 1, bytes: 4 }])
    const [url, init] = f.mock.calls[0]!
    expect(url).toBe('/api/v1/nodes/s/copy')
    const headers = init!.headers as Record<string, string>
    expect(headers['Idempotency-Key']).toBe('k1')
    expect(headers.Accept).toBe('application/x-ndjson')
    expect(JSON.parse(init!.body as string)).toEqual({ parent_id: 'd', conflict: 'rename' })
  })

  it('throws a refusal found on commit, from the error line', async () => {
    streamed(['{"type":"start","items":1,"files":1,"bytes":3}\n', '{"type":"error","status":403,"error":"forbidden","message":"something being copied was restricted"}\n'])
    const e = await streamCopy('s', 'd').catch((x) => x)
    expect(e).toBeInstanceOf(ApiError)
    expect(e).toMatchObject({ status: 403, code: 'forbidden', message: 'something being copied was restricted' })
  })

  it('says so when the stream ends before the copy does', async () => {
    streamed(['{"type":"start","items":1,"files":1,"bytes":3}\n'])
    const e = await streamCopy('s', 'd').catch((x) => x)
    expect(e).toMatchObject({ status: 0 })
  })

  it('returns the result when stopped after the done line came', async () => {
    const enc = new TextEncoder()
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(enc.encode(JSON.stringify({ type: 'done', result }) + '\n'))
      },
      pull(c) {
        c.error(new DOMException('stopped', 'AbortError'))
      },
    })
    vi.stubGlobal('fetch', vi.fn(async () => new Response(body, { status: 200, headers: { 'Content-Type': 'application/x-ndjson' } })))
    expect(await streamCopy('s', 'd')).toEqual(result)
  })

  it('asks what became of a copy by its key', async () => {
    const f = mockFetch(200, { state: 'done', result })
    expect(await api.copyRequestState('k 1')).toEqual({ state: 'done', result })
    expect(f.mock.calls[0]![0]).toBe('/api/v1/copy-requests/k%201')
  })

  it('throws refusals made before anything is copied, caps included', async () => {
    mockFetch(422, { error: 'invalid', message: 'that’s more than 1,000 items, and one copy can hold up to 1,000 items and 20 GiB; copy smaller folders' })
    const e = await streamCopy('s', 'd').catch((x) => x)
    expect(e).toMatchObject({ status: 422, code: 'invalid' })
    expect(e.message).toContain('1,000 items and 20 GiB')
  })
})
