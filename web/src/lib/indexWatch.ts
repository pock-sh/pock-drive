import { useEffect, useMemo } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import { patchNodeInCaches, patchNodeInSearchPages } from '../api/queries'
import type { DriveNode } from '../api/types'

/** At most this many rows are asked about per poll (the API's limit). */
const BATCH = 500
export const PENDING_POLL_MS = 5_000
export const DEFERRED_POLL_MS = 60_000

/** Files among the listed rows that search is still reading: pending ones
 *  first, then deferred, at most one batch. */
export function indexingIds(nodes: readonly DriveNode[]): { ids: string[]; pending: number; deferred: number } {
  const pending: string[] = []
  const deferred: string[] = []
  for (const n of nodes) {
    if (n.kind !== 'file') continue
    if (n.index_state === 'pending') pending.push(n.id)
    // Low priority work moves when the worker is idle: checked as rarely.
    else if (n.index_state === 'deferred' || n.index_state === 'low_priority') deferred.push(n.id)
  }
  return { ids: [...pending, ...deferred].slice(0, BATCH), pending: pending.length, deferred: deferred.length }
}

/**
 * Keeps the index dots of the rows on screen current while the worker reads
 * them. Indexing is routine and never reaches the live stream, so this asks
 * about those rows only (POST /index-states), every few seconds while any is
 * pending and every minute while only deferred ones are left, and patches
 * them in place: the folder is never listed again on a timer, and pages
 * nobody scrolled to are never fetched. New and changed files still arrive
 * through the live stream. Returns the counts, for "N files being indexed".
 */
export function useIndexWatch(nodes: readonly DriveNode[], enabled = true): { pending: number; deferred: number } {
  const qc = useQueryClient()
  const { ids, pending, deferred } = useMemo(() => indexingIds(nodes), [nodes])
  const key = ids.join(',')
  const q = useQuery({
    queryKey: ['index-states', key],
    queryFn: ({ signal }) => api.indexStates(ids, signal),
    enabled: enabled && ids.length > 0,
    refetchInterval: pending > 0 ? PENDING_POLL_MS : DEFERRED_POLL_MS,
    refetchIntervalInBackground: false,
    // The answer is for this set of rows only: keep none around.
    gcTime: 0,
    retry: false,
  })
  useEffect(() => {
    if (!q.data) return
    const now = new Map(nodes.map((n) => [n.id, n]))
    for (const s of q.data.items) {
      const n = now.get(s.id)
      if (n && (n.index_state !== s.index_state || n.indexed !== s.indexed)) {
        const patch = { index_state: s.index_state, indexed: s.indexed }
        patchNodeInCaches(qc, s.id, patch)
        patchNodeInSearchPages(qc, s.id, patch) // a filtered folder's flat listing
      }
    }
  }, [q.data, qc, nodes])
  return { pending, deferred }
}
