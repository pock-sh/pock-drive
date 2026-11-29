import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ApiError } from '../api/client'
import { notifyApi, type LinkSubscriber, type NotifyCandidate } from '../api/notifications'
import type { Link, Me } from '../api/types'
import { SessionProvider, type Session } from '../lib/session'
import { LinkNotifyPanel } from './LinkNotifyPanel'
import * as toasts from './Toast'

const session = { me: { root_id: 'root', user: { id: 'me', name: 'Harrison', base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} } as unknown as Session
const link = { id: 'l1', node_id: 'f1', mode: 'upload', label: 'Structural' } as Link

function sub(id: string, name: string, over: Partial<LinkSubscriber> = {}): LinkSubscriber {
  return { subscription_id: `s-${id}`, user: { id, name }, email: `${id}@pock.test`, added_by: { id: 'me', name: 'Harrison' }, reason: 'added', created_at: '2026-11-20T00:00:00Z', paused: false, you: false, ...over }
}
const cand = (id: string, name: string, subscribed = false): NotifyCandidate => ({ id, name, email: `${id}@pock.test`, subscribed })

function renderPanel() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={session}>
      <QueryClientProvider client={qc}>
        <LinkNotifyPanel link={link} />
      </QueryClientProvider>
    </SessionProvider>,
  )
}

async function typeAndWait(box: HTMLElement, text: string) {
  fireEvent.change(box, { target: { value: text } })
  // The search waits for typing to pause.
  await act(async () => {
    await new Promise((r) => setTimeout(r, 220))
  })
}

describe('LinkNotifyPanel', () => {
  afterEach(() => vi.restoreAllMocks())

  it('shows your switch and the people told, who added them, and paused ones', async () => {
    vi.spyOn(notifyApi, 'subscribers').mockResolvedValue({
      items: [sub('me', 'Harrison', { you: true }), sub('u2', 'Carl'), sub('u3', 'Sam', { added_by: null, paused: true })],
    })
    renderPanel()
    const people = await screen.findByRole('list', { name: 'Also told about uploads' })
    expect(within(people).getAllByRole('listitem')).toHaveLength(2)
    expect(within(people).getByText('Added by you')).toBeTruthy()
    expect(within(people).getByText(/paused: can’t see the folder now/)).toBeTruthy()
    expect(within(people).getByText('Turned it on themselves')).toBeTruthy()
    await waitFor(() => expect(screen.getByRole('switch', { name: /Notify me when files arrive/ }).getAttribute('aria-checked')).toBe('true'))
  })

  it('adds a person found by name, offering only those not already told', async () => {
    vi.spyOn(notifyApi, 'subscribers').mockResolvedValue({ items: [] })
    const find = vi.spyOn(notifyApi, 'linkCandidates').mockResolvedValue({ items: [cand('u2', 'Carl'), cand('u4', 'Chris', true)] })
    const add = vi.spyOn(notifyApi, 'addSubscriber').mockResolvedValue(sub('u2', 'Carl'))
    const toast = vi.spyOn(toasts, 'toast')
    renderPanel()
    const box = screen.getByRole('combobox', { name: 'Also notify' })
    await typeAndWait(box, 'chr')
    await waitFor(() => expect(find).toHaveBeenCalledWith('l1', 'chr'))
    const options = await screen.findAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['Carlu2@pock.test'])
    fireEvent.keyDown(box, { key: 'Enter' })
    await waitFor(() => expect(add).toHaveBeenCalledWith('l1', 'u2'))
    await waitFor(() => expect(toast).toHaveBeenCalledWith('Carl will be told about uploads through this link.'))
    expect((box as HTMLInputElement).value).toBe('')
  })

  it('removes a person', async () => {
    vi.spyOn(notifyApi, 'subscribers').mockResolvedValue({ items: [sub('u2', 'Carl')] })
    const remove = vi.spyOn(notifyApi, 'removeSubscriber').mockResolvedValue(undefined)
    renderPanel()
    fireEvent.click(await screen.findByRole('button', { name: 'Stop telling Carl' }))
    await waitFor(() => expect(remove).toHaveBeenCalledWith('l1', 'u2'))
  })

  it('says why when the server refuses someone (they can’t see the folder)', async () => {
    vi.spyOn(notifyApi, 'subscribers').mockResolvedValue({ items: [] })
    vi.spyOn(notifyApi, 'linkCandidates').mockResolvedValue({ items: [cand('u5', 'Pat')] })
    vi.spyOn(notifyApi, 'addSubscriber').mockRejectedValue(new ApiError(403, 'forbidden', 'Pat can’t see this folder.'))
    const toast = vi.spyOn(toasts, 'toast')
    renderPanel()
    const box = screen.getByRole('combobox', { name: 'Also notify' })
    await typeAndWait(box, 'pat')
    fireEvent.click(await screen.findByRole('option', { name: /Pat/ }))
    await waitFor(() => expect(toast).toHaveBeenCalledWith(expect.stringContaining('Pat can’t see this folder.'), { tone: 'danger' }))
  })

  it('says when no one who can see the folder matches', async () => {
    vi.spyOn(notifyApi, 'subscribers').mockResolvedValue({ items: [] })
    vi.spyOn(notifyApi, 'linkCandidates').mockResolvedValue({ items: [] })
    renderPanel()
    await typeAndWait(screen.getByRole('combobox', { name: 'Also notify' }), 'zz')
    expect(await screen.findByText('No one who can see this folder matches.')).toBeTruthy()
  })
})
