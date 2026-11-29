import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { keys } from '../api/queries'
import type { Config, DriveNode } from '../api/types'
import { stepState } from '../lib/preview'
import { PreviewModal } from './PreviewModal'

// The real player pulls in the decoder; this one shows what it was given.
vi.mock('./ProPlayer', () => ({
  default: (p: { name: string; start?: number | null; poster?: string | null }) => (
    <div data-testid="pro-player" data-start={String(p.start)} data-poster={p.poster ?? ''} />
  ),
}))

afterEach(() => vi.unstubAllGlobals())

function node(id: string, p: Partial<DriveNode> = {}): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind: 'file',
    name: `${id}.png`,
    size: 2048,
    mime: 'image/png',
    restricted: false,
    created_at: '2026-10-01T00:00:00Z',
    updated_at: '2026-10-20T00:00:00Z',
    created_by: null,
    current_version: { id: `${id}-v2`, number: 2, size: 2048, mime: 'image/png', sha256: null, created_at: '2026-10-20T00:00:00Z' },
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: true, manage: false },
    uri: `https://drive.pock.test/n/${id}`,
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
    ...p,
  }
}

function setup(current: string, ids = ['a', 'b', 'c']) {
  const onStep = vi.fn()
  const onClose = vi.fn()
  const onDownload = vi.fn()
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <PreviewModal node={node(current)} step={stepState(ids, current)} onStep={onStep} onClose={onClose} onShare={() => {}} onDownload={onDownload} />
    </QueryClientProvider>,
  )
  return { onStep, onClose, onDownload, dialog: document.querySelector('dialog.pv') as HTMLDialogElement }
}

