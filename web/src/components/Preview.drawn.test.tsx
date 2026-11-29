import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { govApi } from '../api/governance'
import { FileMetadataPanel } from './AecPreview'
import { drawnInBrowser } from './Preview'

describe('the worker’s "no preview" note', () => {
  afterEach(() => vi.restoreAllMocks())

  it('knows which files the browser draws itself, whatever their stored type', () => {
    expect(drawnInBrowser({ kind: 'file', mime: 'application/octet-stream', name: 'massing.glb' })).toBe(true)
    expect(drawnInBrowser({ kind: 'file', mime: '', name: 'site scan.e57' })).toBe(true)
    expect(drawnInBrowser({ kind: 'file', mime: 'image/vnd.dwg', name: 'level 3.dwg' })).toBe(false)
  })

  it('is left out for a model shown in the browser, and kept for others', async () => {
    vi.spyOn(govApi, 'derivatives').mockResolvedValue({ version_id: 'v1', items: [], metadata: { preview: 'none', note: '3D previews need the rosetta component', format: 'glb' } } as never)
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const { unmount } = render(
      <QueryClientProvider client={qc}>
        <FileMetadataPanel target={{ nodeId: 'n1', versionId: 'v1' }} drawnHere />
      </QueryClientProvider>,
    )
    await new Promise((r) => setTimeout(r, 30))
    expect(screen.queryByText('3D previews need the rosetta component')).toBeNull()
    unmount()
    render(
      <QueryClientProvider client={qc}>
        <FileMetadataPanel target={{ nodeId: 'n1', versionId: 'v1' }} />
      </QueryClientProvider>,
    )
    expect(await screen.findByText('3D previews need the rosetta component')).toBeTruthy()
  })
})
