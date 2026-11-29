import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api } from '../api/client'
import type { DriveEvent, Page } from '../api/types'
import { ActivityList } from './DetailsPanel'

function event(id: string): DriveEvent {
  return {
    id,
    seq: 1,
    type: 'file.created',
    routine: false,
    actor: { kind: 'user', id: 'u1', name: 'Ada' },
    channel: 'web',
    node_id: 'n1',
    node_name: 'plan.pdf',
    data: {},
    client: { ip: '', user_agent: '' },
    at: '2026-11-11T09:00:00Z',
  } as DriveEvent
}

function wrap() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <ActivityList nodeId="folder" />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

// The server leaves out events on items the caller can't read, a window at a
// time, so a page can come back short or empty with more after it.
describe('ActivityList paging', () => {
  afterEach(() => vi.restoreAllMocks())

  it('reads past an empty page by itself, with no "No activity" in between', async () => {
    let second: ((p: Page<DriveEvent>) => void) | null = null
    const activity = vi.spyOn(api, 'activity').mockImplementation(async (_id, q) => {
      if (!q.cursor) return { items: [], next_cursor: 'c2' }
      return new Promise<Page<DriveEvent>>((resolve) => (second = resolve))
    })
    wrap()
    await waitFor(() => expect(activity).toHaveBeenCalledTimes(2))
    expect(activity).toHaveBeenLastCalledWith('folder', expect.objectContaining({ cursor: 'c2' }))
    expect(screen.queryByText('No activity yet.')).toBeNull()
    second!({ items: [event('e1')], next_cursor: null })
    expect(await screen.findByText(/Ada/)).toBeTruthy()
    expect(screen.queryByText('No activity yet.')).toBeNull()
  })

  it('stops after five empty pages in a row and leaves the next to the person, then reads five more', async () => {
    let n = 0
    const activity = vi.spyOn(api, 'activity').mockImplementation(async () => ({ items: [], next_cursor: `c${++n}` }))
    wrap()
    const more = await screen.findByRole('button', { name: 'Show earlier activity' })
    expect(activity).toHaveBeenCalledTimes(5)
    expect(screen.queryByText('No activity yet.')).toBeNull()
    fireEvent.click(more)
    await waitFor(() => expect(activity).toHaveBeenCalledTimes(10))
    await screen.findByRole('button', { name: 'Show earlier activity' })
    expect(activity).toHaveBeenCalledTimes(10)
  })

  it('says there is no activity only when the last page has no cursor', async () => {
    vi.spyOn(api, 'activity').mockResolvedValue({ items: [], next_cursor: null })
    wrap()
    expect(await screen.findByText('No activity yet.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Show earlier activity' })).toBeNull()
  })
})
