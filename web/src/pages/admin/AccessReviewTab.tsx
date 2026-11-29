import { useMemo, useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from 'react-router'
import { errorMessage } from '../../api/client'
import { govApi, govKeys, type CreatedLink, type HeldGrant, type PersonAccess, type PersonSummary } from '../../api/governance'
import { ConfirmDialog, Dialog } from '../../components/Dialog'
import { Icon } from '../../components/Icon'
import { toast } from '../../components/Toast'
import { Avatar, Badge, Button, EmptyState, ErrorState, Segmented, Select, Spinner, TextInput } from '../../components/ui'
import { BASE_ROLE_LABEL, ROLE_LABEL, endOfDayIso, formatDateTime, formatRelative, plural } from '../../lib/format'
import { VIA_LABEL, reviewItems, reviewKey, reviewResultText, type ReviewAction } from '../../lib/governance'
import { usePref } from '../../lib/theme'

type View = 'people' | 'stale' | 'expiring'

/** Admin → Access review: who can reach what, stale guest access, what's about to expire; confirm or revoke in bulk. */
export function AccessReviewTab() {
  const [view, setView] = usePref<View>('admin-review', 'people', ['people', 'stale', 'expiring'])
  return (
    <section className="panel">
      <p className="section-lede">
        Check who can reach what. Confirm access that’s still needed (optionally with a new end date) and revoke the rest. Every decision is recorded in the audit log with
        your note.
      </p>
      <div className="panel-bar">
        <Segmented
          label="Review"
          value={view}
          onChange={setView}
          options={[
            { value: 'people', label: 'People' },
            { value: 'stale', label: 'Unused guest access' },
            { value: 'expiring', label: 'Expiring soon' },
          ]}
        />
      </div>
      {view === 'people' && <PeopleReview />}
      {view === 'stale' && <StaleReview />}
      {view === 'expiring' && <ExpiringReview />}
    </section>
  )
}

// ---- selection + the bulk bar ----

function useReviewSelection() {
  const [sel, setSel] = useState<Set<string>>(() => new Set())
  return {
    sel,
    has: (k: string) => sel.has(k),
    toggle: (k: string) =>
      setSel((s) => {
        const n = new Set(s)
        if (n.has(k)) n.delete(k)
        else n.add(k)
        return n
      }),
    setMany: (ks: string[], on: boolean) =>
      setSel((s) => {
        const n = new Set(s)
        for (const k of ks) {
          if (on) n.add(k)
          else n.delete(k)
        }
        return n
      }),
    clear: () => setSel(new Set()),
  }
}
type Selection = ReturnType<typeof useReviewSelection>

function Check({ sel, k, label, disabled, title }: { sel: Selection; k: string; label: string; disabled?: boolean; title?: string }) {
  return <input type="checkbox" className="gov-checkbox" checked={sel.has(k)} onChange={() => sel.toggle(k)} aria-label={label} disabled={disabled} title={title} />
}

function CheckAll({ sel, keys, label }: { sel: Selection; keys: string[]; label: string }) {
  const all = keys.length > 0 && keys.every((k) => sel.has(k))
  const some = !all && keys.some((k) => sel.has(k))
  return (
    <input
      type="checkbox"
      className="gov-checkbox"
      checked={all}
      ref={(el) => {
        if (el) el.indeterminate = some
      }}
      disabled={keys.length === 0}
      onChange={() => sel.setMany(keys, !all)}
      aria-label={label}
    />
  )
}

function ReviewBar({ sel, onDone }: { sel: Selection; onDone?: () => void }) {
  const qc = useQueryClient()
  const [note, setNote] = useState('')
  const [until, setUntil] = useState('')
  const [revoking, setRevoking] = useState(false)
  const m = useMutation({
    mutationFn: (action: ReviewAction) => govApi.review({ note: note.trim(), items: reviewItems(sel.sel, action, endOfDayIso(until)) }),
    onSuccess: (r) => {
      toast(reviewResultText(r), { tone: 'success' })
      sel.clear()
      setNote('')
      setUntil('')
      setRevoking(false)
      void qc.invalidateQueries({ queryKey: ['gov', 'review'] })
      void qc.invalidateQueries({ queryKey: ['access'] })
      void qc.invalidateQueries({ queryKey: ['links'] })
      onDone?.()
    },
    onError: (e) => toast(`Couldn’t apply the review. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const n = sel.sel.size
  if (n === 0) return null
  const valid = !!note.trim()
  const today = new Date().toISOString().slice(0, 10)
  return (
    <div className="review-bar" role="region" aria-label="Review the selected access">
      <strong className="review-count">{plural(n, 'item')} selected</strong>
      <TextInput className="review-note" placeholder="Note for the audit log (required), e.g. “Q4 review”" value={note} onChange={(e) => setNote(e.target.value)} aria-label="Review note" />
      <label className="review-until" title="Confirmed grants end at the end of this day. Leave empty to keep their end date.">
        <span>New end date</span>
        <TextInput type="date" min={today} value={until} onChange={(e) => setUntil(e.target.value)} />
      </label>
      <Button variant="primary" icon="check" disabled={!valid} busy={m.isPending && m.variables === 'confirm'} onClick={() => m.mutate('confirm')}>
        Confirm
      </Button>
      <Button variant="danger" disabled={!valid} busy={m.isPending && m.variables === 'revoke'} onClick={() => setRevoking(true)}>
        Revoke
      </Button>
      <Button variant="ghost" onClick={sel.clear}>
        Clear
      </Button>
      {revoking && (
        <ConfirmDialog open onClose={() => setRevoking(false)} onConfirm={() => m.mutate('revoke')} title={`Revoke ${plural(n, 'item')}?`} confirmLabel="Revoke" danger busy={m.isPending}>
          <p className="dialog-copy">Access ends at once and share links stop working. People keep anything they already downloaded. Your note: “{note.trim()}”.</p>
        </ConfirmDialog>
      )}
    </div>
  )
}

// ---- cells ----

function FolderCell({ node }: { node: { id: string; name: string; path: string } }) {
  return (
    <span className="gov-folder">
      <Link to={`/f/${node.id}`} className="gov-folder-name">
        {node.name || 'Drive'}
      </Link>
      {node.path && <span className="info-sub">{node.path}</span>}
    </span>
  )
}

function Ends({ at }: { at: string | null | undefined }) {
  if (!at) return <span className="muted">No end</span>
  const past = new Date(at).getTime() < Date.now()
  return (
    <span className={past ? 'access-end is-expired' : 'access-end'} title={formatDateTime(at)}>
      {past ? 'Ended' : 'Ends'} {formatRelative(at)}
    </span>
  )
}

function PersonCell({ name, email, extra }: { name: string; email?: string; extra?: ReactNode }) {
  return (
    <span className="person person-compact">
      <Avatar name={name} size={24} />
      <span className="person-text">
        <span>
          {name}
          {extra}
        </span>
        {email && <span className="muted">{email}</span>}
      </span>
    </span>
  )
}

// ---- People ----

function PeopleReview() {
  const q = useQuery({ queryKey: govKeys.reviewPeople, queryFn: ({ signal }) => govApi.reviewPeople(signal) })
  const [find, setFind] = useState('')
  const [open, setOpen] = useState<PersonSummary | null>(null)
  const list = useMemo(() => {
    const f = find.trim().toLowerCase()
    const all = q.data?.items ?? []
    return f ? all.filter((p) => p.user.name.toLowerCase().includes(f) || p.user.email.toLowerCase().includes(f)) : all
  }, [q.data, find])
  if (q.isPending) return <Spinner label="Loading people" />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  return (
    <>
      <div className="panel-bar">
        <TextInput type="search" placeholder="Find people by name or email" value={find} onChange={(e) => setFind(e.target.value)} aria-label="Find people" className="panel-search" />
      </div>
      {list.length === 0 ? (
        <EmptyState icon="users" title={find ? `No one matches “${find}”` : 'No people yet'} />
      ) : (
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>Person</th>
                <th>Role</th>
                <th className="num">Direct access</th>
                <th className="num">Through groups</th>
                <th className="num">Share links</th>
                <th className="num">Devices</th>
                <th>Next end</th>
                <th className="table-act">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {list.map((p) => (
                <tr key={p.user.id} className="is-clickable" onClick={() => setOpen(p)}>
                  <td>
                    <PersonCell
                      name={p.user.name}
                      email={p.user.email}
                      extra={
                        <>
                          {p.user.disabled_at && <Badge tone="danger">Removed</Badge>}
                          {p.user.writes_paused_at && <Badge tone="warn">Paused</Badge>}
                        </>
                      }
                    />
                  </td>
                  <td>{BASE_ROLE_LABEL[p.user.base_role]}</td>
                  <td className="num">{p.direct_grants}</td>
                  <td className="num">{p.group_grants}</td>
                  <td className="num">{p.active_links}</td>
                  <td className="num">{p.devices}</td>
                  <td>{p.next_expiry ? <Ends at={p.next_expiry} /> : <span className="muted">—</span>}</td>
                  <td className="table-act">
                    <Button size="s" variant="ghost" onClick={() => setOpen(p)}>
                      Review
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {open && <PersonDialog person={open} onClose={() => setOpen(null)} />}
    </>
  )
}

function PersonDialog({ person, onClose }: { person: PersonSummary; onClose: () => void }) {
  const q = useQuery({ queryKey: govKeys.personAccess(person.user.id), queryFn: ({ signal }) => govApi.personAccess(person.user.id, signal) })
  return (
    <Dialog
      open
      onClose={onClose}
      size="l"
      className="review-dialog"
      title={`What ${person.user.name} can reach`}
      description={`${person.user.email} · ${BASE_ROLE_LABEL[person.user.base_role]}${person.user.last_seen_at ? ` · last seen ${formatRelative(person.user.last_seen_at)}` : ''}`}
      footer={
        <Button variant="primary" onClick={onClose}>
          Done
        </Button>
      }
    >
      {q.isPending ? (
        <div className="share-loading">
          <Spinner label="Loading their access" />
        </div>
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : (
        <PersonAccessBody access={q.data} />
      )}
    </Dialog>
  )
}

function PersonAccessBody({ access: a }: { access: PersonAccess }) {
  const sel = useReviewSelection()
  const grants = a.grants ?? []
  const links = (a.links ?? []).filter((l) => !l.revoked_at)
  const direct = grants.filter((g) => g.via === 'direct')
  const keys = [...direct.map((g) => reviewKey({ type: 'grant', id: g.id })), ...links.map((l) => reviewKey({ type: 'link', id: l.id }))]
  return (
    <div className="review-person">
      {(a.groups ?? []).length > 0 && (
        <p className="share-note">
          <Icon name="users" size={14} /> In {plural((a.groups ?? []).length, 'group')}: {(a.groups ?? []).map((g) => g.name).join(', ')}
        </p>
      )}
      <section className="share-section">
        <div className="share-h-row">
          <h3 className="share-h">Folder access ({grants.length})</h3>
          <span className="review-select-all">
            <CheckAll sel={sel} keys={keys} label="Select everything that can be reviewed" /> Select all
          </span>
        </div>
        {grants.length === 0 ? (
          <p className="share-note muted">No folder access.</p>
        ) : (
          <GrantsTable grants={grants} sel={sel} />
        )}
      </section>
      <section className="share-section">
        <h3 className="share-h">Share links they made ({links.length})</h3>
        {links.length === 0 ? <p className="share-note muted">No active links.</p> : <LinksTable links={links} sel={sel} />}
      </section>
      <section className="share-section">
        <h3 className="share-h">Devices and tokens</h3>
        {(a.devices ?? []).length === 0 && (a.tokens ?? []).length === 0 ? (
          <p className="share-note muted">No linked drive apps or API tokens.</p>
        ) : (
          <ul className="review-things">
            {(a.devices ?? []).map((d) => (
              <li key={d.id}>
                <Icon name="monitor" size={15} />
                <span>
                  {d.machine || d.client} <span className="muted">{d.client} {d.app_version}{d.read_only ? ', read only' : ''}</span>
                </span>
                <span className="muted">{d.last_heartbeat_at ? `seen ${formatRelative(d.last_heartbeat_at)}` : 'never connected'}</span>
              </li>
            ))}
            {(a.tokens ?? []).map((t) => (
              <li key={t.id}>
                <Icon name="key" size={15} />
                <span>
                  {t.name} <span className="muted">{t.prefix}…{t.read_only ? ', read only' : ''}</span>
                </span>
                <span className="muted">{t.last_used_at ? `used ${formatRelative(t.last_used_at)}` : 'never used'}</span>
              </li>
            ))}
          </ul>
        )}
        <p className="share-note muted">Unlink devices on the Devices tab; tokens are revoked by their owner, or end with their access.</p>
      </section>
      <ReviewBar sel={sel} />
    </div>
  )
}

function GrantsTable({ grants, sel, showUser }: { grants: (HeldGrant & { user?: { name: string; email?: string } })[]; sel: Selection; showUser?: boolean }) {
  return (
    <div className="table-wrap">
      <table className="table table-compact">
        <thead>
          <tr>
            <th className="gov-check-th">
              <span className="sr-only">Select</span>
            </th>
            {showUser && <th>Person</th>}
            <th>Folder</th>
            <th>Role</th>
            <th>How</th>
            <th>Ends</th>
            <th>Last used</th>
            <th>Reviewed</th>
          </tr>
        </thead>
        <tbody>
          {grants.map((g) => {
            const reviewable = g.via === 'direct'
            const k = reviewKey({ type: 'grant', id: g.id })
            const last = g.last_access_at
            return (
              <tr key={`${g.id}:${g.node.id}`} className={sel.has(k) ? 'is-selected' : undefined}>
                <td className="gov-check-td">
                  <Check sel={sel} k={k} label={`Select access to ${g.node.name}`} disabled={!reviewable} title={reviewable ? undefined : 'Granted to a group or all staff: review it on the folder'} />
                </td>
                {showUser && <td>{g.user && <PersonCell name={g.user.name} email={g.user.email} />}</td>}
                <td>
                  <FolderCell node={g.node} />
                </td>
                <td>{ROLE_LABEL[g.role]}</td>
                <td>
                  {VIA_LABEL[g.via] ?? g.via}
                  {g.via === 'group' && g.principal && <span className="info-sub">{g.principal.name}</span>}
                </td>
                <td>
                  <Ends at={g.expires_at} />
                </td>
                <td>{last ? <span title={formatDateTime(last)}>{formatRelative(last)}</span> : <span className="muted">Not in 90 days</span>}</td>
                <td>{g.reviewed_at ? <span title={formatDateTime(g.reviewed_at)}>{formatRelative(g.reviewed_at)}</span> : <span className="muted">Never</span>}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

const MODE: Record<string, string> = { view: 'View only', download: 'View and download', upload: 'Upload only' }

function LinksTable({ links, sel, showOwner }: { links: CreatedLink[]; sel: Selection; showOwner?: boolean }) {
  return (
    <div className="table-wrap">
      <table className="table table-compact">
        <thead>
          <tr>
            <th className="gov-check-th">
              <span className="sr-only">Select</span>
            </th>
            <th>Folder or file</th>
            <th>Link</th>
            {showOwner && <th>Made by</th>}
            <th>Ends</th>
            <th>Uses</th>
          </tr>
        </thead>
        <tbody>
          {links.map((l) => {
            const k = reviewKey({ type: 'link', id: l.id })
            return (
              <tr key={l.id} className={sel.has(k) ? 'is-selected' : undefined}>
                <td className="gov-check-td">
                  <Check sel={sel} k={k} label={`Select the link to ${l.node.name}`} />
                </td>
                <td>
                  <FolderCell node={l.node} />
                </td>
                <td>
                  {MODE[l.mode] ?? l.mode}
                  {l.has_password && (
                    <Badge icon="lock" title="Password protected">
                      Password
                    </Badge>
                  )}
                </td>
                {showOwner && <td>{l.created_by?.name ?? '—'}</td>}
                <td>
                  <Ends at={l.expires_at} />
                </td>
                <td>{l.max_uses !== null ? `${l.uses} of ${l.max_uses}` : l.uses}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

// ---- Stale guests ----

const STALE_DAYS = ['30', '60', '90', '180'] as const

function StaleReview() {
  const [days, setDays] = usePref<(typeof STALE_DAYS)[number]>('admin-review-stale', '30', STALE_DAYS)
  const q = useQuery({ queryKey: govKeys.stale(Number(days)), queryFn: ({ signal }) => govApi.staleGrants(Number(days), signal) })
  const sel = useReviewSelection()
  const items = q.data?.items ?? []
  return (
    <>
      <div className="panel-bar">
        <span className="muted">Guest access older than</span>
        <Select value={days} onChange={(e) => setDays(e.target.value as (typeof STALE_DAYS)[number])} aria-label="Days unused">
          {STALE_DAYS.map((d) => (
            <option key={d} value={d}>
              {d} days
            </option>
          ))}
        </Select>
        <span className="muted">and unused for as long.</span>
        <span className="panel-bar-gap" />
        <span className="review-select-all">
          <CheckAll sel={sel} keys={items.map((g) => reviewKey({ type: 'grant', id: g.id }))} label="Select all" /> Select all
        </span>
      </div>
      {q.isPending ? (
        <Spinner label="Loading" />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : items.length === 0 ? (
        <EmptyState icon="check-circle" title="No unused guest access">
          Every guest has used what was shared with them in the last {days} days.
        </EmptyState>
      ) : (
        <GrantsTable grants={items} sel={sel} showUser />
      )}
      <ReviewBar sel={sel} />
    </>
  )
}

// ---- Expiring ----

const EXP_DAYS = ['7', '14', '30', '60'] as const

function ExpiringReview() {
  const [days, setDays] = usePref<(typeof EXP_DAYS)[number]>('admin-review-exp', '14', EXP_DAYS)
  const q = useQuery({ queryKey: govKeys.expiring(Number(days)), queryFn: ({ signal }) => govApi.expiring(Number(days), signal) })
  const sel = useReviewSelection()
  const grants = q.data?.grants ?? []
  const links = q.data?.links ?? []
  return (
    <>
      <div className="panel-bar">
        <span className="muted">Ending in the next</span>
        <Select value={days} onChange={(e) => setDays(e.target.value as (typeof EXP_DAYS)[number])} aria-label="Days ahead">
          {EXP_DAYS.map((d) => (
            <option key={d} value={d}>
              {d} days
            </option>
          ))}
        </Select>
        <span className="muted">Confirm with a new end date to extend.</span>
      </div>
      {q.isPending ? (
        <Spinner label="Loading" />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : grants.length === 0 && links.length === 0 ? (
        <EmptyState icon="clock" title={`Nothing ends in the next ${days} days`} />
      ) : (
        <>
          <section className="share-section">
            <div className="share-h-row">
              <h3 className="share-h">Folder access ({grants.length})</h3>
              <span className="review-select-all">
                <CheckAll sel={sel} keys={grants.filter((g) => g.via === 'direct').map((g) => reviewKey({ type: 'grant', id: g.id }))} label="Select all access" /> Select all
              </span>
            </div>
            {grants.length ? <GrantsTable grants={grants.map((g) => ({ ...g, user: g.principal ?? undefined }))} sel={sel} showUser /> : <p className="share-note muted">None.</p>}
          </section>
          <section className="share-section">
            <div className="share-h-row">
              <h3 className="share-h">Share links ({links.length})</h3>
              <span className="review-select-all">
                <CheckAll sel={sel} keys={links.map((l) => reviewKey({ type: 'link', id: l.id }))} label="Select all links" /> Select all
              </span>
            </div>
            {links.length ? <LinksTable links={links} sel={sel} showOwner /> : <p className="share-note muted">None.</p>}
          </section>
        </>
      )}
      <ReviewBar sel={sel} />
    </>
  )
}
