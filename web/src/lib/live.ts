import { useEffect, useState } from 'react'
import type { QueryClient } from '@tanstack/react-query'
import { api, STREAM_URL } from '../api/client'
import { keys } from '../api/queries'
import { notifyKeys } from '../api/notifications'
import type { ChangeEvent, Me } from '../api/types'
import { toast } from '../components/Toast'
import { createTransformHandler } from './generated'
import { pinsTouchedBy } from './pins'
import { connectStream, type StreamState } from './sse'
import { visitKeys } from './visits'

/**
 * Coalesces invalidations: a bulk upload by a colleague can emit hundreds
 * of events per second, but each folder should refetch once per burst.
 * With `holdBusy`, a query still loading is left to finish and refreshed in
 * the next window instead: a grouped view loading its pages one by one
 * would otherwise be cancelled and started again on every burst.
 */
export function createInvalidator(qc: QueryClient, delayMs = 250, { holdBusy = false } = {}) {
  const pending = new Map<string, readonly unknown[]>()
  let timer: ReturnType<typeof setTimeout> | null = null
  const add = (queryKey: readonly unknown[]) => {
    pending.set(JSON.stringify(queryKey), queryKey)
    timer ??= setTimeout(flush, delayMs)
  }
  const flush = () => {
    timer = null
    const list = [...pending.values()]
    pending.clear()
    for (const queryKey of list) {
      if (!holdBusy) {
        void qc.invalidateQueries({ queryKey })
        continue
      }
      const busy = new Set(qc.getQueryCache().findAll({ queryKey, fetchStatus: 'fetching' }))
      if (busy.size) add(queryKey)
      void qc.invalidateQueries({ queryKey, predicate: (q) => !busy.has(q) })
    }
  }
  return add
}

/** Tag events (and the filtered listings anything touches) wait this long, then refresh once. */
export const TAG_WINDOW_MS = 2000

function isTagEvent(type: string) {
  return type === 'node.tagged' || type === 'node.untagged' || type === 'tags.renamed' || type === 'tags.deleted'
}

const VISIT_EVENTS = new Set(['node.renamed', 'node.moved', 'node.trashed', 'node.restored', 'node.purged'])

export function keysForChange(e: ChangeEvent): (readonly unknown[])[] {
  const out: (readonly unknown[])[] = []
  if (e.parent_id) out.push(keys.children(e.parent_id))
  if (e.node_id) {
    out.push(keys.node(e.node_id), keys.activity(e.node_id))
    if (e.type.startsWith('access.') || e.type.startsWith('link.') || e.type.startsWith('node.restricted') || e.type.startsWith('node.unrestricted')) {
      out.push(keys.access(e.node_id), keys.links(e.node_id))
    }
    if (e.type === 'file.updated' || e.type === 'file.created') out.push(keys.versions(e.node_id))
    if (e.type.startsWith('node.') && e.type !== 'node.renamed') out.push(keys.children(e.node_id))
  }
  if (e.type === 'node.trashed' || e.type === 'node.restored' || e.type === 'node.purged') out.push(keys.trash)
  // "Recently opened" lists names and places: a rename, move or trash makes it
  // out of date (fetched again only where it is on screen).
  if (e.node_id && VISIT_EVENTS.has(e.type)) out.push(visitKeys.all)
  if (isTagEvent(e.type)) {
    // A folder's tags show on everything below it, and an admin rename or
    // delete reaches every node: refetch whichever tags are on screen (the
    // open node's, the vocabulary and facets while they're open). Filtered
    // views (a folder with ?tag=, search, a saved view's results) list by
    // tags too. Not the sidebar's list of saved views, and not suggestions:
    // those are asked for when someone goes to add a tag.
    // The event may be on a folder above what is open, and doesn't say: the
    // open folder's rows refresh too (only listings on screen refetch).
    out.push(keys.nodeTags(), keys.tags, ['search'], keys.savedResults(), ['children'])
  } else if (e.type.startsWith('node.') || e.type.startsWith('file.')) {
    // A filtered folder, or one sorted past 1,000 children, lists through search's browse.
    out.push(keys.searchPages())
  }
  out.push(keys.recent, keys.shared, keys.adminEvents)
  return out
}

/**
 * Tells the person who asked for a restore that the original can be opened now.
 * The server sends one change per file, so a folder of thousands of frames would
 * be thousands of toasts: they are gathered over one batching window and said
 * once (one file by name, several as a count, with no lookup per file).
 */
function createRestoredNotice(qc: QueryClient, delayMs = 250) {
  const ids = new Set<string>()
  let timer: ReturnType<typeof setTimeout> | null = null
  const flush = () => {
    timer = null
    const list = [...ids]
    ids.clear()
    if (list.length > 1) return void toast(`${list.length.toLocaleString('en-US')} files are restored and ready to open.`)
    const id = list[0]
    if (!id) return
    const say = (name: string) => toast(`“${name}” is restored and ready to open.`)
    const cached = qc.getQueryData<{ node?: { name?: string } }>(keys.node(id))?.node?.name
    if (cached) return void say(cached)
    api
      .node(id)
      .then((n) => say(n.node.name))
      .catch(() => say('Your file'))
  }
  return (e: ChangeEvent) => {
    const me = qc.getQueryData<Me | null>(keys.me)
    if (!e.node_id || !e.for || !me || e.for !== me.user.id) return
    ids.add(e.node_id)
    timer ??= setTimeout(flush, delayMs)
  }
}

/**
 * What one change refreshes, and when: most keys within 250 ms; tag events
 * and search listings in a 2 s window (a model tagging through MCP sends a
 * steady stream, and each refresh of a grouped view is up to ten requests).
 */
export function createChangeHandler(qc: QueryClient) {
  const soon = createInvalidator(qc)
  const later = createInvalidator(qc, TAG_WINDOW_MS, { holdBusy: true })
  const restored = createRestoredNotice(qc)
  return (e: ChangeEvent) => {
    // A seal or a managed folder changes what everything below it shows.
    if (e.type === 'folder.changed' || e.type === 'folder.sealed' || e.type === 'folder.unsealed' || e.type === 'folder.managed' || e.type === 'folder.unmanaged') {
      void qc.invalidateQueries({ type: 'active' })
      return
    }
    if (e.type === 'archive.restored') restored(e)
    const slow = isTagEvent(e.type)
    for (const k of keysForChange(e)) (slow || k[0] === 'search' ? later : soon)(k)
    if (pinsTouchedBy(qc.getQueryData(keys.pins), e)) soon(keys.pins)
  }
}

/**
 * `event: notification` frames: a batch through an upload link sends one per
 * file, so the bell's queries refresh once per window, not once per frame.
 */
export function createNotificationHandler(qc: QueryClient, delayMs = 250) {
  const soon = createInvalidator(qc, delayMs)
  return () => soon(notifyKeys.all)
}

/** One SSE connection for the signed-in app. */
export function useLiveUpdates(qc: QueryClient, enabled: boolean) {
  const [state, setState] = useState<StreamState>('connecting')
  useEffect(() => {
    if (!enabled || typeof EventSource === 'undefined') return
    const h = connectStream({
      url: STREAM_URL,
      onChange: createChangeHandler(qc),
      // Generated files: state and progress are patched into the rows on screen, nothing refetches.
      onTransform: createTransformHandler(qc),
      onNotification: createNotificationHandler(qc),
      // We may have missed events while disconnected: refetch what's on screen.
      onReconnect: () => void qc.invalidateQueries({ type: 'active' }),
      onState: setState,
    })
    return () => h.close()
  }, [qc, enabled])
  return state
}
