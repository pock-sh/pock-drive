import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { MemoryRouter } from 'react-router'
import { govApi, type Settings, type StorageReport } from '../../api/governance'
import { SettingsTab } from './SettingsTab'
import { StorageTab } from './StorageTab'

const GiB = 1024 ** 3

function wrap(ui: ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  )
}

const guard = { enabled: true, window_minutes: 10, delete_threshold: 100, overwrite_threshold: 100, suspicious_threshold: 20, auto_pause: 'suspicious' as const }

afterEach(() => vi.restoreAllMocks())

describe('SettingsTab archiving card', () => {
  it('saves the site defaults', async () => {
    const base: Settings = { trash_purge_days: 0, guard, archive: { archive_after_days: 30, deep_archive_after_days: 0 } }
    vi.spyOn(govApi, 'settings').mockResolvedValue(base)
    const update = vi.spyOn(govApi, 'updateSettings').mockResolvedValue({ ...base, archive: { archive_after_days: 14, deep_archive_after_days: 0 } })
    wrap(<SettingsTab />)
    await screen.findByText('Archiving')
    // No inherit choice on the defaults.
    expect(screen.queryByRole('radio', { name: /Same as the folder above/ })).toBeNull()
    const g = within(screen.getByRole('group', { name: /^Archive after/ }))
    expect((g.getByRole('radio', { name: 'After N days' }) as HTMLInputElement).checked).toBe(true)
    fireEvent.change(screen.getByLabelText('Archive after (days): number of days'), { target: { value: '14' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save archive defaults' }))
    await waitFor(() => expect(update).toHaveBeenCalledWith({ archive: { archive_after_days: 14, deep_archive_after_days: 0 } }))
  })

  it('saving the Archiving card does not reset unsaved edits in the guard form above it', async () => {
    const base: Settings = { trash_purge_days: 0, guard, archive: { archive_after_days: 30, deep_archive_after_days: 0 } }
    vi.spyOn(govApi, 'settings').mockResolvedValue(base)
    vi.spyOn(govApi, 'updateSettings').mockResolvedValue({ ...base, archive: { archive_after_days: 14, deep_archive_after_days: 0 } })
    wrap(<SettingsTab />)
    await screen.findByText('Archiving')
    const window = screen.getByLabelText(/Window/i) as HTMLInputElement
    fireEvent.change(window, { target: { value: '25' } })
    expect(window.value).toBe('25')
    fireEvent.change(screen.getByLabelText('Archive after (days): number of days'), { target: { value: '14' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save archive defaults' }))
    await waitFor(() => expect((screen.getByRole('group', { name: /^Archive after/ }) as HTMLElement).textContent).toBeTruthy())
    await waitFor(() => expect((screen.getByRole('button', { name: 'Save archive defaults' }) as HTMLButtonElement).disabled).toBe(true))
    expect((screen.getByLabelText(/Window/i) as HTMLInputElement).value).toBe('25')
  })

  it('is absent when the feature is off', async () => {
    vi.spyOn(govApi, 'settings').mockResolvedValue({ trash_purge_days: 0, guard })
    wrap(<SettingsTab />)
    await screen.findByText('Trash')
    expect(screen.queryByText('Archiving')).toBeNull()
  })
})

describe('StorageTab by tier', () => {
  const report = (tiers?: StorageReport['totals']['tiers']): StorageReport =>
    ({
      at: '2026-11-12T00:00:00Z',
      totals: { current_bytes: 10 * GiB, versions_bytes: 14 * GiB, trash_bytes: GiB, derivative_bytes: GiB, files: 5, added_bytes_30d: GiB, ...(tiers ? { tiers } : {}) },
      cost: { currency: 'USD', total_monthly: 1, storage_monthly: 1, egress_monthly: 0, stored_gb: 14, storage_per_gb_month: 0.025, egress_gb_30d: 0, downloads_30d: 0, egress_per_gb: 0.114 },
      projects: [],
    }) as unknown as StorageReport

  it('shows Standard, Archived and Deep archive with their bytes', async () => {
    vi.spyOn(govApi, 'storage').mockResolvedValue(report({ standard_bytes: 8 * GiB, archive_bytes: 4 * GiB, deep_bytes: 2 * GiB }))
    wrap(<StorageTab />)
    await screen.findByText('What’s stored')
    const tiers = within(screen.getByLabelText('Storage by tier'))
    expect(tiers.getByText(/Standard/)).toBeTruthy()
    expect(tiers.getByText('4 GB')).toBeTruthy()
    expect(tiers.getByText(/Archived/)).toBeTruthy()
    expect(tiers.getByText(/Deep archive/)).toBeTruthy()
  })

  it('shows nothing about tiers without totals.tiers', async () => {
    vi.spyOn(govApi, 'storage').mockResolvedValue(report())
    wrap(<StorageTab />)
    await screen.findByText('What’s stored')
    expect(screen.queryByLabelText('Storage by tier')).toBeNull()
  })
})
