import { useEffect, useMemo, useState } from 'react'
import { useInfiniteQuery, useMutation, useQuery, useQueryClient, type InfiniteData } from '@tanstack/react-query'
import { api, errorMessage, isApiError } from '../../api/client'
import { govApi, govKeys } from '../../api/governance'
import { flatten, keys } from '../../api/queries'
import type { BaseRole, CapabilityKey, Page, User } from '../../api/types'
import { ConfirmDialog, Dialog } from '../../components/Dialog'
import { Icon } from '../../components/Icon'
import { toast } from '../../components/Toast'
import { Avatar, Badge, Button, EmptyState, ErrorState, Field, Select, Spinner, Switch, TextInput } from '../../components/ui'
import { BASE_ROLE_LABEL, endOfDayIso, formatRelative } from '../../lib/format'
import { accessLabel, canChangeRole, canRemove, DEFAULT_MANAGE_URL, isExpired, mergePeople, type Person } from '../../lib/people'
import { useSession } from '../../lib/session'

export const CAPS: { key: CapabilityKey; label: string; hint: string }[] = [
  { key: 'public_links', label: 'Share links', hint: 'Create view and download links' },
  { key: 'upload_links', label: 'Upload links', hint: 'Create links clients can upload to' },
  { key: 'api_access', label: 'API and MCP', hint: 'Create API tokens for scripts and agents' },
  { key: 'webhooks', label: 'Webhooks', hint: 'Subscribe to file events' },
  { key: 'mount', label: 'Mount', hint: 'Mount the drive on Mac or Windows' },
  { key: 'manage_transforms', label: 'Transforms', hint: 'Set up generated folders (transforms and bindings)' },
  {
    key: 'defer_processing',
    label: 'Defer processing',
    hint: 'Upload files whose previews and indexing wait until the drive is quiet, or until someone opens them (for bulk uploads such as rendered frames)',
  },
]

type InviteSeed = { email?: string; name?: string }

export function PeopleTab() {
  const { me } = useSession()
  const [q, setQ] = useState('')
  const [dq, setDq] = useState('')
  const [inviting, setInviting] = useState<InviteSeed | null>(null)
  const [removing, setRemoving] = useState<Person | null>(null)
  const [pausing, setPausing] = useState<User | null>(null)
  useEffect(() => {
    const t = setTimeout(() => setDq(q.trim()), 200)
    return () => clearTimeout(t)
  }, [q])
  const users = useInfiniteQuery({
    queryKey: keys.adminUsers(dq),
    queryFn: ({ pageParam }) => api.adminUsers(dq || undefined, pageParam),
    initialPageParam: null as string | null,
    getNextPageParam: (p) => p.next_cursor ?? undefined,
  })
  const access = useQuery({ queryKey: keys.adminAccess, queryFn: ({ signal }) => api.adminAccess(signal), retry: false })
  const list = useMemo(() => flatten(users.data), [users.data])
  // Access-only rows are matched against the whole user list, so wait until it's all here.
  const people = useMemo(() => mergePeople(list, users.hasNextPage ? null : access.data, dq), [list, access.data, dq, users.hasNextPage])
  const central = !!access.data?.central
  const manageUrl = access.data?.manage_url || DEFAULT_MANAGE_URL

  return (
    <section className="panel">
      <div className="panel-bar">
        <TextInput type="search" placeholder="Find people by name or email" value={q} onChange={(e) => setQ(e.target.value)} aria-label="Find people" className="panel-search" />
        <Button variant="primary" icon="plus" onClick={() => setInviting({})}>
          Invite someone
        </Button>
      </div>
      {central && (
        <p className="access-note">
          <Icon name="shield" size={15} />
          <span>
            Manage local drive accounts, roles, and permissions here.{' '}
            <a href={manageUrl} target="_blank" rel="noreferrer">
              Open service access
            </a>
          </span>
        </p>
      )}
      {access.isError && !(isApiError(access.error) && access.error.isNotFound) && (
        <p className="access-note is-warn" role="status">
          <Icon name="alert" size={15} />
          <span>Couldn’t load access list. {errorMessage(access.error)}</span>
        </p>
      )}
      {users.isPending ? (
        <Spinner label="Loading people" />
      ) : users.isError ? (
        <ErrorState error={users.error} onRetry={() => void users.refetch()} />
      ) : people.length === 0 ? (
        <EmptyState icon="users" title={dq ? `No one matches “${dq}”` : 'No people yet'} />
      ) : (
        <div className="table-wrap">
          <table className="table people">
            <thead>
              <tr>
                <th>Person</th>
                <th>Role</th>
                {central && <th>Access</th>}
                {CAPS.map((c) => (
                  <th key={c.key} title={c.hint} className="cap-th">
                    {c.label}
                  </th>
                ))}
                <th>Last seen</th>
                <th className="table-act">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {people.map((p) => (
                <PersonRow
                  key={p.key}
                  person={p}
                  selfId={me.user.id}
                  central={central}
                  onRemove={() => setRemoving(p)}
                  onPause={setPausing}
                  onReinvite={() => setInviting({ email: p.email, name: p.name })}
                />
              ))}
            </tbody>
          </table>
        </div>
      )}
      {users.hasNextPage && (
        <Button variant="ghost" busy={users.isFetchingNextPage} onClick={() => void users.fetchNextPage()}>
          Show more people
        </Button>
      )}
      {inviting && <InviteDialog seed={inviting} central={central} manageUrl={manageUrl} onClose={() => setInviting(null)} />}
      {removing?.user && <RemoveAccessDialog user={removing.user} central={central} onClose={() => setRemoving(null)} />}
      {pausing && <PauseDialog user={pausing} onClose={() => setPausing(null)} />}
    </section>
  )
}

