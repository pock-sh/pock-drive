import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router'
import type { ReactNode } from 'react'
import { api, ApiError, publicApi } from '../api/client'
import { govApi, type ArchivePolicy } from '../api/governance'
import { SessionProvider, type Session } from '../lib/session'
import { keys } from '../api/queries'
import type { ArchiveInfo, Config, DriveNode } from '../api/types'
import * as toasts from './Toast'
import { PublicSharePage } from '../pages/PublicSharePage'
import { Route, Routes } from 'react-router'
import { Versions } from './DetailsPanel'
import { EmbedPage } from '../pages/EmbedPage'
import { ArchiveBadge, ArchiveNowDialog, ArchivePolicySection, ArchiveSection, useArchivePolicyMenu } from './Archive'

function node(patch: Partial<DriveNode> = {}): DriveNode {
  return {
    id: 'f1',
    parent_id: 'root',
    kind: 'file',
    name: 'Tower.rvt',
    size: 100,
    mime: 'application/octet-stream',
    restricted: false,
    created_at: '',
    updated_at: '',
    created_by: null,
    current_version: null,
    role: 'viewer',
    can: { read: true, upload: false, write: false, delete: false, share: false, manage: false },
    uri: '',
    thumbnail: false,
    indexed: 'none',
    trashed_at: null,
    ...patch,
  }
}

const manager = { read: true, upload: true, write: true, delete: true, share: true, manage: true }

function info(patch: Partial<ArchiveInfo> = {}): ArchiveInfo {
  return { tier: 'deep', state: 'archived', since: '2026-11-03T10:00:00Z', restore_expires_at: null, ...patch }
}

function wrap(ui: ReactNode, enabled = true) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  qc.setQueryData<Config>(keys.config, { auth_mode: 'dev', public_base_url: '', embedder: false, ...(enabled ? { archive: true } : {}) })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('ArchiveBadge', () => {
  it('names the tier, and renders nothing in standard storage', () => {
    const { container, rerender } = render(<ArchiveBadge archive={info()} />)
    expect(screen.getByText('Deep archive')).toBeTruthy()
    rerender(<ArchiveBadge archive={info({ tier: 'archive' })} />)
    expect(screen.getByText('Archived')).toBeTruthy()
    rerender(<ArchiveBadge archive={info({ tier: 'archive', state: 'archiving' })} />)
    expect(screen.getByText('Archived').getAttribute('title')).toBe('Moving to archive')
    rerender(<ArchiveBadge />)
    expect(container.textContent).toBe('')
  })
})

