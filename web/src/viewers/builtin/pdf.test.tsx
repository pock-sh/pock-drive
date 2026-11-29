import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { PdfViewer } from './pdf'
import type { ViewerProps } from '../types'

const base = { id: 'n1:v1', name: 'spec.pdf', mime: 'application/pdf', size: 4000, kind: 'file' as const, src: '/c/spec.pdf' }

function show(p: Partial<ViewerProps>) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <PdfViewer {...({ source: base, large: true, features: {}, onUnsupported: () => {}, onChoose: () => {}, alternatives: [], fallback: null, ...p } as ViewerProps)} />
    </QueryClientProvider>,
  )
  return screen.getByTitle('Preview of spec.pdf').getAttribute('src')
}

describe('PDF preview', () => {
  afterEach(() => vi.restoreAllMocks())

  it('with the page strip, opens at the linked page with the browser’s own page controls hidden', () => {
    vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response('{}', { status: 404 }))
    const src = show({ source: { ...base, derivatives: { nodeId: 'n1', versionId: 'v1' } } as never, fragment: 'page=2' })
    expect(src).toBe('/c/spec.pdf#page=2&toolbar=0&navpanes=0')
  })

  it('without the strip, leaves the browser’s viewer as it is', () => {
    expect(show({ fragment: 'page=3' })).toBe('/c/spec.pdf#page=3')
  })

  it('never frames a blob: URL (the drive’s own origin): the fallback instead', () => {
    const qc = new QueryClient()
    const { container } = render(
      <QueryClientProvider client={qc}>
        <PdfViewer {...({ source: { ...base, src: 'blob:https://drive.test/1234' }, large: true, features: {}, onUnsupported: () => {}, alternatives: [], fallback: <p>no preview</p> } as unknown as ViewerProps)} />
      </QueryClientProvider>,
    )
    expect(container.querySelector('iframe')).toBeNull()
    expect(screen.getByText('no preview')).toBeTruthy()
  })
})
