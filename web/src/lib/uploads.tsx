import { createContext, useContext, useMemo, useSyncExternalStore, type ReactNode } from 'react'
import { useQueryClient, type QueryClient } from '@tanstack/react-query'
import { api, isApiError } from '../api/client'
import { flatten, keys } from '../api/queries'
import type { DriveNode, Page } from '../api/types'
import type { InfiniteData } from '@tanstack/react-query'
import { dismiss, toast } from '../components/Toast'
import { ensureFolders, folderPaths, type DropResult } from './dnd'
import { suggestedFiles, suggestedToast } from './generated'
import { createInvalidator } from './live'
import { UploadManager, xhrPut, type UploadTask } from './upload'
import { plural } from './format'

interface Ctx {
  manager: UploadManager
  /**
   * Upload dropped/picked files into a folder, creating subfolders first.
   * `suggest`: the folder is generated and takes changes (write-backs): files
   * at the top only, each sent as a suggested change, an existing name too.
   */
  upload: (target: { id: string; name: string }, drop: DropResult, opts?: { suggest?: boolean }) => Promise<void>
}

const UploadCtx = createContext<Ctx | null>(null)

async function findFolder(qc: QueryClient, parentId: string, name: string): Promise<string | null> {
  // Check any cached listing first, then page through the server.
  for (const [, data] of qc.getQueriesData<InfiniteData<Page<DriveNode>>>({ queryKey: keys.children(parentId) })) {
    const hit = flatten(data).find((n) => n.kind === 'folder' && n.name === name)
    if (hit) return hit.id
  }
  let cursor: string | null = null
  for (let i = 0; i < 100; i++) {
    const page: Page<DriveNode> = await api.children(parentId, { sort: 'name', order: 'asc', cursor, limit: 500 })
    const hit = page.items.find((n) => n.kind === 'folder' && n.name === name)
    if (hit) return hit.id
    if (!page.next_cursor) return null
    cursor = page.next_cursor
  }
  return null
}

export function UploadProvider({ children }: { children: ReactNode }) {
  const qc = useQueryClient()
  const value = useMemo<Ctx>(() => {
    const invalidate = createInvalidator(qc, 400)
    const manager = new UploadManager(
      {
        check: async (files) =>
          (await api.checkUploads(files.map((f) => ({ parent_id: f.parentId, name: f.name, size: f.size, fingerprint: f.fingerprint })))).items.map(
            (i) => i.state,
          ),
        init: (r) =>
          api.initUpload({ parent_id: r.parentId, name: r.name, size: r.size, mime: r.mime, conflict: r.conflict, fingerprint: r.fingerprint }),
        partUrls: (init, numbers) => api.uploadPartUrls(init.upload_id, numbers),
        complete: (init, parts) => api.completeUpload(init.upload_id, parts),
        abort: (init) => api.abortUpload(init.upload_id),
        put: xhrPut,
      },
      {
        onComplete: (task) => {
          invalidate(keys.children(task.parentId))
          invalidate(keys.recent)
        },
      },
    )
    const upload: Ctx['upload'] = async (target, drop, opts) => {
      if (opts?.suggest) {
        const { send, skipped } = suggestedFiles(drop.files)
        if (send.length + skipped === 0) return
        toast(suggestedToast(send.length, skipped, target.name))
        manager.add(send.map((f) => ({ file: f.file, name: f.file.name, parentId: target.id, parentLabel: target.name, conflict: 'new_version' as const })))
        return
      }
      const { files, emptyDirs } = drop
      if (files.length === 0 && emptyDirs.length === 0) return
      const paths = folderPaths(files, emptyDirs)
      let ids = new Map<string, string>([['', target.id]])
      if (paths.length > 0) {
        const t = paths.length > 3 ? toast(`Creating ${plural(paths.length, 'folder')}…`, { durationMs: 60_000 }) : null
        try {
          ids = await ensureFolders(target.id, paths, {
            create: (parentId, name) => api.createFolder(parentId, name),
            createRenamed: (parentId, name) => api.createFolder(parentId, name, 'rename'),
            findFolder: (parentId, name) => findFolder(qc, parentId, name),
            isConflict: (e) => isApiError(e) && e.isConflict,
          })
        } catch (e) {
          toast(`Couldn’t create the folders for this upload. ${isApiError(e) ? e.message : ''}`.trim(), { tone: 'danger' })
          return
        } finally {
          if (t) dismiss(t)
          invalidate(keys.children(target.id))
        }
      }
      manager.add(
        files.map((f) => {
          const key = f.dirs.join('/')
          return {
            file: f.file,
            name: f.file.name,
            parentId: ids.get(key) ?? target.id,
            parentLabel: f.dirs.length ? f.dirs[f.dirs.length - 1] : target.name,
            relativePath: f.dirs.length ? `${key}/${f.file.name}` : undefined,
          }
        }),
      )
    }
    return { manager, upload }
  }, [qc])

  return <UploadCtx.Provider value={value}>{children}</UploadCtx.Provider>
}

export function useUploader() {
  const ctx = useContext(UploadCtx)
  if (!ctx) throw new Error('useUploader outside UploadProvider')
  return ctx
}

export function useUploadTasks(manager: UploadManager): readonly UploadTask[] {
  return useSyncExternalStore(manager.subscribe, manager.getSnapshot)
}
