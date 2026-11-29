import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { govApi } from '../api/governance'
import type { DriveNode } from '../api/types'
import { Preview } from './Preview'

// The 3D viewer must not mount here: say so if it does.
vi.mock('./ModelViewer', () => ({ default: () => <div data-testid="model-viewer" /> }))

function rvt(size: number): DriveNode {
  return {
    id: 'n1',
    parent_id: 'root',
    kind: 'file',
    name: 'Site.rvt',
    size,
    mime: 'application/octet-stream',
    restricted: false,
    created_at: '2026-10-01T00:00:00Z',
    updated_at: '2026-10-20T00:00:00Z',
    created_by: null,
    current_version: { id: 'v1', number: 1, size, mime: 'application/octet-stream', sha256: null, created_at: '2026-10-01T00:00:00Z' },
    role: 'viewer',
    can: { read: true, write: false, share: false, delete: false },
  } as unknown as DriveNode
}

describe('a USD or Revit file with no 3D on this device', () => {
  it('opens on Contents with both reasons and the worker’s picture, zoomable, without the 3D viewer', async () => {
    const MB = 1024 * 1024
    vi.spyOn(govApi, 'derivatives').mockResolvedValue({
      version_id: 'v1',
      items: [
        { kind: 'model', mime: 'model/gltf-binary', size: 400 * MB },
        { kind: 'preview', mime: 'image/webp', size: 90_000 },
      ],
      metadata: { format: 'rvt', kind: 'project', title: 'Site' },
    } as never)
    render(
      <QueryClientProvider client={new QueryClient()}>
        <Preview node={rvt(300 * MB)} large info={false} />
      </QueryClientProvider>,
    )
    expect(await screen.findByRole('tab', { name: 'Contents' })).toBeTruthy()
    expect(screen.queryByRole('tab', { name: '3D' })).toBeNull()
    expect(screen.getByText(/viewer\.source_bytes · viewer\.glb_budget/)).toBeTruthy()
    expect(screen.getByText(/Its converted copy is too big too/)).toBeTruthy()
    expect(document.querySelector('.model-contents-picture .zoom-box img')).toBeTruthy()
    expect(screen.queryByTestId('model-viewer')).toBeNull()
  })
})
