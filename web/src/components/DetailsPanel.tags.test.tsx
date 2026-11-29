import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api } from '../api/client'
import type { DriveNode, Tag } from '../api/types'
import { NodeTabs } from './DetailsPanel'

function folder(id: string, name: string): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind: 'folder',
    name,
    size: 0,
    mime: null,
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'editor',
    can: { read: true, upload: true, write: true, delete: true, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
  } as unknown as DriveNode
}

const chiar: Tag = { tag: 'model.category.chiar', name: 'model.category.chiar', source: 'person', at: '' }

describe('Details panel tags', () => {
  afterEach(() => vi.restoreAllMocks())

  it('starts afresh for each node: a hint and typed text from one node never reach the next', async () => {
    vi.spyOn(api, 'tagSearch').mockResolvedValue([])
    vi.spyOn(api, 'tagSuggestions').mockResolvedValue({ items: [] })
    vi.spyOn(api, 'getTags').mockResolvedValue([])
    const apply = vi.spyOn(api, 'applyTags').mockResolvedValue({
      items: [{ id: 'a', tags: [chiar] }],
      hints: [{ tag: 'model.category.chiar', did_you_mean: ['model.category.chair'], reason: 'similar_name' }],
    })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const view = (n: DriveNode) => (
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <NodeTabs node={n} />
        </MemoryRouter>
      </QueryClientProvider>
    )
    const { rerender } = render(view(folder('a', 'A')))
    const input = screen.getByRole('combobox', { name: 'Add a tag' })
    fireEvent.change(input, { target: { value: 'model.category.chiar' } })
    await screen.findByRole('option', { name: /New tag/ })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(await screen.findByText(/Did you mean/)).toBeTruthy()
    fireEvent.change(screen.getByRole('combobox', { name: 'Add a tag' }), { target: { value: 'half typed' } })

    rerender(view(folder('b', 'B')))
    await waitFor(() => expect(screen.queryByText(/Did you mean/)).toBeNull())
    expect((screen.getByRole('combobox', { name: 'Add a tag' }) as HTMLInputElement).value).toBe('')
    expect(apply).toHaveBeenCalledTimes(1)
  })

  it('takes a listed node’s missing tags as none, and asks for those of a node from elsewhere (a shortcut’s original)', async () => {
    const get = vi.spyOn(api, 'getTags').mockResolvedValue([{ tag: 'status:done', name: 'status', value: 'done', source: 'person', at: '' }])
    const view = (n: DriveNode, fromListing?: boolean) => (
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <MemoryRouter>
          <NodeTabs node={n} tagsFromListing={fromListing} />
        </MemoryRouter>
      </QueryClientProvider>
    )
    const listed = render(view(folder('a', 'A'), true))
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20))
    })
    expect(get).not.toHaveBeenCalled()
    listed.unmount()

    render(view(folder('b', 'B')))
    expect(await screen.findByRole('link', { name: /status:done/ })).toBeTruthy()
    expect(get).toHaveBeenCalledWith('b', expect.anything())
  })
})

