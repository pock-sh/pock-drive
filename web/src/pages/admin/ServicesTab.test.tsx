import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { api } from '../../api/client'
import { govApi } from '../../api/governance'
import type { ServiceAccount } from '../../api/types'
import { ServicesTab } from './ServicesTab'

const farm: ServiceAccount = {
  id: 'svc',
  kind: 'service',
  name: 'Render farm',
  email: '',
  description: 'Writes frames',
  is_staff: false,
  base_role: 'member',
  capabilities: { public_links: false, upload_links: false, api_access: true, webhooks: true, mount: false, manage_transforms: false },
  last_seen_at: null,
  created_at: '2026-10-28T00:00:00Z',
  created_by: { id: 'me', name: 'Harrison' },
  tokens: 1,
  folders: 1,
  last_used_at: null,
}

function wrap(children: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{children}</MemoryRouter>
    </QueryClientProvider>,
  )
}

afterEach(() => vi.restoreAllMocks())

describe('ServicesTab', () => {
  it('shows a service’s tokens and folders, and turns it off', async () => {
    vi.spyOn(api, 'adminServices').mockResolvedValue({ items: [farm] })
    vi.spyOn(api, 'adminServiceTokens').mockResolvedValue({
      items: [{ id: 't1', name: 'prod', read_only: false, root_node_id: null, expires_at: null, created_at: '2026-10-28T00:00:00Z', prefix: 'odt_abcdef' }],
    })
    vi.spyOn(govApi, 'personAccess').mockResolvedValue({
      user: farm,
      groups: null,
      links: null,
      devices: null,
      tokens: null,
      grants: [
        {
          id: 'g1',
          node_id: 'renders',
          principal_type: 'user',
          role: 'editor',
          principal: { id: 'svc', name: 'Render farm', kind: 'service' },
          created_by: { id: 'me', name: 'Harrison' },
          created_at: '2026-10-28T00:00:00Z',
          expires_at: null,
          node: { id: 'renders', name: 'Renders', path: '/Renders' },
          via: 'direct',
          last_access_at: null,
        },
      ],
    } as never)
    const update = vi.spyOn(api, 'adminUpdateService').mockResolvedValue({ ...farm, disabled_at: '2026-10-28T01:00:00Z' })
    wrap(<ServicesTab />)

    expect(await screen.findByText('prod')).toBeTruthy()
    expect(await screen.findByRole('link', { name: 'Renders' })).toBeTruthy()
    expect(screen.getByRole('switch', { name: /API and MCP/ }).getAttribute('aria-checked')).toBe('true')

    fireEvent.click(screen.getByRole('button', { name: 'Turn off' }))
    // The confirm dialog's button.
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Turn off' })).toHaveLength(2))
    fireEvent.click(screen.getAllByRole('button', { name: 'Turn off' }).at(-1)!)
    await waitFor(() => expect(update).toHaveBeenCalledWith('svc', { disabled: true }))
  })

  it('turns on access checks for a service, keeping its other capabilities', async () => {
    vi.spyOn(api, 'adminServices').mockResolvedValue({ items: [farm] })
    vi.spyOn(api, 'adminServiceTokens').mockResolvedValue({ items: [] })
    vi.spyOn(govApi, 'personAccess').mockResolvedValue({ user: farm, groups: null, links: null, devices: null, tokens: null, grants: [] } as never)
    const update = vi.spyOn(api, 'adminUpdateService').mockResolvedValue({ ...farm, capabilities: { ...farm.capabilities, access_check: true } })
    wrap(<ServicesTab />)

    const sw = await screen.findByRole('switch', { name: /Check people’s access/ })
    expect(sw.getAttribute('aria-checked')).toBe('false')
    fireEvent.click(sw)
    await waitFor(() => expect(update).toHaveBeenCalledWith('svc', { capabilities: { ...farm.capabilities, access_check: true } }))
  })
})
