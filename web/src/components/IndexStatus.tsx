import { useEffect } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage, isApiError } from '../api/client'
import { keys, patchNodeInCaches } from '../api/queries'
import type { DriveNode } from '../api/types'
import { indexInfo, waitsForProcessing } from '../lib/discover'
import type { MenuItem } from './Menu'
import { toast } from './Toast'
import { Spinner } from './ui'

/**
 * The file list's mark for a file search is still working on, or gave up
 * on: a small dot after the name. Indexed, name-only and skipped files get
 * none, so a healthy folder looks like a plain folder.
 */
export function IndexDot({ node }: { node: DriveNode }) {
  const info = indexInfo(node)
  if (!info?.flag) return null
  return (
    <span className={`ix-dot ix-${info.tone}`} title={`${info.label}. ${info.detail}`}>
      <span className="sr-only">, {info.label.toLowerCase()}</span>
    </span>
  )
}

/**
 * The details pane's line: "Indexed for search · 14 passages", "Waiting to
 * index". It reads the file itself (the passage count isn't in listings) and,
 * while the worker is on it, checks back every few seconds and updates the
 * listing's dot: indexing events aren't on the live stream.
 */
export function IndexLine({ node }: { node: DriveNode }) {
  const qc = useQueryClient()
  const q = useQuery({
    queryKey: keys.node(node.id),
    queryFn: () => api.node(node.id),
    refetchInterval: (query) => {
      const n = query.state.data?.node ?? node
      if (n.index_state === 'pending' || n.index_state === 'deferred') return 5_000
      return n.index_state === 'low_priority' ? 60_000 : false // waits for an idle drive
    },
  })
  const fresh = q.data?.node.id === node.id ? q.data.node : undefined
  const shown = fresh && fresh.current_version?.id === node.current_version?.id ? fresh : node
  useEffect(() => {
    if (fresh && fresh.current_version?.id === node.current_version?.id && fresh.index_state !== node.index_state) {
      patchNodeInCaches(qc, node.id, { index_state: fresh.index_state, indexed: fresh.indexed })
    }
  }, [qc, fresh, node.id, node.index_state, node.current_version?.id])
  const info = indexInfo(shown)
  if (!info) return null
  return (
    <span className={`index ix-line ix-${info.tone}`} title={info.detail}>
      {info.state === 'pending' && <Spinner size={11} />}
      {info.state !== 'pending' && <span className={`ix-dot ix-${info.tone}`} aria-hidden="true" />}
      {info.label}
    </span>
  )
}

/** "Process now" for a file uploaded with deferred or no processing, for
 *  someone who can edit it: its previews and indexing start at normal
 *  priority. Nothing for any other file. */
export function processNowItems(n: DriveNode, qc: ReturnType<typeof useQueryClient>): MenuItem[] {
  if (!waitsForProcessing(n) || !n.can.write) return []
  return [
    {
      label: 'Process now',
      icon: 'refresh',
      onSelect: () =>
        void api.processNow(n.id).then(
          (s) => {
            patchNodeInCaches(qc, n.id, { index_state: s.index_state, indexed: s.indexed })
            toast('Processing started')
          },
          (e) =>
            toast(
              isApiError(e) && e.status === 429
                ? 'The drive is already preparing many files on request. Try again in a minute.'
                : `Couldn’t start processing. ${errorMessage(e)}`,
              { tone: 'danger' },
            ),
        ),
    },
  ]
}
