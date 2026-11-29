import { useMemo } from 'react'
import { useQueryClient, type InfiniteData } from '@tanstack/react-query'
import { api, downloadUrl as downloadHref, errorMessage, isApiError } from '../api/client'
import { keys, patchNodeInCaches, removeNodesFromCaches, snapshotLists } from '../api/queries'
import type { CopyRequestState, CopyResult, DriveNode, Page, Version } from '../api/types'
import { dismiss, toast, updateToast } from '../components/Toast'
import { archiveLine, archiveOn, askRestore, needsRestore, zipRefusal } from './archive'
import { downloadPlan } from './download'
import { downloadWhenGenerated, isGenerated, stepName } from './generated'
import { formatBytes, plural } from './format'
import { copyText, downloadUrl } from './keys'

/**
 * What became of a copy stopped part way, asked with its idempotency key:
 * its result if it had already been made, null if it was undone, or
 * 'running' if it is still being saved after a few seconds (or the drive
 * couldn't be asked).
 */
export async function stoppedCopy(key: string, wait = { tries: 20, everyMs: 500 }): Promise<CopyResult | null | 'running'> {
  for (let i = 0; i < wait.tries; i++) {
    let st: CopyRequestState
    try {
      st = await api.copyRequestState(key)
    } catch {
      return 'running'
    }
    if (st.state === 'done') return st.result
    if (st.state === 'none') return null
    await new Promise((r) => setTimeout(r, wait.everyMs))
  }
  return 'running'
}

/** "3 of 10 files · 12 MB of 40 MB" for a running copy. */
export function copyProgressText(p: { files: number; bytes: number }, total: { files: number; bytes: number }): string {
  if (!total.files) return ''
  return `${p.files} of ${plural(total.files, 'file')} · ${formatBytes(p.bytes)} of ${formatBytes(total.bytes)}`
}

