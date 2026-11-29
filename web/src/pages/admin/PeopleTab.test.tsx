import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { api, ApiError } from '../../api/client'
import type { AccessList, User } from '../../api/types'
import { SessionProvider, type Session } from '../../lib/session'
import { InviteDialog, PeopleTab, RemoveAccessDialog } from './PeopleTab'

const caps = { public_links: false, upload_links: false, api_access: false, webhooks: false, mount: false, manage_transforms: false }
const mk = (id: string, name: string, email: string, extra: Partial<User> = {}): User => ({
  id,
  name,
  email,
  is_staff: true,
  base_role: 'member',
  capabilities: caps,
  last_seen_at: null,
  ...extra,
})
const me = mk('me', 'Harrison', 'harrison@pock.example', { base_role: 'admin' })
const users: User[] = [
  me,
  mk('boss', 'Other Admin', 'boss@pock.example', { base_role: 'admin' }),
  mk('ada', 'Ada Lovelace', 'ada@pock.example'),
  mk('gone', 'Gone Guest', 'gone@client.com', { base_role: 'guest', is_staff: false, disabled_at: '2026-10-01T00:00:00Z' }),
]
const access: AccessList = {
  central: true,
  manage_url: 'https://app.pock.example/admin/service-access',
  items: [
    { email: 'ada@pock.example', name: 'Ada Lovelace', role: 'member', permissions: ['drive.staff'], enabled: true, expires_at: '2099-03-01T00:00:00Z', updated_at: null },
    { email: 'new@client.com', name: 'New Client', role: 'guest', permissions: ['drive.access'], enabled: true, expires_at: null, updated_at: null },
  ],
}

function wrap(children: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const session = { me: { user: me, root_id: 'root' }, config: {}, signOut: async () => {} } as unknown as Session
  return render(
    <QueryClientProvider client={qc}>
      <SessionProvider value={session}>
        <MemoryRouter>{children}</MemoryRouter>
      </SessionProvider>
    </QueryClientProvider>,
  )
}

afterEach(() => vi.restoreAllMocks())

describe('PeopleTab', () => {
  it('sends the whole capability set when one is ticked', async () => {
    const ada = mk('ada', 'Ada Lovelace', 'ada@pock.example', { capabilities: { ...caps, public_links: true, api_access: true } })
    vi.spyOn(api, 'adminUsers').mockResolvedValue({ items: [me, ada], next_cursor: null })
    vi.spyOn(api, 'adminAccess').mockResolvedValue(access)
    const update = vi.spyOn(api, 'adminUpdateUser').mockResolvedValue({ ...ada, capabilities: { ...ada.capabilities, mount: true } })
    wrap(<PeopleTab />)

    fireEvent.click(await screen.findByLabelText('Mount for Ada Lovelace'))
    await waitFor(() => expect(update).toHaveBeenCalled())
    expect(update).toHaveBeenCalledWith('ada', { capabilities: { ...ada.capabilities, mount: true } })
  })

  it('merges drive people with Pock grants and offers the right actions', async () => {
    vi.spyOn(api, 'adminUsers').mockResolvedValue({ items: users, next_cursor: null })
    vi.spyOn(api, 'adminAccess').mockResolvedValue(access)
    wrap(<PeopleTab />)

    expect(await screen.findByText('Invited, not signed in yet')).toBeTruthy()
    expect(screen.getByText(/Manage local drive accounts/)).toBeTruthy()
    expect(screen.getAllByRole('link', { name: 'Open service access' })[0]!.getAttribute('href')).toBe(access.manage_url)

    const row = (name: string) => screen.getByText(name).closest('tr')!
    // Ada: Guest/Member picker only, end date, remove.
    const ada = within(row('Ada Lovelace'))
    const select = ada.getByLabelText('Role for Ada Lovelace') as HTMLSelectElement
    expect([...select.options].map((o) => o.value)).toEqual(['guest', 'member'])
    expect(ada.getByText(/^Until /)).toBeTruthy()
    expect(ada.getByRole('button', { name: 'Remove access' })).toBeTruthy()
    // Admins and yourself: no role picker.
    expect(within(row('Other Admin')).queryByRole('combobox')).toBeNull()
    expect(within(row('Harrison')).queryByRole('combobox')).toBeNull()
    expect(within(row('Harrison')).queryByRole('button', { name: 'Remove access' })).toBeNull()
    // Removed person.
    const gone = within(row('Gone Guest'))
    expect(gone.getByText('Removed')).toBeTruthy()
    expect(gone.getByRole('button', { name: 'Invite again' })).toBeTruthy()
    // Invited, never signed in.
    expect(within(row('New Client')).getByText('Set once they sign in')).toBeTruthy()
  })

  it('changes a role Guest↔Member', async () => {
    vi.spyOn(api, 'adminUsers').mockResolvedValue({ items: users, next_cursor: null })
    vi.spyOn(api, 'adminAccess').mockResolvedValue(access)
    const patch = vi.spyOn(api, 'adminUpdateUser').mockResolvedValue({ ...users[2]!, base_role: 'guest' })
    wrap(<PeopleTab />)
    fireEvent.change(await screen.findByLabelText('Role for Ada Lovelace'), { target: { value: 'guest' } })
    await waitFor(() => expect(patch).toHaveBeenCalledWith('ada', { base_role: 'guest' }))
  })

  it('works in dev mode without central access', async () => {
    vi.spyOn(api, 'adminUsers').mockResolvedValue({ items: users, next_cursor: null })
    vi.spyOn(api, 'adminAccess').mockResolvedValue({ central: false, manage_url: access.manage_url, items: [] })
    wrap(<PeopleTab />)
    expect(await screen.findByText('Ada Lovelace')).toBeTruthy()
    expect(screen.queryByText(/Manage local drive accounts/)).toBeNull()
    expect(screen.queryByText('New Client')).toBeNull()
    expect(screen.queryByRole('columnheader', { name: 'Access' })).toBeNull()
  })
})

