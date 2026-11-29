import { useEffect, useMemo, type KeyboardEvent } from 'react'
import { useQueries } from '@tanstack/react-query'
import { api, isApiError } from '../api/client'
import { keys } from '../api/queries'
import { forgetDestination, readDestinations } from '../lib/destinations'
import { pinParentName, sharedNames, usePins, type PinnedNode } from '../lib/pins'
import { PinIcon } from './PinnedNav'
import '../styles/pins.css'

type Chip = { node: PinnedNode; label: string; parent: string | null }

/**
 * The move/copy dialog's quick row: the person's pinned folders and the
 * folders they picked last. A chip opens that folder in the picker (the
 * person still confirms). ←/→ move between chips.
 */
export function QuickDestinations({ userId, disabledIds, onOpen }: { userId: string; disabledIds?: ReadonlySet<string>; onOpen: (id: string) => void }) {
  const pins = usePins()
  const recentIds = useMemo(() => readDestinations(userId), [userId])
  const recents = useQueries({
    queries: recentIds.map((id) => ({ queryKey: keys.node(id), queryFn: () => api.node(id), retry: false, staleTime: 30_000 })),
  })

  // One that can't be opened any more is forgotten, never shown.
  const gone = recents
    .flatMap((q, i) => (q.isError && isApiError(q.error) && (q.error.status === 404 || q.error.status === 403) ? [recentIds[i]!] : []))
    .join(' ')
  useEffect(() => {
    for (const id of gone.split(' ').filter(Boolean)) forgetDestination(userId, id)
  }, [gone, userId])

  const pinned = pins.data ?? []
  const pinnedIds = new Set(pinned.map((n) => n.id))
  const recent: PinnedNode[] = recents.flatMap((q) => {
    const d = q.data
    if (!d || d.node.kind !== 'folder' || d.node.trashed_at || pinnedIds.has(d.node.id)) return []
    return [{ ...d.node, path: d.path, location: [...d.path].reverse().find((s) => s.id === d.node.parent_id) ?? null }]
  })
  const chips = (list: PinnedNode[]): Chip[] => {
    const twins = sharedNames(list)
    return list.map((n) => ({ node: n, label: n.parent_id ? n.name : 'Drive', parent: twins.has(n.name.toLocaleLowerCase()) ? pinParentName(n) : null }))
  }
  if (pinned.length === 0 && recent.length === 0) return null

  return (
    <div className="picker-quick">
      {pinned.length > 0 && <ChipRow label="Pinned" chips={chips(pinned)} disabledIds={disabledIds} onOpen={onOpen} />}
      {recent.length > 0 && <ChipRow label="Recent" chips={chips(recent)} disabledIds={disabledIds} onOpen={onOpen} />}
    </div>
  )
}

function ChipRow({ label, chips, disabledIds, onOpen }: { label: string; chips: Chip[]; disabledIds?: ReadonlySet<string>; onOpen: (id: string) => void }) {
  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
    const all = [...e.currentTarget.querySelectorAll<HTMLButtonElement>('button:not(:disabled)')]
    const i = all.indexOf(document.activeElement as HTMLButtonElement)
    if (i < 0) return
    e.preventDefault()
    all[Math.min(all.length - 1, Math.max(0, i + (e.key === 'ArrowRight' ? 1 : -1)))]?.focus()
  }
  return (
    <div className="picker-quick-row">
      <span className="picker-quick-label" aria-hidden="true">
        {label}
      </span>
      <div className="picker-chips" role="group" aria-label={`${label} folders`} onKeyDown={onKeyDown}>
        {chips.map(({ node, label: name, parent }) => {
          const disabled = !!disabledIds?.has(node.id)
          return (
            <button
              key={node.id}
              type="button"
              className="picker-chip"
              disabled={disabled}
              title={disabled ? 'This is one of the items being moved' : `Open ${[...(node.path ?? []).map((s) => s.name), name].join(' › ')}`}
              onClick={() => onOpen(node.id)}
            >
              <PinIcon node={node} />
              <span className="picker-chip-name">
                {name}
                {parent && (
                  <span className="pin-parent">
                    <span aria-hidden="true"> · </span>
                    <span className="sr-only">, in </span>
                    {parent}
                  </span>
                )}
              </span>
            </button>
          )
        })}
      </div>
    </div>
  )
}
