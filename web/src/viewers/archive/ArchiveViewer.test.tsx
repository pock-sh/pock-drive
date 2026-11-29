import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MediaSource } from '../source'
import type { ViewerProps } from '../types'
import { gzipSync } from 'node:zlib'
import ArchiveViewer, { openers } from './ArchiveViewer'
import { buildTar } from './testTar'
import { buildZip, type FixtureEntry } from './testZip'
import type { ArchiveEntry, ArchiveHandle } from './types'

// A .tar.gz above 300 bytes asks first here (256 MB in the app).
vi.mock('./gzip', async (orig) => ({ ...(await orig<typeof import('./gzip')>()), ASK_ABOVE_BYTES: 300 }))

// Archives of 100,000 entries are built in memory: give them room on a busy machine.
vi.setConfig({ testTimeout: 30_000 })

// The archive viewer against a fake object store that answers Range requests
// from an archive built in the test. Blob URLs are faked too (jsdom has none).

let store: Uint8Array
let calls: { url: string; range: string | null }[]
const blobs = new Map<string, Blob>()

function readBlob(b: Blob): Promise<string> {
  return new Promise((ok) => {
    const fr = new FileReader()
    fr.onload = () => ok(String(fr.result))
    fr.readAsText(b)
  })
}

beforeEach(() => {
  calls = []
  blobs.clear()
  Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { configurable: true, get: () => 600 })
  Object.defineProperty(HTMLElement.prototype, 'offsetWidth', { configurable: true, get: () => 800 })
  let n = 0
  URL.createObjectURL = vi.fn((b: Blob) => {
    const u = `blob:test/${++n}`
    blobs.set(u, b)
    return u
  }) as typeof URL.createObjectURL
  URL.revokeObjectURL = vi.fn((u: string) => void blobs.delete(u)) as typeof URL.revokeObjectURL
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      if (url.startsWith('blob:')) {
        const b = blobs.get(url)
        return b ? new Response(await readBlob(b), { status: 200 }) : new Response('gone', { status: 404 })
      }
      const range = (init?.headers as Record<string, string> | undefined)?.Range ?? null
      calls.push({ url, range })
      if (!range) return new Response(store.slice(), { status: 200 })
      const [, s, e] = /bytes=(\d+)-(\d+)/.exec(range)!
      return new Response(store.slice(Number(s), Number(e) + 1), { status: 206 })
    }),
  )
})
afterEach(() => {
  vi.unstubAllGlobals()
})

function source(o: Partial<MediaSource> = {}): MediaSource {
  return {
    id: 'n1:v1',
    name: 'bundle.zip',
    mime: 'application/zip',
    size: store.length,
    kind: 'file',
    src: '/api/v1/nodes/n1/content',
    resolveSrc: async () => 'https://store.test/obj?sig',
    textKey: ['text', 'n1'],
    downloadHref: '/api/v1/nodes/n1/download',
    ...o,
  }
}

function show(entries: FixtureEntry[], o: { source?: Partial<MediaSource>; props?: Partial<ViewerProps>; zip64?: boolean } = {}) {
  store = buildZip(entries, { zip64: o.zip64 })
  const props: ViewerProps = { source: source(o.source), large: true, features: {}, fallback: <p>card</p>, onUnsupported: vi.fn(), alternatives: [], ...o.props }
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const view = render(
    <QueryClientProvider client={qc}>
      <ArchiveViewer {...props} />
    </QueryClientProvider>,
  )
  return { ...view, props }
}

const tree = () => screen.findByRole('tree')
const items = () => screen.queryAllByRole('treeitem')
const active = (t: HTMLElement) => document.getElementById(t.getAttribute('aria-activedescendant')!)