function StatusBadge({ person: p }: { person: Person }) {
  if (p.status === 'invited') return <Badge tone="accent">Invited, not signed in yet</Badge>
  if (p.status === 'removed') return <Badge tone="danger">Removed</Badge>
  return null
}

function PersonRow({
  person: p,
  selfId,
  central,
  onRemove,
  onPause,
  onReinvite,
}: {
  person: Person
  selfId: string
  central: boolean
  onRemove: () => void
  onPause: (user: User) => void
  onReinvite: () => void
}) {
  const qc = useQueryClient()
  const u = p.user
  const isSelf = u?.id === selfId
  const live = p.status === 'active'
  const m = useMutation({
    mutationFn: (patch: { base_role?: BaseRole; capabilities?: Partial<User['capabilities']> }) => api.adminUpdateUser(u!.id, patch),
    onMutate: (patch) => {
      qc.setQueriesData<InfiniteData<Page<User>>>({ queryKey: keys.adminUsers() }, (d) =>
        d
          ? {
              ...d,
              pages: d.pages.map((pg) => ({
                ...pg,
                items: pg.items.map((x) =>
                  x.id === u!.id ? { ...x, ...(patch.base_role ? { base_role: patch.base_role } : {}), capabilities: { ...x.capabilities, ...patch.capabilities } } : x,
                ),
              })),
            }
          : d,
      )
    },
    onError: (e) => toast(`Couldn’t update ${p.name}. ${errorMessage(e)}`, { tone: 'danger' }),
    onSettled: (_d, _e, patch) => {
      void qc.invalidateQueries({ queryKey: keys.adminUsers() })
      if (patch.base_role) void qc.invalidateQueries({ queryKey: keys.adminAccess })
    },
  })
  const roleTitle = p.role === 'admin' ? 'Only admins can change roles' : isSelf ? 'You can’t change your own role' : undefined
  const expired = isExpired(p.expiresAt)

  return (
    <tr className={live ? undefined : `is-${p.status}`}>
      <td>
        <div className="person">
          <Avatar name={p.name} size={28} />
          <span className="principal-text">
            <span className="principal-name">
              {p.name}
              {isSelf && <span className="muted"> (you)</span>}
              {u && live && !u.is_staff && <Badge tone="warn">Not staff</Badge>}
              {u?.writes_paused_at && (
                <Badge tone="warn" icon="lock" title={`Paused ${formatRelative(u.writes_paused_at)}: can read, can’t change anything`}>
                  Changes paused
                </Badge>
              )}
              <StatusBadge person={p} />
            </span>
            <span className="principal-sub">{p.email}</span>
          </span>
        </div>
      </td>
      <td>
        {canChangeRole(p, selfId) ? (
          <Select value={p.role} aria-label={`Role for ${p.name}`} onChange={(e) => m.mutate({ base_role: e.target.value as BaseRole })}>
            <option value="guest">Guest</option>
            <option value="member">Member</option>
          </Select>
        ) : (
          <span className="role-static" title={roleTitle}>
            {BASE_ROLE_LABEL[p.role]}
          </span>
        )}
      </td>
      {central && <td className={expired ? 'access-end is-expired' : 'access-end'}>{p.grant ? accessLabel(p.expiresAt) : <span className="muted">—</span>}</td>}
      {u ? (
        CAPS.map((c) => (
          <td key={c.key} className="cap-td">
            <Switch
              hideLabel
              label={`${c.label} for ${p.name}`}
              checked={!!u.capabilities[c.key]}
              disabled={!live}
              onChange={(v) => m.mutate({ capabilities: { ...u.capabilities, [c.key]: v } })}
            />
          </td>
        ))
      ) : (
        <td colSpan={CAPS.length} className="muted cap-pending">
          Set once they sign in
        </td>
      )}
      <td className="muted">{u?.last_seen_at ? formatRelative(u.last_seen_at) : 'Never'}</td>
      <td className="table-act">
        {u && live && !isSelf && (
          <Button variant="ghost" size="s" icon={u.writes_paused_at ? 'refresh' : 'lock'} onClick={() => onPause(u)}>
            {u.writes_paused_at ? 'Resume changes' : 'Pause changes'}
          </Button>
        )}
        {canRemove(p, selfId) ? (
          <Button variant="danger-ghost" size="s" onClick={onRemove}>
            Remove access
          </Button>
        ) : p.status === 'removed' && !isSelf ? (
          <Button variant="ghost" size="s" onClick={onReinvite}>
            Invite again
          </Button>
        ) : null}
      </td>
    </tr>
  )
}