describe('InviteDialog', () => {
  it('offers Guest and Member only, needs a reason, and sends the invite', async () => {
    const invite = vi.spyOn(api, 'adminInvite').mockResolvedValue(mk('n', 'Nia', 'nia@client.com', { base_role: 'guest' }))
    const onClose = vi.fn()
    wrap(<InviteDialog central manageUrl={access.manage_url} onClose={onClose} />)
    expect(screen.getAllByRole('radio').map((r) => (r as HTMLInputElement).value)).toEqual(['guest', 'member'])
    expect(screen.getByText(/drive-api admin/)).toBeTruthy()

    fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'nia@client.com' } })
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Nia' } })
    const send = screen.getByRole('button', { name: 'Send invite' }) as HTMLButtonElement
    expect(send.disabled).toBe(true)
    fireEvent.change(screen.getByLabelText('Reason'), { target: { value: 'Engineer for 435 Bourke' } })
    fireEvent.change(screen.getByLabelText('Access ends'), { target: { value: '2027-01-31' } })
    expect(send.disabled).toBe(false)
    fireEvent.click(send)
    await waitFor(() => expect(invite).toHaveBeenCalled())
    expect(invite.mock.calls[0]![0]).toMatchObject({ email: 'nia@client.com', name: 'Nia', base_role: 'guest', reason: 'Engineer for 435 Bourke' })
    expect(invite.mock.calls[0]![0].expires_at).toMatch(/^2027-0[12]-/)
    await waitFor(() => expect(onClose).toHaveBeenCalled())
  })

  it('shows the server’s message verbatim', async () => {
    vi.spyOn(api, 'adminInvite').mockRejectedValue(new ApiError(422, 'invalid', 'people outside the organisation can only be guests'))
    wrap(<InviteDialog seed={{ email: 'x@client.com', name: 'X' }} central manageUrl={access.manage_url} onClose={() => {}} />)
    fireEvent.click(screen.getByRole('radio', { name: /Member/ }))
    fireEvent.change(screen.getByLabelText('Reason'), { target: { value: 'Because' } })
    fireEvent.click(screen.getByRole('button', { name: 'Send invite' }))
    expect(await screen.findByText('people outside the organisation can only be guests')).toBeTruthy()
  })
})

describe('RemoveAccessDialog', () => {
  it('requires a reason, then revokes', async () => {
    const revoke = vi.spyOn(api, 'adminRevokeUser').mockResolvedValue({ ...users[2]!, disabled_at: '2026-10-26T00:00:00Z' })
    const onClose = vi.fn()
    wrap(<RemoveAccessDialog user={users[2]!} central onClose={onClose} />)
    const confirm = screen.getByRole('button', { name: 'Remove access' }) as HTMLButtonElement
    expect(confirm.disabled).toBe(true)
    fireEvent.change(screen.getByLabelText('Reason'), { target: { value: 'Contract ended' } })
    fireEvent.click(confirm)
    await waitFor(() => expect(revoke).toHaveBeenCalledWith('ada', 'Contract ended'))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
  })

  it('shows a central refusal verbatim', async () => {
    vi.spyOn(api, 'adminRevokeUser').mockRejectedValue(new ApiError(503, 'access_unavailable', 'central access control is unavailable. Try again shortly.'))
    wrap(<RemoveAccessDialog user={users[2]!} central onClose={() => {}} />)
    fireEvent.change(screen.getByLabelText('Reason'), { target: { value: 'Contract ended' } })
    fireEvent.click(screen.getByRole('button', { name: 'Remove access' }))
    expect(await screen.findByText('central access control is unavailable. Try again shortly.')).toBeTruthy()
  })
})
