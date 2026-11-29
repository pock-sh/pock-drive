import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes } from 'react-router'
import { ApiError, api, publicApi } from '../api/client'
import type { PublicLinkInfo, UploadInit } from '../api/types'
import { PublicSharePage } from './PublicSharePage'

// Storage accepts every PUT at once; only the API calls are under test.
vi.mock('../lib/upload', async (importOriginal) => {
  const real = await importOriginal<typeof import('../lib/upload')>()
  return { ...real, xhrPut: vi.fn(async () => ({ etag: '"e"' })) }
})

const info: PublicLinkInfo = {
  mode: 'upload',
  requires_password: false,
  node: { id: 'folder', name: 'Avengers Tower', kind: 'folder', size: 0, mime: '' },
}

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((a, b) => {
    resolve = a
    reject = b
  })
  return { promise, resolve, reject }
}

const plan = (id: string, session?: string): UploadInit & { session_id?: string } => ({
  upload_id: id,
  method: 'single',
  url: `https://storage.test/${id}`,
  session_id: session,
})

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={['/s/tok']}>
        <Routes>
          <Route path="/s/:token" element={<PublicSharePage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

function choose(container: HTMLElement, names: string[]) {
  const input = container.querySelector('input[type="file"]') as HTMLInputElement
  const files = names.map((n, i) => new File([`body ${n}`], n, { type: 'application/pdf', lastModified: 1_700_000_000_000 + i }))
  fireEvent.change(input, { target: { files } })
}

describe('Upload link: one batch, one session', () => {
  beforeEach(() => {
    vi.spyOn(publicApi, 'info').mockResolvedValue(info)
    vi.spyOn(api, 'config').mockResolvedValue({ notifications: true } as never)
    vi.spyOn(publicApi, 'completeUpload').mockResolvedValue({} as never)
    vi.spyOn(publicApi, 'abortUpload').mockResolvedValue(undefined)
  })
  afterEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  it('opens the session with the first file, hands its id to the others, sends "Your name", and finishes once', async () => {
    const first = deferred<UploadInit & { session_id?: string }>()
    const init = vi.spyOn(publicApi, 'initUpload').mockImplementation(async (_t, body) => {
      if (body.name === 'a.pdf') return first.promise
      return plan(body.name, 'sess-1')
    })
    const finish = vi.spyOn(publicApi, 'finishUploadSession').mockResolvedValue(undefined)
    const { container } = renderPage()
    fireEvent.change(await screen.findByLabelText(/Your name/), { target: { value: '  Sam  ' } })
    choose(container, ['a.pdf', 'b.pdf', 'c.pdf'])

    // Two files may run at once, but the second waits for the first's session.
    await waitFor(() => expect(init).toHaveBeenCalledTimes(1))
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20))
    })
    expect(init).toHaveBeenCalledTimes(1)
    expect(init.mock.calls[0]![1]).toMatchObject({ name: 'a.pdf', session_id: undefined, uploader_name: 'Sam' })

    await act(async () => first.resolve(plan('a', 'sess-1')))
    await waitFor(() => expect(init).toHaveBeenCalledTimes(3))
    for (const call of init.mock.calls.slice(1)) expect(call[1]).toMatchObject({ session_id: 'sess-1', uploader_name: 'Sam' })

    await waitFor(() => expect(finish).toHaveBeenCalledTimes(1))
    expect(finish).toHaveBeenCalledWith('tok', 'sess-1', 3)
    expect(await screen.findByText(/3 files sent/)).toBeTruthy()
  })

  it('a first file that fails still lets the others open the session', async () => {
    const init = vi.spyOn(publicApi, 'initUpload').mockImplementation(async (_t, body) => {
      if (body.name === 'a.pdf') throw new ApiError(422, 'invalid', 'This file type is not accepted.')
      return plan(body.name, 'sess-2')
    })
    const finish = vi.spyOn(publicApi, 'finishUploadSession').mockResolvedValue(undefined)
    const { container } = renderPage()
    await screen.findByLabelText(/Your name/)
    choose(container, ['a.pdf', 'b.pdf'])
    await waitFor(() => expect(finish).toHaveBeenCalledTimes(1))
    expect(init.mock.calls[1]![1]).toMatchObject({ name: 'b.pdf' })
    // The batch closes with what arrived; the failed file stays to retry.
    expect(finish).toHaveBeenCalledWith('tok', 'sess-2', 1)
    // The thank-you says honestly that one of the two didn't go, by name.
    expect(await screen.findByText('Thank you. 1 of 2 files sent.')).toBeTruthy()
    expect(screen.getByText('“a.pdf” didn’t go. Try it again below.')).toBeTruthy()
  })

  it('a batch where a later file fails is still finished, once, with what arrived', async () => {
    vi.spyOn(publicApi, 'initUpload').mockImplementation(async (_t, body) => {
      if (body.name === 'c.pdf') throw new ApiError(422, 'invalid', 'Refused.')
      return plan(body.name, 'sess-3')
    })
    const finish = vi.spyOn(publicApi, 'finishUploadSession').mockResolvedValue(undefined)
    const { container } = renderPage()
    await screen.findByLabelText(/Your name/)
    choose(container, ['a.pdf', 'b.pdf', 'c.pdf'])
    await waitFor(() => expect(finish).toHaveBeenCalledTimes(1))
    expect(finish).toHaveBeenCalledWith('tok', 'sess-3', 2)
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20))
    })
    expect(finish).toHaveBeenCalledTimes(1)
  })

  it('without notifications there is no name field, no session and no finish', async () => {
    vi.mocked(api.config).mockResolvedValue({ notifications: false } as never)
    const init = vi.spyOn(publicApi, 'initUpload').mockImplementation(async (_t, body) => plan(body.name))
    const finish = vi.spyOn(publicApi, 'finishUploadSession').mockResolvedValue(undefined)
    const { container } = renderPage()
    await screen.findByText('Avengers Tower')
    expect(screen.queryByLabelText(/Your name/)).toBeNull()
    choose(container, ['a.pdf', 'b.pdf'])
    expect(await screen.findByText(/2 files sent/)).toBeTruthy()
    expect(init).toHaveBeenCalledTimes(2)
    expect(finish).not.toHaveBeenCalled()
  })
})
