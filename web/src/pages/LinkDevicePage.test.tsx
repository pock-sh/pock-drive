import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { api, ApiError } from '../api/client'
import type { DeviceLink, User } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { LinkDevicePage } from './LinkDevicePage'

const me: User = {
  id: 'me',
  name: 'Ben',
  email: 'ben@pock.example',
  is_staff: true,
  base_role: 'member',
  capabilities: { public_links: true, upload_links: true, api_access: true, webhooks: false, mount: true, manage_transforms: false },
  last_seen_at: null,
}
const link = (extra: Partial<DeviceLink> = {}): DeviceLink => ({
  user_code: 'BCDF-GHJK',
  client: 'pock-drive-windows',
  machine: 'BEN-PC',
  app_version: '0.1.0',
  ip: '203.0.113.9',
  status: 'pending',
  created_at: new Date().toISOString(),
  expires_at: new Date(Date.now() + 9 * 60_000).toISOString(),
  ...extra,
})

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.pathname + l.search}</output>
}

function renderAt(url: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const session = { me: { user: me, root_id: 'root' }, config: {}, signOut: async () => {} } as unknown as Session
  return render(
    <QueryClientProvider client={qc}>
      <SessionProvider value={session}>
        <MemoryRouter initialEntries={[url]}>
          <Routes>
            <Route path="/link" element={<LinkDevicePage />} />
          </Routes>
          <Where />
        </MemoryRouter>
      </SessionProvider>
    </QueryClientProvider>,
  )
}

afterEach(() => vi.restoreAllMocks())

describe('LinkDevicePage', () => {
  it('asks for a code when there is none, normalising what is typed', async () => {
    const get = vi.spyOn(api, 'deviceLink').mockResolvedValue(link())
    renderAt('/link')
    const go = screen.getByRole('button', { name: 'Continue' }) as HTMLButtonElement
    expect(go.disabled).toBe(true)
    fireEvent.change(screen.getByLabelText('Code'), { target: { value: 'bcdf ghjk' } })
    fireEvent.click(go)
    await waitFor(() => expect(get).toHaveBeenCalledWith('BCDF-GHJK', expect.anything()))
    expect(screen.getByTestId('where').textContent).toBe('/link?code=BCDF-GHJK')
  })

  it('shows the request and approves it read-only', async () => {
    vi.spyOn(api, 'deviceLink').mockResolvedValue(link())
    const approve = vi.spyOn(api, 'approveDeviceLink').mockResolvedValue(link({ status: 'approved' }))
    renderAt('/link?code=bcdfghjk')
    expect(await screen.findByText('BEN-PC')).toBeTruthy()
    expect(screen.getByText('Pock Drive on Windows')).toBeTruthy()
    expect(screen.getByText('203.0.113.9')).toBeTruthy()
    expect(screen.getByText(/^\d:\d\d$/)).toBeTruthy()
    expect(screen.getByRole('note').textContent).toMatch(/Only approve if you started this yourself/)
    fireEvent.click(screen.getByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(approve).toHaveBeenCalledWith('BCDF-GHJK', true))
    expect(await screen.findByText('BEN-PC is linked')).toBeTruthy()
    expect(screen.getByText(/Return to the app/)).toBeTruthy()
  })

  it('denies', async () => {
    vi.spyOn(api, 'deviceLink').mockResolvedValue(link())
    const deny = vi.spyOn(api, 'denyDeviceLink').mockResolvedValue(link({ status: 'denied' }))
    renderAt('/link?code=BCDF-GHJK')
    fireEvent.click(await screen.findByRole('button', { name: 'Deny' }))
    await waitFor(() => expect(deny).toHaveBeenCalledWith('BCDF-GHJK'))
    expect(await screen.findByText('Request denied')).toBeTruthy()
  })

  it.each([
    ['approved', 'BEN-PC is linked'],
    ['claimed', 'BEN-PC is linked'],
    ['denied', 'Request denied'],
    ['expired', 'This code has expired'],
  ] as const)('shows the %s state', async (status, text) => {
    vi.spyOn(api, 'deviceLink').mockResolvedValue(link({ status }))
    renderAt('/link?code=BCDF-GHJK')
    expect(await screen.findByText(text)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
  })

  it('treats a pending code past its expiry as expired', async () => {
    vi.spyOn(api, 'deviceLink').mockResolvedValue(link({ expires_at: new Date(Date.now() - 1000).toISOString() }))
    renderAt('/link?code=BCDF-GHJK')
    expect(await screen.findByText('This code has expired')).toBeTruthy()
  })

  it('handles a bad code (404) and lets you type another', async () => {
    vi.spyOn(api, 'deviceLink').mockRejectedValue(new ApiError(404, 'not_found', 'that code isn’t valid'))
    renderAt('/link?code=ZZZZ-ZZZZ')
    expect(await screen.findByText('That code isn’t valid')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Enter the code again' }))
    expect(screen.getByLabelText('Code')).toBeTruthy()
    expect(screen.getByTestId('where').textContent).toBe('/link')
  })

  it('shows the server’s reason on 403', async () => {
    vi.spyOn(api, 'deviceLink').mockRejectedValue(new ApiError(403, 'forbidden', "the drive app isn't enabled for you; ask an admin"))
    renderAt('/link?code=BCDF-GHJK')
    expect(await screen.findByText("The drive app isn't enabled for you; ask an admin.")).toBeTruthy()
  })

  it('shows expiry when approving races the clock (410)', async () => {
    vi.spyOn(api, 'deviceLink').mockResolvedValue(link())
    vi.spyOn(api, 'approveDeviceLink').mockRejectedValue(new ApiError(410, 'link_expired', 'that code has expired or was already used; start again in the app'))
    renderAt('/link?code=BCDF-GHJK')
    fireEvent.click(await screen.findByRole('button', { name: 'Approve' }))
    expect(await screen.findByText('This code has expired')).toBeTruthy()
  })
})