describe('PreviewModal', () => {
  it('starts a video at the matched time (a search snippet’s t= fragment)', () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const v = node('v', { name: 'VID_0412.mp4', mime: 'video/mp4' })
    render(
      <QueryClientProvider client={qc}>
        <PreviewModal node={v} step={stepState(['v'], 'v')} fragment="t=42" onStep={() => {}} onClose={() => {}} onShare={() => {}} onDownload={() => {}} />
      </QueryClientProvider>,
    )
    expect(document.querySelector('video')?.getAttribute('src')).toMatch(/\/api\/v1\/nodes\/v\/content\?.*#t=42$/)
  })

  it('plays ProRes in our player, from the matched time, with the worker’s poster', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        Response.json({ version_id: 'm-v2', items: [{ kind: 'poster', mime: 'image/webp', size: 9 }], pages: [], frames: [], metadata: { format: 'video', codec: 'prores' } }),
      ),
    )
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const m = node('m', { name: 'overlay.mov', mime: 'video/quicktime' })
    render(
      <QueryClientProvider client={qc}>
        <PreviewModal node={m} step={stepState(['m'], 'm')} fragment="t=12" onStep={() => {}} onClose={() => {}} onShare={() => {}} onDownload={() => {}} />
      </QueryClientProvider>,
    )
    const player = await screen.findByTestId('pro-player')
    expect(player.dataset.start).toBe('12')
    expect(player.dataset.poster).toMatch(/\/api\/v1\/nodes\/m\/derivatives\/poster/)
    expect(document.querySelector('video')).toBeNull()
  })

  it('shows the name, version and position in the listing', () => {
    setup('b')
    expect(screen.getByText('b.png')).toBeTruthy()
    expect(screen.getByText('v2')).toBeTruthy()
    expect(screen.getByText('2 of 3')).toBeTruthy()
  })

  it('steps with the arrow keys and the chevrons, and stops at the ends', () => {
    const { onStep, dialog } = setup('a')
    fireEvent.keyDown(dialog, { key: 'ArrowLeft' })
    expect(onStep).not.toHaveBeenCalled()
    fireEvent.keyDown(dialog, { key: 'ArrowRight' })
    expect(onStep).toHaveBeenLastCalledWith('b')
    expect((screen.getByLabelText('Previous file (←)') as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(screen.getByLabelText('Next file (→)'))
    expect(onStep).toHaveBeenCalledTimes(2)
  })

  it('closes on Escape (dialog cancel) and on a click outside the panel', () => {
    const { onClose, dialog } = setup('b')
    fireEvent(dialog, new Event('cancel', { cancelable: true }))
    expect(onClose).toHaveBeenCalledTimes(1)
    fireEvent.mouseDown(dialog)
    expect(onClose).toHaveBeenCalledTimes(2)
    fireEvent.mouseDown(screen.getByText('b.png'))
    expect(onClose).toHaveBeenCalledTimes(2)
  })

  it('downloads through the owner, and hides chevrons for a single file', () => {
    const { onDownload } = setup('a', ['a'])
    fireEvent.click(screen.getByText('Download'))
    expect(onDownload).toHaveBeenCalledWith(expect.objectContaining({ id: 'a' }))
    expect(screen.queryByLabelText('Next file (→)')).toBeNull()
    // No chevrons: no side gutters for them, the preview takes the width.
    expect(document.querySelector('.pv-stage')?.classList.contains('has-nav')).toBe(false)
  })

  it('keeps side gutters for the chevrons when there are other files', () => {
    setup('b')
    expect(document.querySelector('.pv-stage')?.classList.contains('has-nav')).toBe(true)
  })

  it('a deep-archived file shows its stored preview and a restore panel, and never asks for the original', () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => Response.json({ version_id: 'x-v2', items: [{ kind: 'preview', mime: 'image/webp', size: 9 }], pages: [], frames: [], metadata: {} })),
    )
    const deep = { tier: 'deep' as const, state: 'archived' as const, since: '2026-10-01T00:00:00Z', restore_expires_at: null }
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    qc.setQueryData<Config>(keys.config, { auth_mode: 'dev', public_base_url: '', embedder: false, archive: true })
    const n = node('x', { archive: deep })
    const { rerender } = render(
      <QueryClientProvider client={qc}>
        <PreviewModal node={n} step={stepState(['x'], 'x')} onStep={() => {}} onClose={() => {}} onShare={() => {}} onDownload={() => {}} />
      </QueryClientProvider>,
    )
    expect(screen.getByText('Restore to open the original')).toBeTruthy()
    // Nothing stored to show yet (the preview is still being asked for): no promise of one.
    expect(screen.getByText('This file is in deep archive.')).toBeTruthy()
    return waitFor(() => {
      expect(screen.getByText('This file is in deep archive. You can still see its preview.')).toBeTruthy()
      const srcs = [...document.querySelectorAll('img, video, iframe, audio, embed')].map((e) => e.getAttribute('src') ?? '')
      expect(srcs.some((s) => /\/nodes\/x\/derivatives\/preview/.test(s))).toBe(true)
      expect(srcs.some((s) => /\/nodes\/x\/content/.test(s))).toBe(false)
      expect(document.querySelector('a[aria-label="Open in new tab"]')).toBeNull()
      expect(document.querySelector('[aria-label="Open in new tab"]')?.getAttribute('aria-disabled')).toBe('true')
      expect(document.querySelector('[aria-label="Open in new tab"]')?.getAttribute('title')).toBe('Restore this file to open it')
      expect((screen.getByRole('button', { name: 'Download' }) as HTMLButtonElement).disabled).toBe(true)
      expect(screen.getByRole('button', { name: 'Download' }).getAttribute('title')).toBe('Restore this file to download it')
    }).then(() => {
      rerender(
        <QueryClientProvider client={qc}>
          <PreviewModal node={{ ...n, archive: { ...deep, state: 'restored', restore_expires_at: '2026-11-20T00:00:00Z' } }} step={stepState(['x'], 'x')} onStep={() => {}} onClose={() => {}} onShare={() => {}} onDownload={() => {}} />
        </QueryClientProvider>,
      )
      expect(screen.queryByText('Restore to open the original')).toBeNull()
      expect(document.querySelector('img')?.getAttribute('src')).toMatch(/\/nodes\/x\/content/)
    })
  })

  it('flips to the restore panel when the original fails to load and the node now says deep (the window ended)', async () => {
    const deep = { tier: 'deep' as const, state: 'archived' as const, since: '2026-10-01T00:00:00Z', restore_expires_at: null }
    vi.stubGlobal(
      'fetch',
      vi.fn(async (u: string) => {
        if (/\/nodes\/t$/.test(String(u))) return Response.json({ node: { ...node('t'), archive: deep }, path: [] })
        return Response.json({ version_id: 't-v2', items: [], pages: [], frames: [], metadata: {} })
      }),
    )
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    qc.setQueryData<Config>(keys.config, { auth_mode: 'dev', public_base_url: '', embedder: false, archive: true })
    render(
      <QueryClientProvider client={qc}>
        <PreviewModal node={node('t')} step={stepState(['t'], 't')} onStep={() => {}} onClose={() => {}} onShare={() => {}} onDownload={() => {}} />
      </QueryClientProvider>,
    )
    const img = document.querySelector('img')!
    fireEvent.error(img)
    expect(await screen.findByText('Restore to open the original')).toBeTruthy()
  })

  it('with archive tiers off, a media error asks nothing and the preview has no wrapper', async () => {
    const fetchMock = vi.fn(async () => Response.json({ node: { ...node('t'), archive: { tier: 'deep', state: 'archived', since: '', restore_expires_at: null } }, path: [] }))
    vi.stubGlobal('fetch', fetchMock)
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    qc.setQueryData<Config>(keys.config, { auth_mode: 'dev', public_base_url: '', embedder: false })
    render(
      <QueryClientProvider client={qc}>
        <PreviewModal node={node('t')} step={stepState(['t'], 't')} onStep={() => {}} onClose={() => {}} onShare={() => {}} onDownload={() => {}} />
      </QueryClientProvider>,
    )
    const calls = fetchMock.mock.calls.length
    fireEvent.error(document.querySelector('img')!)
    await new Promise((r) => setTimeout(r, 30))
    expect(fetchMock.mock.calls.slice(calls).some((c) => /\/nodes\/t$/.test(String((c as unknown[])[0])))).toBe(false)
    expect(screen.queryByText('Restore to open the original')).toBeNull()
    expect(document.querySelector('.pv-stage > div[style*="contents"]')).toBeNull()
  })
})
