import { useEffect, useMemo, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, contentUrl, isApiError, downloadUrl, thumbnailUrl } from '../api/client'
import { keys } from '../api/queries'
import type { DriveNode } from '../api/types'
import { FileMetadataPanel } from './AecPreview'
import { rendererFor } from '../lib/preview'
import { ArchivedPreview } from './Archive'
import { GeneratedPending, needsGenerating } from './Generated'
import { needsRestore, useArchiveEnabled } from '../lib/archive'
import { MediaFallback } from '../viewers/common'
import type { MediaSource } from '../viewers/source'
import type { Surface, ViewerFeatures } from '../viewers/types'
import { ViewerHost } from '../viewers/ViewerHost'

// The drive's file preview. Which viewer draws a file is the viewer
// registry's choice (web/src/viewers, docs/viewers.md); this file keeps the
// gates in front of it (no read right, generating, archived) and its inputs.

export { MediaFallback } from '../viewers/common'
export type { MediaSource } from '../viewers/source'

export function nodeSource(node: DriveNode): MediaSource {
  const version = node.current_version?.id
  return {
    id: `${node.id}:${version ?? ''}`,
    name: node.name,
    mime: node.mime,
    size: node.size,
    kind: node.kind,
    src: contentUrl(node.id, { disposition: 'inline', version }),
    resolveSrc: (signal) => api.signedContentUrl(node.id, { disposition: 'inline', version }, signal),
    thumbnailSrc: node.thumbnail ? thumbnailUrl(node) : null,
    momentUrl: version ? seconds => {
      const url = new URL(`/n/${encodeURIComponent(node.id)}`, window.location.origin)
      url.searchParams.set('version', version)
      url.hash = `t=${Number(seconds.toFixed(6))}`
      return url.href
    } : undefined,
    textKey: keys.text(node.id, version),
    loadChunks: async () => (await api.text(node.id, version)).chunks,
    indexed: node.indexed,
    downloadHref: downloadUrl(node.id, { version }),
    resolveDownloadSrc: (signal) => api.signedContentUrl(node.id, { disposition: 'attachment', version }, signal),
    derivatives:
      node.kind === 'file'
        ? {
            nodeId: node.id,
            versionId: version,
            // New, or its processing was waiting: opening it starts that work
            // now (docs/api.md "Deferred processing"), so look again shortly.
            fresh:
              (!!node.current_version && Date.now() - Date.parse(node.current_version.created_at) < 120_000) ||
              node.index_state === 'low_priority' ||
              node.index_state === 'not_processed',
          }
        : undefined,
  }
}

/**
 * Inline preview of a file in the drive. `info={false}`: the file info (camera,
 * layers, Revit category…) is shown elsewhere, by NodeMetadata in a side panel.
 */
export function Preview({ node, large = false, fragment, info = true }: { node: DriveNode; large?: boolean; fragment?: string; info?: boolean }) {
  const qc = useQueryClient()
  const archiveOn = useArchiveEnabled()
  const config = useQuery({ queryKey: keys.config, queryFn: api.config, staleTime: Infinity })
  const databases = config.data?.databases
  const features = useMemo<ViewerFeatures>(() => (databases ? { databases } : {}), [databases])
  // The restore window can end (or the file be archived) while this is open: the original then answers 409 `archived`.
  const [flipped, setFlipped] = useState<DriveNode | null>(null)
  const asked = useRef(false)
  const checkRef = useRef<(sure: boolean) => Promise<void>>(async () => {})
  const nodeRef = useRef(node)
  nodeRef.current = node
  useEffect(() => {
    setFlipped(null)
    asked.current = false
  }, [node.id, node.current_version?.id, node.archive?.state, node.archive?.tier])
  useEffect(() => {
    const check = async (sure: boolean) => {
      if (asked.current || !archiveOn) return
      asked.current = true
      const n = nodeRef.current
      void qc.invalidateQueries({ queryKey: keys.node(n.id) })
      try {
        const fresh = (await api.node(n.id)).node
        if (needsRestore(fresh.archive)) setFlipped({ ...n, archive: fresh.archive })
        else if (sure) setFlipped({ ...n, archive: { tier: 'deep', state: 'archived', since: '', restore_expires_at: null } })
        else asked.current = false
      } catch {
        if (sure) setFlipped({ ...n, archive: { tier: 'deep', state: 'archived', since: '', restore_expires_at: null } })
        else asked.current = false
      }
    }
    checkRef.current = check
    return qc.getQueryCache().subscribe((ev) => {
      if (ev.type !== 'updated' || ev.action.type !== 'error') return
      const err = ev.action.error
      if (isApiError(err) && err.isArchived && JSON.stringify(ev.query.queryKey).includes(nodeRef.current.id)) void check(true)
    })
  }, [qc, archiveOn])
  if (!node.can.read) return <MediaFallback name={node.name} mime={node.mime} kind={node.kind} reason="You can’t open this file." large={large} />
  // A generated file not made yet: its progress until the stream says it's ready, then the file.
  if (needsGenerating(node)) return <GeneratedPending node={node} large={large} />
  // A deep-archived original can't be read: show its stored preview and a way to restore it, and ask for nothing else.
  if (flipped || needsRestore(node.archive)) return <ArchivedPreview node={flipped ?? node} large={large} />
  const source = nodeSource(node)
  const body = (
    <ViewerHost
      source={source}
      node={node}
      surface="drive"
      large={large}
      fragment={fragment}
      restricted={node.restricted}
      features={features}
      disabled={config.data?.viewers_disabled}
      after={info && source.derivatives ? <FileMetadataPanel target={source.derivatives} large={large} drawnHere={drawnInBrowser(node)} /> : null}
    />
  )
  // With archive tiers off the DOM is exactly what it was before them: no wrapper, no lookups.
  // A media element that fails to load gives no status code: look the file up again and flip if it is now blocked.
  return archiveOn ? (
    <div style={{ display: 'contents' }} onErrorCapture={() => void checkRef.current(false)}>
      {body}
    </div>
  ) : (
    body
  )
}

/** The file info on its own, for the big preview's details panel. */
export function NodeMetadata({ node }: { node: DriveNode }) {
  const target = node.can.read && !needsRestore(node.archive) ? nodeSource(node).derivatives : undefined
  return target ? <FileMetadataPanel target={target} drawnHere={drawnInBrowser(node)} /> : null
}

/** Files the browser draws from their own bytes (glTF models, point clouds), whatever the worker made of them. */
export function drawnInBrowser(node: Pick<DriveNode, 'kind' | 'mime' | 'name'>): boolean {
  const r = rendererFor(node.kind, node.mime, node.name)
  return r === 'model' || r === 'pointcloud'
}

/** A file that isn't a drive node (a share link, an embed): the registry's viewers that run there. */
export function MediaPreview({
  source,
  large = false,
  fragment,
  restricted,
  surface = 'share',
}: {
  source: MediaSource
  large?: boolean
  fragment?: string
  restricted?: boolean
  surface?: Exclude<Surface, 'drive'>
}) {
  return <ViewerHost source={source} surface={surface} large={large} fragment={fragment} restricted={restricted} />
}
