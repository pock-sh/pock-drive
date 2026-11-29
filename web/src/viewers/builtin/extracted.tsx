import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Icon } from '../../components/Icon'
import { KIND_LABEL, fileKind } from '../../lib/format'
import { groupChunks } from '../../lib/preview'
import { MediaFallback, PreviewLoading } from '../common'
import type { MediaSource } from '../source'
import type { ViewerProps } from '../types'

export function ExtractedPreview({ source: s, restricted }: { source: MediaSource; restricted?: boolean }) {
  const [thumbFailed, setThumbFailed] = useState(false)
  const q = useQuery({ queryKey: [...s.textKey, 'chunks'], staleTime: 60_000, queryFn: () => s.loadChunks!() })
  if (q.isPending) return <PreviewLoading block />
  const sections = q.isSuccess ? groupChunks(q.data) : []
  if (sections.length === 0) {
    const reason = s.indexed === 'pending' ? 'The text of this file is still being extracted. Check back in a moment.' : undefined
    return <MediaFallback name={s.name} mime={s.mime} kind={s.kind} thumbnailSrc={s.thumbnailSrc} large restricted={restricted} reason={reason} downloadHref={s.downloadHref} />
  }
  return (
    <div className="preview preview-text preview-extracted is-large">
      <div className="preview-scroll">
        <div className="extracted">
          {s.thumbnailSrc && !thumbFailed && <img className="extracted-thumb" src={s.thumbnailSrc} alt={`Thumbnail of ${s.name}`} onError={() => setThumbFailed(true)} />}
          <p className="extracted-note">
            <Icon name="info" size={14} />
            Text extracted from this {KIND_LABEL[fileKind(s.kind, s.mime, s.name)].toLowerCase()}. Formatting and images aren’t shown.
          </p>
          {sections.map((sec) => (
            <section key={sec.key} className="extracted-section">
              {sec.label && <h3 className="extracted-label">{sec.label}</h3>}
              <p>{sec.text}</p>
            </section>
          ))}
        </div>
      </div>
    </div>
  )
}

/** Office documents (and anything indexed): the worker's extracted text. Large preview only. */
export function ExtractedViewer({ source, restricted }: ViewerProps) {
  return <ExtractedPreview source={source} restricted={restricted} />
}
