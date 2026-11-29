import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import { api } from '../api/client'
import { alertWorthy, groupByDay, notifyApi, type Notification } from '../api/notifications'
import type { Config, Me } from '../api/types'
import { announceOpen } from '../lib/popovers'
import { SessionProvider, type Session } from '../lib/session'
import { announcement, NotificationBell } from './NotificationBell'
import { dismissAll, Toaster } from './Toast'

const config = (on: boolean): Config => ({ auth_mode: 'dev', public_base_url: '', embedder: false, ...(on ? { notifications: true } : {}) })

function note(id: string, over: Partial<Notification> = {}): Notification {
  return {
    id,
    kind: 'link.upload',
    stage: 'open',
    text: 'Sam (via ‘Structural’) is uploading to Avengers Tower',
    segments: [
      { t: 'actor', v: 'Sam (via ‘Structural’)' },
      { t: 'text', v: ' is uploading to ' },
      { t: 'subject', v: 'Avengers Tower' },
    ],
    body: '3 files so far',
    href: `/uploads/s-${id}`,
    item_count: 3,
    new_since_read: 0,
    items: [{ id: 'f1', name: 'plan.pdf', kind: 'file', size: 2048, parent_id: 'folder' }],
    reason: 'link_creator',
    why: 'You made this upload link.',
    subscription_id: 'sub-1',
    first_at: new Date().toISOString(),
    last_at: new Date().toISOString(),
    seen: false,
    read: false,
    done: false,
    ...over,
  }
}

const sessionFor = (id: string) => ({ me: { root_id: 'root', user: { id, name: id, base_role: 'member' } } as unknown as Me, config: {}, signOut: async () => {} }) as unknown as Session

function renderBell(userId = 'u1') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <SessionProvider value={sessionFor(userId)}>
      <QueryClientProvider client={qc}>
        <MemoryRouter>
          <NotificationBell />
        </MemoryRouter>
      </QueryClientProvider>
    </SessionProvider>,
  )
}

