import { useVirtualizer } from '@tanstack/react-virtual'
import { Component, useCallback, useDeferredValue, useEffect, useId, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { Icon } from '../../components/Icon'
import { formatBytes, formatDateTime, plural } from '../../lib/format'
import { TEXT_FETCH_LIMIT } from '../builtin/text'
import { MediaFallback, PreviewLoading } from '../common'
import { viewers } from '../index'
import type { MediaSource } from '../source'
import type { ViewerProps } from '../types'
import { ViewerProblem } from '../ViewerProblem'
import { BLOB_SAVE_MAX_BYTES, EntryError, extractToBlob, extractToWritable, PREVIEW_MAX_BYTES, type WritableStreamLike } from './extract'
import { safeDownloadName, visibleName, visibleText } from './names'
import { openArchive, type OpenOptions } from './open'
import { planEntry, type EntryPlan } from './plan'
import { httpRangeReader } from './range'
import { buildTree, initialExpanded, visibleRows, type Row, type Tree, type TreeNode } from './tree'
import { ArchiveError, type ArchiveEntry, type ArchiveHandle, type ArchiveIndex } from './types'
import { ZipError } from './zip'
import './archive.css'

// An archive's contents, read in the browser (zip, 7z, RAR, tar, tar.gz,
// gzip): listed by range requests where the format allows, one entry at a
// time on demand (docs/guide-files.md, "Looking inside an archive"). Only a
// .tar.gz listing (which costs reading the whole file) is kept for the session.

const ROW_HEIGHT = 34

type Listing =
  | { state: 'loading' }
  | { state: 'confirm'; bytes: number; label: string; stopped?: boolean }
  | { state: 'scanning'; read: number; total: number }
  | { state: 'ready'; handle: ArchiveHandle; tree: Tree }
  | { state: 'error'; title: string; message: string; retry: boolean }

/** The File System Access save dialog, where the browser has it. */
type SavePicker = (o: { suggestedName: string }) => Promise<{ createWritable(): Promise<WritableStreamLike> }>
function savePicker(): SavePicker | null {
  const w = window as unknown as { showSaveFilePicker?: SavePicker }
  return typeof w.showSaveFilePicker === 'function' ? w.showSaveFilePicker.bind(window) : null
}

function failure(e: unknown): Extract<Listing, { state: 'error' }> {
  if (e instanceof ArchiveError) {
    const titles: Record<ArchiveError['code'], string> = {
      'not-archive': 'This isn’t an archive this viewer can read',
      'too-large': 'This archive is too large to list here',
      unsupported: 'This kind of archive isn’t supported here',
      encrypted: 'This archive is encrypted',
      inconsistent: 'This archive looks damaged',
      timeout: 'Reading this archive took too long',
    }
    return { state: 'error', title: titles[e.code], message: e.message, retry: e.code === 'timeout' }
  }
  if (e instanceof ZipError) {
    const title = e.code === 'not-zip' ? 'This isn’t a zip archive this viewer can read' : e.code === 'too-large' ? 'This archive is too large to list here' : e.code === 'unsupported' ? 'This kind of zip isn’t supported here' : 'This archive looks damaged'
    return { state: 'error', title, message: e.message, retry: false }
  }
  return { state: 'error', title: 'The archive couldn’t be read', message: (e as Error)?.message || 'The connection dropped.', retry: true }
}

export default function ArchiveViewer(props: ViewerProps) {
  const { source, large, fallback, alternatives, onUnsupported } = props
  if (!large) return <>{fallback}</>
  // Not an archive after all, and another viewer can show the file: hand over to it (the host says why).
  return <Archive key={source.id} source={source} onNotZip={alternatives.length > 0 ? onUnsupported : undefined} />
}

/** Tests hand in their own 7z/RAR opener (the real one runs a WebAssembly decoder in a worker). */
export const openers: { sevenZip?: OpenOptions['sevenZip'] } = {}

function Archive({ source, onNotZip }: { source: MediaSource; onNotZip?: (reason: string) => void }) {
  // One reader per visit (the component is keyed by file version): it keeps a
  // signed URL, refreshed as it ages, and nothing outlives the viewer.
  const [reader] = useState(() => httpRangeReader(source))
  const [listing, setListing] = useState<Listing>({ state: 'loading' })
  const [attempt, setAttempt] = useState(0)
  const [open, setOpen] = useState<ArchiveEntry | null>(null)
  const [confirmed, setConfirmed] = useState(false)
  const scan = useRef<AbortController | null>(null)
  const [focusEntry, setFocusEntry] = useState<number | null>(null)
  // Single entries can be saved where the file can be downloaded, except through a
  // share link with a use limit: there only the archive's own download (counted) is offered.
  const canDownload = !!source.downloadHref && !source.downloadsCounted
  const download = useEntryDownload(listing.state === 'ready' ? listing.handle : null, source)
  // The host hands a new callback each render; the listing must not restart for that.
  const notZip = useRef(onNotZip)
  notZip.current = onNotZip

  useEffect(() => {
    const ac = new AbortController()
    scan.current = ac
    let last = 0
    setListing({ state: 'loading' })
    openArchive(reader, {
      name: source.name,
      key: source.id,
      signal: ac.signal,
      confirmed,
      sevenZip: openers.sevenZip,
      onScan: (read, total) => {
        const now = performance.now()
        if (now - last > 150) {
          last = now
          setListing({ state: 'scanning', read, total })
        }
      },
    }).then(
      (r) => {
        if (ac.signal.aborted) return
        if ('confirm' in r) setListing({ state: 'confirm', ...r.confirm })
        else setListing({ state: 'ready', handle: r.handle, tree: buildTree(r.handle.index.entries) })
      },
      (e: unknown) => {
        if (ac.signal.aborted) return
        const notArchive = (e instanceof ZipError && e.code === 'not-zip') || (e instanceof ArchiveError && e.code === 'not-archive')
        if (notArchive && notZip.current) notZip.current(e.message)
        else setListing(failure(e))
      },
    )
    return () => ac.abort()
  }, [reader, attempt, confirmed, source.name, source.id])

  if (listing.state === 'loading') return <PreviewLoading block />
  if (listing.state === 'confirm' || listing.state === 'scanning') {
    const scanning = listing.state === 'scanning'
    return (
      <div className="archive is-large">
        <ViewerProblem
          title={scanning ? 'Reading the archive to list it…' : listing.stopped ? 'Listing stopped' : 'This archive has no index'}
          icon="archive"
          actions={
            <>
              {scanning ? (
                <button
                  type="button"
                  className="btn btn-secondary btn-s"
                  onClick={() => {
                    scan.current?.abort()
                    setConfirmed(false)
                    setListing({ state: 'confirm', bytes: reader.size, label: '', stopped: true })
                  }}
                >
                  Stop
                </button>
              ) : (
                <button type="button" className="btn btn-primary btn-s" onClick={() => (confirmed ? setAttempt((n) => n + 1) : setConfirmed(true))}>
                  List it
                </button>
              )}
              {canDownload && (
                <a className="btn btn-secondary btn-s" href={source.downloadHref} download>
                  <Icon name="download" size={15} />
                  <span>Download the archive</span>
                </a>
              )}
            </>
          }
        >
          {scanning ? (
            <span role="status">
              Read {formatBytes(listing.read)} of {formatBytes(listing.total)}.
            </span>
          ) : (
            <>Listing this archive means reading all of it: {formatBytes(listing.bytes)}. List it?</>
          )}
        </ViewerProblem>
      </div>
    )
  }
  if (listing.state === 'error') {
    return (
      <div className="archive is-large">
        <ViewerProblem
          title={listing.title}
          tone="warn"
          icon="archive"
          actions={
            <>
              {listing.retry && (
                <button type="button" className="btn btn-secondary btn-s" onClick={() => setAttempt((n) => n + 1)}>
                  Try again
                </button>
              )}
              {canDownload && (
                <a className="btn btn-secondary btn-s" href={source.downloadHref} download>
                  <Icon name="download" size={15} />
                  <span>Download the archive</span>
                </a>
              )}
            </>
          }
        >
          {listing.message}
        </ViewerProblem>
      </div>
    )
  }
  const { handle, tree } = listing
  const index = handle.index
  return (
    <div className="archive is-large">
      {open ? (
        <EntryView
          key={open.index}
          entry={open}
          handle={handle}
          archive={source}
          canDownload={canDownload}
          onDownload={(blob) => download.start(open, blob)}
          onBack={() => {
            setFocusEntry(open.index)
            setOpen(null)
          }}
        />
      ) : (
        <Listing index={index} tree={tree} archive={source} canDownload={canDownload} focusEntry={focusEntry} onOpen={setOpen} onDownload={(e) => download.start(e)} />
      )}
      {download.status}
    </div>
  )
}

// --- the listing ------------------------------------------------------------

function Listing({ index, tree, archive, canDownload, focusEntry, onOpen, onDownload }: { index: ArchiveIndex; tree: Tree; archive: MediaSource; canDownload: boolean; focusEntry: number | null; onOpen: (e: ArchiveEntry) => void; onDownload: (e: ArchiveEntry) => void }) {
  const baseId = useId()
  const [expanded, setExpanded] = useState<Set<number>>(() => {
    const s = initialExpanded(tree)
    // Coming back from an entry: its folders open again.
    const back = focusEntry === null ? null : tree.nodes.find((n) => n.entry?.index === focusEntry && !n.isDir)
    for (let p = back?.parent; p && p.depth >= 0; p = p.parent) s.add(p.id)
    return s
  })
  const [query, setQuery] = useState('')
  const filter = useDeferredValue(query)
  const rows = useMemo(() => visibleRows(tree, expanded, filter), [tree, expanded, filter])
  const [active, setActive] = useState(() => Math.max(0, focusEntry === null ? 0 : rows.findIndex((r) => r.node.entry?.index === focusEntry && !r.node.isDir)))
  const at = Math.min(active, Math.max(0, rows.length - 1))
  const scroller = useRef<HTMLDivElement>(null)
  const treeEl = useRef<HTMLDivElement>(null)
  const v = useVirtualizer({ count: rows.length, getScrollElement: () => scroller.current, estimateSize: () => ROW_HEIGHT, overscan: 12 })
  const flagged = useMemo(() => index.entries.filter((e) => e.problems.length > 0 || e.unsafe).length, [index])

  useEffect(() => {
    if (focusEntry !== null) {
      treeEl.current?.focus()
      v.scrollToIndex(at, { align: 'center' })
    }
    // Only on arrival.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const toggle = (n: TreeNode, to?: boolean) =>
    setExpanded((cur) => {
      const next = new Set(cur)
      if (to ?? !next.has(n.id)) next.add(n.id)
      else next.delete(n.id)
      return next
    })
  const move = (i: number) => {
    const to = Math.max(0, Math.min(rows.length - 1, i))
    setActive(to)
    v.scrollToIndex(to)
  }
  const activate = (r: Row) => {
    if (r.node.isDir) {
      if (!filter) toggle(r.node)
    } else if (r.node.entry) onOpen(r.node.entry)
  }
  const onKey = (e: KeyboardEvent<HTMLDivElement>) => {
    const r = rows[at]
    if (!r) return
    const page = Math.max(1, Math.floor((scroller.current?.clientHeight ?? 400) / ROW_HEIGHT) - 1)
    switch (e.key) {
      case 'ArrowDown':
        move(at + 1)
        break
      case 'ArrowUp':
        move(at - 1)
        break
      case 'Home':
        move(0)
        break
      case 'End':
        move(rows.length - 1)
        break
      case 'PageDown':
        move(at + page)
        break
      case 'PageUp':
        move(at - page)
        break
      case 'ArrowRight':
        if (r.node.isDir && !r.expanded && !filter) toggle(r.node, true)
        else if (r.node.isDir && r.expanded) move(at + 1)
        break
      case 'ArrowLeft':
        if (r.node.isDir && r.expanded && !filter) toggle(r.node, false)
        else if (r.node.parent && r.node.parent.depth >= 0) move(rows.findIndex((x) => x.node === r.node.parent))
        break
      case 'Enter':
      case ' ':
        activate(r)
        break
      default:
        return
    }
    e.preventDefault()
  }

  const allDirs = () => new Set(tree.nodes.filter((n) => n.isDir && n.depth >= 0).map((n) => n.id))
  const rowId = (n: TreeNode) => `${baseId}-row-${n.id}`
  const activeRow = rows[at]
  const label = visibleName(archive.name)

  return (
    <>
      <header className="archive-head">
        <p className="archive-summary">
          <Icon name="archive" size={16} />
          <span>
            <strong>{plural(tree.files, 'file')}</strong>
            {tree.folders > 0 && ` in ${plural(tree.folders, 'folder')}`} · {formatBytes(index.totalSize)} unpacked · {formatBytes(index.fileSize)} archive · <span className="archive-format">{index.label}</span>
            {(index.format === '7z' || index.format === 'rar') && (
              <>
                {' · '}
                <a href="/licenses/sevenzip-wasm.txt" target="_blank" rel="noopener noreferrer">
                  read with 7-Zip (LGPL)
                </a>
              </>
            )}
          </span>
        </p>
        {index.access === 'sequential' && index.format !== 'gz' && <p className="archive-hint">This kind of archive has no index: opening an entry means reading the archive up to it, so entries far in can take a while.</p>}
        {index.solid && index.access === 'random' && <p className="archive-hint">This archive is solid: an entry is unpacked after the ones before it in its block, so some take longer to open.</p>}
        <div className="archive-tools">
          <label className="archive-filter">
            <Icon name="search" size={15} />
            <input className="input" type="search" value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Filter by name or folder" aria-label={`Filter the entries in ${label}`} aria-controls={`${baseId}-tree`} />
          </label>
          <button type="button" className="btn btn-ghost btn-s" onClick={() => setExpanded(allDirs())} disabled={!!filter || tree.folders === 0}>
            Open all
          </button>
          <button type="button" className="btn btn-ghost btn-s" onClick={() => setExpanded(new Set())} disabled={!!filter || tree.folders === 0}>
            Close all
          </button>
        </div>
        {flagged > 0 && (
          <p className="viewer-note" role="note">
            <Icon name="alert" size={14} />
            <span>{plural(flagged, 'entry', 'entries')} {flagged === 1 ? 'has' : 'have'} a suspicious name or data that doesn’t add up (marked below). They’re listed but not opened.</span>
          </p>
        )}
        {!canDownload && !archive.downloadHref && <p className="archive-hint">This link is for viewing: entries can be previewed, not downloaded.</p>}
        {!canDownload && archive.downloadHref && (
          <p className="archive-hint">
            This link counts downloads, so files can’t be saved one by one.{' '}
            <a href={archive.downloadHref} download>
              Download the archive to save its files.
            </a>
          </p>
        )}
        {index.comment && (
          <details className="archive-comment">
            <summary>Archive comment</summary>
            <pre>{visibleText(index.comment)}</pre>
          </details>
        )}
      </header>
      <div className="archive-cols" aria-hidden="true">
        <span>Name</span>
        <span className="archive-size">Size</span>
        <span className="archive-csize">Packed</span>
        <span className="archive-date">Modified</span>
        {canDownload && <span className="archive-act" />}
      </div>
      {rows.length === 0 ? (
        <p className="archive-empty" role="status">
          {tree.nodes.length <= 1 ? 'This archive is empty.' : `Nothing matches “${filter}”.`}
        </p>
      ) : (
        <div className="archive-scroll" ref={scroller}>
          <div
            id={`${baseId}-tree`}
            ref={treeEl}
            className="archive-tree"
            role="tree"
            aria-label={`Contents of ${label}`}
            tabIndex={0}
            aria-activedescendant={activeRow ? rowId(activeRow.node) : undefined}
            onKeyDown={onKey}
            style={{ height: v.getTotalSize() }}
          >
            {v.getVirtualItems().map((item) => {
              const r = rows[item.index]!
              const n = r.node
              const siblings = n.parent?.children ?? []
              return (
                <div
                  key={n.id}
                  id={rowId(n)}
                  role="treeitem"
                  aria-level={n.depth + 1}
                  aria-expanded={n.isDir ? r.expanded : undefined}
                  aria-selected={item.index === at}
                  aria-setsize={siblings.length}
                  aria-posinset={siblings.indexOf(n) + 1}
                  aria-label={rowLabel(n)}
                  className={`archive-row ${item.index === at ? 'is-active' : ''} ${n.flagged ? 'is-flagged' : ''}`}
                  style={{ transform: `translateY(${item.start}px)`, height: ROW_HEIGHT }}
                  onClick={() => {
                    setActive(item.index)
                    activate(r)
                  }}
                >
                  <span className="archive-name" style={{ paddingInlineStart: 6 + Math.min(n.depth, 24) * 16 }}>
                    {n.isDir ? <Icon name={r.expanded ? 'chevron-down' : 'chevron-right'} size={14} className="archive-twisty" /> : <span className="archive-twisty" />}
                    <Icon name={n.isDir ? 'folder' : n.entry?.kind === 'symlink' || n.entry?.kind === 'hardlink' ? 'link' : 'file'} size={16} />
                    <span className="archive-label" title={n.name}>
                      {n.name}
                    </span>
                    {n.flagged && <Icon name="alert" size={14} className="archive-flag" aria-hidden="true" />}
                  </span>
                  <span className="archive-size">{formatBytes(n.size)}</span>
                  <span className="archive-csize">{n.isDir ? '' : n.compressed === null ? '—' : formatBytes(n.compressed)}</span>
                  <span className="archive-date">{dateOf(n.entry)}</span>
                  {canDownload && (
                    <span className="archive-act">
                      {!n.isDir && n.entry?.kind === 'file' && (
                        <button
                          type="button"
                          className="icon-btn"
                          tabIndex={-1}
                          aria-label={`Download ${n.name}`}
                          title="Download this file"
                          onClick={(e) => {
                            e.stopPropagation()
                            onDownload(n.entry!)
                          }}
                        >
                          <Icon name="download" size={15} />
                        </button>
                      )}
                    </span>
                  )}
                </div>
              )
            })}
          </div>
        </div>
      )}
    </>
  )
}

function dateOf(e: ArchiveEntry | null): string {
  return e?.modified ? formatDateTime(e.modified.toISOString()) : ''
}

function rowLabel(n: TreeNode): string {
  const kind = n.entry?.kind === 'symlink' ? 'link, ' : n.entry?.kind === 'hardlink' ? 'hard link, ' : n.entry && n.entry.kind !== 'file' && !n.isDir ? 'special file, ' : ''
  const what = n.isDir ? `folder, ${plural(n.files, 'file')}, ${formatBytes(n.size)}` : `${kind}${formatBytes(n.size)}${n.entry?.modified ? `, modified ${dateOf(n.entry)}` : ''}`
  return `${n.name}, ${what}${n.flagged ? ', marked as suspicious' : ''}`
}

// --- one entry ----------------------------------------------------------------

type Opened = { state: 'working'; done: number; scanned?: number } | { state: 'ready'; blob: Blob; url: string; shown: number; partial: boolean } | { state: 'failed'; message: string }

const TEXT_VIEWERS = ['drive.text', 'drive.markdown', 'drive.csv']

function EntryView({ entry, handle, archive, canDownload, onBack, onDownload }: { entry: ArchiveEntry; handle: ArchiveHandle; archive: MediaSource; canDownload: boolean; onBack: () => void; onDownload: (blob?: Blob) => void }) {
  const plan = useMemo<EntryPlan>(() => planEntry(entry, viewers), [entry])
  const [opened, setOpened] = useState<Opened>({ state: 'working', done: 0 })
  const [unsupported, setUnsupported] = useState<string | null>(null)
  const back = useRef<HTMLButtonElement>(null)
  const name = visibleName(entry.segments[entry.segments.length - 1] ?? '')

  useEffect(() => back.current?.focus(), [])
  useEffect(() => {
    if (plan.kind !== 'preview') return
    const ac = new AbortController()
    let url: string | null = null
    let last = 0
    extractToBlob(handle, entry, plan.mime, {
      signal: ac.signal,
      maxBytes: PREVIEW_MAX_BYTES,
      onProgress: (done) => {
        // A few updates a second at most.
        const now = performance.now()
        if (now - last > 150) {
          last = now
          setOpened({ state: 'working', done })
        }
      },
      onScan: (read) => {
        const now = performance.now()
        if (now - last > 150) {
          last = now
          setOpened((o) => ({ state: 'working', done: o.state === 'working' ? o.done : 0, scanned: read }))
        }
      },
    }).then(
      (blob) => {
        // The text viewers read up to 512 KB: hand them the beginning (the whole entry stays for a download).
        const shown = TEXT_VIEWERS.includes(plan.viewer.id) && blob.size > TEXT_FETCH_LIMIT ? blob.slice(0, TEXT_FETCH_LIMIT, plan.mime) : blob
        url = URL.createObjectURL(shown)
        setOpened({ state: 'ready', blob, url, shown: shown.size, partial: shown !== blob })
      },
      (e: unknown) => !ac.signal.aborted && setOpened({ state: 'failed', message: e instanceof EntryError ? e.message : (e as Error)?.message || 'The entry couldn’t be read.' }),
    )
    return () => {
      ac.abort()
      if (url) URL.revokeObjectURL(url)
    }
  }, [plan, handle, entry])
  const slow = plan.kind === 'refused' ? null : handle.slowNote(entry)

  const crumbs = entry.segments.slice(0, -1).map(visibleName)
  const ready = opened.state === 'ready' ? opened : null
  const downloadButton = canDownload && plan.kind !== 'refused' && (
    <button type="button" className="btn btn-secondary btn-s" onClick={() => onDownload(ready?.blob)}>
      <Icon name="download" size={15} />
      <span>Download</span>
    </button>
  )

  let body: ReactNode
  if (plan.kind === 'refused') {
    body = <ViewerProblem title="This entry can’t be opened here" tone="warn" icon="lock">{plan.reason}</ViewerProblem>
  } else if (plan.kind === 'download') {
    body = (
      <ViewerProblem title="No preview for this entry" actions={downloadButton || undefined}>
        {plan.reason} {canDownload ? 'Download it to open it on your computer.' : archive.downloadHref ? 'Download the archive to save its files.' : 'This link doesn’t allow downloads.'}
      </ViewerProblem>
    )
  } else if (opened.state === 'failed' || unsupported) {
    body = <ViewerProblem title="This entry couldn’t be shown" tone="warn">{unsupported ?? (opened as { message: string }).message}</ViewerProblem>
  } else if (!ready) {
    body = (
      <div className="archive-progress" role="status">
        <PreviewLoading block />
        <span>
          {opened.state === 'working' && opened.scanned !== undefined && opened.done === 0
            ? `Reading the archive up to this entry: ${formatBytes(opened.scanned)} of ${formatBytes(handle.index.fileSize)}…`
            : `Unpacking ${formatBytes(opened.state === 'working' ? opened.done : 0)} of ${formatBytes(entry.size)}…`}
        </span>
      </div>
    )
  } else {
    const View = plan.viewer.component
    const entrySource: MediaSource = {
      id: `${archive.id}#${entry.index}`,
      name,
      mime: plan.mime,
      size: ready.shown,
      kind: 'file',
      src: ready.url,
      textKey: ['archive-entry', archive.id, entry.index, ready.url],
    }
    body = View ? (
      <PreviewBoundary onError={(m) => setUnsupported(m)}>
        <View
          source={entrySource}
          large
          features={{}}
          fallback={<MediaFallback name={name} mime={plan.mime} kind="file" large reason="This entry couldn’t be shown." />}
          onUnsupported={(reason) => setUnsupported(reason)}
          alternatives={[]}
        />
      </PreviewBoundary>
    ) : (
      <ViewerProblem title="No preview for this entry">There’s no preview for this kind of file.</ViewerProblem>
    )
  }

  return (
    <section className="archive-entry" aria-label={name}>
      <nav className="archive-crumbs" aria-label="Where this entry is">
        <button ref={back} type="button" className="btn btn-ghost btn-s" onClick={onBack}>
          <Icon name="chevron-left" size={15} />
          <span>All entries</span>
        </button>
        <ol>
          <li title={visibleName(archive.name)}>{visibleName(archive.name)}</li>
          {crumbs.map((c, i) => (
            <li key={i}>{c}</li>
          ))}
          <li aria-current="page">
            <strong>{name}</strong>
          </li>
        </ol>
        <span className="archive-crumbs-meta">{formatBytes(entry.size)}</span>
        {plan.kind === 'preview' && downloadButton}
      </nav>
      {slow && <p className="archive-hint">{slow}</p>}
      {plan.kind === 'preview' && plan.note && <p className="archive-hint">{plan.note}</p>}
      {ready?.partial && <p className="archive-hint">Showing the first {formatBytes(ready.shown)} of {formatBytes(ready.blob.size)}. Download the entry to see all of it.</p>}
      {entry.unsafe && <p className="archive-hint">This entry’s stored name has {entry.unsafe}; it is shown, and saved, by its last part only.</p>}
      <div className="archive-entry-stage">{body}</div>
    </section>
  )
}

/** A preview that throws shows a note instead of taking the archive view down with it. */
class PreviewBoundary extends Component<{ children: ReactNode; onError: (message: string) => void }, { failed: boolean }> {
  override state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  override componentDidCatch(error: unknown) {
    this.props.onError((error as Error)?.message?.slice(0, 160) || 'The preview stopped.')
  }
  override render() {
    return this.state.failed ? null : this.props.children
  }
}

// --- saving one entry -------------------------------------------------------------

/** Saving entries, one at a time, with progress and a way to stop. */
function useEntryDownload(archive: ArchiveHandle | null, source: MediaSource) {
  const [job, setJob] = useState<{ name: string; done: number; total: number; ac: AbortController } | null>(null)
  const [message, setMessage] = useState<{ text: string; tone: 'info' | 'warn' } | null>(null)
  const jobRef = useRef(job)
  jobRef.current = job
  useEffect(() => () => jobRef.current?.ac.abort(), [])

  const start = useCallback(
    (e: ArchiveEntry, ready?: Blob) => {
      if (!archive || jobRef.current || !source.downloadHref || source.downloadsCounted) return
      const name = safeDownloadName(e.segments)
      const picker = !ready && e.size > PREVIEW_MAX_BYTES ? savePicker() : null
      if (!ready && e.size > BLOB_SAVE_MAX_BYTES && !picker) {
        setMessage({ text: `${name} is ${formatBytes(e.size)}: too large to unpack in this browser. Download the whole archive, or use a browser that can save straight to disk (Chrome or Edge).`, tone: 'warn' })
        return
      }
      const ac = new AbortController()
      const progress = (done: number) => setJob((j) => (j && j.ac === ac ? { ...j, done } : j))
      setMessage(null)
      setJob({ name, done: 0, total: e.size, ac })
      const run = async () => {
        // The save dialog first, while the click still counts as the person's.
        const file = picker ? await picker({ suggestedName: name }) : null
        // Saving reads through a download URL of its own, so it is recorded as a
        // download (file.downloaded; a counted use on a share link), not a preview.
        const record = source.resolveDownloadSrc
        if (ready) {
          if (record) await record(ac.signal)
          saveBlob(ready, name)
          return
        }
        const from = record ? archive.withReader(httpRangeReader({ size: source.size, src: source.src, resolveSrc: record })) : archive
        if (file) await extractToWritable(from, e, await file.createWritable(), { signal: ac.signal, onProgress: progress })
        else saveBlob(await extractToBlob(from, e, 'application/octet-stream', { signal: ac.signal, onProgress: progress, maxBytes: BLOB_SAVE_MAX_BYTES }), name)
      }
      run().then(
        () => setMessage({ text: `Saved ${name}.`, tone: 'info' }),
        (x: unknown) => {
          if ((x as Error)?.name === 'AbortError') setMessage(ac.signal.aborted ? { text: 'Stopped.', tone: 'info' } : null)
          else setMessage({ text: `${name} wasn’t saved: ${(x as Error)?.message ?? 'it couldn’t be read.'}`, tone: 'warn' })
        },
      ).finally(() => setJob((j) => (j?.ac === ac ? null : j)))
    },
    [archive, source],
  )

  const status = (
    <div className="archive-status" role="status" aria-live="polite">
      {job && (
        <>
          <span>
            Unpacking {job.name}: {formatBytes(job.done)} of {formatBytes(job.total)}
          </span>
          <progress max={job.total || 1} value={job.done} aria-label={`Unpacking ${job.name}`} />
          <button type="button" className="btn btn-ghost btn-s" onClick={() => job.ac.abort()}>
            Stop
          </button>
        </>
      )}
      {!job && message && <span className={message.tone === 'warn' ? 'archive-status-warn' : ''}>{message.text}</span>}
    </div>
  )
  return { start, status }
}

/** Hands a Blob to the browser as a download (never opened: the type is octet-stream), then lets it go. */
function saveBlob(blob: Blob, name: string) {
  const file = blob.type === 'application/octet-stream' ? blob : new Blob([blob], { type: 'application/octet-stream' })
  const url = URL.createObjectURL(file)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 60_000)
}
