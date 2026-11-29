import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createElement, type ReactNode } from 'react'
import { renderHook } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { keys } from '../api/queries'
import type { ArchiveInfo, Config, DriveNode, Version } from '../api/types'
import * as toasts from '../components/Toast'
import { onRestoreRequest } from './archive'
import { useNodeActions } from './actions'

const navigate = vi.hoisted(() => vi.fn())
vi.mock('./keys', async (orig) => ({ ...(await orig<typeof import('./keys')>()), downloadUrl: navigate }))

const can = { read: true, upload: false, write: false, delete: false, share: false, manage: false }
const deep: ArchiveInfo = { tier: 'deep', state: 'archived', since: '2026-11-03T10:00:00Z', restore_expires_at: null }
const file = (id: string, archive?: ArchiveInfo) => ({ id, parent_id: 'p', kind: 'file', name: `${id}.rvt`, can, ...(archive ? { archive } : {}) }) as DriveNode
const folder = { id: 'd1', parent_id: 'p', kind: 'folder', name: 'Scans', can } as DriveNode

function setup(archive = true) {
  const qc = new QueryClient()
  qc.setQueryData<Config>(keys.config, { auth_mode: 'dev', public_base_url: '', embedder: false, ...(archive ? { archive: true } : {}) })
  const wrapper = ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client: qc }, children)
  return renderHook(() => useNodeActions(), { wrapper }).result.current
}

function reply(status: number, body?: unknown) {
  return vi.fn(async () => new Response(body === undefined ? null : JSON.stringify(body), { status }))
}

describe('downloads of deep-archived files', () => {
  beforeEach(() => navigate.mockClear())
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    onRestoreRequest(null)
  })

  it('Download on a blocked file opens the restore dialog and does not navigate', async () => {
    const ask = vi.fn()
    onRestoreRequest(ask)
    const f = file('a', deep)
    await setup().download([f])
    expect(ask).toHaveBeenCalledWith(f)
    expect(navigate).not.toHaveBeenCalled()
  })

  it('still downloads a restored or standard file', async () => {
    const ask = vi.fn()
    onRestoreRequest(ask)
    await setup().download([file('a', { ...deep, state: 'restored' })])
    await setup().download([file('b')])
    expect(ask).not.toHaveBeenCalled()
    expect(navigate).toHaveBeenCalledTimes(2)
  })

  it('a zip the server refuses for archived files shows its message and does not navigate', async () => {
    const toast = vi.spyOn(toasts, 'toast').mockReturnValue(1)
    const message = '2 files in “Scans” are in deep archive. Restore them first.'
    const fetchMock = vi.fn(async (_url: string, init?: RequestInit) =>
      init?.method === 'HEAD' ? new Response(null, { status: 409 }) : new Response(JSON.stringify({ error: 'archived', message }), { status: 409 }),
    )
    vi.stubGlobal('fetch', fetchMock)
    await setup().download([folder])
    expect(fetchMock.mock.calls[0]![1]).toMatchObject({ method: 'HEAD' })
    expect(toast).toHaveBeenCalledWith(message, { tone: 'danger' })
    expect(navigate).not.toHaveBeenCalled()
  })

  it('a zip the server accepts navigates', async () => {
    vi.spyOn(toasts, 'toast').mockReturnValue(1)
    vi.stubGlobal('fetch', reply(200))
    await setup().download([folder])
    expect(navigate).toHaveBeenCalledTimes(1)
    expect(String(navigate.mock.calls[0]![0])).toContain('/nodes/d1/zip')
  })

  it('asks nothing before a download when the feature is off', async () => {
    const fetchMock = reply(409)
    vi.stubGlobal('fetch', fetchMock)
    await setup(false).download([folder])
    await setup(false).download([file('b')])
    expect(fetchMock).not.toHaveBeenCalled()
    expect(navigate).toHaveBeenCalledTimes(2)
  })

  it('zip race: HEAD says 409 but the GET answers 200, so the GET is aborted and the browser navigates', async () => {
    vi.spyOn(toasts, 'toast').mockReturnValue(1)
    let signal: AbortSignal | undefined
    const fetchMock = vi.fn(async (_url: string, init?: RequestInit) => {
      if (init?.method === 'HEAD') return new Response(null, { status: 409 })
      signal = init?.signal ?? undefined
      return new Response('zip bytes', { status: 200 })
    })
    vi.stubGlobal('fetch', fetchMock)
    await setup().download([folder])
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(signal?.aborted).toBe(true)
    expect(navigate).toHaveBeenCalledTimes(1)
  })

  it('a file archived by policy since the list loaded: HEAD says 409, the node is refreshed and the restore dialog opens', async () => {
    const ask = vi.fn()
    onRestoreRequest(ask)
    const fetchMock = vi.fn(async (_url: string, init?: RequestInit) =>
      init?.method === 'HEAD' ? new Response(null, { status: 409 }) : new Response(JSON.stringify({ error: 'archived', message: 'x' }), { status: 409 }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const f = file('a')
    await setup().download([f])
    expect(String(fetchMock.mock.calls[0]![0])).toContain('/nodes/a/download')
    expect(ask).toHaveBeenCalledWith(f)
    expect(navigate).not.toHaveBeenCalled()
  })

  it('a version download is checked, and opens the restore dialog for that version when it is archived', async () => {
    const ask = vi.fn()
    onRestoreRequest(ask)
    const fetchMock = vi.fn(async (_url: string, init?: RequestInit) =>
      init?.method === 'HEAD' ? new Response(null, { status: 409 }) : new Response(JSON.stringify({ error: 'archived' }), { status: 409 }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const f = file('a')
    await setup().downloadVersion(f, { id: 'v1', number: 1 } as Version)
    expect(String(fetchMock.mock.calls[0]![0])).toContain('version=v1')
    expect(ask).toHaveBeenCalledWith(f, 'v1')
    expect(navigate).not.toHaveBeenCalled()
    vi.stubGlobal('fetch', reply(200))
    await setup().downloadVersion(f, { id: 'v1', number: 1 } as Version)
    expect(navigate).toHaveBeenCalledTimes(1)
  })
})