describe('NotificationBell', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    localStorage.clear()
  })

  it('desktop alerts are one person’s choice: kept under their id, off for the next person', async () => {
    vi.stubGlobal('Notification', Object.assign(function () {}, { permission: 'granted', requestPermission: async () => 'granted' }))
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(notifyApi, 'count').mockResolvedValue({ unseen: 0, unread: 0 })
    vi.spyOn(notifyApi, 'list').mockResolvedValue({ items: [], unseen: 0, unread: 0 })
    const first = renderBell('ada')
    fireEvent.click(await screen.findByRole('button', { name: 'Notifications' }))
    const on = await screen.findByRole('switch', { name: /Desktop alerts/ })
    expect(on.getAttribute('aria-checked')).toBe('false')
    fireEvent.click(on)
    await waitFor(() => expect(localStorage.getItem('drive.notifications.desktop.ada')).toBe('1'))
    expect(localStorage.getItem('drive.notifications.desktop')).toBeNull()
    first.unmount()

    renderBell('bea')
    fireEvent.click(await screen.findByRole('button', { name: 'Notifications' }))
    expect((await screen.findByRole('switch', { name: /Desktop alerts/ })).getAttribute('aria-checked')).toBe('false')
  })

  it('renders nothing while notifications are off', async () => {
    const cfg = vi.spyOn(api, 'config').mockResolvedValue(config(false))
    const count = vi.spyOn(notifyApi, 'count')
    const { container } = renderBell()
    await waitFor(() => expect(cfg).toHaveBeenCalled())
    expect(container.querySelector('.notif')).toBeNull()
    expect(count).not.toHaveBeenCalled()
  })

  it('shows the unseen count, opens the panel, clears the badge and lists rows as text', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(notifyApi, 'count').mockResolvedValue({ unseen: 2, unread: 2 })
    const seen = vi.spyOn(notifyApi, 'seen').mockResolvedValue({ unseen: 0 })
    vi.spyOn(notifyApi, 'list').mockResolvedValue({
      items: [note('a'), note('b', { kind: 'share.received', text: 'Carl shared <b>X</b> with you', segments: undefined, subscription_id: null, read: true })],
      unseen: 0,
      unread: 1,
    })
    renderBell()
    const bell = await screen.findByRole('button', { name: 'Notifications, 2 new' })
    expect(bell.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(bell)
    const panel = await screen.findByRole('dialog', { name: 'Notifications' })
    await waitFor(() => expect(seen).toHaveBeenCalled())
    expect(bell.getAttribute('aria-expanded')).toBe('true')
    // Text, never HTML: a name with markup shows its characters.
    expect(await within(panel).findByText('Carl shared <b>X</b> with you')).toBeTruthy()
    expect(within(panel).getByText('Avengers Tower').tagName).toBe('STRONG')
    expect(within(panel).getByText('Today')).toBeTruthy()
    expect(within(panel).getAllByRole('link', { name: /plan\.pdf/ })[0]!.getAttribute('href')).toBe('/f/folder?sel=f1')
    // Only the row from a subscription has Stop.
    expect(within(panel).getAllByRole('button', { name: 'Stop these notifications' })).toHaveLength(1)
  })

  it('marks read, moves to done, and closes with Escape back to the bell', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(notifyApi, 'count').mockResolvedValue({ unseen: 0, unread: 1 })
    vi.spyOn(notifyApi, 'list').mockResolvedValue({ items: [note('a')], unseen: 0, unread: 1 })
    const patch = vi.spyOn(notifyApi, 'patch').mockImplementation(async (id, p) => note(id, { read: !!p.read, done: !!p.done }))
    const readAll = vi.spyOn(notifyApi, 'readAll').mockResolvedValue({ unread: 0 })
    renderBell()
    const bell = await screen.findByRole('button', { name: 'Notifications' })
    fireEvent.click(bell)
    const panel = await screen.findByRole('dialog', { name: 'Notifications' })
    fireEvent.click(await within(panel).findByRole('button', { name: 'Mark read' }))
    await waitFor(() => expect(patch).toHaveBeenCalledWith('a', { read: true }))
    fireEvent.click(within(panel).getByRole('button', { name: 'Done' }))
    await waitFor(() => expect(patch).toHaveBeenCalledWith('a', { done: true }))
    fireEvent.click(within(panel).getByRole('button', { name: /Mark all read/ }))
    await waitFor(() => expect(readAll).toHaveBeenCalled())
    fireEvent.keyDown(panel, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).toBeNull())
    expect(document.activeElement).toBe(bell)
  })

  it('opens with N, and j/e work from the keyboard', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(notifyApi, 'count').mockResolvedValue({ unseen: 0, unread: 1 })
    vi.spyOn(notifyApi, 'list').mockResolvedValue({ items: [note('a')], unseen: 0, unread: 1 })
    const patch = vi.spyOn(notifyApi, 'patch').mockImplementation(async (id) => note(id, { done: true }))
    renderBell()
    await screen.findByRole('button', { name: 'Notifications' })
    fireEvent.keyDown(window, { key: 'n' })
    const panel = await screen.findByRole('dialog', { name: 'Notifications' })
    await within(panel).findByText('Avengers Tower')
    fireEvent.keyDown(panel, { key: 'j' })
    expect(document.activeElement?.getAttribute('data-notif-row')).toBe('a')
    fireEvent.keyDown(document.activeElement!, { key: 'e' })
    await waitFor(() => expect(patch).toHaveBeenCalledWith('a', { done: true }))
  })

  it('keeps keyboard focus in the panel when a row goes: the next, else the one before, else the panel', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(notifyApi, 'count').mockResolvedValue({ unseen: 0, unread: 3 })
    let rows = [note('a'), note('b'), note('c')]
    vi.spyOn(notifyApi, 'list').mockImplementation(async () => ({ items: rows, unseen: 0, unread: rows.length }))
    vi.spyOn(notifyApi, 'patch').mockImplementation(async (id) => {
      rows = rows.filter((r) => r.id !== id)
      return note(id, { done: true })
    })
    const bell = (renderBell(), await screen.findByRole('button', { name: 'Notifications' }))
    fireEvent.keyDown(window, { key: 'n' })
    const panel = await screen.findByRole('dialog', { name: 'Notifications' })
    await within(panel).findAllByText('Avengers Tower')
    const focused = () => document.activeElement?.getAttribute('data-notif-row')
    // Done on the middle row: the row now in its place (the next one).
    fireEvent.keyDown(panel, { key: 'j' })
    fireEvent.keyDown(document.activeElement!, { key: 'j' })
    expect(focused()).toBe('b')
    fireEvent.keyDown(document.activeElement!, { key: 'e' })
    await waitFor(() => expect(focused()).toBe('c'))
    // Done on the last row: the one before it.
    fireEvent.keyDown(document.activeElement!, { key: 'e' })
    await waitFor(() => expect(focused()).toBe('a'))
    // Done on the only row: the panel itself, where J, K and Escape still work.
    fireEvent.keyDown(document.activeElement!, { key: 'e' })
    await waitFor(() => expect(document.activeElement).toBe(panel))
    await within(panel).findByText('Nothing new')
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).toBeNull())
    expect(document.activeElement).toBe(bell)
  })

  it('Stop is always shown and named, and can be undone', async () => {
    act(() => dismissAll())
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(notifyApi, 'count').mockResolvedValue({ unseen: 0, unread: 1 })
    vi.spyOn(notifyApi, 'list').mockResolvedValue({ items: [note('a', { kind: 'link.added', link: { id: 'link-1', label: 'Structural' } })], unseen: 0, unread: 1 })
    const stop = vi.spyOn(notifyApi, 'stop').mockResolvedValue(undefined)
    const restore = vi.spyOn(notifyApi, 'restore').mockResolvedValue(undefined)
    render(<Toaster />)
    renderBell()
    fireEvent.click(await screen.findByRole('button', { name: 'Notifications' }))
    const panel = await screen.findByRole('dialog', { name: 'Notifications' })
    const button = await within(panel).findByRole('button', { name: 'Stop these notifications' })
    expect(button.textContent).toBe('Stop')
    expect(button.closest('.notif-actions')).toBeNull() // not in the hover-only actions
    fireEvent.click(button)
    await waitFor(() => expect(stop).toHaveBeenCalledWith('sub-1'))
    fireEvent.click(await screen.findByRole('button', { name: 'Undo' }))
    // Back as it was, even for someone who was added by a manager.
    await waitFor(() => expect(restore).toHaveBeenCalledWith('sub-1'))
    expect(await screen.findByText('You’ll be told about this link’s uploads again.')).toBeTruthy()
    act(() => dismissAll())
  })

  it('N from inside the panel closes it and puts focus back on the bell', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(notifyApi, 'count').mockResolvedValue({ unseen: 0, unread: 0 })
    vi.spyOn(notifyApi, 'list').mockResolvedValue({ items: [], unseen: 0, unread: 0 })
    renderBell()
    const bell = await screen.findByRole('button', { name: 'Notifications' })
    fireEvent.keyDown(window, { key: 'n' })
    const panel = await screen.findByRole('dialog', { name: 'Notifications' })
    expect(document.activeElement).toBe(panel)
    fireEvent.keyDown(panel, { key: 'n' })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).toBeNull())
    expect(document.activeElement).toBe(bell)
  })

  it('one top-bar popover at a time: the bell says it opened, and closes when the search opens', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(notifyApi, 'count').mockResolvedValue({ unseen: 0, unread: 0 })
    vi.spyOn(notifyApi, 'list').mockResolvedValue({ items: [], unseen: 0, unread: 0 })
    const heard: string[] = []
    const on = (e: Event) => heard.push((e as CustomEvent<string>).detail)
    window.addEventListener('drive:popover-open', on)
    renderBell()
    fireEvent.click(await screen.findByRole('button', { name: 'Notifications' }))
    await screen.findByRole('dialog', { name: 'Notifications' })
    expect(heard).toEqual(['bell'])
    act(() => announceOpen('search'))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).toBeNull())
    window.removeEventListener('drive:popover-open', on)
  })

  it('closes when focus moves on to something else on the page (Tab, or `/` to the search box)', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(notifyApi, 'count').mockResolvedValue({ unseen: 0, unread: 0 })
    vi.spyOn(notifyApi, 'list').mockResolvedValue({ items: [note('a')], unseen: 0, unread: 0 })
    renderBell()
    fireEvent.click(await screen.findByRole('button', { name: 'Notifications' }))
    const panel = await screen.findByRole('dialog', { name: 'Notifications' })
    const inside = await within(panel).findByRole('button', { name: 'Done' })
    // Moving within the panel, or the window losing focus, keeps it open.
    fireEvent.blur(panel, { relatedTarget: inside })
    fireEvent.blur(panel, { relatedTarget: null })
    expect(screen.getByRole('dialog', { name: 'Notifications' })).toBeTruthy()
    const elsewhere = document.createElement('input')
    document.body.append(elsewhere)
    fireEvent.blur(panel, { relatedTarget: elsewhere })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Notifications' })).toBeNull())
    elsewhere.remove()
  })

  it('a failed “seen” leaves the badge and the panel as they are (no unhandled error)', async () => {
    vi.spyOn(api, 'config').mockResolvedValue(config(true))
    vi.spyOn(notifyApi, 'count').mockResolvedValue({ unseen: 3, unread: 3 })
    const seen = vi.spyOn(notifyApi, 'seen').mockRejectedValue(new Error('offline'))
    vi.spyOn(notifyApi, 'list').mockResolvedValue({ items: [], unseen: 3, unread: 3 })
    renderBell()
    fireEvent.click(await screen.findByRole('button', { name: 'Notifications, 3 new' }))
    await waitFor(() => expect(seen).toHaveBeenCalled())
    await new Promise((r) => setTimeout(r, 0))
    expect(screen.getByRole('button', { name: 'Notifications, 3 new' })).toBeTruthy()
    expect(screen.getByRole('dialog', { name: 'Notifications' })).toBeTruthy()
  })
})

