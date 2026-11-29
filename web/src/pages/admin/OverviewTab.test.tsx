import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api } from '../../api/client'
import type { Overview } from '../../api/types'
import { OverviewTab, deferredNote } from './OverviewTab'

const overview: Overview = {
  totals: { storage_bytes: 5 * 1024 ** 3, files: 12_900, folders: 40, users: 12, guests: 3, active_links: 4, jobs_queued: 3, embed_backlog: 9 },
  health: { db: 'ok', s3: 'unreachable', embedder: 'disabled', jobs: { queued: 3, running: 1, failed_24h: 1, oldest_queued_seconds: 12, last_finished_at: null } },
  daily: [
    { date: '2026-10-25', uploads: 2, upload_bytes: 2048, downloads: 5, active_users: 2, searches: 1, link_uses: 0 },
    { date: '2026-10-26', uploads: 3, upload_bytes: 1024, downloads: 1, active_users: 4, searches: 0, link_uses: 1 },
  ],
  storage: [{ date: '2026-10-26', bytes: 5 * 1024 ** 3 }],
  jobs: [
    { kind: 'extract', status: 'done', count: 120 },
    { kind: 'embed', status: 'failed', count: 1 },
  ],
  failures: [{ id: 7, kind: 'embed', last_error: 'connection refused\nstack line', attempts: 8, at: '2026-10-26T01:00:00Z' }],
  top_folders: [{ id: 'f1', name: 'Projects', bytes: 3 * 1024 ** 3, files: 400 }],
  active_people: [{ id: 'u1', name: 'Ada Lovelace', email: 'ada@pock.example', events: 120, last_seen_at: '2026-10-26T01:00:00Z' }],
}

describe('OverviewTab', () => {
  it('renders totals, health, tables and failures from the overview', async () => {
    const spy = vi.spyOn(api, 'adminOverview').mockResolvedValue(overview)
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <OverviewTab />
        </MemoryRouter>
      </QueryClientProvider>,
    )
    expect(await screen.findByText('12.9K')).toBeTruthy()
    expect(spy).toHaveBeenCalledWith(30, expect.anything())
    // Health: words, not just colour.
    expect(screen.getByText('Unreachable')).toBeTruthy()
    expect(screen.getByText('Turned off')).toBeTruthy()
    expect(screen.getByText('1 failure in 24 h')).toBeTruthy()
    // Tables
    expect(screen.getByText('Projects')).toBeTruthy()
    expect(screen.getByText('Ada Lovelace')).toBeTruthy()
    expect(screen.getByRole('columnheader', { name: 'failed' })).toBeTruthy()
    // Failures expand to the full error text.
    expect(screen.getByText('connection refused')).toBeTruthy()
    expect(screen.getByText(/stack line/)).toBeTruthy()
    // Every chart has a table twin.
    fireEvent.click(screen.getAllByText('Table')[0]!)
    expect(screen.getByRole('columnheader', { name: 'Uploads' })).toBeTruthy()

    fireEvent.click(screen.getByRole('radio', { name: 'Last 7 days' }))
    expect(spy).toHaveBeenLastCalledWith(7, expect.anything())
  })
})

describe('deferred processing on the overview', () => {
  it('counts it apart from queued work, never as a warning', async () => {
    vi.spyOn(api, 'adminOverview').mockResolvedValue({
      ...overview,
      totals: { ...overview.totals, jobs_queued: 5_003, jobs_deferred: 5_000, deferred_folders_waiting: 2 },
    })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <OverviewTab />
        </MemoryRouter>
      </QueryClientProvider>,
    )
    expect(await screen.findByText('5,000 deferred, waiting for uploads to finish in 2 folders')).toBeTruthy()
    const queued = screen.getByText('Jobs queued').closest('.stat')!
    expect(queued.textContent).toContain('3')
    expect(queued.className).not.toContain('is-warn')
  })

  it('says when deferred work only waits for an idle drive', () => {
    expect(deferredNote(12, 0)).toBe('12 deferred, done when the drive is idle')
    expect(deferredNote(1_204, 1)).toBe('1,204 deferred, waiting for uploads to finish in 1 folder')
  })
})
