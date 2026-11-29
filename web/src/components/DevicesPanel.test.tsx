import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { api } from '../api/client'
import type { Device } from '../api/types'
import { DevicesPanel } from './DevicesPanel'

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString()
const dev = (id: string, machine: string, extra: Partial<Device> = {}): Device => ({
  id,
  client: 'pock-drive-windows',
  machine,
  app_version: '0.1.0',
  read_only: false,
  state: 'mounted',
  mount_path: 'D:\\',
  error_code: '',
  last_heartbeat_at: ago(1),
  created_at: ago(600),
  ...extra,
})

function renderPanel(scope: 'mine' | 'admin') {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <DevicesPanel scope={scope} />
    </QueryClientProvider>,
  )
}

afterEach(() => vi.restoreAllMocks())

describe('DevicesPanel', () => {
  it('lists my devices and unlinks after confirming', async () => {
    vi.spyOn(api, 'devices').mockResolvedValue({ items: [dev('d1', 'BEN-PC', { read_only: true })] })
    const del = vi.spyOn(api, 'unlinkDevice').mockResolvedValue(undefined)
    renderPanel('mine')
    expect(await screen.findByText('BEN-PC')).toBeTruthy()
    expect(screen.getByText('Online')).toBeTruthy()
    expect(screen.getByText('Read only')).toBeTruthy()
    expect(screen.queryByRole('columnheader', { name: 'Person' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Unlink' }))
    expect(del).not.toHaveBeenCalled()
    const dialog = screen.getByRole('dialog')
    expect(within(dialog).getByText('Unlink BEN-PC?')).toBeTruthy()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Unlink' }))
    await waitFor(() => expect(del).toHaveBeenCalledWith('d1'))
  })

  it('shows admins who, offline devices, error codes and unlinked devices', async () => {
    vi.spyOn(api, 'adminDevices').mockResolvedValue({
      items: [
        dev('a', 'CAD-01', { user: { id: 'u1', name: 'Ada' }, last_heartbeat_at: ago(15) }),
        dev('b', 'CAD-02', { user: { id: 'u2', name: 'Cy' }, state: 'error', error_code: 'dokan_mount_failed' }),
        dev('c', 'OLD-PC', { user: { id: 'u3', name: 'Di' }, state: 'revoked', revoked_at: ago(60) }),
      ],
    })
    renderPanel('admin')
    expect(await screen.findByText('Ada')).toBeTruthy()
    expect(screen.getByRole('columnheader', { name: 'Person' })).toBeTruthy()
    const row = (m: string) => within(screen.getByText(m).closest('tr')!)
    expect(row('CAD-01').getByText('Offline')).toBeTruthy()
    expect(row('CAD-02').getByText('Error')).toBeTruthy()
    expect(row('CAD-02').getByText('dokan_mount_failed')).toBeTruthy()
    expect(row('OLD-PC').getByText('Unlinked')).toBeTruthy()
    expect(row('OLD-PC').queryByRole('button', { name: 'Unlink' })).toBeNull()
    expect(row('CAD-01').getByRole('button', { name: 'Unlink' })).toBeTruthy()
  })
})
