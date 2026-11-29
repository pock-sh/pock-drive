import { useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { PdfPageStrip, usePdfPage } from '../../components/AecPreview'
import { PreviewLoading } from '../common'
import type { MediaSource } from '../source'
import type { ViewerProps } from '../types'

function PdfPreview({ source: s, large, frag }: { source: MediaSource; large: boolean; frag: string }) {
  const [loaded, setLoaded] = useState(false)
  // The browser's own viewer, in an iframe of the signed URL. Signed URLs are
  // short-lived, so don't keep one around after the preview closes.
  const signed = useQuery({
    queryKey: ['signed', s.id],
    queryFn: ({ signal }) => s.resolveSrc!(signal),
    enabled: !!s.resolveSrc,
    staleTime: 60_000,
    gcTime: 0,
    retry: false,
  })
  const url = s.resolveSrc ? (signed.isError ? s.src : signed.data) : s.src
  // The page strip (big preview of drive files): a chosen page reopens the viewer there.
  const [page, setPage] = usePdfPage(frag.slice(1) || undefined)
  const strip = large && s.derivatives
  // With the strip, it is the one set of page controls: the browser's own toolbar
  // and thumbnails (Chrome, Edge) stay hidden. Ctrl+scroll still zooms.
  const at = strip ? `#${page ? `page=${page}&` : ''}toolbar=0&navpanes=0` : frag
  // Some browsers never fire load for a PDF they hand to a plugin: don't keep it hidden for good.
  useEffect(() => {
    if (loaded || !url) return
    const t = setTimeout(() => setLoaded(true), 8000)
    return () => clearTimeout(t)
  }, [loaded, at, url])
  return (
    <div className={`preview preview-pdf ${large ? 'is-large' : ''} ${strip ? 'has-pages' : ''}`}>
      <div className={`pdf-frame ${loaded ? 'is-loaded' : ''}`}>
        {url && <iframe key={`${s.id}${at}`} src={`${url}${at}`} title={`Preview of ${s.name}`} onLoad={() => setLoaded(true)} />}
        {!loaded && <PreviewLoading />}
      </div>
      {strip && (
        <PdfPageStrip
          target={s.derivatives!}
          page={page}
          onPage={(n) => {
            if (n === page) return
            setLoaded(false)
            setPage(n)
          }}
        />
      )}
    </div>
  )
}

/**
 * A PDF in the browser's own viewer (#page=N opens there). Never a blob: or
 * data: URL: those have the drive's own origin, and the browser's PDF viewer
 * won't run in the sandboxed frame they would need (archive entries plan PDFs
 * as downloads, archive/plan.ts); here that is refused, not framed.
 */
export function PdfViewer({ source, large, fragment, fallback }: ViewerProps) {
  if (!source.resolveSrc && /^(blob|data):/i.test(source.src)) return <>{fallback}</>
  return <PdfPreview source={source} large={large} frag={fragment ? `#${fragment}` : ''} />
}
