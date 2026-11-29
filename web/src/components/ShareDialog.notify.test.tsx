import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api } from '../api/client'
import { notifyApi } from '../api/notifications'
import type { Access, Config, DriveNode, Link, Me } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { ShareDialog } from './ShareDialog'

// The share dialog's additions for upload links: "Who is it for?", "Notify
// me" when making one, and the bell on each upload link that opens who is told.

const me = {
  root_id: 'root',
  user: { id: 'me', name: 'Harrison', base_role: 'member', capabilities: { public_links: true, upload_links: true, api_access: false, webhooks: false, mount: false, manage_transforms: false } },
} as unknown as Me
const session = { me, config: {}, signOut: async () => {} } as unknown as Session
const folder = { id: 'f1', name: 'Avengers Tower', kind: 'folder', can: { manage: true, share: true }, sealed: false, restricted: false } as unknown as DriveNode
const access: Access = { effective_role: 'manager', restricted: false, direct: [], inherited: [] }
const config = (on: boolean): Config => ({ auth_mode: 'dev', public_base_url: '', embedder: false, ...(on ? { notifications: true } : {}) })

function upload(over: Partial<Link> = {}): Link {
  return {
    id: 'l1',
    node_id: 'f1',
    mode: 'upload',
    url: 'https://drive.test/s/abc',
    has_password: false,
    expires_at: null,
    max_uses: null,
    uses: 0,
    created_by: { id: 'me', name: 'Harrison' },
    created_at: '2026-11-20T00:00:00Z',
    revoked_at: null,
    slug: null,
    label: 'Structural',
    notify_me: true,
    ...over,
  } as Link
}

function renderDialog() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <ShareDialog node={folder} onClose={() => {}} />
        </MemoryRouter>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

describe('ShareDialog: upload link notifications', () => {
  afterEach(() => vi.restoreAllMocks())

  it('shows the link’s label, and its bell opens who is told about uploads', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(api, 'access').mockResolvedValue(access)
    vi.spyOn(api, 'links').mockResolvedValue({ items: [upload(), upload({ id: 'l2', mode: 'view', label: null, notify_me: undefined })] })
    vi.spyOn(notifyApi, 'subscribers').mockResolvedValue({ items: [] })
    renderDialog()
    expect(await screen.findByText('Structural')).toBeTruthy()
    // Only the upload link has a bell.
    const bells = await screen.findAllByRole('button', { name: /Notifications for this link/ })
    expect(bells).toHaveLength(1)
    expect(bells[0]!.getAttribute('aria-label')).toBe('Notifications for this link (you’re told)')
    fireEvent.click(bells[0]!)
    expect(await screen.findByRole('combobox', { name: 'Also notify' })).toBeTruthy()
    fireEvent.click(bells[0]!)
    await waitFor(() => expect(screen.queryByRole('combobox', { name: 'Also notify' })).toBeNull())
  })

  it('a new upload link carries who it is for and “notify me”, then offers to add people', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(api, 'access').mockResolvedValue(access)
    vi.spyOn(api, 'links').mockResolvedValue({ items: [] })
    vi.spyOn(notifyApi, 'subscribers').mockResolvedValue({ items: [] })
    const create = vi.spyOn(api, 'createLink').mockResolvedValue(upload({ id: 'l3' }))
    renderDialog()
    fireEvent.click(await screen.findByRole('button', { name: 'Create link' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Upload only' }))
    fireEvent.change(screen.getByLabelText(/Who is it for/), { target: { value: '  Structural  ' } })
    const notifyMe = await screen.findByRole('switch', { name: /Notify me when files arrive/ })
    expect(notifyMe.getAttribute('aria-checked')).toBe('true')
    fireEvent.submit(notifyMe.closest('form')!)
    await waitFor(() => expect(create).toHaveBeenCalled())
    expect(create.mock.calls[0]![1]).toMatchObject({ mode: 'upload', label: 'Structural', notify_me: true })
    const created = (await screen.findByText('Link created and copied.')).closest('.link-created') as HTMLElement
    expect(within(created).getByRole('combobox', { name: 'Also notify' })).toBeTruthy()
  })

  it('with notifications off: no bell, no switch, and notify_me isn’t sent', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(false))
    vi.spyOn(api, 'access').mockResolvedValue(access)
    vi.spyOn(api, 'links').mockResolvedValue({ items: [upload()] })
    const create = vi.spyOn(api, 'createLink').mockResolvedValue(upload({ id: 'l3' }))
    renderDialog()
    expect(await screen.findByText('Structural')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Notifications for this link/ })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Create link' }))
    fireEvent.click(screen.getByRole('radio', { name: 'Upload only' }))
    expect(screen.queryByRole('switch', { name: /Notify me when files arrive/ })).toBeNull()
    fireEvent.submit(screen.getByLabelText(/Who is it for/).closest('form')!)
    await waitFor(() => expect(create).toHaveBeenCalled())
    expect(create.mock.calls[0]![1].notify_me).toBeUndefined()
    // End once the dialog has settled, not with the mutation still landing.
    expect(await screen.findByText('Link created and copied.')).toBeTruthy()
  })
})
