// Running tasks: this tab's uploads plus what the server reports
// (GET /activity/live). Pure merging/counting here; the page renders it.
import { useQuery } from '@tanstack/react-query'
import { api, isApiError } from '../api/client'
import { keys } from '../api/queries'
import type { JobStage, JobStatus, LiveActivity, LiveJob, LiveScope, LiveUpload } from '../api/types'
import type { UploadTask } from './upload'

export const STAGE_LABEL: Record<JobStage, string> = {
  extract: 'Checksum & text',
  embed: 'Search index',
  media: 'Video & audio',
  transcribe: 'Transcript',
}
export const STATUS_LABEL: Record<JobStatus, string> = { queued: 'Queued', running: 'Running', retrying: 'Retrying', failed: 'Failed' }

const MOVING = new Set(['queued', 'uploading', 'completing'])

export function isMoving(t: Pick<UploadTask, 'status'>) {
  return MOVING.has(t.status)
}

/** This tab's uploads that aren't settled (done or canceled). */
export function unsettled(tasks: readonly UploadTask[]) {
  return tasks.filter((t) => t.status !== 'done' && t.status !== 'canceled')
}

export function isActiveJob(j: Pick<LiveJob, 'status'>) {
  return j.status !== 'failed'
}

const uploadKey = (name: string, size: number, parentId: string) => `${name}\u0000${size}\u0000${parentId}`

/**
 * Server-side unfinished uploads that this tab isn't already showing. A local
 * task and a server upload are the same when name, size and folder match.
 */
export function remoteUploads(local: readonly UploadTask[], server: readonly LiveUpload[]): LiveUpload[] {
  const here = new Map<string, number>()
  for (const t of unsettled(local)) {
    const k = uploadKey(t.name, t.size, t.parentId)
    here.set(k, (here.get(k) ?? 0) + 1)
  }
  return server.filter((u) => {
    const k = uploadKey(u.name, u.size, u.parent_id)
    const n = here.get(k) ?? 0
    if (n === 0) return true
    here.set(k, n - 1)
    return false
  })
}

/** The shell indicator's count: this tab's moving uploads plus server jobs still to do. */
export function runningCount(local: readonly UploadTask[], live: LiveActivity | null | undefined) {
  return local.filter(isMoving).length + (live?.processing.filter(isActiveJob).length ?? 0)
}

/** Failed jobs the person should know about (shown, not counted). */
export function failedCount(live: LiveActivity | null | undefined) {
  return live?.processing.filter((j) => j.status === 'failed').length ?? 0
}

export const FAST_POLL_MS = 4_000
export const SLOW_POLL_MS = 30_000

/**
 * Live activity, polled fast while someone is looking at it and slowly for the
 * indicator otherwise. Polling pauses in a hidden tab. null when the server
 * doesn't have the endpoint (404): render nothing.
 */
export function useLiveActivity(scope: LiveScope, fast: boolean) {
  return useQuery({
    queryKey: keys.liveActivity(scope),
    queryFn: async ({ signal }) => {
      try {
        return await api.liveActivity(scope, signal)
      } catch (e) {
        if (isApiError(e) && e.status === 404) return null
        throw e
      }
    },
    refetchInterval: fast ? FAST_POLL_MS : SLOW_POLL_MS,
    refetchIntervalInBackground: false,
    staleTime: 2_000,
  })
}