describe('notification helpers', () => {
  it('announces the count as the badge shows it: the drive counts to 100, so 100 is “more than 99”', () => {
    expect(announcement(0, 1)).toBe('1 new notification')
    expect(announcement(3, 8)).toBe('5 new notifications')
    expect(announcement(5, 99)).toBe('94 new notifications')
    expect(announcement(5, 100)).toBe('More than 99 new notifications')
  })

  it('groups by day of last activity', () => {
    const now = new Date('2026-11-23T12:00:00')
    const groups = groupByDay(
      [note('a', { last_at: '2026-11-23T09:00:00' }), note('b', { last_at: '2026-11-22T09:00:00' }), note('c', { last_at: '2026-11-01T09:00:00' })],
      now,
    )
    expect(groups.map((g) => g.label)).toEqual(['Today', 'Yesterday', 'Earlier'])
  })

  it('alerts on a new row, a finished batch or a row back after reading; not on a growing one', () => {
    const open = note('a')
    expect(alertWorthy(undefined, open)).toBe(true)
    expect(alertWorthy(open, { ...open, item_count: 4 })).toBe(false)
    expect(alertWorthy(open, { ...open, stage: 'finished' })).toBe(true)
    expect(alertWorthy({ ...open, read: true }, open)).toBe(true)
    expect(alertWorthy(undefined, { ...open, seen: true })).toBe(false)
  })
})
