import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { PdfPageStrip } from './AecPreview'

vi.mock('../api/governance', async (importOriginal) => {
  const real = await importOriginal<typeof import('../api/governance')>()
  return {
    ...real,
    derivativeUrl: (nodeId: string, kind: string) => `/d/${nodeId}/${kind}`,
    govApi: { ...real.govApi, derivatives: vi.fn(async () => ({ version_id: 'v1', items: [], pages: [1, 2, 3], metadata: { page_count: 3 } })) },
  }
})

afterEach(() => localStorage.clear())

function setup() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const onPage = vi.fn()
  render(
    <QueryClientProvider client={qc}>
      <PdfPageStrip target={{ nodeId: 'n1', versionId: 'v1' }} page={2} onPage={onPage} />
    </QueryClientProvider>,
  )
  return { onPage }
}

describe('PdfPageStrip', () => {
  it('hides and shows the thumbnails, keeping Page n of N, and remembers the choice', async () => {
    setup()
    expect(await screen.findByRole('list', { name: 'Pages' })).toBeTruthy()
    expect(screen.getAllByRole('button', { name: /^Page \d$/ })).toHaveLength(3)

    const toggle = screen.getByRole('button', { name: 'Page thumbnails' })
    expect(toggle.getAttribute('aria-pressed')).toBe('true')
    fireEvent.click(toggle)
    expect(screen.queryByRole('list', { name: 'Pages' })).toBeNull()
    expect(screen.getByRole('spinbutton', { name: 'Page number' })).toBeTruthy()
    expect(toggle.getAttribute('aria-pressed')).toBe('false')
    expect(localStorage.getItem('drive.pdf-thumbs')).toBe('closed')

    fireEvent.click(toggle)
    expect(screen.getByRole('list', { name: 'Pages' })).toBeTruthy()
  })

  it('starts hidden when that was the last choice', async () => {
    localStorage.setItem('drive.pdf-thumbs', 'closed')
    const { onPage } = setup()
    const next = await screen.findByRole('button', { name: 'Next page' })
    expect(screen.queryByRole('list', { name: 'Pages' })).toBeNull()
    fireEvent.click(next)
    expect(onPage).toHaveBeenCalledWith(3)
  })
})
