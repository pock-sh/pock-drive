import { useEffect, useId, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage, thumbnailUrl } from '../api/client'
import { derivativeUrl, govApi, govKeys, type ArchivePolicy } from '../api/governance'
import { keys } from '../api/queries'
import type { ArchiveInfo, ArchiveTier, DriveNode } from '../api/types'
import { archiveLine, needsRestore, onRestoreRequest, restoreWait, tierLabel, useArchiveEnabled } from '../lib/archive'
import { formatBytes, formatCount, plural } from '../lib/format'
import { archiveRuleError, inheritedLine } from '../lib/governance'
import { useSession } from '../lib/session'
import { useDerivatives } from './AecPreview'
import { ConfirmDialog, Dialog } from './Dialog'
import { FileIcon } from './FileIcon'
import type { MenuItem } from './Menu'
import { toast } from './Toast'

// Archive tiers: files nobody has opened for a while move to cheaper storage.
// "Archived" files open as usual; "Deep archive" ones have to be restored
// first. The list shows a small chip, the details panel says where the file is
// and offers the actions, and a restore asks how long to keep the original.

/** The chip beside a file's name in the list and grid; nothing in standard storage. */
export function ArchiveBadge({ archive }: { archive?: ArchiveInfo }) {
  if (!archive) return null
  return (
    <span className={`archive-tag archive-tag-${archive.tier}`} title={archive.state === 'archiving' ? 'Moving to archive' : archiveLine(archive)}>
      {tierLabel(archive.tier)}
    </span>
  )
}

function refresh(qc: ReturnType<typeof useQueryClient>, node: DriveNode) {
  void qc.invalidateQueries({ queryKey: keys.node(node.id) })
  void qc.invalidateQueries({ queryKey: keys.archive(node.id) })
  if (node.parent_id) void qc.invalidateQueries({ queryKey: keys.children(node.parent_id) })
  void qc.invalidateQueries({ queryKey: ['children'] })
  void qc.invalidateQueries({ queryKey: keys.versions(node.id) })
}

