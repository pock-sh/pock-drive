import { useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { api, errorMessage, type ManagedRefusal } from '../api/client'
import type { DriveNode, ManagedTree } from '../api/types'
import { formatDateTime, formatRelative } from '../lib/format'
import { treeServiceLabel, treeSummary } from '../lib/managedTree'
import { useIsAdmin } from '../lib/session'
import { ConfirmDialog } from './Dialog'
import { Icon } from './Icon'
import { toast } from './Toast'
import '../styles/managedFolders.css'

// Managed folders (docs/api.md "Managed folders"): a service owns the
// folder's structure. The folder shows a badge in lists, a note at the top
// of the folder and of every folder inside, and a row in the details panel.
// Refusals someone can override ask once (ManagedOverrideHost).

/** The list/grid tag beside a managed folder's name. */
export function ManagedFolderMark({ tree }: { tree: ManagedTree }) {
  const label = `Structure managed by ${tree.managed_by.name}`
  return (
    <span className="mf-mark" title={treeSummary(tree)} aria-label={label} role="img">
      <Icon name="bot" size={12} strokeWidth={1.9} />
    </span>
  )
}

/** What the caller may do here, in one sentence. */
function whatYouCanDo(t: ManagedTree): string {
  if (t.yours) return 'Your service manages this structure.'
  if (t.can_force) return 'You can still open, tag and share items here. You manage this folder, so you can override after confirming; the service may undo it.'
  return 'You can still open, download, tag and share items here, and save new versions of files you can edit.'
}

/** The note at the top of a folder in (or that is) a managed folder. */
export function ManagedFolderBanner({ folder }: { folder: DriveNode }) {
  const t = folder.managed_tree
  if (!t) return null
  const where = t.root ? 'This folder' : t.folder ? `“${t.folder.name}”` : 'A folder above this one'
  return (
    <div className={`mf-banner ${t.yours ? 'is-yours' : ''}`} role="note" aria-label={`Managed by ${t.managed_by.name}`}>
      <Icon name="bot" size={16} strokeWidth={1.8} aria-hidden="true" />
      <div className="mf-banner-text">
        <p>
          <strong>
            {where} is managed by {treeServiceLabel(t)}.
          </strong>{' '}
          Only it adds, renames, moves or removes items {t.root ? 'here' : 'there'}.
        </p>
        {t.message && <p className="mf-message">{t.message}</p>}
        <p className="mf-sub">{whatYouCanDo(t)}</p>
      </div>
    </div>
  )
}

/** The details panel row: which service, since when, and (admins) a way to stop it. */
export function ManagedFolderRow({ node }: { node: DriveNode & { managed_tree: ManagedTree } }) {
  const t = node.managed_tree
  const admin = useIsAdmin()
  const qc = useQueryClient()
  const [asking, setAsking] = useState(false)
  const [busy, setBusy] = useState(false)
  const release = async () => {
    setBusy(true)
    try {
      await api.releaseManagedFolder(node.id)
      await qc.invalidateQueries()
      toast(`${t.managed_by.name} no longer manages “${node.name}”.`)
      setAsking(false)
    } catch (e) {
      toast(`Couldn’t stop it managing the folder. ${errorMessage(e)}`, { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }
  return (
    <div className="info-row mf-row">
      <dt>Structure</dt>
      <dd>
        <span className="managed-who">
          <Icon name="bot" size={14} strokeWidth={1.8} aria-hidden="true" />
          <span>
            <strong>{t.managed_by.name}</strong>
            <span className="info-sub">
              {t.root ? 'Manages this folder' : t.folder ? `Manages “${t.folder.name}”` : 'Manages a folder above this one'}
              {t.root && t.managed_by.since && (
                <>
                  {' · '}
                  <span title={formatDateTime(t.managed_by.since)}>since {formatRelative(t.managed_by.since)}</span>
                </>
              )}
            </span>
          </span>
        </span>
        {t.message && <p className="mf-message">{t.message}</p>}
        <p className="managed-note">{whatYouCanDo(t)}</p>
        {admin && t.root && !t.yours && (
          <button type="button" className="btn btn-ghost btn-s" onClick={() => setAsking(true)}>
            <span>Stop managing…</span>
          </button>
        )}
      </dd>
      <ConfirmDialog
        open={asking}
        onClose={() => setAsking(false)}
        onConfirm={() => void release()}
        busy={busy}
        title="Stop the service managing this folder?"
        confirmLabel="Stop managing"
        danger
      >
        <p>
          Anyone who can edit “{node.name}” will be able to add, rename, move and remove items in it, which may break what {treeServiceLabel(t)} expects to
          find. The change is recorded as an override. The service can claim the folder again.
        </p>
      </ConfirmDialog>
    </div>
  )
}

/** Asked when a managed folder refuses a change the caller may override. */
export function ManagedFolderAsk({ refusal, tree, onAnswer }: { refusal: ManagedRefusal; tree: ManagedTree; onAnswer: (ok: boolean) => void }) {
  const item = refusal.item ? `“${refusal.item}”` : 'This item'
  const many = refusal.managedFolders
  return (
    <ConfirmDialog
      open
      onClose={() => onAnswer(false)}
      onConfirm={() => onAnswer(true)}
      title={many ? 'This folder holds managed folders' : 'A service manages this folder'}
      confirmLabel="Override and continue"
      danger
    >
      <div className="managed-ask">
        <p className="managed-who">
          <Icon name="bot" size={16} strokeWidth={1.8} aria-hidden="true" />
          <span>
            {many ? (
              <>
                {item} holds {many === 1 ? 'a folder' : `${many} folders`} that {treeServiceLabel(tree)} keeps in order.
              </>
            ) : (
              <>
                {item} can’t be {refusal.action ?? 'changed'} by hand: {treeServiceLabel(tree)} adds, renames, moves and removes items
                {tree.folder ? ` in “${tree.folder.name}”` : ' there'}.
              </>
            )}
          </span>
        </p>
        {tree.message && <p className="mf-message">{tree.message}</p>}
        <p>You manage the folder, so you can go ahead. The override is recorded, and the service may undo it on its next run.</p>
      </div>
    </ConfirmDialog>
  )
}
