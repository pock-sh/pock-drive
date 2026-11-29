import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { api } from '../api/client'
import type { ApiToken, CreatedToken, User } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { ConnectPage } from './ConnectPage'

const user = (caps: Partial<User['capabilities']> = {}): User => ({
  id: 'me',
  name: 'Ben',
  email: 'ben@pock.example',
  is_staff: true,
  base_role: 'member',
  capabilities: { public_links: true, upload_links: true, api_access: true, webhooks: false, mount: true, manage_transforms: false, ...caps },
  last_seen_at: null,
})
const created = (extra: Partial<CreatedToken> = {}): CreatedToken => ({
  id: 't1',
  name: 'AI assistant',
  read_only: true,
  root_node_id: null,
  expires_at: null,
  created_at: '2026-10-27T03:00:00Z',
  last_used_at: null,
  token: 'odt_secret123',
  ...extra,
})

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.pathname + l.search}</output>
}

function renderAt(url: string, me = user()) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const session = { me: { user: me, root_id: 'root' }, config: {}, signOut: async () => {} } as unknown as Session
  return render(
    <QueryClientProvider client={qc}>
      <SessionProvider value={session}>
        <MemoryRouter initialEntries={[url]}>
          <Routes>
            <Route path="/connect" element={<ConnectPage />} />
          </Routes>
          <Where />
        </MemoryRouter>
      </SessionProvider>
    </QueryClientProvider>,
  )
}

afterEach(() => vi.restoreAllMocks())

describe('ConnectPage', () => {
  it('offers each kind of connection, and says why one is unavailable', () => {
    renderAt('/connect', user({ mount: false }))
    const mac = screen.getByRole('button', { name: /^Mac/ }) as HTMLButtonElement
    expect(mac.disabled).toBe(true)
    expect(mac.textContent).toContain('turn on Mount')
    const ai = screen.getByRole('button', { name: /AI assistant/ }) as HTMLButtonElement
    expect(ai.disabled).toBe(false)
    fireEvent.click(ai)
    expect(screen.getByTestId('where').textContent).toBe('/connect?for=mcp')
    expect((screen.getByLabelText('Name') as HTMLInputElement).value).toBe('AI assistant')
  })

  it('makes a read-only key for an assistant and shows the config with it', async () => {
    const create = vi.spyOn(api, 'createToken').mockResolvedValue(created())
    vi.spyOn(api, 'tokens').mockResolvedValue({ items: [created({ last_used_at: null }) as ApiToken] })
    renderAt('/connect?for=mcp')
    fireEvent.click(screen.getByRole('button', { name: 'Create key' }))
    await waitFor(() => expect(create).toHaveBeenCalledWith(expect.objectContaining({ name: 'AI assistant', read_only: true })))
    expect(await screen.findByText(/claude mcp add --transport http pock-drive .*\/mcp --header "Authorization: Bearer odt_secret123"/)).toBeTruthy()
    expect(await screen.findByText('Waiting for your assistant to use the drive…')).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: 'Cursor' }))
    expect(screen.getByText(/"Authorization": "Bearer odt_secret123"/)).toBeTruthy()
  })

  it('gives Windows a read-write key and the drive address, and sees it connect', async () => {
    const create = vi.spyOn(api, 'createToken').mockResolvedValue(created({ name: 'Windows (File Explorer)', read_only: false }))
    vi.spyOn(api, 'tokens').mockResolvedValue({ items: [created({ last_used_at: '2026-10-27T03:01:00Z' }) as ApiToken] })
    renderAt('/connect?for=windows')
    fireEvent.click(screen.getByRole('button', { name: 'Create key' }))
    await waitFor(() => expect(create).toHaveBeenCalledWith(expect.objectContaining({ name: 'Windows (File Explorer)', read_only: false })))
    expect(await screen.findByText(/\/dav$/)).toBeTruthy()
    expect(await screen.findByText('Connected')).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: 'Command line' }))
    expect(screen.getByText(/net use W: .*\/dav \/user:pock "odt_secret123" \/persistent:yes/)).toBeTruthy()
  })


})