const ROLE_OPTIONS: { value: Exclude<BaseRole, 'admin'>; label: string; who: string; hint: string }[] = [
  { value: 'guest', label: 'Guest', who: 'Clients, contractors', hint: 'Sees only what’s shared with them.' },
  { value: 'member', label: 'Member', who: 'Team member', hint: 'Full access to team folders and sharing.' },
]

export function InviteDialog({ seed = {}, central, manageUrl, onClose }: { seed?: InviteSeed; central: boolean; manageUrl: string; onClose: () => void }) {
  const qc = useQueryClient()
  const [username, setUsername] = useState('')
  const [email, setEmail] = useState(seed.email ?? '')
  const [name, setName] = useState(seed.name ?? '')
  const [password, setPassword] = useState('')
  const [role, setRole] = useState<Exclude<BaseRole, 'admin'>>('guest')
  const [expires, setExpires] = useState('')
  const [reason, setReason] = useState('')
  const m = useMutation({
    mutationFn: () => api.adminInvite({ username: username.trim() || undefined, email: email.trim(), name: name.trim(), password: password || undefined, base_role: role, expires_at: endOfDayIso(expires), reason: reason.trim() }),
    onSuccess: (u) => {
      toast(central ? `Invited ${u.name}. Account created for ${u.email}.` : `Invited ${u.name}. They can sign in with ${u.email}.`, { tone: 'success' })
      void qc.invalidateQueries({ queryKey: keys.adminUsers() })
      void qc.invalidateQueries({ queryKey: keys.adminAccess })
      void qc.invalidateQueries({ queryKey: keys.adminStats })
      onClose()
    },
  })
  const valid = /\S+@\S+\.\S+/.test(email.trim()) && !!name.trim() && !!reason.trim()
  const today = new Date().toISOString().slice(0, 10)
  return (
    <Dialog
      open
      onClose={onClose}
      title="Invite someone to the drive"
      description={
        central
          ? 'Creates a local account on this drive.'
          : 'They can sign in straight away. The reason is kept in the audit trail.'
      }
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" form="invite-form" busy={m.isPending} disabled={!valid}>
            Send invite
          </Button>
        </>
      }
    >
      <form
        id="invite-form"
        className="form-stack"
        onSubmit={(e) => {
          e.preventDefault()
          if (valid && !m.isPending) m.mutate()
        }}
      >
        <div className="form-grid">
          <Field label="Email" htmlFor="inv-email">
            <TextInput id="inv-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} autoFocus data-autofocus autoComplete="off" />
          </Field>
          <Field label="Name" htmlFor="inv-name">
            <TextInput id="inv-name" value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" />
          </Field>
        </div>
        <div className="form-grid">
          <Field label="Username" hint="Optional login handle." htmlFor="inv-username">
            <TextInput id="inv-username" value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="off" />
          </Field>
          <Field label="Initial password" hint="Optional (min 8 chars)." htmlFor="inv-password">
            <TextInput id="inv-password" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" />
          </Field>
        </div>
        <fieldset className="field role-pick">
          <legend className="field-label">Drive role</legend>
          <div className="role-pick-opts">
            {ROLE_OPTIONS.map((o) => (
              <label key={o.value} className={`role-opt ${role === o.value ? 'is-on' : ''}`}>
                <input type="radio" name="inv-role" value={o.value} checked={role === o.value} onChange={() => setRole(o.value)} />
                <span className="role-opt-text">
                  <span className="role-opt-title">
                    {o.label} <span className="muted">· {o.who}</span>
                  </span>
                  <span className="role-opt-hint">{o.hint}</span>
                </span>
              </label>
            ))}
          </div>
          <div className="field-hint">
            Admins can also be created or updated with the `drive-api admin` CLI.{' '}
            <a href={manageUrl} target="_blank" rel="noreferrer">
              Open service access
            </a>
          </div>
        </fieldset>
        <div className="form-grid">
          <Field label="Access ends" hint="Optional. Recommended for clients and contractors." htmlFor="inv-exp">
            <TextInput id="inv-exp" type="date" min={today} value={expires} onChange={(e) => setExpires(e.target.value)} />
          </Field>
        </div>
        <Field label="Reason" hint="Required. Kept in the audit trail, e.g. “Structural engineer for 435 Bourke”." htmlFor="inv-reason">
          <TextInput id="inv-reason" value={reason} onChange={(e) => setReason(e.target.value)} autoComplete="off" />
        </Field>
        {m.isError && (
          <p className="form-error" role="alert">
            {errorMessage(m.error)}
          </p>
        )}
      </form>
    </Dialog>
  )
}