describe('ArchiveViewer', () => {
  it('lists the archive with counts and sizes, from range requests only', async () => {
    show([{ name: 'scene/', data: '' }, { name: 'scene/model.usda', data: '#usda 1.0\n' }, { name: 'scene/tex.png', data: 'x'.repeat(2000), method: 8 }, { name: 'readme.txt', data: 'hi' }])
    await tree()
    expect(screen.getByText(/3 files/)).toBeTruthy()
    expect(screen.getByText(/in 1 folder/)).toBeTruthy()
    // Folders first, closed; sizes in the row's name for screen readers.
    expect(items().map((i) => i.getAttribute('aria-label')!.split(',')[0])).toEqual(['scene', 'readme.txt'])
    expect(screen.getByRole('treeitem', { name: /^scene, folder, 2 files/ })).toBeTruthy()
    expect(calls.length).toBeGreaterThan(0)
    for (const c of calls) {
      expect(c.range).toMatch(/^bytes=\d+-\d+$/)
      expect(c.url).toBe('https://store.test/obj?sig')
    }
  })

  it('draws only the rows on screen for 100,000 entries', async () => {
    show(
      Array.from({ length: 100_000 }, (_, i) => ({ name: `f${i}.txt` })),
      { zip64: true },
    )
    await tree()
    expect(screen.getByText(/100,000 files/)).toBeTruthy()
    expect(items().length).toBeGreaterThan(5)
    expect(items().length).toBeLessThan(80)
  })

  it('is a keyboard tree: arrows move, right/left open and close folders, Enter opens', async () => {
    show([{ name: 'a/one.txt', data: '1' }, { name: 'b/two.txt', data: '2' }, { name: 'top.txt', data: '3' }])
    const t = await tree()
    t.focus()
    expect(active(t)!.getAttribute('aria-label')).toMatch(/^a,/)
    expect(active(t)!.getAttribute('aria-expanded')).toBe('false')
    fireEvent.keyDown(t, { key: 'ArrowRight' })
    await waitFor(() => expect(active(t)!.getAttribute('aria-expanded')).toBe('true'))
    fireEvent.keyDown(t, { key: 'ArrowDown' })
    expect(active(t)!.getAttribute('aria-label')).toMatch(/^one\.txt,/)
    expect(active(t)!.getAttribute('aria-level')).toBe('2')
    fireEvent.keyDown(t, { key: 'ArrowLeft' })
    expect(active(t)!.getAttribute('aria-label')).toMatch(/^a,/)
    fireEvent.keyDown(t, { key: 'ArrowLeft' })
    await waitFor(() => expect(active(t)!.getAttribute('aria-expanded')).toBe('false'))
    fireEvent.keyDown(t, { key: 'End' })
    expect(active(t)!.getAttribute('aria-label')).toMatch(/^top\.txt,/)
    fireEvent.keyDown(t, { key: 'Enter' })
    expect(await screen.findByRole('navigation', { name: 'Where this entry is' })).toBeTruthy()
  })

  it('filters by name', async () => {
    show([{ name: 'docs/plan.pdf', data: '1' }, { name: 'docs/notes.md', data: '2' }, { name: 'img/logo.png', data: '3' }])
    await tree()
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'LOGO' } })
    await waitFor(() => expect(items().map((i) => i.getAttribute('aria-label')!.split(',')[0])).toEqual(['img', 'logo.png']))
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'zzz' } })
    expect(await screen.findByText(/Nothing matches/)).toBeTruthy()
  })

  it('opens a text entry with the drive’s text viewer, with a way back to the listing', async () => {
    // A lone top folder starts open.
    show([{ name: 'docs/readme.txt', data: 'Hello from inside the zip', method: 8 }, { name: 'docs/other.txt', data: 'x' }])
    await tree()
    fireEvent.click(screen.getByRole('treeitem', { name: /^readme\.txt/ }))
    expect(await screen.findByText('Hello from inside the zip')).toBeTruthy()
    const nav = screen.getByRole('navigation', { name: 'Where this entry is' })
    expect(within(nav).getByText('bundle.zip')).toBeTruthy()
    expect(within(nav).getByText('docs')).toBeTruthy()
    const back = within(nav).getByRole('button', { name: /All entries/ })
    expect(document.activeElement).toBe(back)
    fireEvent.click(back)
    const t = await tree()
    expect(document.activeElement).toBe(t)
    expect(active(t)!.getAttribute('aria-label')).toMatch(/^readme\.txt,/)
    // The entry's blob URL was let go.
    await waitFor(() => expect(URL.revokeObjectURL).toHaveBeenCalled())
  })

  it('a large text entry shows its beginning, saying so', async () => {
    show([{ name: 'big.log', data: 'line of log\n'.repeat(60_000), method: 8 }])
    await tree()
    fireEvent.click(screen.getByRole('treeitem', { name: /^big\.log/ }))
    expect(await screen.findByText(/Showing the first 512 KB of 703 KB/)).toBeTruthy()
  })

  it('shows HTML and SVG entries as text, never as a page', async () => {
    show([{ name: 'page.html', data: '<script>window.__pwned = 1</script><h1>Hi</h1>' }])
    await tree()
    fireEvent.click(screen.getByRole('treeitem', { name: /^page\.html/ }))
    expect(await screen.findByText('<script>window.__pwned = 1</script><h1>Hi</h1>')).toBeTruthy()
    expect(screen.getByText(/never run here/)).toBeTruthy()
    expect(document.querySelector('iframe, h1, script')).toBeNull()
    expect((window as unknown as { __pwned?: number }).__pwned).toBeUndefined()
  })

  it('says plainly when an entry is encrypted or uses a compression it can’t open', async () => {
    show([{ name: 'secret.txt', data: 'x', encrypted: true }, { name: 'packed.bin', method: 14, raw: new Uint8Array(5), size: 10 }])
    await tree()
    fireEvent.click(screen.getByRole('treeitem', { name: /^secret\.txt/ }))
    expect((await screen.findByRole('alert')).textContent).toMatch(/encrypted.*Download the archive/)
    fireEvent.click(screen.getByRole('button', { name: /All entries/ }))
    fireEvent.click(await screen.findByRole('treeitem', { name: /^packed\.bin/ }))
    expect((await screen.findByRole('alert')).textContent).toMatch(/LZMA compression/)
  })

  it('a damaged entry (CRC mismatch) is not shown', async () => {
    show([{ name: 'bad.txt', data: 'tampered', crc: 1 }])
    await tree()
    fireEvent.click(screen.getByRole('treeitem', { name: /^bad\.txt/ }))
    expect((await screen.findByRole('alert')).textContent).toMatch(/checksum/)
    expect(screen.queryByText('tampered')).toBeNull()
  })

  it('download off (a view-only link): the listing and previews but no downloads', async () => {
    show([{ name: 'a.txt', data: 'view me' }, { name: 'b.bin', data: 'x' }], { source: { downloadHref: undefined } })
    await tree()
    expect(screen.queryByRole('button', { name: /Download/ })).toBeNull()
    expect(screen.getByText(/entries can be previewed, not downloaded/)).toBeTruthy()
    fireEvent.click(screen.getByRole('treeitem', { name: /^b\.bin/ }))
    expect(await screen.findByText(/doesn’t allow downloads/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Download/ })).toBeNull()
  })

  it('download on with a use limit: previews, but only the archive’s own (counted) download', async () => {
    show([{ name: 'a.txt', data: 'view me' }, { name: 'b.bin', data: 'x' }], {
      source: { downloadHref: '/api/public/links/tok/download', downloadsCounted: true, resolveDownloadSrc: undefined },
    })
    await tree()
    expect(screen.queryByRole('button', { name: /Download/ })).toBeNull()
    const whole = screen.getByRole('link', { name: /Download the archive to save its files/ })
    expect(whole.getAttribute('href')).toBe('/api/public/links/tok/download')
    fireEvent.click(screen.getByRole('treeitem', { name: /^a\.txt/ }))
    expect(await screen.findByText('view me')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Download/ })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /All entries/ }))
    fireEvent.click(await screen.findByRole('treeitem', { name: /^b\.bin/ }))
    expect(await screen.findByText(/Download the archive to save its files\./)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Download/ })).toBeNull()
  })

  it('download on, unlimited: an entry is saved through a download URL, so it is recorded as a download', async () => {
    const clicked: string[] = []
    const orig = HTMLAnchorElement.prototype.click
    HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) {
      clicked.push(this.download)
    }
    const resolveDownloadSrc = vi.fn(async () => 'https://store.test/obj?attachment')
    try {
      show([{ name: 'a.txt', data: 'payload' }, { name: 'b.txt', data: 'other' }], { source: { resolveDownloadSrc } })
      await tree()
      const listed = calls.length
      expect(calls.every((c) => c.url === 'https://store.test/obj?sig')).toBe(true)
      fireEvent.click(screen.getByRole('button', { name: /^Download a\.txt/ }))
      await waitFor(() => expect(clicked).toEqual(['a.txt']))
      expect(resolveDownloadSrc).toHaveBeenCalled()
      const saving = calls.slice(listed)
      expect(saving.length).toBeGreaterThan(0)
      expect(saving.every((c) => c.url === 'https://store.test/obj?attachment')).toBe(true)
    } finally {
      HTMLAnchorElement.prototype.click = orig
    }
  })

  it('downloads one entry under its sanitised base name, as octet-stream', async () => {
    const clicked: { name: string; type: string }[] = []
    const orig = HTMLAnchorElement.prototype.click
    HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) {
      clicked.push({ name: this.download, type: blobs.get(this.href)?.type ?? '' })
    }
    try {
      show([{ name: '..\\a:b.txt', data: 'payload' }])
      await tree()
      fireEvent.click(screen.getByRole('button', { name: /^Download/ }))
      await waitFor(() => expect(clicked).toHaveLength(1))
      expect(clicked[0]).toEqual({ name: 'a_b.txt', type: 'application/octet-stream' })
    } finally {
      HTMLAnchorElement.prototype.click = orig
    }
  })

  it('flags suspicious entries in the listing', async () => {
    show([{ name: '../outside.txt', data: '1' }, { name: 'dup.txt', data: '2' }, { name: 'dup.txt', data: '3' }])
    await tree()
    expect(screen.getByText(/3 entries have a suspicious name/)).toBeTruthy()
    // The ".." folder (closed) and both duplicates.
    expect(items().filter((i) => /suspicious/.test(i.getAttribute('aria-label')!))).toHaveLength(3)
  })

  it('says what is wrong with a file that isn’t a zip, or hands over to the next viewer', async () => {
    store = new TextEncoder().encode('# Not an archive\n'.repeat(10))
    const qc = new QueryClient()
    const props: ViewerProps = { source: source({ size: store.length }), large: true, features: {}, fallback: null, onUnsupported: vi.fn(), alternatives: [] }
    const { unmount } = render(
      <QueryClientProvider client={qc}>
        <ArchiveViewer {...props} />
      </QueryClientProvider>,
    )
    expect((await screen.findByRole('alert')).textContent).toMatch(/isn’t a zip archive/)
    expect(screen.getByRole('link', { name: /Download the archive/ })).toBeTruthy()
    unmount()
    const onUnsupported = vi.fn()
    render(
      <QueryClientProvider client={qc}>
        <ArchiveViewer {...props} onUnsupported={onUnsupported} alternatives={[{ id: 'drive.markdown', label: 'Markdown' }]} />
      </QueryClientProvider>,
    )
    await waitFor(() => expect(onUnsupported).toHaveBeenCalledWith(expect.stringMatching(/isn’t a zip archive/)))
  })

  it('an empty archive says so', async () => {
    show([])
    expect(await screen.findByText('This archive is empty.')).toBeTruthy()
  })

  it('stops reading when closed', async () => {
    const { unmount } = show([{ name: 'a.txt', data: 'a' }])
    await act(async () => unmount())
    // Nothing throws after unmount; no further requests start.
    const n = calls.length
    await new Promise((r) => setTimeout(r, 20))
    expect(calls.length).toBe(n)
  })

  it('the side panel shows the file card, not the archive', () => {
    store = buildZip([{ name: 'a.txt', data: 'a' }])
    render(<ArchiveViewer source={source()} large={false} features={{}} fallback={<p>card</p>} onUnsupported={() => {}} alternatives={[]} />)
    expect(screen.getByText('card')).toBeTruthy()
    expect(calls).toHaveLength(0)
  })

  describe('other formats, the same viewer', () => {
    function showBytes(bytes: Uint8Array, name: string, mime = 'application/octet-stream') {
      store = bytes
      const props: ViewerProps = { source: source({ name, mime, size: bytes.length }), large: true, features: {}, fallback: <p>card</p>, onUnsupported: vi.fn(), alternatives: [] }
      const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
      return render(
        <QueryClientProvider client={qc}>
          <ArchiveViewer {...props} />
        </QueryClientProvider>,
      )
    }

    it('a .tar: listed and opened with range requests, the format in the header, links shown as links', async () => {
      showBytes(buildTar([{ name: 'docs/readme.txt', data: 'hello from tar' }, { name: 'docs/latest', type: '2', link: 'readme.txt' }]), 'src.tar', 'application/x-tar')
      const t = await tree()
      expect(screen.getByText('TAR')).toBeTruthy()
      fireEvent.keyDown(t, { key: 'ArrowRight' })
      expect(await screen.findByRole('treeitem', { name: /^latest, link/ })).toBeTruthy()
      for (const c of calls) expect(c.range).toMatch(/^bytes=\d+-\d+$/)
    })

    it('a large .tar.gz asks before reading all of it, then lists it with progress', async () => {
      const tar = buildTar([{ name: 'a.txt', data: 'x'.repeat(5000) }, { name: 'b.txt', data: 'bee' }])
      const gz = new Uint8Array(gzipSync(tar, { level: 0 }))
      expect(gz.length).toBeGreaterThan(300)
      showBytes(gz, 'logs.tar.gz', 'application/gzip')
      expect(await screen.findByText(/Listing this archive means reading all of it/)).toBeTruthy()
      // Only the first bytes so far.
      expect(calls).toHaveLength(1)
      fireEvent.click(screen.getByRole('button', { name: 'List it' }))
      await tree()
      expect(screen.getByText('TAR.GZ')).toBeTruthy()
      expect(screen.getByText(/has no index/)).toBeTruthy()
      expect(items().map((i) => i.getAttribute('aria-label')!.split(',')[0])).toEqual(['a.txt', 'b.txt'])
    })

    it('a 7z (decoder mocked): its label, and “—” where a solid block has no packed size per file', async () => {
      const entry = (index: number, name: string, packed: number | null): ArchiveEntry => ({ index, name, segments: [name], isDir: false, unsafe: null, kind: 'file', methodName: 'LZMA2:24', encrypted: false, compressedSize: packed, size: 10, modified: null, problems: [] })
      const handle: ArchiveHandle = {
        index: { format: '7z', label: '7Z', entries: [entry(0, 'one.txt', 8), entry(1, 'two.txt', null)], comment: '', totalSize: 20, fileSize: 40, access: 'random', solid: true },
        extract: async (_e, sink) => void (await sink(new TextEncoder().encode('0123456789'))),
        slowNote: () => null,
        withReader: () => handle,
      }
      openers.sevenZip = vi.fn(async () => handle)
      try {
        showBytes(new Uint8Array([0x37, 0x7a, 0xbc, 0xaf, 0x27, 0x1c, 0, 4, ...new Array(32).fill(0)]), 'old.7z')
        await tree()
        expect(screen.getByText('7Z')).toBeTruthy()
        expect(screen.getByText(/This archive is solid/)).toBeTruthy()
        expect(screen.getByText('—')).toBeTruthy()
        expect(openers.sevenZip).toHaveBeenCalledOnce()
      } finally {
        openers.sevenZip = undefined
      }
    })

    it('a format it can’t read says which and why', async () => {
      showBytes(new Uint8Array([0xfd, 0x37, 0x7a, 0x58, 0x5a, 0, 0, 0, 0, 0]), 'src.tar.xz')
      expect(await screen.findByText(/xz/i)).toBeTruthy()
    })
  })
})