/** The details panel block: where the file is, and what can be done about it. */
export function ArchiveSection({ node }: { node: DriveNode }) {
  const enabled = useArchiveEnabled()
  const qc = useQueryClient()
  const hid = useId()
  const [dialog, setDialog] = useState<'restore' | 'archive' | 'deep' | null>(null)
  const [busy, setBusy] = useState(false)
  const file = node.kind === 'file'
  if (!enabled || node.trashed_at || (!file && node.kind !== 'folder')) return null
  const a = node.archive
  const manage = node.can.manage
  const canArchive = manage
  const canRestore = file ? node.can.read && needsRestore(a) && a?.state !== 'restoring' : manage
  const canMoveBack = manage && file && !!a && (a.tier === 'archive' || a.state === 'restored')
  if (!a && !canArchive) return null

  const moveBack = async () => {
    setBusy(true)
    try {
      await api.moveToStandard(node.id)
      refresh(qc, node)
      toast(`“${node.name}” is moving back to Standard.`)
    } catch (e) {
      toast(`Couldn’t move it back. ${errorMessage(e)}`, { tone: 'danger' })
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="archive-panel" aria-labelledby={hid}>
      <h3 className="tags-h" id={hid}>
        Archive
      </h3>
      {a && <p className="archive-line">{archiveLine(a)}</p>}
      <div className="archive-actions">
        {canRestore && (
          <button type="button" className="btn btn-ghost btn-s" onClick={() => setDialog('restore')}>
            <span>Restore</span>
          </button>
        )}
        {canMoveBack && (
          <button type="button" className="btn btn-ghost btn-s" onClick={() => void moveBack()} disabled={busy}>
            <span>Move back to Standard</span>
          </button>
        )}
        {canArchive && a?.tier !== 'deep' && a?.tier !== 'archive' && (
          <button type="button" className="btn btn-ghost btn-s" onClick={() => setDialog('archive')}>
            <span>Archive now</span>
          </button>
        )}
        {canArchive && a?.tier !== 'deep' && (
          <button type="button" className="btn btn-ghost btn-s" onClick={() => setDialog('deep')}>
            <span>Deep archive now</span>
          </button>
        )}
      </div>
      {dialog === 'restore' && <RestoreDialog node={node} onClose={() => setDialog(null)} />}
      {(dialog === 'archive' || dialog === 'deep') && <ArchiveNowDialog node={node} tier={dialog === 'deep' ? 'deep' : 'archive'} onClose={() => setDialog(null)} />}
    </section>
  )
}

/** Days to keep the original open (1-30, default 7) and how fast; a folder says how much it brings back. */
export function RestoreDialog({ node, onClose, version }: { node: DriveNode; onClose: () => void; version?: string }) {
  const qc = useQueryClient()
  const uid = useId()
  const folder = node.kind === 'folder'
  const [days, setDays] = useState('7')
  const [speed, setSpeed] = useState<'standard' | 'bulk'>('standard')
  const [busy, setBusy] = useState(false)
  const summary = useQuery({ queryKey: keys.archive(node.id), queryFn: ({ signal }) => api.archiveSummary(node.id, signal), enabled: folder })
  const n = Number(days)
  const valid = Number.isInteger(n) && n >= 1 && n <= 30
  const touched = summary.data?.deep
  const nothing = folder && !!touched && touched.files === 0

  const submit = async () => {
    if (!valid || busy) return
    setBusy(true)
    try {
      await api.restoreArchived(node.id, { days: n, speed, ...(version ? { version } : {}) })
      refresh(qc, node)
      toast(`Restore requested for “${node.name}”. It should be ready in ${restoreWait(speed)}, and you’ll get a message when it is.`)
      onClose()
    } catch (e) {
      toast(`Couldn’t ask for the restore. ${errorMessage(e)}`, { tone: 'danger' })
      setBusy(false)
    }
  }

  return (
    <Dialog
      open
      onClose={onClose}
      size="s"
      title={`Restore “${node.name}”`}
      description={folder ? 'Brings back the files in this folder that are in deep archive.' : 'Brings back the original from deep archive.'}
      footer={
        <>
          <button type="button" className="btn btn-ghost btn-m" onClick={onClose}>
            <span>Cancel</span>
          </button>
          <button type="button" className="btn btn-primary btn-m" onClick={() => void submit()} disabled={busy || !valid || nothing}>
            <span>Restore</span>
          </button>
        </>
      }
    >
      <form
        className="archive-form"
        onSubmit={(e) => {
          e.preventDefault()
          void submit()
        }}
      >
        {folder && (
          <p className="archive-count" aria-live="polite">
            {summary.isPending && 'Counting…'}
            {summary.isError && 'Couldn’t count what is in deep archive.'}
            {touched && (nothing ? 'Nothing in this folder needs restoring.' : `${formatCount(touched.files)} ${touched.files === 1 ? 'file' : 'files'} · ${formatBytes(touched.bytes)}`)}
          </p>
        )}
        <div className="field">
          <label className="field-label" htmlFor={`${uid}-days`}>
            Days to keep it open
          </label>
          <input id={`${uid}-days`} className="input archive-days" type="number" min={1} max={30} step={1} value={days} onChange={(e) => setDays(e.target.value)} data-autofocus />
          <span className="field-hint">1 to 30 days. After that the original goes back to deep archive.</span>
        </div>
        <fieldset className="archive-speed">
          <legend className="field-label">How fast</legend>
          <label className="archive-opt">
            <input type="radio" name={`${uid}-speed`} checked={speed === 'standard'} onChange={() => setSpeed('standard')} />
            <span>
              Standard
              <span className="field-hint"> · {restoreWait('standard')}</span>
            </span>
          </label>
          <label className="archive-opt">
            <input type="radio" name={`${uid}-speed`} checked={speed === 'bulk'} onChange={() => setSpeed('bulk')} />
            <span>
              Bulk
              <span className="field-hint"> · {restoreWait('bulk')}, for large amounts</span>
            </span>
          </label>
        </fieldset>
        {!valid && <p className="field-error">Enter a whole number of days from 1 to 30.</p>}
      </form>
    </Dialog>
  )
}

/** Confirms moving a file, or everything in a folder, to archive or deep archive right now. */
export function ArchiveNowDialog({ node, tier, onClose }: { node: DriveNode; tier: ArchiveTier; onClose: () => void }) {
  const qc = useQueryClient()
  const [busy, setBusy] = useState(false)
  const deep = tier === 'deep'
  const folder = node.kind === 'folder'
  const summary = useQuery({ queryKey: keys.archive(node.id), queryFn: ({ signal }) => api.archiveSummary(node.id, signal), enabled: folder })
  // What moves: files still in standard storage, plus archived ones when going to deep archive.
  const moving = summary.data ? { files: summary.data.standard.files + (deep ? summary.data.archive.files : 0), bytes: summary.data.standard.bytes + (deep ? summary.data.archive.bytes : 0) } : null
  const go = async () => {
    setBusy(true)
    try {
      const c = await api.archiveNow(node.id, tier)
      refresh(qc, node)
      toast(c.files === 0 ? 'Nothing needed moving.' : `Moving ${plural(c.files, 'file')} (${formatBytes(c.bytes)}) to ${deep ? 'deep archive' : 'archive'}.`)
      onClose()
    } catch (e) {
      toast(`Couldn’t archive it. ${errorMessage(e)}`, { tone: 'danger' })
      setBusy(false)
    }
  }
  return (
    <ConfirmDialog open onClose={onClose} onConfirm={() => void go()} busy={busy} confirmDisabled={folder && moving?.files === 0} title={deep ? 'Deep archive now?' : 'Archive now?'} confirmLabel={deep ? 'Deep archive now' : 'Archive now'}>
      <p>
        {folder ? `Every file in “${node.name}”` : `“${node.name}”`} moves to cheaper storage. Files under 128 KB stay in Standard.{' '}
        {deep
          ? `Deep archive is the cheapest. The original can’t be opened until someone restores it, which takes ${restoreWait('standard')}.`
          : 'Archived files open as usual.'}
      </p>
      {folder && (
        <p className="archive-count" aria-live="polite">
          {summary.isPending && 'Counting…'}
          {summary.isError && 'Couldn’t count what would move.'}
          {moving && (moving.files === 0 ? 'Nothing in this folder would move. Files under 128 KB stay in Standard.' : `${plural(moving.files, 'file')} · ${formatBytes(moving.bytes)}`)}
        </p>
      )}
    </ConfirmDialog>
  )
}

/**
 * What opens in place of a deep-archived original: the stored preview (else the
 * thumbnail, else the file icon) and a panel to restore it. Nothing here asks
 * for the original itself.
 */
export function ArchivedPreview({ node, large = false }: { node: DriveNode; large?: boolean }) {
  const [dialog, setDialog] = useState(false)
  const [broken, setBroken] = useState<'preview' | 'thumb' | null>(null)
  const hid = useId()
  const q = useDerivatives({ nodeId: node.id, versionId: node.current_version?.id })
  const a = node.archive
  const hasPreview = !!q.data?.items?.some((i) => i.kind === 'preview')
  const src =
    hasPreview && broken === null
      ? derivativeUrl(node.id, 'preview', q.data!.version_id)
      : node.thumbnail && broken !== 'thumb'
        ? thumbnailUrl(node)
        : null
  const restoring = a?.state === 'restoring'
  return (
    <div className={`archived-open ${large ? 'is-large' : ''}`}>
      <div className={`preview preview-image ${large ? 'is-large' : ''}`}>
        {src ? (
          <img src={src} alt={`Preview of ${node.name}`} onError={() => setBroken(broken === null && hasPreview ? 'preview' : 'thumb')} />
        ) : (
          <FileIcon kind={node.kind} mime={node.mime} name={node.name} size={large ? 72 : 48} restricted={node.restricted} />
        )}
      </div>
      <section className="archive-panel archived-open-panel" aria-labelledby={hid}>
        <h3 className="tags-h" id={hid}>
          Restore to open the original
        </h3>
        <p className="archive-line">This file is in deep archive.{src ? ' You can still see its preview.' : ''}</p>
        {restoring && a ? (
          <p className="archive-line">{archiveLine(a)}</p>
        ) : (
          node.can.read && (
            <div className="archive-actions">
              <button type="button" className="btn btn-primary btn-s" onClick={() => setDialog(true)}>
                <span>Restore</span>
              </button>
            </div>
          )
        )}
      </section>
      {dialog && <RestoreDialog node={node} onClose={() => setDialog(false)} />}
    </div>
  )
}

/** Opens the restore dialog for any download that hits a deep-archived file. Mount once, near the app root. */
export function ArchiveRestoreHost() {
  const [ask, setAsk] = useState<{ node: DriveNode; version?: string } | null>(null)
  useEffect(() => {
    onRestoreRequest((node, version) => setAsk({ node, version }))
    return () => onRestoreRequest(null)
  }, [])
  return ask ? <RestoreDialog node={ask.node} version={ask.version} onClose={() => setAsk(null)} /> : null
}

// ---- The folder setting and the site defaults ----

export type DaysMode = 'inherit' | 'never' | 'days'
export interface DaysChoiceValue {
  mode: DaysMode
  days: string
}

/** A stored value (null inherits, 0 is never) as a choice. */
export const choiceOf = (v: number | null): DaysChoiceValue => (v === null ? { mode: 'inherit', days: '' } : v === 0 ? { mode: 'never', days: '' } : { mode: 'days', days: String(v) })

/** The number to send: null inherits, 0 is never; undefined while the days typed are not a whole number from 1 to 36,500. */
export function choiceValue(c: DaysChoiceValue): number | null | undefined {
  if (c.mode === 'inherit') return null
  if (c.mode === 'never') return 0
  const n = Number(c.days)
  return c.days.trim() !== '' && Number.isInteger(n) && n >= 1 && n <= 36500 ? n : undefined
}

/** One field: Same as the folder above / Never / After N days. `inherit` is left out on the site defaults. */
export function DaysChoice({ legend, hint, value, onChange, inherit, inheritedNote, disabled }: { legend: string; hint: string; value: DaysChoiceValue; onChange: (v: DaysChoiceValue) => void; inherit?: boolean; inheritedNote?: string; disabled?: boolean }) {
  const uid = useId()
  const bad = value.mode === 'days' && choiceValue(value) === undefined
  return (
    <fieldset className="archive-speed archive-choice" disabled={disabled}>
      <legend className="field-label">{legend}</legend>
      {inherit && (
        <label className="archive-opt">
          <input type="radio" name={`${uid}-mode`} checked={value.mode === 'inherit'} onChange={() => onChange({ ...value, mode: 'inherit' })} />
          <span>
            <span>Same as the folder above</span>
            {inheritedNote && <span className="field-hint archive-inherited">{inheritedNote}</span>}
          </span>
        </label>
      )}
      <label className="archive-opt">
        <input type="radio" name={`${uid}-mode`} checked={value.mode === 'never'} onChange={() => onChange({ ...value, mode: 'never' })} />
        <span>Never</span>
      </label>
      <label className="archive-opt">
        <input type="radio" name={`${uid}-mode`} checked={value.mode === 'days'} onChange={() => onChange({ ...value, mode: 'days' })} />
        <span>After N days</span>
      </label>
      {value.mode === 'days' && (
        <input
          className="input archive-days"
          type="number"
          inputMode="numeric"
          min={1}
          max={36500}
          step={1}
          aria-label={`${legend}: number of days`}
          aria-invalid={bad || undefined}
          value={value.days}
          onChange={(e) => onChange({ mode: 'days', days: e.target.value })}
        />
      )}
      {bad && <span className="field-error">Whole days from 1 to 36,500.</span>}
      <span className="field-hint">{hint}</span>
    </fieldset>
  )
}

const ARCHIVE_HINT = 'Files in a folder move to Archive together once nothing in it has been added or opened for this long. They open as usual.'
const DEEP_HINT = 'Deep archive costs least, but a file must be restored before it opens, which takes hours.'

/** Archive and Deep archive for one folder, with what applies from above. Saves on its own. */
export function ArchivePolicySection({ folder }: { folder: { id: string; name: string } }) {
  const enabled = useArchiveEnabled()
  const q = useQuery({ queryKey: govKeys.archivePolicy(folder.id), queryFn: ({ signal }) => govApi.archivePolicy(folder.id, signal), enabled })
  if (!enabled) return null
  return (
    <section className="share-section">
      <h3 className="share-h">Archiving</h3>
      {q.isPending ? (
        <p className="share-note muted">Loading…</p>
      ) : q.isError ? (
        <p className="form-error" role="alert">
          {errorMessage(q.error)}
        </p>
      ) : (
        <ArchivePolicyForm folder={folder} policy={q.data} />
      )}
    </section>
  )
}

function ArchivePolicyForm({ folder, policy: p }: { folder: { id: string; name: string }; policy: ArchivePolicy }) {
  const qc = useQueryClient()
  const [a, setA] = useState(() => choiceOf(p.archive_after_days))
  const [d, setD] = useState(() => choiceOf(p.deep_archive_after_days))
  useEffect(() => {
    setA(choiceOf(p.archive_after_days))
    setD(choiceOf(p.deep_archive_after_days))
  }, [p.archive_after_days, p.deep_archive_after_days])
  const av = choiceValue(a)
  const dv = choiceValue(d)
  // What would apply: inheriting is only known while the folder inherits today (the server reports the value above only then).
  const known = (v: number | null | undefined, own: number | null, effective: number) => (v === null ? (own === null ? effective : undefined) : v)
  const ea = known(av, p.archive_after_days, p.effective_archive_after_days)
  const ed = known(dv, p.deep_archive_after_days, p.effective_deep_archive_after_days)
  const rule = ea !== undefined && ed !== undefined ? archiveRuleError(ea, ed) : null
  const valid = av !== undefined && dv !== undefined && !rule
  const changed = av !== p.archive_after_days || dv !== p.deep_archive_after_days
  const m = useMutation({
    mutationFn: () => govApi.setArchivePolicy(folder.id, { archive_after_days: av as number | null, deep_archive_after_days: dv as number | null }),
    onSuccess: (np) => {
      qc.setQueryData(govKeys.archivePolicy(folder.id), np)
      void qc.invalidateQueries({ queryKey: govKeys.all })
      toast(`Archive settings saved for “${folder.name}”.`, { tone: 'success' })
    },
  })
  const note = (own: number | null, eff: number, from: ArchivePolicy['archive_from'], what: 'archive' | 'deep') =>
    own === null ? inheritedLine(eff, from, what) : 'Takes the value from the folder above, or the drive’s default when no folder sets one.'
  return (
    <form
      className="archive-form"
      onSubmit={(e) => {
        e.preventDefault()
        if (valid && changed && !m.isPending) m.mutate()
      }}
    >
      <p className="share-note muted">
        Files in this folder move to cheaper storage after the days below with no changes or opens, and still open as usual. Past the second number they go to deep archive,
        where opening the original takes hours and has to be requested.
      </p>
      <DaysChoice legend="Archive after (days)" hint={ARCHIVE_HINT} value={a} onChange={setA} inherit inheritedNote={note(p.archive_after_days, p.effective_archive_after_days, p.archive_from, 'archive')} disabled={m.isPending} />
      <DaysChoice legend="Deep archive after (days)" hint={DEEP_HINT} value={d} onChange={setD} inherit inheritedNote={note(p.deep_archive_after_days, p.effective_deep_archive_after_days, p.deep_archive_from, 'deep')} disabled={m.isPending} />
      {rule && (
        <p className="form-error" role="alert">
          {rule}
        </p>
      )}
      {m.isError && (
        <p className="form-error" role="alert">
          {errorMessage(m.error)}
        </p>
      )}
      <div className="archive-actions">
        <button type="submit" className="btn btn-primary btn-s" disabled={!valid || !changed || m.isPending}>
          <span>Save</span>
        </button>
      </div>
    </form>
  )
}

/** For folder menus: managers (not admins, whose dialog already has it) get "Archive settings…"; render `dialog` once. */
export function useArchivePolicyMenu() {
  const enabled = useArchiveEnabled()
  const { me } = useSession()
  const [folder, setFolder] = useState<{ id: string; name: string } | null>(null)
  const isAdmin = me.user.base_role === 'admin'
  return {
    items: (n: DriveNode | null | undefined): MenuItem[] =>
      enabled && !isAdmin && n && n.kind === 'folder' && n.can.manage && !n.trashed_at
        ? [{ label: 'Archive settings…', icon: 'archive', onSelect: () => setFolder({ id: n.id, name: n.name || 'Drive' }) }]
        : [],
    dialog: folder ? (
      <Dialog
        open
        onClose={() => setFolder(null)}
        size="s"
        title="Archive settings"
        description={folder.name}
        footer={
          <button type="button" className="btn btn-primary btn-m" onClick={() => setFolder(null)}>
            <span>Done</span>
          </button>
        }
      >
        <ArchivePolicySection folder={folder} />
      </Dialog>
    ) : null,
  }
}
