import { useEffect, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { errorMessage } from '../api/client'
import { govApi, govKeys, type FolderPolicy, type Hold, type IndexingMode } from '../api/governance'
import type { DriveNode } from '../api/types'
import { formatBytes, formatDateTime, formatRelative } from '../lib/format'
import { bytesToQuota, formatDays, quotaToBytes, quotaUsage, type QuotaUnit } from '../lib/governance'
import { useSession } from '../lib/session'
import { ConfirmDialog, Dialog } from './Dialog'
import { ArchivePolicySection } from './Archive'
import { Icon } from './Icon'
import type { MenuItem } from './Menu'
import { toast } from './Toast'
import { Badge, Button, ErrorState, Field, Select, Spinner, TextInput } from './ui'

// A folder's governance for admins: legal holds, retention and quota, in one
// dialog reachable from the admin pages and from the folder's menu.

/** For folder menus: admins get "Retention, quota and holds…"; render `dialog` once. */
export function useFolderPolicyMenu() {
  const { me } = useSession()
  const [folder, setFolder] = useState<{ id: string; name: string } | null>(null)
  const isAdmin = me.user.base_role === 'admin'
  return {
    items: (n: DriveNode | null | undefined): MenuItem[] =>
      isAdmin && n && n.kind === 'folder' ? [{ label: 'Retention, quota and holds…', icon: 'shield', onSelect: () => setFolder({ id: n.id, name: n.name || 'Drive' }) }] : [],
    dialog: folder ? <FolderPolicyDialog folder={folder} onClose={() => setFolder(null)} /> : null,
  }
}

/** Thin usage bar: amber from 80 %, red when full. Text carries the numbers too. */
export function UsageBar({ used, quota, compact }: { used: number; quota: number | null | undefined; compact?: boolean }) {
  const u = quotaUsage(used, quota)
  if (!u) return compact ? <span className="muted">No quota</span> : null
  return (
    <span className={`usage ${compact ? 'is-compact' : ''} is-${u.tone}`}>
      <span className="usage-track" role="meter" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(u.ratio * 100)} aria-label="Quota used">
        <span className="usage-fill" style={{ width: `${Math.max(u.ratio > 0 ? 1.5 : 0, u.ratio * 100)}%` }} />
      </span>
      <span className="usage-label">{u.label}</span>
    </span>
  )
}

function invalidateGov(qc: ReturnType<typeof useQueryClient>) {
  void qc.invalidateQueries({ queryKey: govKeys.all })
}

export function PlaceHoldDialog({ folder, onClose, onPlaced }: { folder: { id: string; name: string }; onClose: () => void; onPlaced?: (h: Hold) => void }) {
  const qc = useQueryClient()
  const [reason, setReason] = useState('')
  const m = useMutation({
    mutationFn: () => govApi.placeHold(folder.id, reason.trim()),
    onSuccess: (h) => {
      toast(`“${folder.name}” is on legal hold. Nothing in it can be deleted or moved out until the hold is released.`, { tone: 'success' })
      invalidateGov(qc)
      onPlaced?.(h)
      onClose()
    },
  })
  const valid = !!reason.trim() && reason.trim().length <= 2000
  const confirm = () => valid && !m.isPending && m.mutate()
  return (
    <ConfirmDialog open onClose={onClose} onConfirm={confirm} title={`Place a legal hold on “${folder.name}”?`} confirmLabel="Place hold" busy={m.isPending} confirmDisabled={!valid}>
      <form
        className="form-stack"
        onSubmit={(e) => {
          e.preventDefault()
          confirm()
        }}
      >
        <p className="dialog-copy">
          While it’s held, nothing in this folder can be moved to the trash, deleted forever or moved out, and no stored version can be removed. People can still open, rename and
          add new versions. The reason is only shown to admins.
        </p>
        <Field label="Reason" hint="Required. Kept in the audit log, e.g. “Dispute with Acme, matter 2026-114”." htmlFor="hold-reason">
          <TextInput id="hold-reason" data-autofocus value={reason} maxLength={2000} onChange={(e) => setReason(e.target.value)} autoComplete="off" />
        </Field>
        {m.isError && (
          <p className="form-error" role="alert">
            {errorMessage(m.error)}
          </p>
        )}
      </form>
    </ConfirmDialog>
  )
}

export function ReleaseHoldDialog({ hold, onClose }: { hold: Hold; onClose: () => void }) {
  const qc = useQueryClient()
  const [reason, setReason] = useState('')
  const m = useMutation({
    mutationFn: () => govApi.releaseHold(hold.id, reason.trim()),
    onSuccess: () => {
      toast(`Released the hold on “${hold.node.name}”.`, { tone: 'success' })
      invalidateGov(qc)
      onClose()
    },
  })
  const valid = !!reason.trim()
  const confirm = () => valid && !m.isPending && m.mutate()
  return (
    <ConfirmDialog open onClose={onClose} onConfirm={confirm} title={`Release the hold on “${hold.node.name}”?`} confirmLabel="Release hold" danger busy={m.isPending} confirmDisabled={!valid}>
      <form
        className="form-stack"
        onSubmit={(e) => {
          e.preventDefault()
          confirm()
        }}
      >
        <p className="dialog-copy">
          Placed {formatRelative(hold.created_at)}
          {hold.created_by ? ` by ${hold.created_by.name}` : ''}: “{hold.reason}”. Once released, its contents can be deleted again (other holds and retention still apply).
        </p>
        <Field label="Reason" hint="Required. Kept in the audit log, e.g. “Matter settled”." htmlFor="release-reason">
          <TextInput id="release-reason" data-autofocus value={reason} onChange={(e) => setReason(e.target.value)} autoComplete="off" />
        </Field>
        {m.isError && (
          <p className="form-error" role="alert">
            {errorMessage(m.error)}
          </p>
        )}
      </form>
    </ConfirmDialog>
  )
}

