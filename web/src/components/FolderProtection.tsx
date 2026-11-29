import { useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { api, errorMessage, isApiError } from '../api/client'
import { keys, useNode } from '../api/queries'
import { tfApi, tfKeys, type Freeze } from '../api/transforms'
import type { DriveNode, Me } from '../api/types'
import { formatDate, formatDateTime, plural } from '../lib/format'
import { useMaybeSession, useSession } from '../lib/session'
import { ConfirmDialog, Dialog } from './Dialog'
import { FolderPicker } from './FolderPicker'
import { Icon } from './Icon'
import { toast } from './Toast'
import { Button, Field, Spinner, TextInput } from './ui'

// Sealing (docs/api.md § Sealed folders) and freezing (§ Publication
// freezes) a folder: the confirmations, and the quiet rows and actions the
// details panel shows. Both need an admin, or a manager of the folder who may
// manage transforms; only an admin unseals or removes a freeze.

export const SEAL_MEANS = 'Nothing inside can be changed, added, renamed or deleted. Only an admin can undo this.'

/** Seal or freeze this folder: admins, and its managers who may manage transforms. */
export function canProtect(me: Pick<Me, 'user'>, node: Pick<DriveNode, 'can' | 'kind' | 'generated' | 'parent_id'>): boolean {
  if (node.kind !== 'folder' || node.generated || !node.parent_id) return false
  return me.user.base_role === 'admin' || (!!me.user.capabilities?.manage_transforms && node.can.manage)
}

function useRefreshFolder() {
  const qc = useQueryClient()
  return (id: string) => {
    void qc.invalidateQueries({ queryKey: keys.node(id) })
    void qc.invalidateQueries({ queryKey: ['node', id] })
    void qc.invalidateQueries({ queryKey: ['children'] })
    void qc.invalidateQueries({ queryKey: tfKeys.freezes })
  }
}

/** "12 of 40 made, 2 failed"; while capturing, the total isn't known yet. */
export function freezeCounts(f: Pick<Freeze, 'built' | 'total' | 'failed' | 'captured' | 'state'>): string {
  if (!f.captured && f.state === 'building') return f.total ? `Recording… ${f.total} so far` : 'Recording what’s there…'
  const parts = [`${f.built} of ${plural(f.total, 'file')} made`]
  if (f.failed) parts.push(`${f.failed} failed`)
  return parts.join(', ')
}

/** Why trying a failed freeze again was refused. */
export function retryError(e: unknown): string {
  if (isApiError(e) && e.status === 409) return 'This folder has a newer freeze already, or this one isn’t failed any more.'
  if (isApiError(e) && e.status === 422 && /seal/i.test(e.message)) return 'This freeze needs the folder sealed, and it isn’t any more. Seal it, then try again.'
  if (isApiError(e) && e.status === 403) return 'You can’t freeze this folder: it needs an admin, or a manager of it who may manage transforms.'
  return `Couldn’t try again. ${errorMessage(e)}`
}

/** How far a freeze in progress has got. */
export function FreezeBar({ freeze: f }: { freeze: Freeze }) {
  const pct = f.total ? Math.round(((f.built + f.failed) / f.total) * 100) : 0
  return (
    <span className="tf-progress" role="progressbar" aria-valuemin={0} aria-valuemax={f.total} aria-valuenow={f.built + f.failed} aria-label="Made so far">
      <span className="tf-progress-bar">
        <span style={{ width: `${pct}%` }} />
      </span>
    </span>
  )
}

/**
 * The newest freeze of a folder, for the people who can see freezes; checked
 * every few seconds while it is being made. Undefined while unknown or when
 * the folder has a ready one (its `frozen_at` says so).
 */
function useFolderFreeze(node: Pick<DriveNode, 'id' | 'frozen_at'>, enabled: boolean) {
  return useQuery({
    queryKey: [...tfKeys.freezes, 'folder', node.id],
    queryFn: async ({ signal }) => {
      const items = (await tfApi.freezes(node.id, signal)).items ?? []
      return items.reduce<Freeze | null>((a, f) => (!a || f.created_at > a.created_at ? f : a), null)
    },
    enabled: enabled && !node.frozen_at,
    refetchInterval: (q) => (q.state.data?.state === 'building' ? 3000 : false),
    retry: false,
  })
}

function seesFreezesOf(me: Pick<Me, 'user'> | undefined): boolean {
  return !!me && (me.user.base_role === 'admin' || !!me.user.capabilities?.manage_transforms)
}

/** A freeze being made, or one that failed (with Try again): instead of offering Freeze… again. */
function FreezeStateRow({ freeze: f, folderId, folderName }: { freeze: Freeze; folderId: string; folderName: string }) {
  const qc = useQueryClient()
  const retry = useMutation({
    mutationFn: () => tfApi.retryFreeze(f.id),
    onSuccess: (next) => {
      toast(`Freezing “${folderName}” again`)
      qc.setQueryData([...tfKeys.freezes, 'folder', folderId], next)
      void qc.invalidateQueries({ queryKey: tfKeys.freezes })
    },
  })
  if (f.state === 'building')
    return (
      <div className="info-row">
        <dt>Frozen</dt>
        <dd>
          <span>Freezing…</span>
          <span className="info-sub">{freezeCounts(f)}</span>
          {f.captured && f.total > 0 && <FreezeBar freeze={f} />}
          <FreezeLink folderId={folderId} />
        </dd>
      </div>
    )
  if (f.state !== 'failed') return null
  return (
    <div className="info-row">
      <dt>Frozen</dt>
      <dd>
        <span title={formatDateTime(f.created_at)}>Freeze failed</span>
        {f.error && <span className="info-sub">{f.error}</span>}
        {retry.isError && (
          <span className="field-error" role="alert">
            {retryError(retry.error)}
          </span>
        )}
        <span>
          <Button size="s" variant="ghost" icon="refresh" busy={retry.isPending} onClick={() => retry.mutate()}>
            Try again
          </Button>
        </span>
        <FreezeLink folderId={folderId} />
      </dd>
    </div>
  )
}

/** The details panel's Frozen and Sealed rows for a folder. */
export function ProtectionRows({ node }: { node: DriveNode }) {
  const me = useMaybeSession()?.me
  const seesFreezes = seesFreezesOf(me)
  const frozenAt = node.frozen_at ?? node.publication?.frozen_at
  // Being frozen, or a freeze that failed: said instead of nothing (Freeze… would only be refused).
  const latest = useFolderFreeze(node, seesFreezes && node.kind === 'folder' && !node.generated && !!node.parent_id)
  const pending = !frozenAt && latest.data && latest.data.state !== 'ready' ? latest.data : null
  if (!frozenAt && !node.sealed && !pending) return null
  return (
    <>
      {pending && <FreezeStateRow freeze={pending} folderId={node.id} folderName={node.name} />}
      {frozenAt && (
        <div className="info-row">
          <dt>Frozen</dt>
          <dd>
            <span title={formatDateTime(frozenAt)}>Frozen {formatDate(frozenAt)}</span>
            <span className="info-sub">{node.frozen_at ? 'Its generated files stay as they were then.' : 'Seen through a frozen folder: generated files stay as they were then.'}</span>
            {node.frozen_at && seesFreezes && <FreezeLink folderId={node.id} />}
          </dd>
        </div>
      )}
      {node.sealed && (
        <div className="info-row">
          <dt>Sealed</dt>
          <dd>
            {node.sealed_at && (
              <span title={formatDateTime(node.sealed_at)}>
                {formatDate(node.sealed_at)}
                {node.sealed_by?.name ? ` by ${node.sealed_by.name}` : ''}
              </span>
            )}
            {node.sealed_via ? (
              <span className={node.sealed_at ? 'info-sub' : undefined}>
                {node.sealed_at ? 'Also sealed by ' : 'By '}
                <Link to={`/f/${node.sealed_via.id}`}>{node.sealed_via.name}</Link>
              </span>
            ) : (
              !node.sealed_at && <span>By a folder above it</span>
            )}
            <span className="info-sub">{SEAL_MEANS}</span>
          </dd>
        </div>
      )}
    </>
  )
}

/** Freeze…, Seal… and Unseal… for the details panel's actions; nothing for people who can't. */
export function ProtectionActions({ node }: { node: DriveNode }) {
  // Share pages have no session: nobody there seals or freezes.
  const me = useMaybeSession()?.me
  const [open, setOpen] = useState<'freeze' | 'seal' | 'unseal' | null>(null)
  const allowed = !!me && canProtect(me, node)
  const latest = useFolderFreeze(node, allowed)
  if (!me || !allowed) return null
  const isAdmin = me.user.base_role === 'admin'
  const ownSeal = !!node.sealed_at
  // Only when there's no freeze yet, or the last one failed: anything else would be refused.
  const canFreeze = !node.frozen_at && latest.isSuccess && (!latest.data || latest.data.state === 'failed')
  return (
    <>
      {canFreeze && (
        <Button size="s" variant="ghost" icon="clock" onClick={() => setOpen('freeze')}>
          Freeze…
        </Button>
      )}
      {!node.sealed && (
        <Button size="s" variant="ghost" icon="lock" onClick={() => setOpen('seal')}>
          Seal…
        </Button>
      )}
      {isAdmin && ownSeal && (
        <Button size="s" variant="ghost" icon="lock" onClick={() => setOpen('unseal')}>
          Unseal…
        </Button>
      )}
      {open === 'freeze' && <FreezeDialog folder={node} onClose={() => setOpen(null)} />}
      {open === 'seal' && <SealDialog folder={node} onClose={() => setOpen(null)} />}
      {open === 'unseal' && <UnsealDialog folder={node} onClose={() => setOpen(null)} />}
    </>
  )
}

export function SealDialog({ folder, onClose }: { folder: Pick<DriveNode, 'id' | 'name'>; onClose: () => void }) {
  const refresh = useRefreshFolder()
  const m = useMutation({
    mutationFn: () => api.seal(folder.id),
    onSuccess: () => {
      toast(`Sealed “${folder.name}”`)
      refresh(folder.id)
      onClose()
    },
  })
  return (
    <ConfirmDialog open onClose={onClose} onConfirm={() => m.mutate()} title={`Seal “${folder.name}”?`} confirmLabel="Seal folder" busy={m.isPending}>
      <div className="form-stack">
        <p className="dialog-copy">
          <strong>{SEAL_MEANS}</strong>
        </p>
        <p className="dialog-copy muted">Everyone who can open it still can, and can download what’s there. Tags and locations can still be set.</p>
        {m.isError && (
          <p className="form-error" role="alert">
            {sealError(m.error)}
          </p>
        )}
      </div>
    </ConfirmDialog>
  )
}

function sealError(e: unknown): string {
  if (isApiError(e) && e.status === 409) return 'A file in it finished uploading moments ago. Try again in a minute.'
  if (isApiError(e) && e.status === 403) return 'You can’t seal this folder.'
  return `Couldn’t seal. ${errorMessage(e)}`
}

/** Typed confirmation for removing a folder's own seal (admins, signed in). */
export function UnsealDialog({ folder, onClose }: { folder: Pick<DriveNode, 'id' | 'name'>; onClose: () => void }) {
  const refresh = useRefreshFolder()
  const [typed, setTyped] = useState('')
  const valid = typed.trim() === folder.name
  const m = useMutation({
    mutationFn: () => api.unseal(folder.id),
    onSuccess: () => {
      toast(`Unsealed “${folder.name}”`)
      refresh(folder.id)
      onClose()
    },
  })
  const confirm = () => valid && !m.isPending && m.mutate()
  return (
    <ConfirmDialog open onClose={onClose} onConfirm={confirm} title={`Unseal “${folder.name}”?`} confirmLabel="Unseal" danger busy={m.isPending} confirmDisabled={!valid}>
      <form
        className="form-stack"
        onSubmit={(e) => {
          e.preventDefault()
          confirm()
        }}
      >
        <p className="dialog-copy">People who can edit it will be able to change, add, rename and delete what’s inside again. A seal on a folder above or below it stays.</p>
        <Field label={`Type “${folder.name}” to confirm`} htmlFor="unseal-confirm">
          <TextInput id="unseal-confirm" data-autofocus value={typed} autoComplete="off" spellCheck={false} onChange={(e) => setTyped(e.target.value)} />
        </Field>
        {m.isError && (
          <p className="form-error" role="alert">
            {isApiError(m.error) && m.error.status === 403 ? 'Only an admin signed in to the drive can unseal.' : `Couldn’t unseal. ${errorMessage(m.error)}`}
          </p>
        )}
      </form>
    </ConfirmDialog>
  )
}

/** What freezing does, the order to publish in, and the choice to seal first. `folder` absent: pick one. */
export function FreezeDialog({ folder: given, onClose, onCreated }: { folder?: Pick<DriveNode, 'id' | 'name'>; onClose: () => void; onCreated?: (f: Freeze) => void }) {
  const refresh = useRefreshFolder()
  const { me } = useSession()
  const [picked, setPicked] = useState<{ id: string; name: string } | null>(given ?? null)
  const [picking, setPicking] = useState(!given)
  const node = useNode(picked?.id)
  const folder = node.data?.node
  const sealed = !!folder?.sealed
  // Sealing and freezing are two requests: say which one failed, and that a
  // folder sealed by the first stays sealed when the second fails.
  const m = useMutation({
    mutationFn: async (how: 'seal' | 'as-is') => {
      let sealedNow = false
      if (how === 'seal' && !sealed) {
        try {
          await api.seal(picked!.id)
        } catch (e) {
          throw new StepError('seal', e)
        }
        sealedNow = true
      }
      try {
        return { freeze: await tfApi.createFreeze(picked!.id, how === 'seal'), sealedNow }
      } catch (e) {
        throw new StepError('freeze', e, sealedNow)
      }
    },
    onSuccess: ({ freeze, sealedNow }) => {
      toast(`${sealedNow ? 'Sealed and freezing' : 'Freezing'} “${picked!.name}”. It’s ready when Admin › Freezes says Ready.`)
      refresh(picked!.id)
      onCreated?.(freeze)
      onClose()
    },
    onError: () => refresh(picked!.id),
  })
  if (picking)
    return (
      <FolderPicker
        title="Freeze which folder?"
        confirmLabel="Choose this folder"
        requireUpload={false}
        startId={picked?.id}
        onClose={() => (picked ? setPicking(false) : onClose())}
        onPick={(f) => {
          setPicked(f)
          setPicking(false)
          m.reset()
        }}
      />
    )
  const path = node.data ? `/${[...node.data.path.filter((p) => p.id !== me.root_id).map((p) => p.name), node.data.node.name].join('/')}` : null
  return (
    <Dialog
      open
      onClose={onClose}
      title={picked ? `Freeze “${picked.name}”?` : 'Freeze a folder'}
      size="m"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          {folder && !sealed && (
            <Button busy={m.isPending && m.variables === 'as-is'} disabled={m.isPending} onClick={() => m.mutate('as-is')} title="Its own files can still change; only generated files stay">
              Freeze without sealing
            </Button>
          )}
          <Button variant="primary" icon={sealed ? 'clock' : 'lock'} busy={m.isPending && m.variables === 'seal'} disabled={!folder || m.isPending} onClick={() => m.mutate('seal')}>
            {sealed ? 'Freeze' : 'Seal and freeze'}
          </Button>
        </>
      }
    >
      <div className="form-stack">
        <p className="dialog-copy">
          Freezing keeps the generated files in this folder exactly as they are now, whatever later happens to their sources, rules or transforms. Only an admin
          can remove a freeze.
        </p>
        <div className="scope-row">
          <span className="tf-path">{node.isPending ? <Spinner size={13} /> : (path ?? picked?.name)}</span>
          {!given && (
            <Button size="s" onClick={() => setPicking(true)}>
              Change
            </Button>
          )}
        </div>
        <div>
          <h3 className="tf-sub">To publish a folder</h3>
          <ol className="freeze-steps">
            <Step done={sealed}>Seal it, so nothing in it can change.</Step>
            <Step>Freeze it.</Step>
            <Step>Wait until Admin › Freezes says Ready.</Step>
            <Step>Then point links at it.</Step>
          </ol>
        </div>
        {folder && !sealed && (
          <p className="tf-note" role="note">
            <Icon name="lock" size={15} />
            <span>
              <strong>Seal and freeze</strong> seals it first: {SEAL_MEANS} <strong>Freeze without sealing</strong> leaves its own files open to change; only the
              generated files stay as they are.
            </span>
          </p>
        )}
        {sealed && <p className="muted">It’s sealed already.</p>}
        {m.isError && (
          <p className="form-error" role="alert">
            {stepError(m.error)}
          </p>
        )}
      </div>
    </Dialog>
  )
}

