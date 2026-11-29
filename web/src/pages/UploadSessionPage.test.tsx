import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes } from 'react-router'
import { ApiError } from '../api/client'
import { notifyApi, type LinkSession } from '../api/notifications'
import { UploadSessionPage } from './UploadSessionPage'

function session(over: Partial<LinkSession> = {}): LinkSession {
  return {
    id: 's1',
    stage: 'finished',
    who: { kind: 'link', given: 'Sam', place: 'Sydney, AU', browser: 'Safari on macOS' },
    link: { id: 'l1', label: 'Structural' },
    folder: { id: 'f1', name: 'Avengers Tower' },
    files_started: 3,
    files_done: 3,
    bytes: 3 * 1024 * 1024,
    hidden: 1,
    items: [
      { id: 'a', name: 'plan.pdf', kind: 'file', size: 2048, parent_id: 'f2', thumbnail: true, version_id: 'va' },
      { id: 'b', name: 'section.dwg', kind: 'file', size: 4096, parent_id: null },
    ],
    started_at: '2026-11-20T01:00:00Z',
    ...over,
  } as LinkSession
}

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={['/uploads/s1']}>
        <Routes>
          <Route path="/uploads/:id" element={<UploadSessionPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('UploadSessionPage', () => {
  afterEach(() => vi.restoreAllMocks())

  it('names who sent what where, lists the files you can open, and offers them all as a zip', async () => {
    const get = vi.spyOn(notifyApi, 'session').mockResolvedValue(session())
    renderPage()
    const h = await screen.findByRole('heading', { level: 1 })
    expect(get).toHaveBeenCalledWith('s1')
    expect(h.textContent).toContain('Sam (name given by the uploader)')
    expect(within(h).getByRole('link', { name: 'Avengers Tower' }).getAttribute('href')).toBe('/f/f1')
    expect(screen.getByText(/via ‘Structural’ · Finished · 3 files/)).toBeTruthy()
    expect(screen.getByText(/Sydney, AU, Safari on macOS/)).toBeTruthy()
    expect(screen.getByText('1 file you can’t open now isn’t listed.')).toBeTruthy()
    const files = screen.getByRole('list', { name: 'Files in this upload' })
    // Each file opens selected in the folder it is in now (the batch's folder if not known).
    expect(within(files).getByRole('link', { name: 'plan.pdf' }).getAttribute('href')).toBe('/f/f2?sel=a')
    expect(within(files).getByRole('link', { name: 'section.dwg' }).getAttribute('href')).toBe('/f/f1?sel=b')
    expect(screen.getByRole('link', { name: 'Download all' }).getAttribute('href')).toBe(notifyApi.sessionZipUrl('s1'))
    expect(document.title).toBe('Uploads to Avengers Tower · Pock Drive')
    // Where it is: back to the folder, and pictures where the worker made them.
    const crumbs = screen.getByRole('navigation', { name: 'Where this is' })
    expect(within(crumbs).getByRole('link', { name: 'Avengers Tower' }).getAttribute('href')).toBe('/f/f1')
    expect(within(crumbs).getByText('Uploads from Sam')).toBeTruthy()
    expect(files.querySelectorAll('img.upload-session-thumb')).toHaveLength(1)
    expect(files.querySelector('img.upload-session-thumb')!.getAttribute('src')).toContain('/nodes/a/thumbnail')
  })

  it('a batch still arriving with nothing to show yet says so, without a download', async () => {
    vi.spyOn(notifyApi, 'session').mockResolvedValue(session({ stage: 'open', items: [], hidden: 0, who: { kind: 'link', visitor_no: 4 } }))
    renderPage()
    expect((await screen.findByRole('heading', { level: 1 })).textContent).toContain('Visitor 4')
    expect(screen.getByText(/Still uploading/)).toBeTruthy()
    expect(screen.getByText('No files to show')).toBeTruthy()
    expect(screen.queryByRole('link', { name: 'Download all' })).toBeNull()
  })

  it('one you can’t open says it isn’t available', async () => {
    vi.spyOn(notifyApi, 'session').mockRejectedValue(new ApiError(404, 'not_found', 'Not found'))
    renderPage()
    expect(await screen.findByText('This upload isn’t available')).toBeTruthy()
  })
})
