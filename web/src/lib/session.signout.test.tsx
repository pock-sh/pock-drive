import { afterEach, describe, expect, it, vi } from 'vitest'
import { act, render, renderHook, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { ApiError } from '../api/client'
import type { Config } from '../api/types'
import { Toaster, toast } from '../components/Toast'
import { rememberChoice, rememberedChoice } from '../viewers/choice'
import { sniffSignature } from '../viewers/signature'
import type { MediaSource } from '../viewers/source'
import { endSession } from './session'
import { useRecordVisit, visitsApi } from './visits'

// Signing out on a shared browser: nothing of the last person's stays in
// memory for the next one, and what is kept in storage is kept per person.

const config = { auth_mode: 'dev', public_base_url: '', embedder: false } as Config

function sqliteHead() {
  const b = new Uint8Array(100)
  const magic = 'SQLite format 3\0'
  for (let i = 0; i < magic.length; i++) b[i] = magic.charCodeAt(i)
  return b
}

describe('after sign-out', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('drops the last person’s toasts, with their Undo', () => {
    render(<Toaster />)
    act(() => {
      toast('Unpinned “Avengers Tower”', { action: { label: 'Undo', onClick: () => {} } })
    })
    expect(screen.getByText('Unpinned “Avengers Tower”')).toBeTruthy()
    act(() => endSession(new QueryClient(), config))
    expect(screen.queryByText('Unpinned “Avengers Tower”')).toBeNull()
  })

  it('forgets what was read of the last person’s files', async () => {
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(sqliteHead(), { status: 206 }))
    const source = { id: 'v1', name: 'project.sqlite', size: 4096, src: '/content/v1', kind: 'file' } as unknown as MediaSource
    await sniffSignature(source)
    await sniffSignature(source)
    expect(fetch).toHaveBeenCalledTimes(1)
    endSession(new QueryClient(), config)
    await sniffSignature(source)
    expect(fetch).toHaveBeenCalledTimes(2)
  })

  it('starts recording visits afresh for the next person', async () => {
    const record = vi.spyOn(visitsApi, 'record').mockRejectedValueOnce(new ApiError(404, 'not_found', 'Not Found')).mockResolvedValue(undefined)
    const qc = new QueryClient()
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    const { rerender } = renderHook(({ id }: { id: string }) => useRecordVisit(id), { wrapper, initialProps: { id: 'a' } })
    await waitFor(() => expect(record).toHaveBeenCalledTimes(1))
    await act(async () => {})
    rerender({ id: 'b' })
    expect(record).toHaveBeenCalledTimes(1)
    endSession(qc, config)
    rerender({ id: 'c' })
    await waitFor(() => expect(record).toHaveBeenCalledTimes(2))
  })

  it('keeps a remembered "view as" per person', () => {
    rememberChoice('sqlite:OPRJ', 'drive.database', 'u1')
    expect(rememberedChoice('sqlite:OPRJ', 'u1')).toBe('drive.database')
    expect(rememberedChoice('sqlite:OPRJ', 'u2')).toBeNull()
    expect(rememberedChoice('sqlite:OPRJ')).toBeNull()
    expect(localStorage.getItem('drive.viewer.choice')).toBeNull()
  })
})
