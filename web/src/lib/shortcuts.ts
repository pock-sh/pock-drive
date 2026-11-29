// Shortcuts (kind "shortcut"): a node pointing at a file or folder elsewhere.
// It grants nothing; `target` is absent when the original is trashed, deleted
// or not readable by this person ("broken", deliberately indistinguishable).
//
// The rule of thumb: opening, previewing and downloading follow the shortcut
// to its target; renaming, moving and trashing act on the shortcut itself;
// sharing, links, pins, covers, restriction and versions don't apply.
import { useCallback } from 'react'
import { useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import { keys } from '../api/queries'
import type { DriveNode } from '../api/types'
import { toast } from '../components/Toast'
import { useSession } from './session'

export function isShortcut(n: Pick<DriveNode, 'kind'>): boolean {
  return n.kind === 'shortcut'
}

export function isBroken(n: Pick<DriveNode, 'kind' | 'target'>): boolean {
  return n.kind === 'shortcut' && !n.target
}

// A link's target as a list row, made once per node so memoised views stay stable.
export function resolveNode(n: DriveNode): DriveNode | null {
  return n.kind === 'shortcut' ? (n.target ?? null) : n
}

/** 'file' | 'folder' as the person sees it (a shortcut shows as what it points at); null when broken. */
export function shownKind(n: DriveNode): 'file' | 'folder' | null {
  const t = resolveNode(n)
  if (!t || t.kind === 'shortcut') return null
  return t.kind
}

export type OpenAction = { kind: 'folder'; to: string } | { kind: 'preview'; id: string } | { kind: 'broken' }

/**
 * Where opening an item goes. A folder (or a shortcut to one) navigates into
 * the folder itself; a file (or a shortcut to one) previews. Previews keep the
 * listed id (the shortcut's), so the row stays selected behind the modal; the
 * modal shows the resolved target.
 */
export function openAction(n: DriveNode, rootId?: string): OpenAction {
  const t = resolveNode(n)
  if (!t) return { kind: 'broken' }
  if (t.kind === 'folder') return { kind: 'folder', to: t.id === rootId ? '/' : `/f/${t.id}` }
  return { kind: 'preview', id: n.id }
}

/** What can be done to an item from menus and panels. Shortcuts lose everything that would act on the original's sharing. */
export function capabilities(n: DriveNode) {
  const sc = n.kind === 'shortcut'
  const t = resolveNode(n)
  return {
    open: !!t,
    // Generated folders don't download whole (their files download one by one).
    download: !!t && t.can.read && !(n.generated && n.kind === 'folder'),
    share: !sc,
    copyLink: !sc,
    pin: !sc && !n.generated,
    cover: !n.sealed && !sc && n.kind === 'folder' && n.can.write,
    versions: !sc && n.kind === 'file',
    restrict: !sc,
    rename: !n.sealed && n.can.write,
    move: !n.sealed && n.can.write,
    trash: !n.sealed && n.can.delete,
    /** Make a shortcut to this: anything but a broken shortcut (a shortcut to a shortcut resolves to the original). */
    shortcut: !isBroken(n),
    showOriginal: sc && !!t,
    /** Point a drive shortcut somewhere else, in place. Not inside a seal; the server also wants add rights on its folder. */
    retarget: sc && !n.sealed && n.can.write && !n.generated,
    /** Copy into another folder (the server copies the bytes): real drive items only, not generated ones. */
    copy: !n.generated && Boolean(n.id) && n.can.read && (n.kind !== 'file' || !!n.current_version),
  }
}

/** Default name the server gives a new shortcut, for messages. */
export function shortcutTargetName(n: DriveNode) {
  return resolveNode(n)?.name ?? n.name
}

/**
 * "Show original": open the folder holding the target with it selected. Falls
 * back to its stable link when that folder isn't readable (shared on its own).
 */
export function useShowOriginal() {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { me } = useSession()
  return useCallback(
    async (shortcut: DriveNode) => {
      const t = shortcut.target
      if (!t) return
      try {
        const { node, path } = await qc.fetchQuery({ queryKey: keys.node(t.id), queryFn: () => api.node(t.id), staleTime: 10_000 })
        const parentReadable = !!node.parent_id && path.length > 0 && path[path.length - 1]!.id === node.parent_id
        if (parentReadable) navigate(`${node.parent_id === me.root_id ? '/' : `/f/${node.parent_id}`}?sel=${encodeURIComponent(node.id)}`)
        else navigate(`/n/${node.id}`)
      } catch {
        toast('The original isn’t available any more.', { tone: 'danger' })
      }
    },
    [qc, navigate, me.root_id],
  )
}
