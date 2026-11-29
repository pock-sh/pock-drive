import { useState } from 'react'
import type { NodeKind } from '../api/types'
import { KIND_LABEL, fileKind } from '../lib/format'
import { FileIcon } from '../components/FileIcon'
import { Icon } from '../components/Icon'
import { Spinner } from '../components/ui'

// What every viewer shares: the spinner while it starts and the card shown
// when there is nothing to draw (moved from components/Preview.tsx).

export function PreviewLoading({ block }: { block?: boolean }) {
  return (
    <div className={`preview-loading ${block ? 'is-block' : ''}`}>
      <Spinner size={20} label="Loading preview" />
    </div>
  )
}

export function MediaFallback({
  name,
  mime,
  kind,
  reason,
  large,
  thumbnailSrc,
  restricted,
  downloadHref,
}: {
  name: string
  mime: string
  kind: NodeKind
  reason?: string
  large?: boolean
  thumbnailSrc?: string | null
  restricted?: boolean
  downloadHref?: string
}) {
  const [thumbFailed, setThumbFailed] = useState(false)
  const k = fileKind(kind, mime, name)
  if (thumbnailSrc && !thumbFailed && kind === 'file' && !reason) {
    return (
      <div className={`preview preview-image ${large ? 'is-large' : ''}`}>
        <img src={thumbnailSrc} alt={`Thumbnail of ${name}`} onError={() => setThumbFailed(true)} />
      </div>
    )
  }
  return (
    <div className={`preview preview-none ${large ? 'is-large' : ''}`}>
      <FileIcon kind={kind} mime={mime} name={name} size={large ? 72 : 48} restricted={restricted} />
      <span className="preview-none-label">{reason ?? (kind === 'folder' ? 'Folder' : `${KIND_LABEL[k]}. No preview for this file type.`)}</span>
      {downloadHref && (
        <a className="btn btn-primary btn-m" href={downloadHref} download>
          <Icon name="download" size={17} />
          <span>Download</span>
        </a>
      )}
    </div>
  )
}
