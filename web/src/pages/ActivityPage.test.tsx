import type { ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { ApiError, api } from '../api/client'
import type { LiveActivity } from '../api/types'
import { ActivityIndicator } from '../components/ActivityIndicator'
import type { UploadTask } from '../lib/upload'
import { UploadProvider } from '../lib/uploads'
import { RunningSections } from './ActivityPage'

const live: LiveActivity = {
  uploads: [
    { upload_id: 'u1', name: 'Survey.e57', size: 4096, uploaded_bytes: 1024, parent_id: 'p1', parent_name: 'Site', user: { id: 'me', name: 'Harrison', email: '' }, via_link: false, created_at: '2026-10-26T00:00:00Z' },
    { upload_id: 'u2', name: 'Scan.las', size: 2048, uploaded_bytes: null, parent_id: 'p1', parent_name: 'Site', user: { id: 'u9', name: 'Carl', email: '' }, via_link: false, created_at: '2026-10-26T00:00:00Z' },
  ],
  processing: [
    { node_id: 'n1', version_id: 'v1', name: 'Plans.pdf', stage: 'extract', status: 'running', attempts: 1, since: '2026-10-26T00:00:00Z' },
    { node_id: 'n2', version_id: 'v2', name: 'Spec.docx', stage: 'embed', status: 'failed', attempts: 8, since: '2026-10-26T00:00:00Z', error: 'embedder unreachable' },
  ],
  queue: { extract: { queued: 2, running: 1, failed_24h: 0 }, embed: { queued: 5, running: 0, failed_24h: 3 } },
}

// The same file this tab is uploading: shown once, as this tab's.
const mine: UploadTask = { id: 't1', name: 'Survey.e57', size: 4096, mime: '', parentId: 'p1', parentLabel: 'Site', status: 'uploading', loaded: 2048, attempts: 1 }

function wrap(ui: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <UploadProvider>{ui}</UploadProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('RunningSections', () => {
  it('groups uploads (deduped against this tab), processing and queue totals', () => {
    wrap(<RunningSections tasks={[mine]} live={live} scope="all" meId="me" />)
    const uploads = screen.getByRole('region', { name: /Uploading/ })
    const rows = within(uploads).getAllByRole('listitem')
    expect(rows.map((r) => r.querySelector('.run-name')!.textContent)).toEqual(['Survey.e57', 'Scan.las'])
    expect(within(rows[0]!).getByText('This tab')).toBeTruthy()
    expect(within(rows[0]!).getByRole('progressbar').getAttribute('aria-valuenow')).toBe('50')
    // Someone else's upload names them for an admin looking at everyone's
    expect(within(rows[1]!).getByText('Carl')).toBeTruthy()

    const processing = screen.getByRole('region', { name: /Processing/ })
    expect(within(processing).getByText('Checksum & text')).toBeTruthy()
    expect(within(processing).getByText('Search index')).toBeTruthy()
    expect(within(processing).getByText('Failed')).toBeTruthy()
    expect(within(processing).getByText(/embedder unreachable/)).toBeTruthy()
    expect(within(processing).getByRole('link', { name: 'Plans.pdf' }).getAttribute('href')).toBe('/n/n1')

    const queue = screen.getByRole('region', { name: 'Queue totals' })
    expect(within(queue).getByRole('rowheader', { name: 'Search index' })).toBeTruthy()
    expect(within(queue).getByText('3').className).toContain('run-bad')
  })

  it('shows only this tab’s uploads when the server has no live activity (404)', () => {
    wrap(<RunningSections tasks={[mine]} live={null} scope="mine" meId="me" />)
    expect(screen.getByText('Survey.e57')).toBeTruthy()
    expect(screen.queryByRole('region', { name: /Processing/ })).toBeNull()
    expect(screen.queryByRole('region', { name: 'Queue totals' })).toBeNull()
  })

  it('says so when nothing is running', () => {
    wrap(<RunningSections tasks={[]} live={{ uploads: [], processing: [], queue: null }} scope="mine" meId="me" />)
    expect(screen.getByText('Nothing uploading.')).toBeTruthy()
    expect(screen.getByText(/Nothing processing/)).toBeTruthy()
  })
})

describe('ActivityIndicator', () => {
  afterEach(() => vi.restoreAllMocks())

  it('counts unfinished server jobs for the signed-in person', async () => {
    const spy = vi.spyOn(api, 'liveActivity').mockResolvedValue(live)
    wrap(<ActivityIndicator />)
    await waitFor(() => expect(screen.getByRole('link').getAttribute('aria-label')).toBe('Running tasks: 1 running, 1 failed'))
    expect(spy).toHaveBeenCalledWith('mine', expect.anything())
    expect(screen.getByRole('link').getAttribute('href')).toBe('/activity')
  })

  it('stays quiet when the endpoint is missing', async () => {
    const spy = vi.spyOn(api, 'liveActivity').mockRejectedValue(new ApiError(404, 'not_found', 'Not Found'))
    wrap(<ActivityIndicator />)
    await waitFor(() => expect(spy).toHaveBeenCalled())
    expect(screen.getByRole('link').getAttribute('aria-label')).toBe('Running tasks: Nothing running')
    expect(document.querySelector('.activity-count')).toBeNull()
  })
})
