import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { askPage, derivativeUrl, govApi, govKeys, type Derivatives } from '../api/governance'
import { clampPage, initialPage, metadataNote, metadataRows, metadataTitle, pageBlock, pollPage } from '../lib/aec'
import { usePref } from '../lib/theme'
import { Icon } from './Icon'
import { IconButton, Spinner } from './ui'

// AEC previews: the PDF page strip, the worker's preview image for files the
// browser can't draw (HEIC, raw, TIFF, DXF/DWG, point clouds) and a compact
// panel of what the worker read from the file.

/** Which file version's derivatives to show. */
export interface DerivativeTarget {
  nodeId: string
  versionId?: string | null
  /** Uploaded moments ago: the worker may not have written anything yet, so look again. */
  fresh?: boolean
}

export function useDerivatives(t: DerivativeTarget | null | undefined) {
  return useQuery({
    queryKey: govKeys.derivatives(t?.nodeId ?? '', t?.versionId),
    queryFn: ({ signal }) => govApi.derivatives(t!.nodeId, t!.versionId, signal),
    enabled: !!t,
    staleTime: 30_000,
    retry: false,
    // Fresh uploads: the worker writes metadata a few seconds after the version lands.
    refetchInterval: (q) => (t?.fresh && q.state.data && !q.state.data.metadata && !(q.state.data.items ?? []).length && q.state.dataUpdateCount < 8 ? 4000 : false),
  })
}

function hasKind(d: Derivatives | undefined, kind: string) {
  return !!d?.items?.some((i) => i.kind === kind)
}

function Loading() {
  return (
    <div className="preview-loading">
      <Spinner size={20} label="Loading preview" />
    </div>
  )
}

/**
 * The worker's 2048 px preview instead of the raw bytes. Falls back to
 * `fallback` (the thumbnail or a file icon) while there isn't one.
 */
export function DerivedPreview({ target, fallback, children }: { target: DerivativeTarget; fallback: ReactNode; children: (src: string, onFail: () => void) => ReactNode }) {
  const q = useDerivatives(target)
  const [failed, setFailed] = useState(false)
  if (q.isPending) {
    return (
      <div className="preview preview-image">
        <Loading />
      </div>
    )
  }
  if (failed || !hasKind(q.data, 'preview')) return <>{fallback}</>
  return <>{children(derivativeUrl(target.nodeId, 'preview', q.data!.version_id), () => setFailed(true))}</>
}

/** The page a PDF preview is on: from a citation ("page=3" / ?page=3), else none (the viewer's own first page). */
export function usePdfPage(fragment?: string): [number | null, (n: number) => void] {
  const [page, setPage] = useState<number | null>(() => initialPage(fragment, typeof window === 'undefined' ? null : window.location.search))
  const frag = useRef(fragment)
  useEffect(() => {
    if (frag.current === fragment) return
    frag.current = fragment
    const p = initialPage(fragment)
    if (p) setPage(p)
  }, [fragment])
  return [page, setPage]
}

type BlockState = 'polling' | 'failed'

/**
 * PDF pages: Page n of N with previous/next, and a strip of page
 * thumbnails beside it (one row, so the document keeps the height; it can be
 * hidden, and that sticks). Pages past the first block are drawn on request: the first
 * missing page of a block asks the server (202 → wait Retry-After, ask again),
 * then the page list is refetched for the whole block.
 */