/** Pause (reason required) or resume someone's changes. Paused people can still read and download. */
export function PauseDialog({ user, onClose }: { user: User; onClose: () => void }) {
  const qc = useQueryClient()
  const pausing = !user.writes_paused_at
  const [reason, setReason] = useState('')
  const m = useMutation({
    mutationFn: () => (pausing ? govApi.pauseUser(user.id, reason.trim()) : govApi.resumeUser(user.id, reason.trim() || undefined)),
    onSuccess: () => {
      toast(pausing ? `Paused ${user.name}’s changes. They can still open and download files.` : `${user.name} can make changes again.`, { tone: 'success' })
      void qc.invalidateQueries({ queryKey: keys.adminUsers() })
      void qc.invalidateQueries({ queryKey: govKeys.all })
      onClose()
    },
  })
  const valid = !pausing || !!reason.trim()
  const confirm = () => valid && !m.isPending && m.mutate()
  return (
    <ConfirmDialog
      open
      onClose={onClose}
      onConfirm={confirm}
      title={pausing ? `Pause ${user.name}’s changes?` : `Resume ${user.name}’s changes?`}
      confirmLabel={pausing ? 'Pause changes' : 'Resume changes'}
      danger={pausing}
      busy={m.isPending}
      confirmDisabled={!valid}
    >
      <form
        className="form-stack"
        onSubmit={(e) => {
          e.preventDefault()
          confirm()
        }}
      >
        <p className="dialog-copy">
          {pausing
            ? `${user.name} keeps reading and downloading everything they can now, but every upload, edit, move and delete is refused until an admin resumes them. Use it while you look into unusual activity.`
            : `${user.name} can upload, edit, move and delete again. If an incident is still open, resolve it on the Incidents tab too.`}
        </p>
        <Field label="Reason" hint={pausing ? 'Required. Kept in the audit log.' : 'Optional. Kept in the audit log.'} htmlFor="pause-reason">
          <TextInput id="pause-reason" data-autofocus value={reason} onChange={(e) => setReason(e.target.value)} autoComplete="off" />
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

export function RemoveAccessDialog({ user, central, onClose }: { user: User; central: boolean; onClose: () => void }) {
  const qc = useQueryClient()
  const [reason, setReason] = useState('')
  const m = useMutation({
    mutationFn: () => api.adminRevokeUser(user.id, reason.trim()),
    onSuccess: () => {
      toast(`Removed ${user.name}’s access.`, { tone: 'success' })
      void qc.invalidateQueries({ queryKey: keys.adminUsers() })
      void qc.invalidateQueries({ queryKey: keys.adminAccess })
      void qc.invalidateQueries({ queryKey: keys.adminStats })
      onClose()
    },
  })
  const valid = !!reason.trim()
  const confirm = () => {
    if (valid && !m.isPending) m.mutate()
  }
  return (
    <ConfirmDialog open onClose={onClose} onConfirm={confirm} title={`Remove ${user.name}’s access?`} confirmLabel="Remove access" danger busy={m.isPending} confirmDisabled={!valid}>
      <form
        className="form-stack"
        onSubmit={(e) => {
          e.preventDefault()
          confirm()
        }}
      >
        <p className="dialog-copy">
          {user.name} is signed out now and can’t open the drive{central ? '' : ''}. Their files and the folders shared with them stay, so you can
          invite them again later.
        </p>
        <Field label="Reason" hint="Required. Kept in the audit trail, e.g. “Contract ended”." htmlFor="rm-reason">
          <TextInput id="rm-reason" data-autofocus value={reason} onChange={(e) => setReason(e.target.value)} autoComplete="off" />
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
