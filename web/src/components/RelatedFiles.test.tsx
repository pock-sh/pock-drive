import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api } from '../api/client'
import type { DriveNode } from '../api/types'
import { RelatedFiles } from './RelatedFiles'

function file(id: string, name: string, patch: Partial<DriveNode> = {}): DriveNode {
  return {
    id,
    parent_id: 'root',
    kind: 'file',
    name,
    size: 100,
    mime: 'application/pdf',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'viewer',
    can: { read: true, upload: false, write: false, delete: false, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'semantic',
    index_state: 'indexed',
    trashed_at: null,
    ...patch,
  }
}

function renderFor(node: DriveNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <RelatedFiles node={node} />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const noDups = { exact: [], near: [], reclaimable: 0, semantic: true, min_similarity: 0.96 }

describe('RelatedFiles', () => {
  afterEach(() => vi.restoreAllMocks())

  it('lists copies and related files, each linking to the file, with strength in words', async () => {
    vi.spyOn(api, 'duplicatesOf').mockResolvedValue({
      ...noDups,
      exact: [{ node: file('c1', 'Spec copy.pdf'), location: { id: 'f', name: 'Archive' } }],
      reclaimable: 100,
    })
    const similar = vi.spyOn(api, 'similar').mockResolvedValue({
      semantic: true,
      min_similarity: 0.8,
      items: [
        { node: file('r1', 'Fire report.pdf'), path: '/Drive/Projects/CBUS/Fire report.pdf', similarity: 0.93 },
        { node: file('r2', 'Egress memo.pdf'), path: '/Drive/…/Egress memo.pdf', similarity: 0.84 },
      ],
    })
    renderFor(file('f1', 'Spec.pdf'))

    expect(await screen.findByRole('region', { name: 'Related files' })).toBeTruthy()
    expect(similar).toHaveBeenCalledWith('f1', 6, expect.anything())
    expect(screen.getByText('1 exact copy · 100 B to free')).toBeTruthy()
    expect(screen.getByRole('link', { name: /Spec copy\.pdf/ }).getAttribute('href')).toBe('/n/c1')
    const fire = screen.getByRole('link', { name: /Fire report\.pdf/ })
    expect(fire.getAttribute('href')).toBe('/n/r1')
    expect(fire.textContent).toContain('Drive / Projects / CBUS')
    expect(fire.textContent).toContain('Strong')
    expect(screen.getByRole('link', { name: /Egress memo\.pdf/ }).textContent).toContain('Related')
    // Never the raw cosine.
    expect(document.body.textContent).not.toMatch(/0\.9|93%/)
  })

  it('doesn’t ask for related files until the file is indexed, and says nothing when there are none', async () => {
    const dups = vi.spyOn(api, 'duplicatesOf').mockResolvedValue(noDups)
    const similar = vi.spyOn(api, 'similar')
    const { container } = renderFor(file('f1', 'Scan.pdf', { index_state: 'name_only' }))
    await waitFor(() => expect(dups).toHaveBeenCalled())
    expect(similar).not.toHaveBeenCalled()
    expect(container.querySelector('.related')).toBeNull()
  })
})
