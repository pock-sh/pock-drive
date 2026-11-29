// "Recently opened by me" (GET /me/visits): what this person opened in the
// web app, private to them. The app records a folder page shown and a file
// previewed; the server ignores what it can't name to them, and records
// nothing while they have paused it. Servers without it answer 404: the app
// then shows nothing and records nothing.
import { useEffect, useMemo } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { errorMessage, isApiError, request } from '../api/client'
import type { DriveNode, PathSegment } from '../api/types'
import { toast } from '../components/Toast'

export type VisitedNode = DriveNode & { path?: PathSegment[]; location?: PathSegment | null; visited_at: string; visits: number; frecency: number }
export interface VisitList {
  items: VisitedNode[]
  paused: boolean
}
export type VisitKind = 'all' | 'folder' | 'file'

const base = '/api/v1/me/visits'
export const visitsApi = {
  list: (kind: VisitKind, limit: number, signal?: AbortSignal) => request<VisitList>('GET', base, { query: { kind, limit: String(limit) }, signal }),
  record: (id: string) => request<void>('POST', base, { body: { node_id: id } }),
  forget: (id?: string) => request<void>('DELETE', base, id ? { query: { node_id: id } } : undefined),
  pause: (paused: boolean) => request<void>(paused ? 'PUT' : 'DELETE', `${base}/pause`),
}

export const visitKeys = {
  all: ['visits'] as const,
  list: (kind: VisitKind, limit: number) => ['visits', kind, limit] as const,
}

/** The server has no history (an older one): stop asking for this page load. */
let unsupported = false

/** The last visit sent. One opening can mount its page more than once (the
 *  /f/<id> address moving on to /drive/<path>, React's development double
 *  effects): the same id again within a few seconds is the same visit. */
let lastSent = { id: '', at: 0 }
const SAME_VISIT_MS = 5_000

/** Sign-out: the next person starts over. */
export function resetVisitRecording() {
  unsupported = false
  lastSent = { id: '', at: 0 }
}

/** Record that `id` was opened (a folder page, a preview), once per change of id. */
export function useRecordVisit(id: string | null | undefined) {
  const qc = useQueryClient()
  useEffect(() => {
    if (!id || unsupported) return
    const now = Date.now()
    if (lastSent.id === id && now - lastSent.at < SAME_VISIT_MS) return
    lastSent = { id, at: now }
    visitsApi.record(id).then(
      // Out of date, but not fetched again now: lists refetch when next shown
      // (the search box asks only when it opens).
      () => void qc.invalidateQueries({ queryKey: visitKeys.all, refetchType: 'none' }),
      (e: unknown) => {
        // 404: no history on this server; 403: not the web app's own session. Either way, stay quiet.
        if (isApiError(e) && e.status === 404) unsupported = true
      },
    )
  }, [id, qc])
}

/** The person's history, newest first; null where the server has none. */
export function useVisits(kind: VisitKind = 'all', limit = 100, { enabled = true }: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: visitKeys.list(kind, limit),
    enabled,
    queryFn: async ({ signal }) => {
      try {
        return await visitsApi.list(kind, limit, signal)
      } catch (e) {
        if (isApiError(e) && (e.status === 404 || e.status === 403)) return null
        throw e
      }
    },
    staleTime: 15_000,
  })
}

export function useVisitActions() {
  const qc = useQueryClient()
  return useMemo(() => {
    const refresh = () => void qc.invalidateQueries({ queryKey: visitKeys.all })
    const run = async (call: () => Promise<unknown>, ok: string | null, fail: string) => {
      try {
        await call()
        if (ok) toast(ok)
        return true
      } catch (e) {
        toast(`${fail} ${errorMessage(e)}`, { tone: 'danger' })
        return false
      } finally {
        refresh()
      }
    }
    return {
      remove: (nodes: Pick<DriveNode, 'id' | 'name'>[]) =>
        run(
          () => Promise.all(nodes.map((n) => visitsApi.forget(n.id))),
          nodes.length === 1 ? `Removed “${nodes[0]!.name}” from Recently opened` : `Removed ${nodes.length} items from Recently opened`,
          'Couldn’t remove it from Recently opened.',
        ),
      clear: () => run(() => visitsApi.forget(), 'Cleared what you opened', 'Couldn’t clear what you opened.'),
      setPaused: (paused: boolean) =>
        run(
          () => visitsApi.pause(paused),
          paused ? 'Paused: the drive won’t remember what you open' : 'The drive remembers what you open again',
          paused ? 'Couldn’t pause.' : 'Couldn’t resume.',
        ),
    }
  }, [qc])
}
