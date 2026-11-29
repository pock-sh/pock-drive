import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import { useEffect, useState } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api } from '../api/client'
import { govApi } from '../api/governance'
import type { DriveNode } from '../api/types'
import type { MaterialPackageFile } from './MaterialViewer'
import type { NativeSource } from './ModelViewer'
import { Preview } from './Preview'
import { samplePackage } from '../test/usdz'

const SIGNED = 'https://store.example/signed'
const seen = { materialLoads: 0, breakViewer: false }

// Neither viewer draws here. The 3D viewer does what the real one does with the network: asks its native source for
// the URL and fetches the file whole, with the source's headers. The material previewer counts its package loads
// (the real one reads the package in an effect on its file's reader and probe).
vi.mock('./ModelViewer', () => ({
  default: ({ model }: { model: { native?: NativeSource } }) => {
    const [state, setState] = useState('starting')
    useEffect(() => {
      const abort = new AbortController()
      if (model.native) {
        void model.native
          .url(abort.signal)
          .then((url) => fetch(url, { signal: abort.signal, headers: model.native!.headers ?? {} }))
          .then(() => setState('fetched'))
          .catch(() => {})
      }
      return () => abort.abort()
      // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [])
    return <div data-testid="model-viewer" data-state={state} />
  },
}))
vi.mock('./MaterialViewer', () => ({
  default: ({ file }: { file: MaterialPackageFile }) => {
    const { source, probe } = file
    useEffect(() => {
      seen.materialLoads++
    }, [source, probe])
    if (seen.breakViewer) throw new Error('a bug in the previewer')
    return (
      <div data-testid="material-viewer" data-root={file.probe.root}>
        {file.name}
      </div>
    )
  },
}))

afterEach(() => {
  vi.useRealTimers()
  seen.materialLoads = 0
  seen.breakViewer = false
})

function node(name: string, size: number): DriveNode {
  return {
    id: 'n1',
    parent_id: 'root',
    kind: 'file',
    name,
    size,
    mime: 'application/octet-stream',
    restricted: false,
    created_at: '2026-10-01T00:00:00Z',
    updated_at: '2026-10-20T00:00:00Z',
    created_by: null,
    current_version: { id: 'v1', number: 1, size, mime: 'application/octet-stream', sha256: null, created_at: '2026-10-01T00:00:00Z' },
    role: 'viewer',
    can: { read: true, write: false, share: false, delete: false },
  } as unknown as DriveNode
}

/** Every URL answers Range over these bytes; requests are recorded. `metadata`: what the worker found. */
function serve(bytes: Uint8Array, metadata: Record<string, unknown> = { format: 'usdz' }) {
  const signed = vi.spyOn(api, 'signedContentUrl').mockResolvedValue(SIGNED)
  vi.spyOn(govApi, 'derivatives').mockResolvedValue({ version_id: 'v1', items: [], metadata } as never)
  const fetched = vi.spyOn(globalThis, 'fetch').mockImplementation(async (_url, init) => {
    const range = (init?.headers as Record<string, string> | undefined)?.Range
    const m = range ? /bytes=(\d+)-(\d+)/.exec(range) : null
    return m ? new Response(bytes.slice(Number(m[1]), Number(m[2]) + 1), { status: 206 }) : new Response(bytes.slice(), { status: 200 })
  })
  // The app's own config request (as on main) aside: the file's requests.
  const requests = () => fetched.mock.calls.map(([url, init]) => ({ url: String(url), headers: (init?.headers ?? {}) as Record<string, string> })).filter((r) => r.url !== '/api/v1/config')
  return { signed, fetched, requests }
}

function ui(n: DriveNode, info = false, qc = new QueryClient()) {
  return (
    <QueryClientProvider client={qc}>
      <Preview node={n} large info={info} />
    </QueryClientProvider>
  )
}

describe('which viewer a USD file opens in', () => {
  it('a library material package opens in the material previewer, from one small read', async () => {
    const z = samplePackage()
    const { requests } = serve(z)
    render(ui(node('Claystone.usdz', z.length)))
    const viewer = await screen.findByTestId('material-viewer')
    expect(viewer.dataset.root).toBe('material.usda')
    expect(screen.queryByTestId('model-viewer')).toBeNull()
    // A small package comes whole with the first range: its directory is read from that.
    expect(requests().filter((r) => r.url === SIGNED).map((r) => r.headers.Range)).toEqual([`bytes=0-${z.length - 1}`])
  })

  it('a usdz with geometry opens in the 3D viewer, as before', async () => {
    const z = samplePackage({ geometry: true })
    serve(z)
    render(ui(node('Kitchen.usdz', z.length)))
    expect(await screen.findByTestId('model-viewer')).toBeTruthy()
    expect(screen.queryByTestId('material-viewer')).toBeNull()
  })

  it('a usdz that can’t be read for the check still opens in the 3D viewer', async () => {
    vi.spyOn(api, 'signedContentUrl').mockResolvedValue(SIGNED)
    vi.spyOn(govApi, 'derivatives').mockResolvedValue({ version_id: 'v1', items: [], metadata: {} } as never)
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('', { status: 500 }))
    render(ui(node('Broken.usdz', 1000)))
    expect(await screen.findByTestId('model-viewer')).toBeTruthy()
  })

  it('other USD files aren’t checked: the 3D viewer fetches them whole, as before', async () => {
    const { signed, requests } = serve(new Uint8Array(10))
    render(ui(node('Layer.usdc', 10)))
    expect((await screen.findByTestId('model-viewer', {}, { timeout: 2000 })).dataset).toBeTruthy()
    await vi.waitFor(() => expect(screen.getByTestId('model-viewer').dataset.state).toBe('fetched'))
    expect(signed).toHaveBeenCalledTimes(1)
    expect(requests().filter((r) => r.url === SIGNED).map((r) => r.headers.Range ?? 'whole')).toEqual(['whole'])
  })
})

describe('one open is one audit event', () => {
  it('a geometry usdz: one signed URL (one file.previewed), the 3D viewer’s whole fetch, plus only Range reads of that URL', async () => {
    const z = samplePackage({ geometry: true })
    const { signed, requests } = serve(z)
    render(ui(node('Kitchen.usdz', z.length)))
    await vi.waitFor(() => expect(screen.getByTestId('model-viewer').dataset.state).toBe('fetched'))
    expect(signed).toHaveBeenCalledTimes(1)
    const file = requests().filter((r) => r.url === SIGNED)
    expect(file.filter((r) => !r.headers.Range)).toHaveLength(1)
    expect(file.filter((r) => r.headers.Range).every((r) => /^bytes=\d+-\d+$/.test(r.headers.Range!))).toBe(true)
    expect(requests().every((r) => r.url === SIGNED)).toBe(true)
  })

  it('a geometry usdz the worker counted triangles in: no probe at all (exactly as before)', async () => {
    const z = samplePackage({ geometry: true })
    const { signed, requests } = serve(z, { format: 'usdz', triangles: 1200 })
    render(ui(node('Kitchen.usdz', z.length)))
    await vi.waitFor(() => expect(screen.getByTestId('model-viewer').dataset.state).toBe('fetched'))
    expect(signed).toHaveBeenCalledTimes(1)
    expect(requests().map((r) => r.headers.Range ?? 'whole')).toEqual(['whole'])
  })

  it('a material package: one signed URL, Range reads only', async () => {
    const z = samplePackage()
    const { signed, requests } = serve(z)
    render(ui(node('Claystone.usdz', z.length)))
    await screen.findByTestId('material-viewer')
    expect(signed).toHaveBeenCalledTimes(1)
    expect(requests().every((r) => r.url === SIGNED && !!r.headers.Range)).toBe(true)
  })

})

describe('the probe', () => {
  it('re-rendering the page reads nothing again and doesn’t reload the material', async () => {
    const z = samplePackage()
    const { fetched, signed } = serve(z)
    const qc = new QueryClient()
    const n = node('Claystone.usdz', z.length)
    const r = render(ui(n, false, qc))
    await screen.findByTestId('material-viewer')
    const reads = fetched.mock.calls.length
    expect(seen.materialLoads).toBe(1)
    for (let i = 0; i < 6; i++) r.rerender(ui({ ...n }, i % 2 === 0, qc))
    await act(async () => {})
    expect(fetched.mock.calls.length).toBe(reads)
    expect(signed).toHaveBeenCalledTimes(1)
    expect(seen.materialLoads).toBe(1)
  })

  it('the previewer breaking shows its card (not a blank page), and the 3D viewer is a click away', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.spyOn(console, 'warn').mockImplementation(() => {})
    seen.breakViewer = true
    const z = samplePackage()
    serve(z)
    render(ui(node('Claystone.usdz', z.length)))
    const card = await screen.findByRole('alert')
    expect(card.textContent).toContain('a bug in the previewer')
    expect(card.querySelector('a[download]')).toBeTruthy()
    act(() => card.querySelector('button')!.click())
    await vi.waitFor(() => expect(screen.getByTestId('model-viewer').dataset.state).toBe('fetched'))
  })

  it('gives up after a few seconds (a server that doesn’t answer): the 3D viewer goes on', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.spyOn(api, 'signedContentUrl').mockResolvedValue(SIGNED)
    vi.spyOn(govApi, 'derivatives').mockResolvedValue({ version_id: 'v1', items: [], metadata: {} } as never)
    const aborted: boolean[] = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (_url, init) => {
      if ((init?.headers as Record<string, string> | undefined)?.Range) {
        // The probe's read hangs until it's given up on.
        return new Promise<Response>((_, reject) =>
          init!.signal!.addEventListener('abort', () => {
            aborted.push(true)
            reject(new DOMException('Aborted', 'AbortError'))
          }),
        )
      }
      return new Response(new Uint8Array(4), { status: 200 })
    })
    render(ui(node('Slow.usdz', 5000)))
    await screen.findByTestId('model-viewer')
    // The 3D viewer waits for the probe before fetching the file…
    expect(screen.getByTestId('model-viewer').dataset.state).toBe('starting')
    await act(async () => {
      vi.advanceTimersByTime(4100)
    })
    // …which gives up, and it goes on.
    await vi.waitFor(() => expect(screen.getByTestId('model-viewer').dataset.state).toBe('fetched'))
    expect(aborted).toEqual([true])
    expect(screen.queryByTestId('material-viewer')).toBeNull()
  })

  it('is stopped when the preview closes', async () => {
    vi.spyOn(api, 'signedContentUrl').mockResolvedValue(SIGNED)
    vi.spyOn(govApi, 'derivatives').mockResolvedValue({ version_id: 'v1', items: [], metadata: {} } as never)
    const signals: AbortSignal[] = []
    vi.spyOn(globalThis, 'fetch').mockImplementation(async (_url, init) => {
      if (init?.signal) signals.push(init.signal)
      return new Promise<Response>(() => {})
    })
    const r = render(ui(node('Slow.usdz', 5000)))
    await vi.waitFor(() => expect(signals.length).toBeGreaterThan(0))
    r.unmount()
    expect(signals.every((s) => s.aborted)).toBe(true)
  })
})