function Step({ done, children }: { done?: boolean; children: ReactNode }) {
  return <li className={done ? 'is-done' : ''}>{children}{done && <span className="muted"> Done.</span>}</li>
}

/** A failure of one of the dialog's two requests; `sealed`: the seal before it went through. */
class StepError extends Error {
  constructor(
    readonly step: 'seal' | 'freeze',
    readonly reason: unknown,
    readonly sealed = false,
  ) {
    super(errorMessage(reason))
  }
}

function stepError(e: unknown): string {
  if (!(e instanceof StepError)) return freezeError(e)
  if (e.step === 'seal') return `Nothing was frozen. ${sealError(e.reason)}`
  if (e.sealed) return `The folder is now sealed, but freezing it failed. ${freezeError(e.reason)} Choose Freeze to try again.`
  return freezeError(e.reason)
}

function freezeError(e: unknown): string {
  if (isApiError(e) && e.status === 409 && /upload/i.test(e.message)) return sealError(e)
  if (isApiError(e) && e.status === 409) return 'This folder already has a freeze. Delete it under Admin › Freezes first.'
  if (isApiError(e) && e.status === 422 && /seal/i.test(e.message)) return 'It must be sealed first: choose Seal and freeze, or Freeze without sealing.'
  if (isApiError(e) && e.status === 403) return 'You can’t freeze this folder: it needs an admin, or a manager of it who may manage transforms.'
  return `Couldn’t freeze. ${errorMessage(e)}`
}