/** Retention, quota and holds for one folder. */
export function FolderPolicyDialog({ folder, onClose }: { folder: { id: string; name: string }; onClose: () => void }) {
  const q = useQuery({ queryKey: govKeys.folderPolicy(folder.id), queryFn: ({ signal }) => govApi.folderPolicy(folder.id, signal) })
  return (
    <Dialog
      open
      onClose={onClose}
      size="m"
      title={`Retention, quota and holds`}
      description={q.data ? <span className="policy-path">{q.data.node.path || folder.name}</span> : folder.name}
      footer={
        <Button variant="primary" onClick={onClose}>
          Done
        </Button>
      }
    >
      {q.isPending ? (
        <div className="share-loading">
          <Spinner label="Loading the folder’s policy" />
        </div>
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <PolicyBody policy={q.data} />
      )}
    </Dialog>
  )
}

export function PolicyBody({ policy: p }: { policy: FolderPolicy }) {
  const [placing, setPlacing] = useState(false)
  const [releasing, setReleasing] = useState<Hold | null>(null)
  const holds = p.holds ?? []
  return (
    <div className="policy">
      <section className="share-section">
        <div className="share-h-row">
          <h3 className="share-h">Legal holds</h3>
          <Button size="s" icon="lock" onClick={() => setPlacing(true)}>
            Place hold
          </Button>
        </div>
        {holds.length === 0 ? (
          <p className="share-note muted">No holds here or above. Content can be deleted as usual.</p>
        ) : (
          <ul className="grants holds-list">
            {holds.map((h) => {
              const here = h.node.id === p.node.id
              return (
                <li key={h.id} className="grant hold-item">
                  <span className="principal-icon">
                    <Icon name="lock" size={15} />
                  </span>
                  <span className="principal-text">
                    <span className="principal-name">
                      {here ? 'On this folder' : <>Inherited from <Link to={`/f/${h.node.id}`}>{h.node.name || 'Drive'}</Link></>}
                      {!here && <Badge>Above</Badge>}
                    </span>
                    <span className="principal-sub">
                      “{h.reason}”, placed {formatRelative(h.created_at)}
                      {h.created_by ? ` by ${h.created_by.name}` : ''}
                    </span>
                  </span>
                  <Button size="s" variant="danger-ghost" onClick={() => setReleasing(h)} title={`Placed ${formatDateTime(h.created_at)}`}>
                    Release
                  </Button>
                </li>
              )
            })}
          </ul>
        )}
      </section>
      <RetentionSection policy={p} />
      <QuotaSection policy={p} />
      <IndexingSection policy={p} />
      <ArchivePolicySection folder={p.node} />
      {p.updated_at && (
        <p className="share-note muted">
          Policy last changed {formatRelative(p.updated_at)}
          {p.updated_by ? ` by ${p.updated_by.name}` : ''}.
        </p>
      )}
      {placing && <PlaceHoldDialog folder={p.node} onClose={() => setPlacing(false)} />}
      {releasing && <ReleaseHoldDialog hold={releasing} onClose={() => setReleasing(null)} />}
    </div>
  )
}

function usePolicyMutation<T>(p: FolderPolicy, fn: (v: T) => Promise<FolderPolicy>, ok: (v: T) => string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: fn,
    onSuccess: (np, v) => {
      qc.setQueryData(govKeys.folderPolicy(p.node.id), np)
      invalidateGov(qc)
      toast(ok(v), { tone: 'success' })
    },
    onError: (e) => toast(`Couldn’t save. ${errorMessage(e)}`, { tone: 'danger' }),
  })
}

