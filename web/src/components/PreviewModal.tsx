import { useLayoutEffect, useRef } from 'react'
import { contentUrl } from '../api/client'
import type { DriveNode } from '../api/types'
import { formatBytes, formatDateTime, formatRelative } from '../lib/format'
import { needsRestore } from '../lib/archive'
import { generatedSize, rowStateText } from '../lib/generated'
import { isTypingTarget } from '../lib/keys'
import type { StepState } from '../lib/preview'
import { usePref } from '../lib/theme'
import { NodeTabs } from './DetailsPanel'
import { FileIcon } from './FileIcon'
import { Icon } from './Icon'
import { NodeMetadata, Preview } from './Preview'
import { openModal } from '../lib/modals'
import { Badge, Button, IconButton } from './ui'

/**
 * A file preview over the folder view. Native <dialog> in the top layer: the
 * page behind is inert (focus stays inside), Escape and a click on the dim
 * backdrop close it. ← → step through the listing's files in its sort order;
 * the owner keeps ?preview=<id> in the URL so it's linkable and Back closes it.
 */
export function PreviewModal({
  node,
  step,
  fragment,
  onStep,
  onClose,
  onShare,
  onDownload,
  tagsFromListing = false,
}: {
  node: DriveNode
  /** `node` is the listed item itself (not a shortcut's original): a missing `tags` field means none. */
  tagsFromListing?: boolean
  step: StepState
  fragment?: string
  onStep: (id: string) => void
  onClose: () => void
  onShare: (n: DriveNode) => void
  onDownload: (n: DriveNode) => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const closeBtn = useRef<HTMLButtonElement>(null)
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const [side, setSide] = usePref<'open' | 'closed'>('preview-details', 'closed', ['open', 'closed'])
  const sideOpen = side === 'open'

  useLayoutEffect(() => {
    const d = ref.current
    if (!d) return
    const close = openModal(d)
    closeBtn.current?.focus()
    return close
  }, [])

  const v = node.current_version
  const readable = node.can.read
  const archived = needsRestore(node.archive)

  return (
    <dialog
      ref={ref}
      className="pv"
      aria-label={`Preview of ${node.name}`}
      onCancel={(e) => {
        e.preventDefault()
        closeRef.current()
      }}
      onMouseDown={(e) => {
        // The dialog element itself is the dim area around the panel.
        if (e.target === ref.current) closeRef.current()
      }}
      onKeyDown={(e) => {
        e.stopPropagation()
        const t = e.target as HTMLElement
        if (isTypingTarget(t) || t.tagName === 'VIDEO' || t.tagName === 'AUDIO' || t.closest('[role="tablist"]')) return
        if (e.altKey || e.metaKey || e.ctrlKey) return
        if (e.key === 'ArrowRight' && step.next) {
          e.preventDefault()
          onStep(step.next)
        } else if (e.key === 'ArrowLeft' && step.prev) {
          e.preventDefault()
          onStep(step.prev)
        }
      }}
    >
      <div className="pv-panel">
        <header className="pv-head">
          <FileIcon kind={node.kind} mime={node.mime} name={node.name} size={24} restricted={node.restricted} generated={!!node.generated} />
          <div className="pv-title">
            <strong title={node.name}>{node.name}</strong>
            <span className="pv-meta">
              <span>{node.generated ? generatedSize(node) : formatBytes(node.size)}</span>
              {node.generated ? (
                <span>{rowStateText(node.generated) ?? 'Generated'}</span>
              ) : (
                <span title={formatDateTime(node.updated_at)}>Modified {formatRelative(node.updated_at, undefined, { past: true })}</span>
              )}
              {v && (
                <Badge tone={v.number > 1 ? 'accent' : 'neutral'} title={`Version ${v.number}, ${formatDateTime(v.created_at)}`}>
                  v{v.number}
                </Badge>
              )}
              {step.count > 1 && step.index >= 0 && (
                <span className="pv-count">
                  {step.index + 1} of {step.count}
                </span>
              )}
            </span>
          </div>
          <div className="pv-actions">
            {!node.generated && (
              <Button size="s" variant="ghost" icon="share" onClick={() => onShare(node)} className="pv-hide-narrow">
                {node.can.share ? 'Share' : 'Access'}
              </Button>
            )}
            {readable && archived && (
              <span className="icon-btn pv-hide-narrow" role="link" aria-disabled="true" aria-label="Open in new tab" title="Restore this file to open it">
                <Icon name="external" size={18} />
              </span>
            )}
            {readable && !archived && !(node.generated && node.generated.state !== 'built') && (
              <a className="icon-btn pv-hide-narrow" href={contentUrl(node.id, { disposition: 'inline', version: v?.id })} target="_blank" rel="noopener noreferrer" aria-label="Open in new tab" title="Open in new tab">
                <Icon name="external" size={18} />
              </a>
            )}
            <Button size="s" icon="download" onClick={() => onDownload(node)} disabled={!readable || archived} title={archived ? 'Restore this file to download it' : undefined}>
              Download
            </Button>
            <IconButton icon="panel" label={sideOpen ? 'Hide details' : 'Show details'} pressed={sideOpen} onClick={() => setSide(sideOpen ? 'closed' : 'open')} />
            <IconButton ref={closeBtn} icon="x" label="Close preview (Esc)" onClick={() => closeRef.current()} />
          </div>
        </header>
        <div className={`pv-body ${sideOpen ? 'has-side' : ''}`}>
          <div className={`pv-stage ${step.count > 1 ? 'has-nav' : ''}`}>
            <Preview key={node.id} node={node} large fragment={fragment} info={!sideOpen} />
            {step.count > 1 && (
              <>
                <IconButton className="pv-nav pv-prev" icon="chevron-left" label="Previous file (←)" size={22} disabled={!step.prev} onClick={() => step.prev && onStep(step.prev)} />
                <IconButton className="pv-nav pv-next" icon="chevron-right" label="Next file (→)" size={22} disabled={!step.next} onClick={() => step.next && onStep(step.next)} />
              </>
            )}
          </div>
          {sideOpen && (
            <aside className="pv-side" aria-label="Details">
              <NodeTabs key={node.id} node={node} tagsFromListing={tagsFromListing} after={<NodeMetadata node={node} />} />
            </aside>
          )}
        </div>
      </div>
    </dialog>
  )
}