/** Typed confirmation for removing a freeze: what stops being pinned. */
export function DeleteFreezeDialog({ freeze, folderName, folderPath, onClose, onDeleted }: { freeze: Freeze; folderName: string; folderPath: string | null; onClose: () => void; onDeleted?: () => void }) {
  const qc = useQueryClient()
  const [typed, setTyped] = useState('')
  const valid = typed.trim() === folderName
  const m = useMutation({
    mutationFn: () => tfApi.removeFreeze(freeze.id),
    onSuccess: () => {
      toast(`Removed the freeze on “${folderName}”`)
      void qc.invalidateQueries({ queryKey: tfKeys.freezes })
      void qc.invalidateQueries({ queryKey: ['node', freeze.folder_id] })
      void qc.invalidateQueries({ queryKey: ['children'] })
      onDeleted?.()
      onClose()
    },
  })
  const confirm = () => valid && !m.isPending && m.mutate()
  return (
    <ConfirmDialog open onClose={onClose} onConfirm={confirm} title={`Remove the freeze on “${folderName}”?`} confirmLabel="Remove freeze" danger busy={m.isPending} confirmDisabled={!valid}>
      <form
        className="form-stack"
        onSubmit={(e) => {
          e.preventDefault()
          confirm()
        }}
      >
        <p className="dialog-copy">
          {freeze.state === 'failed' ? (
            <>Nothing is pinned by a failed freeze. Removing it lets the folder be frozen again.</>
          ) : (
            <>
              {plural(freeze.built, 'generated file')} in {folderPath ?? folderName} stop being pinned: links into it will serve files made from the current sources,
              rules and transforms, and the frozen copies can be cleaned up. The folder’s own files don’t change; a seal stays.
            </>
          )}
        </p>
        <Field label={`Type “${folderName}” to confirm`} htmlFor="unfreeze-confirm">
          <TextInput id="unfreeze-confirm" data-autofocus value={typed} autoComplete="off" spellCheck={false} onChange={(e) => setTyped(e.target.value)} />
        </Field>
        {m.isError && (
          <p className="form-error" role="alert">
            {isApiError(m.error) && m.error.status === 403 ? 'Only an admin can remove this freeze.' : `Couldn’t remove it. ${errorMessage(m.error)}`}
          </p>
        )}
      </form>
    </ConfirmDialog>
  )
}

/** A link to the freeze on this folder, for the people who can see freezes. */
export function FreezeLink({ folderId }: { folderId: string }) {
  return (
    <Link to={`/admin/freezes?folder=${encodeURIComponent(folderId)}`} className="info-sub">
      See the freeze
    </Link>
  )
}