function RetentionSection({ policy: p }: { policy: FolderPolicy }) {
  const [days, setDays] = useState(p.retention_days ? String(p.retention_days) : '')
  useEffect(() => setDays(p.retention_days ? String(p.retention_days) : ''), [p.retention_days])
  const m = usePolicyMutation<number | null>(
    p,
    (d) => govApi.setRetention(p.node.id, d),
    (d) => (d ? `“${p.node.name}” now keeps everything for ${formatDays(d)}.` : `Retention cleared on “${p.node.name}”.`),
  )
  const n = Number(days)
  const valid = days.trim() !== '' && Number.isInteger(n) && n >= 1 && n <= 36500
  const changed = (p.retention_days ?? null) !== (valid ? n : null)
  const inherited = p.effective_retention_days && (!p.retention_days || p.effective_retention_days > p.retention_days)
  return (
    <section className="share-section">
      <h3 className="share-h">Retention</h3>
      <p className="share-note muted">Content can be trashed at any time, but isn’t deleted forever (by a person or trash auto-purge) until it’s this many days old.</p>
      <form
        className="policy-row"
        onSubmit={(e) => {
          e.preventDefault()
          if (valid && changed) m.mutate(n)
        }}
      >
        <Field label="Keep for (days)" htmlFor="pol-days" error={days.trim() && !valid ? 'Whole days from 1 to 36,500.' : null}>
          <TextInput id="pol-days" type="number" inputMode="numeric" min={1} max={36500} step={1} placeholder="No retention" value={days} onChange={(e) => setDays(e.target.value)} />
        </Field>
        <Button type="submit" variant="primary" busy={m.isPending && m.variables !== null} disabled={!valid || !changed}>
          Save
        </Button>
        {p.retention_days !== null && (
          <Button variant="ghost" busy={m.isPending && m.variables === null} onClick={() => m.mutate(null)}>
            Clear
          </Button>
        )}
      </form>
      {inherited && (
        <p className="share-note">
          <Icon name="info" size={14} /> A folder above keeps content for {formatDays(p.effective_retention_days)}, which applies here too.
        </p>
      )}
    </section>
  )
}

const INDEXING_LABEL: Record<IndexingMode, string> = {
  full: 'Read everything',
  light: 'Thumbnails only for pictures',
}

function IndexingSection({ policy: p }: { policy: FolderPolicy }) {
  const m = usePolicyMutation<IndexingMode | null>(
    p,
    (mode) => govApi.setIndexing(p.node.id, mode),
    (mode) => (mode ? `“${p.node.name}”: ${INDEXING_LABEL[mode].toLowerCase()}.` : `“${p.node.name}” now follows the folder above.`),
  )
  const value = p.indexing ?? ''
  return (
    <section className="share-section">
      <h3 className="share-h">Search indexing</h3>
      <p className="share-note muted">
        For render output and image sequences: pictures get a thumbnail and are found by name, without reading their text or
        what they show. Documents and videos are still read. Applies to files added from now on.
      </p>
      <div className="policy-row">
        <Field label="Pictures in this folder" htmlFor="pol-indexing">
          <Select
            id="pol-indexing"
            value={value}
            disabled={m.isPending}
            onChange={(e) => m.mutate((e.target.value || null) as IndexingMode | null)}
          >
            <option value="">
              Same as the folder above{p.indexing ? '' : ` (${INDEXING_LABEL[p.effective_indexing ?? 'full'].toLowerCase()})`}
            </option>
            <option value="full">{INDEXING_LABEL.full}</option>
            <option value="light">{INDEXING_LABEL.light}</option>
          </Select>
        </Field>
      </div>
    </section>
  )
}

function QuotaSection({ policy: p }: { policy: FolderPolicy }) {
  const init = bytesToQuota(p.quota_bytes)
  const [value, setValue] = useState(init.value)
  const [unit, setUnit] = useState<QuotaUnit>(init.unit)
  useEffect(() => {
    const v = bytesToQuota(p.quota_bytes)
    setValue(v.value)
    setUnit(v.unit)
  }, [p.quota_bytes])
  const m = usePolicyMutation<number | null>(
    p,
    (b) => govApi.setQuota(p.node.id, b),
    (b) => (b ? `“${p.node.name}” can now hold up to ${formatBytes(b)}.` : `Quota removed from “${p.node.name}”.`),
  )
  const bytes = quotaToBytes(value, unit)
  const changed = bytes !== (p.quota_bytes ?? null)
  return (
    <section className="share-section">
      <h3 className="share-h">Quota</h3>
      <p className="share-note muted">Counts every stored version, the trash and uploads in progress. Uploads and moves that wouldn’t fit are refused.</p>
      <form
        className="policy-row"
        onSubmit={(e) => {
          e.preventDefault()
          if (bytes && changed) m.mutate(bytes)
        }}
      >
        <Field label="Quota" htmlFor="pol-quota" error={value.trim() && !bytes ? 'Enter a size above zero.' : null}>
          <span className="policy-quota">
            <TextInput id="pol-quota" type="number" inputMode="decimal" min={0} step="any" placeholder="No quota" value={value} onChange={(e) => setValue(e.target.value)} />
            <Select value={unit} onChange={(e) => setUnit(e.target.value as QuotaUnit)} aria-label="Unit">
              <option value="GB">GB</option>
              <option value="TB">TB</option>
            </Select>
          </span>
        </Field>
        <Button type="submit" variant="primary" busy={m.isPending && m.variables !== null} disabled={!bytes || !changed}>
          Save
        </Button>
        {p.quota_bytes !== null && (
          <Button variant="ghost" busy={m.isPending && m.variables === null} onClick={() => m.mutate(null)}>
            Remove
          </Button>
        )}
      </form>
      {p.quota_bytes ? <UsageBar used={p.used_bytes} quota={p.quota_bytes} /> : <p className="share-note muted">Uses {formatBytes(p.used_bytes)} now.</p>}
    </section>
  )
}