/** A fresh idempotency key. */
function newKey(): string {
  const c = globalThis.crypto
  if (c && typeof c.randomUUID === 'function') return c.randomUUID()
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}${Math.random().toString(36).slice(2)}`
}

function label(nodes: DriveNode[]) {
  return nodes.length === 1 ? `“${nodes[0]!.name}”` : plural(nodes.length, 'item')
}

async function settleAll<T>(items: T[], fn: (t: T) => Promise<unknown>, concurrency = 6) {
  const failed: { item: T; error: unknown }[] = []
  let i = 0
  const worker = async () => {
    while (i < items.length) {
      const item = items[i++]!
      try {
        await fn(item)
      } catch (error) {
        failed.push({ item, error })
      }
    }
  }
  await Promise.all(Array.from({ length: Math.min(concurrency, items.length) }, worker))
  return failed
}

/** File operations with optimistic cache updates and undo where it's safe. */
export function useNodeActions() {
  const qc = useQueryClient()
  return useMemo(() => {
    // A filtered folder (?tag=), or one sorted past 1,000 children, lists
    // through search's browse: its rows aren't patched in place, so refetch.
    const refreshFlat = () => void qc.invalidateQueries({ queryKey: keys.searchPages() })
    const refreshLists = () => {
      void qc.invalidateQueries({ queryKey: ['children'] })
      void qc.invalidateQueries({ queryKey: keys.trash })
      void qc.invalidateQueries({ queryKey: keys.recent })
      void qc.invalidateQueries({ queryKey: keys.shared })
      // Trashed folders drop out of pins; renamed/moved ones change there too.
      void qc.invalidateQueries({ queryKey: keys.pins })
      refreshFlat()
    }

    const restore = async (nodes: DriveNode[], quiet = false) => {
      const ids = new Set(nodes.map((n) => n.id))
      removeNodesFromCaches(qc, ids, [keys.trash])
      const failed = await settleAll(nodes, (n) => api.restoreNode(n.id))
      refreshLists()
      if (failed.length) toast(`Couldn’t restore ${label(failed.map((f) => f.item))}. ${errorMessage(failed[0]!.error)}`, { tone: 'danger' })
      else if (!quiet) toast(`Restored ${label(nodes)}`)
    }

    return {
      async rename(node: DriveNode, name: string) {
        const rollback = snapshotLists(qc)
        patchNodeInCaches(qc, node.id, { name })
        try {
          const updated = await api.updateNode(node.id, { name })
          patchNodeInCaches(qc, node.id, updated)
          refreshFlat()
          void qc.invalidateQueries({ queryKey: keys.activity(node.id) })
          if (node.kind === 'folder') void qc.invalidateQueries({ queryKey: keys.pins })
        } catch (e) {
          rollback()
          toast(isApiError(e) && e.isConflict ? `Something named “${name}” is already here. Choose another name.` : `Couldn’t rename. ${errorMessage(e)}`, {
            tone: 'danger',
          })
        }
      },

      async trash(nodes: DriveNode[]) {
        if (nodes.length === 0) return
        const rollback = snapshotLists(qc)
        removeNodesFromCaches(qc, new Set(nodes.map((n) => n.id)))
        const failed = await settleAll(nodes, (n) => api.trashNode(n.id))
        if (failed.length === nodes.length) {
          rollback()
          toast(`Couldn’t move ${label(nodes)} to trash. ${errorMessage(failed[0]!.error)}`, { tone: 'danger' })
          return
        }
        refreshLists()
        const ok = nodes.filter((n) => !failed.some((f) => f.item === n))
        toast(`Moved ${label(ok)} to trash`, { action: { label: 'Undo', onClick: () => void restore(ok, true) } })
        if (failed.length) toast(`${label(failed.map((f) => f.item))} couldn’t be moved: ${errorMessage(failed[0]!.error)}`, { tone: 'danger' })
      },

      async move(nodes: DriveNode[], target: { id: string; name: string }) {
        const moving = nodes.filter((n) => n.id !== target.id && n.parent_id !== target.id)
        if (moving.length === 0) return
        const rollback = snapshotLists(qc)
        removeNodesFromCaches(qc, new Set(moving.map((n) => n.id)), [['children']])
        const failed = await settleAll(moving, (n) => api.updateNode(n.id, { parent_id: target.id }))
        void qc.invalidateQueries({ queryKey: keys.children(target.id) })
        for (const n of moving) {
          void qc.invalidateQueries({ queryKey: keys.node(n.id) })
          void qc.invalidateQueries({ queryKey: keys.access(n.id) })
        }
        if (failed.length === moving.length) {
          rollback()
          const e = failed[0]!.error
          toast(isApiError(e) && e.isConflict ? `Something with the same name is already in ${target.name}.` : `Couldn’t move ${label(moving)}. ${errorMessage(e)}`, {
            tone: 'danger',
          })
          return
        }
        refreshLists()
        const ok = moving.filter((n) => !failed.some((f) => f.item === n))
        toast(`Moved ${label(ok)} to ${target.name}`)
        if (failed.length) toast(`${label(failed.map((f) => f.item))} couldn’t be moved: ${errorMessage(failed[0]!.error)}`, { tone: 'danger' })
      },

      /** Shortcuts in `dest` to each item (a shortcut's own original, not the shortcut). Names never clash: the server renames. */
      async shortcut(nodes: DriveNode[], dest: { id: string; name: string }): Promise<DriveNode[]> {
        const targets = nodes.flatMap((n) => (n.kind === 'shortcut' ? (n.target ? [n.target] : []) : [n]))
        if (targets.length === 0) {
          toast('The original isn’t available, so there’s nothing to link to.', { tone: 'danger' })
          return []
        }
        const made: DriveNode[] = []
        const linked: DriveNode[] = []
        const failed = await settleAll(targets, async (t) => {
          made.push(await api.createShortcut(dest.id, t.id, 'rename'))
          linked.push(t)
        })
        void qc.invalidateQueries({ queryKey: keys.children(dest.id) })
        if (made.length) toast(made.length === 1 ? `Created a shortcut to “${linked[0]!.name}” in ${dest.name}` : `Created ${made.length} shortcuts in ${dest.name}`, { tone: 'success' })
        if (failed.length) toast(`Couldn’t create a shortcut to ${label(failed.map((f) => f.item))}. ${errorMessage(failed[0]!.error)}`, { tone: 'danger' })
        return made
      },

      /** Point a shortcut at `target` in place. Returns the updated shortcut, or null when refused (with a toast saying why). */
      async retarget(shortcut: DriveNode, target: { id: string; name: string }): Promise<DriveNode | null> {
        try {
          const updated = await api.retargetShortcut(shortcut.id, target.id)
          patchNodeInCaches(qc, shortcut.id, updated)
          if (shortcut.parent_id) void qc.invalidateQueries({ queryKey: keys.children(shortcut.parent_id) })
          void qc.invalidateQueries({ queryKey: keys.activity(shortcut.id) })
          toast(`“${shortcut.name}” now points at “${updated.target?.name ?? target.name}”`, { tone: 'success' })
          return updated
        } catch (e) {
          toast(`Couldn’t change where “${shortcut.name}” points. ${errorMessage(e)}`, { tone: 'danger' })
          return null
        }
      },

      /**
       * Copy items into `dest`, one after another; the server copies the
       * bytes and picks a free name ("name (1)") on a clash. While it runs a
       * toast shows how far it has got; its Stop stops the copy. Each item
       * carries its own idempotency key, so a retried request never makes a
       * second copy, and after Stop the key tells whether the copy under way
       * was undone or had already been made (Stop after its bytes are copied
       * doesn't undo it). The last toast opens the copy (or the destination).
       */
      async copy(nodes: DriveNode[], dest: { id: string; name: string }, show: (n: DriveNode | { id: string; kind: 'folder' }) => void): Promise<DriveNode[]> {
        const made: DriveNode[] = []
        const failed: { item: DriveNode; error: unknown }[] = []
        const stop = new AbortController()
        const what = label(nodes)
        let finishing: DriveNode | null = null
        // ✕ only hides it (the copy goes on and its result is still told); Stop stops it.
        const bar = toast(`Copying ${what} to ${dest.name}…`, { durationMs: 0, progress: null, action: { label: 'Stop', onClick: () => stop.abort() } })
        for (const n of nodes) {
          if (stop.signal.aborted) break
          let total = { files: 0, bytes: 0 }
          const key = newKey()
          try {
            const res = await api.copyNode(n.id, dest.id, {
              idempotencyKey: key,
              signal: stop.signal,
              onProgress: (p) => {
                if (p.totalFiles !== undefined) total = { files: p.totalFiles, bytes: p.totalBytes ?? 0 }
                const so = copyProgressText(p, total)
                updateToast(bar, {
                  message: `Copying “${n.name}” to ${dest.name}…${so ? ` ${so}` : ''}`,
                  progress: total.bytes > 0 ? Math.min(1, p.bytes / total.bytes) : total.files > 0 ? p.files / total.files : null,
                })
              },
            })
            made.push(res.node)
          } catch (e) {
            if ((e as Error)?.name === 'AbortError') {
              updateToast(bar, { message: `Stopping…`, progress: null })
              const after = await stoppedCopy(key)
              if (after === 'running') finishing = n
              else if (after) made.push(after.node)
              break
            }
            failed.push({ item: n, error: e })
          }
        }
        dismiss(bar)
        void qc.invalidateQueries({ queryKey: keys.children(dest.id) })
        refreshFlat()
        if (stop.signal.aborted) {
          const open = made.length === 1 ? { label: 'Open', onClick: () => show(made[0]!) } : { label: 'Open folder', onClick: () => show({ id: dest.id, kind: 'folder' }) }
          let msg =
            made.length === 0
              ? 'Copy stopped; nothing was copied'
              : made.length === 1
                ? `Copy stopped, but “${made[0]!.name}” had already been copied to ${dest.name}`
                : `Copy stopped; ${plural(made.length, 'item')} had already been copied to ${dest.name}`
          if (finishing) msg = `Copy stopped, but “${finishing.name}” was still being saved; look in ${dest.name} in a moment`
          toast(msg, made.length || finishing ? { action: finishing ? { label: 'Open folder', onClick: () => show({ id: dest.id, kind: 'folder' }) } : open } : {})
          return made
        }
        if (made.length === 1) {
          const copy = made[0]!
          toast(`Copied to ${dest.name} as “${copy.name}”`, { tone: 'success', action: { label: 'Open', onClick: () => show(copy) } })
        } else if (made.length > 1) {
          toast(`Copied ${plural(made.length, 'item')} to ${dest.name}`, { tone: 'success', action: { label: 'Open folder', onClick: () => show({ id: dest.id, kind: 'folder' }) } })
        }
        if (failed.length) toast(`Couldn’t copy ${label(failed.map((f) => f.item))}. ${errorMessage(failed[0]!.error)}`, { tone: 'danger' })
        return made
      },

      restore,

      async purge(nodes: DriveNode[]) {
        const rollback = snapshotLists(qc)
        removeNodesFromCaches(qc, new Set(nodes.map((n) => n.id)), [keys.trash])
        const failed = await settleAll(nodes, (n) => api.purge(n.id))
        void qc.invalidateQueries({ queryKey: keys.trash })
        void qc.invalidateQueries({ queryKey: keys.pins })
        if (failed.length === nodes.length) {
          rollback()
          toast(`Couldn’t delete ${label(nodes)}. ${errorMessage(failed[0]!.error)}`, { tone: 'danger' })
        } else toast(`Deleted ${label(nodes.filter((n) => !failed.some((f) => f.item === n)))} permanently`)
      },

      async createFolder(parent: { id: string }, name: string): Promise<DriveNode | null> {
        try {
          const node = await api.createFolder(parent.id, name)
          // Show it immediately at the top of every cached listing of the parent.
          qc.setQueriesData<InfiniteData<Page<DriveNode>>>({ queryKey: keys.children(parent.id) }, (d) =>
            d && d.pages.length ? { ...d, pages: [{ ...d.pages[0]!, items: [node, ...d.pages[0]!.items.filter((x) => x.id !== node.id)] }, ...d.pages.slice(1)] } : d,
          )
          void qc.invalidateQueries({ queryKey: keys.children(parent.id) })
          return node
        } catch (e) {
          throw isApiError(e) && e.isConflict ? new Error(`Something named “${name}” is already here.`) : e
        }
      },

      /** One file as itself; a folder or several items as one zip (checked first, then navigated to). */
      async download(nodes: DriveNode[], zipName?: string) {
        const plan = downloadPlan(nodes, zipName)
        if (plan.kind === 'none') return
        // Only with archive tiers on can a download be refused for archived files: with them off nothing extra is asked.
        const checking = archiveOn(qc)
        if (plan.kind === 'file') {
          // A deep-archived original can't be fetched: ask to restore it instead.
          const only = nodes.map((n) => (n.kind === 'shortcut' ? n.target : n)).filter((n): n is DriveNode => !!n && n.can.read)[0]
          // A generated file not made yet: make it, with a progress toast that can be cancelled, then download.
          if (only && isGenerated(only) && only.generated.state !== 'built') {
            if (only.generated.state === 'failed') {
              const step = only.generated.error_step
              toast(`“${only.name}” couldn’t be generated${step ? `: ${stepName(step).toLowerCase()} failed` : ''}. Its details say why.`, { tone: 'danger' })
              return
            }
            downloadWhenGenerated(qc, only, downloadUrl)
            return
          }
          if (only && needsRestore(only.archive)) {
            if (only.archive?.state === 'restoring') toast(archiveLine(only.archive))
            else if (!askRestore(only)) toast(`“${only.name}” is in deep archive. Restore it to download it.`)
            return
          }
          // Policy can archive a file with no live event, so a cached node may lack `archive`: the server has the last word.
          if (checking && only && (await zipRefusal(plan.url))) {
            void qc.invalidateQueries({ queryKey: keys.node(only.id) })
            void qc.invalidateQueries({ queryKey: ['children'] })
            if (!askRestore(only)) toast(`“${only.name}” is in deep archive. Restore it to download it.`)
            return
          }
        } else if (checking) {
          const refused = await zipRefusal(plan.url)
          if (refused) {
            toast(refused, { tone: 'danger' })
            return
          }
        }
        downloadUrl(plan.url)
        if (plan.kind === 'zip') toast('Preparing the zip. It downloads as it’s built, so large folders take a while.')
      },

      /** One old version's bytes: checked first when archive tiers are on, then the restore dialog if it turns out to be in deep archive. */
      async downloadVersion(node: DriveNode, version: Version) {
        const url = downloadHref(node.id, { version: version.id })
        if (archiveOn(qc) && (await zipRefusal(url))) {
          void qc.invalidateQueries({ queryKey: keys.versions(node.id) })
          void qc.invalidateQueries({ queryKey: keys.node(node.id) })
          if (!askRestore(node, version.id)) toast(`v${version.number} is in deep archive. Restore it to download it.`)
          return
        }
        downloadUrl(url)
      },

      /** Makes a new current version with an old version's bytes. History stays linear. */
      async restoreVersion(node: DriveNode, version: Version): Promise<boolean> {
        try {
          const updated = await api.restoreVersion(node.id, version.id)
          if (updated) patchNodeInCaches(qc, node.id, updated)
          toast(`Restored v${version.number}. It’s now the current version.`, { tone: 'success' })
          return true
        } catch (e) {
          toast(`Couldn’t restore v${version.number}. ${errorMessage(e)}`, { tone: 'danger' })
          return false
        } finally {
          void qc.invalidateQueries({ queryKey: keys.node(node.id) })
          void qc.invalidateQueries({ queryKey: ['children'] })
          refreshFlat()
          void qc.invalidateQueries({ queryKey: keys.versions(node.id) })
          void qc.invalidateQueries({ queryKey: keys.activity(node.id) })
          void qc.invalidateQueries({ queryKey: keys.recent })
        }
      },

      async copyLink(node: DriveNode) {
        const ok = await copyText(node.uri)
        toast(ok ? 'Link copied. It keeps working after renames and moves.' : 'Couldn’t copy the link.', { tone: ok ? 'neutral' : 'danger' })
      },
    }
  }, [qc])
}

export type NodeActions = ReturnType<typeof useNodeActions>