describe('ArchiveSection', () => {
  afterEach(() => vi.restoreAllMocks())

  it('offers a viewer Restore on a deep file, and not Move back to Standard', () => {
    wrap(<ArchiveSection node={node({ archive: info() })} />)
    expect(screen.getByText('In deep archive since 3 Nov 2026. Restore it to open the original.')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Restore' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Move back to Standard' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Archive now' })).toBeNull()
  })

  it('asks for days and speed, then restores', async () => {
    const restore = vi.spyOn(api, 'restoreArchived').mockResolvedValue({ files: 1, bytes: 100 })
    wrap(<ArchiveSection node={node({ archive: info() })} />)
    fireEvent.click(screen.getByRole('button', { name: 'Restore' }))
    expect((screen.getByLabelText(/days to keep/i) as HTMLInputElement).value).toBe('7')
    expect((screen.getByRole('radio', { name: /standard/i }) as HTMLInputElement).checked).toBe(true)
    const dialogButtons = screen.getAllByRole('button', { name: 'Restore' })
    fireEvent.click(dialogButtons[dialogButtons.length - 1]!)
    await waitFor(() => expect(restore).toHaveBeenCalledWith('f1', { days: 7, speed: 'standard' }))
  })

  it('shows what a folder restore brings back', async () => {
    vi.spyOn(api, 'archiveSummary').mockResolvedValue({
      standard: { files: 3, bytes: 10 },
      archive: { files: 0, bytes: 0 },
      deep: { files: 1204, bytes: 41_000_000_000 },
      restoring: { files: 0, bytes: 0 },
      restored: { files: 0, bytes: 0 },
    })
    wrap(<ArchiveSection node={node({ id: 'd1', kind: 'folder', name: 'Scans', can: manager })} />)
    fireEvent.click(screen.getByRole('button', { name: 'Restore' }))
    expect(await screen.findByText('1,204 files · 38.2 GB')).toBeTruthy()
  })

  it('lets a manager move an archived file back to Standard', async () => {
    const back = vi.spyOn(api, 'moveToStandard').mockResolvedValue(node())
    wrap(<ArchiveSection node={node({ can: manager, archive: info({ tier: 'archive' }) })} />)
    expect(screen.getByRole('button', { name: 'Deep archive now' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Move back to Standard' }))
    await waitFor(() => expect(back).toHaveBeenCalledWith('f1'))
  })

  it('archives on request', async () => {
    const now = vi.spyOn(api, 'archiveNow').mockResolvedValue({ files: 1, bytes: 100 })
    wrap(<ArchiveSection node={node({ can: manager })} />)
    fireEvent.click(screen.getByRole('button', { name: 'Archive now' }))
    const buttons = screen.getAllByRole('button', { name: 'Archive now' })
    fireEvent.click(buttons[buttons.length - 1]!)
    await waitFor(() => expect(now).toHaveBeenCalledWith('f1', 'archive'))
  })

  it('does not offer Archive now on a file that is already Archived', () => {
    wrap(<ArchiveSection node={node({ can: manager, archive: info({ tier: 'archive' }) })} />)
    expect(screen.queryByRole('button', { name: 'Archive now' })).toBeNull()
  })

  it('says nothing needed moving, and does not blame the 128 KB rule, when an archive moves no files', async () => {
    vi.spyOn(api, 'archiveNow').mockResolvedValue({ files: 0, bytes: 0 })
    const toast = vi.spyOn(toasts, 'toast').mockReturnValue(1)
    wrap(<ArchiveSection node={node({ can: manager })} />)
    fireEvent.click(screen.getByRole('button', { name: 'Archive now' }))
    const buttons = screen.getAllByRole('button', { name: 'Archive now' })
    fireEvent.click(buttons[buttons.length - 1]!)
    await waitFor(() => expect(toast).toHaveBeenCalledWith('Nothing needed moving.'))
  })

  it('shows nothing when archive tiers are off', () => {
    const { container } = wrap(<ArchiveSection node={node({ can: manager, archive: info() })} />, false)
    expect(container.textContent).toBe('')
  })
})

describe('Versions', () => {
  afterEach(() => vi.restoreAllMocks())

  function versions() {
    const v = (id: string, number: number, archive?: ArchiveInfo) => ({ id, number, size: 10, mime: 'x', sha256: null, created_at: '2026-10-01T00:00:00Z', ...(archive ? { archive } : {}) })
    vi.spyOn(api, 'versions').mockResolvedValue({ items: [v('v2', 2), v('v1', 1, info())] } as Awaited<ReturnType<typeof api.versions>>)
  }

  it('disables restoring a deep version as current and offers to restore it from deep archive', async () => {
    versions()
    const restore = vi.spyOn(api, 'restoreArchived').mockResolvedValue({ files: 1, bytes: 10 })
    wrap(<Versions node={node({ can: manager, current_version: { id: 'v2', number: 2, size: 10, mime: 'x', sha256: null, created_at: '' } })} />)
    const make = await screen.findByRole('button', { name: 'Restore' })
    expect((make as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByText(/In deep archive\. Restore it first\./)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Restore v1 from deep archive' }))
    const buttons = screen.getAllByRole('button', { name: 'Restore' })
    fireEvent.click(buttons[buttons.length - 1]!)
    await waitFor(() => expect(restore).toHaveBeenCalledWith('f1', { days: 7, speed: 'standard', version: 'v1' }))
  })
})

describe('public page', () => {
  afterEach(() => vi.restoreAllMocks())

  it('says an archived file is archived, with no preview or download', async () => {
    vi.spyOn(publicApi, 'info').mockResolvedValue({
      mode: 'download',
      requires_password: false,
      node: { id: 'f1', name: 'Tower.rvt', kind: 'file', size: 10, mime: 'x', archived: true },
    })
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/s/t']}>
          <Routes>
            <Route path="/s/:token" element={<PublicSharePage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    )
    expect(await screen.findByText('This file is archived. Ask the person who shared it with you to restore it.')).toBeTruthy()
    expect(screen.queryByText('Download')).toBeNull()
    const srcs = [...document.querySelectorAll('img, video, iframe')].map((e) => e.getAttribute('src') ?? '')
    expect(srcs.some((x) => /thumbnail/.test(x))).toBe(true)
    expect(srcs.some((x) => /content|download/.test(x))).toBe(false)
  })

  function mount(path: string, el: ReactNode, route: string) {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={[path]}>
          <Routes>
            <Route path={route} element={el} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    )
  }
  const SENTENCE = 'This file is archived. Ask the person who shared it with you to restore it.'

  it('the embed page shows the stored thumbnail and the sentence for an archived file', async () => {
    vi.spyOn(publicApi, 'info').mockResolvedValue({ mode: 'download', requires_password: false, node: { id: 'f1', name: 'Tower.rvt', kind: 'file', size: 10, mime: 'x', archived: true } })
    mount('/embed/t', <EmbedPage />, '/embed/:token')
    expect(await screen.findByText(SENTENCE)).toBeTruthy()
    const srcs = [...document.querySelectorAll('img, video, iframe')].map((e) => e.getAttribute('src') ?? '')
    expect(srcs.some((x) => /thumbnail/.test(x))).toBe(true)
    expect(srcs.some((x) => /content/.test(x))).toBe(false)
  })

  it('a folder row that is archived shows the badge, no download icon, and the sentence when opened', async () => {
    vi.spyOn(publicApi, 'info').mockResolvedValue({ mode: 'download', requires_password: false, node: { id: 'd1', name: 'Share', kind: 'folder', size: 0, mime: '' } })
    vi.spyOn(publicApi, 'children').mockResolvedValue([
      { id: 'a1', name: 'Old.rvt', kind: 'file', size: 10, mime: 'x', archived: true },
      { id: 'a2', name: 'New.rvt', kind: 'file', size: 10, mime: 'x' },
    ])
    mount('/s/t', <PublicSharePage />, '/s/:token')
    fireEvent.click(await screen.findByText('Old.rvt'))
    expect(screen.getAllByText('Deep archive').length).toBeGreaterThan(0)
    expect(screen.queryByLabelText('Download Old.rvt')).toBeNull()
    expect(screen.getByLabelText('Download New.rvt')).toBeTruthy()
    expect(await screen.findByText(SENTENCE)).toBeTruthy()
  })
})

describe('public share page with archive tiers', () => {
  afterEach(() => vi.restoreAllMocks())
  function open(archive: boolean) {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    qc.setQueryData<Config>(keys.config, { auth_mode: 'dev', public_base_url: '', embedder: false, ...(archive ? { archive: true } : {}) })
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={['/s/t']}>
          <Routes>
            <Route path="/s/:token" element={<PublicSharePage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    )
  }
  const folderInfo = { mode: 'download' as const, requires_password: false, node: { id: 'd1', name: 'Share', kind: 'folder' as const, size: 0, mime: '' } }

  it('keeps the preview a direct child of .public-preview (the audio/no-preview CSS needs it)', async () => {
    vi.spyOn(publicApi, 'info').mockResolvedValue({ mode: 'download', requires_password: false, node: { id: 'f1', name: 'Song.mp3', kind: 'file', size: 10, mime: 'audio/mpeg' } })
    open(false)
    await screen.findByText('Song.mp3', { selector: 'h1' })
    const box = document.querySelector('.public-preview')!
    expect(box.querySelector('[style*="contents"]')).toBeNull()
    expect(box.firstElementChild?.classList.contains('preview-audio')).toBe(true)
  })

  it('a folder dialog flips to the archived note when the listing refreshes', async () => {
    vi.spyOn(publicApi, 'info').mockResolvedValue(folderInfo)
    const children = vi.spyOn(publicApi, 'children').mockResolvedValue([{ id: 'a1', name: 'Song.mp3', kind: 'file', size: 10, mime: 'audio/mpeg' }])
    open(true)
    fireEvent.click(await screen.findByText('Song.mp3'))
    expect(document.querySelector('.dialog-body .preview-audio')).toBeTruthy()
    children.mockResolvedValue([{ id: 'a1', name: 'Song.mp3', kind: 'file', size: 10, mime: 'audio/mpeg', archived: true }])
    const dialogBody = document.querySelector('.dialog-body')!
    fireEvent.error(dialogBody.querySelector('audio')!)
    expect(await screen.findByText('This file is archived. Ask the person who shared it with you to restore it.')).toBeTruthy()
  })

  it('Download all is checked first when archive tiers are on, and says so instead of failing', async () => {
    vi.spyOn(publicApi, 'info').mockResolvedValue(folderInfo)
    vi.spyOn(publicApi, 'children').mockResolvedValue([{ id: 'a1', name: 'Old.rvt', kind: 'file', size: 10, mime: 'x' }])
    const fetchMock = vi.fn(async (_u: string, init?: RequestInit) =>
      init?.method === 'HEAD' ? new Response(null, { status: 409 }) : new Response(JSON.stringify({ error: 'archived', message: 'nope' }), { status: 409 }),
    )
    vi.stubGlobal('fetch', fetchMock)
    open(true)
    const link = await screen.findByRole('link', { name: /Download all/ })
    fireEvent.click(link)
    expect(await screen.findByText(/can’t be downloaded as one zip/)).toBeTruthy()
    expect(String(fetchMock.mock.calls[0]![0])).toContain('/zip')
    vi.unstubAllGlobals()
  })

  it('Download all stays a plain link when archive tiers are off', async () => {
    vi.spyOn(publicApi, 'info').mockResolvedValue(folderInfo)
    vi.spyOn(publicApi, 'children').mockResolvedValue([{ id: 'a1', name: 'Old.rvt', kind: 'file', size: 10, mime: 'x' }])
    const fetchMock = vi.fn(async () => new Response(null, { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    open(false)
    const link = (await screen.findByRole('link', { name: /Download all/ })) as HTMLAnchorElement
    // Seen after React's handler has run (the document is above the root); then stop jsdom from navigating.
    let prevented: boolean | null = null
    const seen = (e: Event) => {
      prevented = e.defaultPrevented
      e.preventDefault()
    }
    document.addEventListener('click', seen)
    fireEvent.click(link)
    document.removeEventListener('click', seen)
    expect(prevented).toBe(false)
    expect(fetchMock).not.toHaveBeenCalled()
    vi.unstubAllGlobals()
  })
})

describe('ArchiveNowDialog', () => {
  afterEach(() => vi.restoreAllMocks())
  const folder = () => node({ id: 'd1', kind: 'folder', name: 'Scans', can: manager })
  const sum = (standard: number, archive = 0) => ({
    standard: { files: standard, bytes: standard * 1000 },
    archive: { files: archive, bytes: archive * 1000 },
    deep: { files: 0, bytes: 0 },
    restoring: { files: 0, bytes: 0 },
    restored: { files: 0, bytes: 0 },
  })

  it('shows what would move', async () => {
    vi.spyOn(api, 'archiveSummary').mockResolvedValue(sum(12))
    wrap(<ArchiveNowDialog node={folder()} tier="archive" onClose={() => {}} />)
    expect(await screen.findByText(/12 files/)).toBeTruthy()
    expect((screen.getByRole('button', { name: 'Archive now' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('says plainly when nothing would move, and disables the confirm', async () => {
    vi.spyOn(api, 'archiveSummary').mockResolvedValue(sum(0))
    wrap(<ArchiveNowDialog node={folder()} tier="archive" onClose={() => {}} />)
    expect(await screen.findByText(/Nothing in this folder would move/)).toBeTruthy()
    expect((screen.getByRole('button', { name: 'Archive now' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('says when it could not count', async () => {
    vi.spyOn(api, 'archiveSummary').mockRejectedValue(new Error('boom'))
    wrap(<ArchiveNowDialog node={folder()} tier="deep" onClose={() => {}} />)
    expect(await screen.findByText('Couldn’t count what would move.')).toBeTruthy()
  })
})

function policy(patch: Partial<ArchivePolicy> = {}): ArchivePolicy {
  return {
    node: { id: 'd1', name: 'Renders', path: '' },
    archive_after_days: null,
    deep_archive_after_days: null,
    effective_archive_after_days: 30,
    effective_deep_archive_after_days: 0,
    archive_from: null,
    deep_archive_from: null,
    ...patch,
  }
}

describe('ArchivePolicySection', () => {
  afterEach(() => vi.restoreAllMocks())
  const group = (name: RegExp) => within(screen.getByRole('group', { name }))

  it('shows the inherited value and where it comes from', async () => {
    vi.spyOn(govApi, 'archivePolicy').mockResolvedValue(policy({ effective_deep_archive_after_days: 7, deep_archive_from: { id: 'x', name: 'Scratch' } }))
    wrap(<ArchivePolicySection folder={{ id: 'd1', name: 'Renders' }} />)
    expect(await screen.findByText("30 days, the drive's default")).toBeTruthy()
    expect(screen.getByText('7 days, from “Scratch”')).toBeTruthy()
    expect(screen.getByText('Archiving')).toBeTruthy()
  })

  it('shows the label and what it would take as two separate elements', async () => {
    vi.spyOn(govApi, 'archivePolicy').mockResolvedValue(policy())
    wrap(<ArchivePolicySection folder={{ id: 'd1', name: 'Renders' }} />)
    const hint = await screen.findByText("30 days, the drive's default")
    const label = within(group(/^Archive after/).getByRole('radio', { name: /Same as the folder above/ }).closest('label')!).getByText('Same as the folder above')
    expect(label).not.toBe(hint)
    expect(label.textContent).toBe('Same as the folder above')
    expect(hint.classList.contains('archive-inherited')).toBe(true)
    expect(label.contains(hint)).toBe(false)
  })

  it('says "from a folder above" when the source cannot be read', async () => {
    vi.spyOn(govApi, 'archivePolicy').mockResolvedValue(policy({ archive_from: { id: null, name: '' } }))
    wrap(<ArchivePolicySection folder={{ id: 'd1', name: 'Renders' }} />)
    expect(await screen.findByText('30 days, from a folder above')).toBeTruthy()
  })

  it('renders nothing and asks nothing when archive is off', () => {
    const get = vi.spyOn(govApi, 'archivePolicy')
    const { container } = wrap(<ArchivePolicySection folder={{ id: 'd1', name: 'Renders' }} />, false)
    expect(container.textContent).toBe('')
    expect(get).not.toHaveBeenCalled()
  })

  it('saves After N days, Never and Same as the folder above', async () => {
    vi.spyOn(govApi, 'archivePolicy').mockResolvedValue(policy())
    const set = vi.spyOn(govApi, 'setArchivePolicy').mockResolvedValue(policy({ archive_after_days: 7 }))
    wrap(<ArchivePolicySection folder={{ id: 'd1', name: 'Renders' }} />)
    await screen.findByText("30 days, the drive's default")
    fireEvent.click(group(/^Archive after/).getByRole('radio', { name: 'After N days' }))
    fireEvent.change(screen.getByLabelText('Archive after (days): number of days'), { target: { value: '7' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(set).toHaveBeenCalledWith('d1', { archive_after_days: 7, deep_archive_after_days: null }))

    set.mockClear()
    fireEvent.click(group(/^Archive after/).getByRole('radio', { name: 'Never' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(set).toHaveBeenCalledWith('d1', { archive_after_days: 0, deep_archive_after_days: null }))
  })

  it('sends null for Same as the folder above', async () => {
    vi.spyOn(govApi, 'archivePolicy').mockResolvedValue(policy({ archive_after_days: 0, effective_archive_after_days: 0 }))
    const set = vi.spyOn(govApi, 'setArchivePolicy').mockResolvedValue(policy())
    wrap(<ArchivePolicySection folder={{ id: 'd1', name: 'Renders' }} />)
    await screen.findByText('Takes the value from the folder above, or the drive’s default when no folder sets one.')
    expect((group(/^Archive after/).getByRole('radio', { name: 'Never' }) as HTMLInputElement).checked).toBe(true)
    fireEvent.click(group(/^Archive after/).getByRole('radio', { name: /Same as the folder above/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(set).toHaveBeenCalledWith('d1', { archive_after_days: null, deep_archive_after_days: null }))
  })

  it('shows the rule sentence and disables Save for a pair that is too close', async () => {
    vi.spyOn(govApi, 'archivePolicy').mockResolvedValue(policy())
    const set = vi.spyOn(govApi, 'setArchivePolicy')
    wrap(<ArchivePolicySection folder={{ id: 'd1', name: 'Renders' }} />)
    await screen.findByText("30 days, the drive's default")
    fireEvent.click(group(/^Deep archive after/).getByRole('radio', { name: 'After N days' }))
    fireEvent.change(screen.getByLabelText('Deep archive after (days): number of days'), { target: { value: '100' } })
    expect(screen.getByText('Deep archive must come at least 90 days after Archive (120 days or more here).')).toBeTruthy()
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
    expect(set).not.toHaveBeenCalled()
  })

  it('shows the server message when it refuses', async () => {
    vi.spyOn(govApi, 'archivePolicy').mockResolvedValue(policy())
    vi.spyOn(govApi, 'setArchivePolicy').mockRejectedValue(new ApiError(422, 'invalid', 'Deep archive must come at least 90 days after Archive (210 days or more here)'))
    wrap(<ArchivePolicySection folder={{ id: 'd1', name: 'Renders' }} />)
    await screen.findByText("30 days, the drive's default")
    fireEvent.click(group(/^Deep archive after/).getByRole('radio', { name: 'Never' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('Deep archive must come at least 90 days after Archive (210 days or more here)')).toBeTruthy()
  })
})

describe('useArchivePolicyMenu', () => {
  const sessionFor = (role: string) => ({ me: { user: { id: 'u', base_role: role }, root_id: 'root' }, config: {}, signOut: async () => {} }) as unknown as Session
  function items(n: DriveNode, role = 'member', enabled = true) {
    const qc = new QueryClient()
    qc.setQueryData<Config>(keys.config, { auth_mode: 'dev', public_base_url: '', embedder: false, ...(enabled ? { archive: true } : {}) })
    const { result } = renderHook(() => useArchivePolicyMenu(), {
      wrapper: ({ children }) => (
        <QueryClientProvider client={qc}>
          <SessionProvider value={sessionFor(role)}>{children}</SessionProvider>
        </QueryClientProvider>
      ),
    })
    return result.current.items(n)
  }

  it('offers Archive settings to a manager on a folder', () => {
    const got = items(node({ kind: 'folder', can: manager }))
    expect(got.map((i) => (i === 'separator' ? i : i.label))).toEqual(['Archive settings…'])
  })

  it('offers nothing to an editor, on a file, to an admin, or when archive is off', () => {
    expect(items(node({ kind: 'folder', can: { ...manager, manage: false } }))).toEqual([])
    expect(items(node({ kind: 'file', can: manager }))).toEqual([])
    expect(items(node({ kind: 'folder', can: manager }), 'admin')).toEqual([])
    expect(items(node({ kind: 'folder', can: manager }), 'member', false)).toEqual([])
  })
})