export function PdfPageStrip({ target, page, onPage }: { target: DerivativeTarget; page: number | null; onPage: (n: number) => void }) {
  const q = useDerivatives(target)
  const qc = useQueryClient()
  const count = Math.max(0, Math.floor(Number(q.data?.metadata?.page_count) || 0))
  const drawn = useMemo(() => new Set(q.data?.pages ?? []), [q.data?.pages])
  const [blocks, setBlocks] = useState<Record<number, BlockState>>({})
  const inflight = useRef(new Map<number, AbortController>())
  const stripRef = useRef<HTMLOListElement>(null)
  const [thumbs, setThumbs] = usePref<'open' | 'closed'>('pdf-thumbs', 'open', ['open', 'closed'])
  const showThumbs = thumbs === 'open'
  const current = clampPage(page ?? 1, count)
  const versionId = q.data?.version_id ?? target.versionId

  useEffect(() => {
    const live = inflight.current
    return () => {
      for (const c of live.values()) c.abort()
      live.clear()
    }
  }, [target.nodeId, versionId])

  const want = useCallback(
    (n: number) => {
      if (n < 1 || n > count || drawn.has(n)) return
      const b = pageBlock(n)
      if (inflight.current.has(b) || blocks[b] === 'failed') return
      const ctl = new AbortController()
      inflight.current.set(b, ctl)
      setBlocks((s) => ({ ...s, [b]: 'polling' }))
      void pollPage((signal) => askPage(target.nodeId, n, versionId, signal), { signal: ctl.signal })
        .then(async (url) => {
          if (url) await qc.invalidateQueries({ queryKey: govKeys.derivatives(target.nodeId, target.versionId) })
          setBlocks((s) => {
            const next = { ...s }
            if (url) delete next[b]
            else next[b] = 'failed'
            return next
          })
        })
        .catch(() => {
          if (!ctl.signal.aborted) setBlocks((s) => ({ ...s, [b]: 'failed' }))
        })
        .finally(() => {
          if (inflight.current.get(b) === ctl) inflight.current.delete(b)
        })
    },
    [count, drawn, blocks, target.nodeId, target.versionId, versionId, qc],
  )

  // The page on screen is always worth drawing.
  useEffect(() => {
    if (count) want(current)
  }, [current, count, want])

  // Keep the current thumbnail in view.
  useEffect(() => {
    const el = stripRef.current?.querySelector<HTMLElement>(`[data-page="${current}"]`)
    el?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [current, count, showThumbs])

  // Placeholders scrolled into view ask for their block.
  const wantRef = useRef(want)
  wantRef.current = want
  useEffect(() => {
    const root = stripRef.current
    if (!root || typeof IntersectionObserver === 'undefined') return
    const io = new IntersectionObserver(
      (entries) => {
        for (const e of entries) if (e.isIntersecting) wantRef.current(Number((e.target as HTMLElement).dataset.page))
      },
      { root, rootMargin: '0px 200px' },
    )
    for (const el of root.querySelectorAll<HTMLElement>('[data-missing]')) io.observe(el)
    return () => io.disconnect()
  }, [count, drawn, showThumbs])

  if (!count) return null
  const go = (n: number) => onPage(clampPage(n, count))

  return (
    <div
      className={`pdf-pages ${showThumbs ? '' : 'is-collapsed'}`}
      onKeyDown={(e) => {
        // Arrows here turn pages, not files.
        if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
        if ((e.target as HTMLElement).tagName === 'INPUT') return
        e.stopPropagation()
        e.preventDefault()
        go(current + (e.key === 'ArrowRight' ? 1 : -1))
      }}
    >
      <div className="pdf-pages-bar">
        <IconButton icon="chevron-left" label="Previous page" size={16} disabled={current <= 1} onClick={() => go(current - 1)} />
        <label className="pdf-pages-at">
          <span>Page</span>
          <PageInput value={current} max={count} onChange={go} />
          <span>of {count.toLocaleString('en-AU')}</span>
        </label>
        <IconButton icon="chevron-right" label="Next page" size={16} disabled={current >= count} onClick={() => go(current + 1)} />
        {blocks[pageBlock(current)] === 'polling' && !drawn.has(current) && (
          <span className="pdf-pages-status" role="status">
            <Spinner size={12} /> Drawing pages {pageBlock(current) * 24 + 1}–{Math.min(count, pageBlock(current) * 24 + 24)}…
          </span>
        )}
        <IconButton className="pdf-pages-toggle" icon="grid" label="Page thumbnails" size={16} pressed={showThumbs} onClick={() => setThumbs(showThumbs ? 'closed' : 'open')} />
      </div>
      {showThumbs && (
        <ol className="pdf-strip" ref={stripRef} aria-label="Pages">
          {Array.from({ length: count }, (_, i) => i + 1).map((n) => {
            const ready = drawn.has(n)
            const state = blocks[pageBlock(n)]
            return (
              <li key={n}>
                <button
                  type="button"
                  className={`pdf-thumb ${n === current ? 'is-on' : ''}`}
                  aria-current={n === current ? 'page' : undefined}
                  aria-label={`Page ${n}`}
                  data-page={n}
                  data-missing={ready ? undefined : ''}
                  onClick={() => go(n)}
                >
                  {ready ? (
                    <img src={derivativeUrl(target.nodeId, `page-${n}`, versionId)} alt="" loading="lazy" draggable={false} />
                  ) : (
                    <span className="pdf-thumb-wait" aria-hidden="true">
                      {state === 'polling' ? <Spinner size={14} /> : state === 'failed' ? <Icon name="minus-circle" size={14} /> : null}
                    </span>
                  )}
                  <span className="pdf-thumb-n">{n}</span>
                </button>
              </li>
            )
          })}
        </ol>
      )}
    </div>
  )
}

function PageInput({ value, max, onChange }: { value: number; max: number; onChange: (n: number) => void }) {
  const [text, setText] = useState(String(value))
  useEffect(() => setText(String(value)), [value])
  const commit = () => {
    const n = Number(text)
    if (Number.isFinite(n) && n >= 1) onChange(n)
    else setText(String(value))
  }
  return (
    <input
      className="input pdf-pages-input"
      type="number"
      inputMode="numeric"
      min={1}
      max={max}
      value={text}
      aria-label="Page number"
      onChange={(e) => setText(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === 'Enter') {
          e.preventDefault()
          commit()
        }
      }}
    />
  )
}

/**
 * What the worker read from the file (page count and sheet size, camera,
 * DXF layers, IFC storeys, point counts…), and why there's no preview
 * when there isn't one. In the big preview it's a small "File info" toggle.
 */
export function FileMetadataPanel({ target, large, drawnHere }: { target: DerivativeTarget; large?: boolean; drawnHere?: boolean }) {
  const q = useDerivatives(target)
  const meta = q.data?.metadata
  const rows = useMemo(() => metadataRows(meta), [meta])
  // The worker's "no preview" note is about its still picture: a file the
  // browser draws itself (a glTF model, a point cloud) is shown all the same.
  const note = drawnHere ? null : metadataNote(meta)
  if (!meta || (!rows.length && !note)) return null
  const body = (
    <>
      {note && (
        <p className="aec-meta-note">
          <Icon name="info" size={14} />
          <span>{note}</span>
        </p>
      )}
      {rows.length > 0 && (
        <dl className="aec-meta-list">
          {rows.map((r) => (
            <div key={r.label} className="aec-meta-row">
              <dt>{r.label}</dt>
              <dd title={r.value}>{r.value}</dd>
            </div>
          ))}
        </dl>
      )}
    </>
  )
  if (large) {
    return (
      <details className="aec-meta is-floating">
        <summary aria-label={`${metadataTitle(meta)} details`} title="File info">
          <Icon name="info" size={16} />
          <span className="aec-meta-summary">{metadataTitle(meta)}</span>
        </summary>
        <div className="aec-meta-card">{body}</div>
      </details>
    )
  }
  return (
    <section className="aec-meta" aria-label="File details">
      <h3 className="aec-meta-h">{metadataTitle(meta)}</h3>
      {body}
    </section>
  )
}
