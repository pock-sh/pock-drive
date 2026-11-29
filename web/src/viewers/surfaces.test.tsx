import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter, Route, Routes } from 'react-router'
import { publicApi } from '../api/client'
import type { PublicLinkInfo } from '../api/types'
import { EmbedPage } from '../pages/EmbedPage'
import { PublicSharePage } from '../pages/PublicSharePage'
import type { Surface } from './types'

// Each place that previews a file that isn't a drive node names its surface,
// so viewers limited to some surfaces (and the parity test's matrix) see
// where they are drawn.

const surfaces: (Surface | undefined)[] = []
vi.mock('../components/Preview', async (importOriginal) => ({
  ...(await importOriginal<typeof import('../components/Preview')>()),
  MediaPreview: (p: { surface?: Surface }) => {
    surfaces.push(p.surface)
    return null
  },
}))

const file: PublicLinkInfo = { mode: 'view', requires_password: false, node: { id: 'f', name: 'plan.pdf', kind: 'file', size: 10, mime: 'application/pdf' } }

function at(url: string, path: string, page: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[url]}>
        <Routes>
          <Route path={path} element={page} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('preview surfaces', () => {
  afterEach(() => {
    surfaces.length = 0
    vi.restoreAllMocks()
  })

  it('an embed says embed', async () => {
    vi.spyOn(publicApi, 'info').mockResolvedValue(file)
    at('/embed/t', '/embed/:token', <EmbedPage />)
    await waitFor(() => expect(surfaces).toContain('embed'))
    expect(surfaces.every((s) => s === 'embed')).toBe(true)
  })

  it('a share link says share (the default)', async () => {
    vi.spyOn(publicApi, 'info').mockResolvedValue(file)
    at('/s/t', '/s/:token', <PublicSharePage />)
    await waitFor(() => expect(surfaces.length).toBeGreaterThan(0))
    expect(surfaces.every((s) => s === undefined || s === 'share')).toBe(true)
  })
})
