import { useQuery, type QueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import { keys } from '../api/queries'
import type { ArchiveInfo, ArchiveTier, Config, DriveNode } from '../api/types'
import { formatDate } from './format'

export function tierLabel(t: ArchiveTier): 'Archived' | 'Deep archive' {
  return t === 'deep' ? 'Deep archive' : 'Archived'
}

/** The original can't be opened until it is restored: deep, and not restored. */
export function needsRestore(a?: ArchiveInfo | null): boolean {
  return a?.tier === 'deep' && a.state !== 'restored'
}

/** How long a restore takes, in words. */
export function restoreWait(speed: 'standard' | 'bulk'): string {
  return speed === 'bulk' ? 'up to 2 days' : 'about 12 hours'
}

/** One sentence for the details panel. */
export function archiveLine(a: ArchiveInfo, _now: Date = new Date()): string {
  const since = a.since ? formatDate(a.since) : ''
  const on = since ? ` since ${since}` : ''
  if (a.tier === 'archive') return a.state === 'archiving' ? 'Moving to archive. Opens as usual.' : `Archived${on}. Opens as usual.`
  switch (a.state) {
    case 'restoring':
      return `Restore requested. This usually takes ${restoreWait('standard')}.`
    case 'restored': {
      const until = a.restore_expires_at ? formatDate(a.restore_expires_at) : ''
      return until ? `Restored. The original can be opened until ${until}.` : 'Restored. The original can be opened for now.'
    }
    case 'archiving':
      return 'Moving to deep archive. Restore it to open the original.'
    default:
      return `In deep archive${on}. Restore it to open the original.`
  }
}

/** Archive tiers are on for this drive (GET /config says `archive: true`). When off, show no archive UI. */
export function useArchiveEnabled(active = true): boolean {
  const q = useQuery({ queryKey: keys.config, queryFn: api.config, staleTime: Infinity, enabled: active })
  return q.data?.archive === true
}

// Downloads are plain browser navigations, so a deep-archived original would
// land on a raw error page. Anything that would download one asks for a
// restore instead: the host (mounted once at the app root) opens the dialog.
let restoreHandler: ((node: DriveNode, version?: string) => void) | null = null

export function onRestoreRequest(fn: ((node: DriveNode, version?: string) => void) | null) {
  restoreHandler = fn
}

/** Opens the restore dialog for a file (or one of its versions); false when nothing is mounted to show it. */
export function askRestore(node: DriveNode, version?: string): boolean {
  if (!restoreHandler) return false
  if (version) restoreHandler(node, version)
  else restoreHandler(node)
  return true
}

/** The cached config says archive tiers are on. Never fetches: with the feature off nothing extra is asked. */
export function archiveOn(qc: QueryClient): boolean {
  return qc.getQueryData<Config>(keys.config)?.archive === true
}

/**
 * Checks a zip (folder or selection) before navigating to it. Resolves to the
 * server's message when it refuses because deep-archived files are inside, else
 * null (go ahead; any other failure is left to the browser as before).
 */
export async function zipRefusal(url: string): Promise<string | null> {
  try {
    const head = await fetch(url, { method: 'HEAD', credentials: 'same-origin' })
    if (head.status !== 409) return null
    // A HEAD answer has no body: ask again for the message (it refuses before streaming).
    const ctl = new AbortController()
    const res = await fetch(url, { credentials: 'same-origin', signal: ctl.signal })
    if (res.status !== 409) {
      ctl.abort()
      return null
    }
    const body = (await res.json().catch(() => null)) as { error?: string; message?: string } | null
    return body?.error === 'archived' ? (body.message ?? 'Some of these files are in deep archive. Restore them first.') : null
  } catch {
    return null
  }
}
