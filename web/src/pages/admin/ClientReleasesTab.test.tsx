import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api } from '../../api/client'
import type { ClientRelease } from '../../api/types'
import { ClientReleasesTab } from './ClientReleasesTab'

const rel = (over: Partial<ClientRelease>): ClientRelease => ({
  id: 'r1',
  channel: 'stable',
  version: '1.0.0',
  published_at: '2026-11-20T00:00:00Z',
  rollback: false,
  key_id: 'k2026a',
  current: false,
  created_by: { id: 'svc', name: 'Release pipeline' },
  created_at: '2026-11-20T00:01:00Z',
  artifacts: [{ platform: 'windows-x64', role: 'installer', file: 'PockDriveSetup-1.0.0-x64.exe', size: 1024, sha256: 'ab'.repeat(32) }],
  ...over,
})

function wrap() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <ClientReleasesTab />
    </QueryClientProvider>,
  )
}

afterEach(() => vi.restoreAllMocks())

describe('ClientReleasesTab', () => {
  it('shows what each channel serves and the history', async () => {
    vi.spyOn(api, 'clientReleases').mockResolvedValue({
      channels: ['stable', 'beta'],
      platforms: ['windows-x64'],
      items: [rel({ id: 'r2', version: '1.0.0', rollback: true, current: true, min_supported: '0.9.0' }), rel({ id: 'r1', version: '1.1.0' })],
    })
    wrap()
    expect(await screen.findByText('Current')).toBeTruthy()
    expect(screen.getByText('Rollback')).toBeTruthy()
    expect(screen.getByText('nothing published')).toBeTruthy() // beta
    expect(screen.getByText('Requires 0.9.0 or later to mount')).toBeTruthy()
    expect(screen.getAllByText(/windows-x64 installer/)).toHaveLength(2)
    expect(screen.queryByRole('button', { name: /publish/i })).toBeNull()
  })

  it('says when nothing is published', async () => {
    vi.spyOn(api, 'clientReleases').mockResolvedValue({ channels: ['stable', 'beta'], platforms: [], items: [] })
    wrap()
    expect(await screen.findByText('No releases yet')).toBeTruthy()
  })
})
