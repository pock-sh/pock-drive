import { useEffect, useRef, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link as RouterLink } from 'react-router'
import { api, errorMessage } from '../api/client'
import { keys, patchNodeInCaches } from '../api/queries'
import type { Access, DriveNode, Grant, InheritedGrant, ItemRole, Link, LinkMode } from '../api/types'
import { ROLES, ROLE_HINT, ROLE_LABEL, cappedRole, endOfDayIso, formatDateTime, formatRelative } from '../lib/format'
import { copyText } from '../lib/keys'
import { useSession } from '../lib/session'
import { linkAddress, MODE_LABEL, sharingHref, slugError } from '../lib/links'
import { messageIsEmpty } from '../lib/richText'
import { Dialog } from './Dialog'
import { Icon } from './Icon'
import { LinkNotifyPanel } from './LinkNotifyPanel'
import { useNotificationsOn } from '../api/notifications'
import { MessageEditor } from './MessageEditor'
import { LinkEditDialog, SlugInput } from './LinkEditDialog'
import { PrincipalLabel, PrincipalPicker, type Principal } from './PrincipalPicker'
import { toast } from './Toast'
import { Avatar, Badge, Button, ErrorState, Field, IconButton, Segmented, Select, Spinner, Switch, TextInput } from './ui'

export function ShareDialog({ node, onClose }: { node: DriveNode; onClose: () => void }) {
  const access = useQuery({ queryKey: keys.access(node.id), queryFn: () => api.access(node.id) })
  const isManager = node.can.manage || node.can.share
  return (
    <Dialog
      open
      onClose={onClose}
      size="l"
      className="dialog-anchored"
      title={isManager ? `Share “${node.name}”` : `Who has access to “${node.name}”`}
      description={isManager ? undefined : 'Only managers of this item can change its access.'}
      footer={
        <Button variant="primary" onClick={onClose}>
          Done
        </Button>
      }
    >
      {access.isPending ? (
        <div className="share-loading">
          <Spinner label="Loading access" />
        </div>
      ) : access.isError ? (
        <ErrorState error={access.error} onRetry={() => void access.refetch()} />
      ) : (
        <ShareBody node={node} access={access.data} isManager={isManager} />
      )}
    </Dialog>
  )
}

function ShareBody({ node, access, isManager }: { node: DriveNode; access: Access; isManager: boolean }) {
  const qc = useQueryClient()
  const { me } = useSession()
  const [pending, setPending] = useState<{ p: Principal; role: ItemRole; until?: string } | null>(null)
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.access(node.id) })
    void qc.invalidateQueries({ queryKey: keys.activity(node.id) })
  }

  const grant = useMutation({
    mutationFn: (v: { p: Principal; role: ItemRole; until?: string }) =>
      api.grant(node.id, {
        principal_type: v.p.type,
        principal_id: v.p.type === 'user' ? v.p.user.id : v.p.type === 'group' ? v.p.group.id : undefined,
        role: v.role,
        // An end date stops the access at the end of that day.
        ...(v.until ? { expires_at: endOfDayIso(v.until) } : {}),
      }),
    onSuccess: () => {
      setPending(null)
      refresh()
    },
    onError: (e) => toast(`Couldn’t share. ${errorMessage(e)}`, { tone: 'danger' }),
  })

  const changeRole = useMutation({
    mutationFn: (v: { g: Grant; role: ItemRole }) => api.grant(node.id, { principal_type: v.g.principal_type, principal_id: v.g.principal?.id, role: v.role }),
    onMutate: (v) => {
      qc.setQueryData<Access>(keys.access(node.id), (a) => (a ? { ...a, direct: a.direct.map((g) => (g.id === v.g.id ? { ...g, role: v.role } : g)) } : a))
    },
    onError: (e) => {
      toast(`Couldn’t change access. ${errorMessage(e)}`, { tone: 'danger' })
    },
    onSettled: refresh,
  })

  const revoke = useMutation({
    mutationFn: (g: Grant) => api.revokeGrant(g.id),
    onMutate: (g) => {
      qc.setQueryData<Access>(keys.access(node.id), (a) => (a ? { ...a, direct: a.direct.filter((x) => x.id !== g.id) } : a))
    },
    onError: (e) => toast(`Couldn’t remove access. ${errorMessage(e)}`, { tone: 'danger' }),
    onSettled: refresh,
  })

  const existing = new Set(access.direct.map((g) => g.principal?.id ?? 'all_staff'))
  const pendingGuest = pending?.p.type === 'user' && pending.p.user.base_role === 'guest'
  const pendingService = pending?.p.type === 'user' && pending.p.user.kind === 'service'

  return (
    <div className="share">
      {isManager && (
        <section className="share-section">
          <h3 className="share-h">Add people</h3>
          {pending ? (
            <div className="share-pending">
              <div className="share-who">
                <PrincipalLabel p={pending.p} />
              </div>
              <RoleSelect value={pending.role} onChange={(role) => setPending({ ...pending, role })} label="Role for new access" noManager={pendingService} />
              <label className="share-until" title="Optional. Access ends at the end of this day.">
                <span className="sr-only">Access ends</span>
                <TextInput
                  type="date"
                  min={new Date().toISOString().slice(0, 10)}
                  value={pending.until ?? ''}
                  onChange={(e) => setPending({ ...pending, until: e.target.value })}
                  aria-label="Access ends (optional)"
                />
              </label>
              <Button variant="primary" busy={grant.isPending} onClick={() => grant.mutate(pending)}>
                Give access
              </Button>
              <IconButton icon="x" label="Cancel" onClick={() => setPending(null)} />
              {pendingGuest && pending.role === 'manager' && (
                <p className="share-cap">
                  <Icon name="info" size={14} /> Guests can’t manage items. They’ll act as an Editor.
                </p>
              )}
              {pendingGuest && <p className="share-cap muted">Guests only see what’s shared with them directly. They can’t reshare or make links.</p>}
              <p className="share-cap muted">{pending.until ? `Access ends at the end of ${new Date(`${pending.until}T12:00:00`).toLocaleDateString('en-AU', { day: 'numeric', month: 'short', year: 'numeric' })}.` : 'Optional: pick a date for access to end, e.g. when a contract does.'}</p>
            </div>
          ) : (
            <PrincipalPicker
              autoFocus
              excludeIds={existing}
              allowAllStaff={!existing.has('all_staff')}
              onPick={(p) => setPending({ p, role: 'viewer' })}
            />
          )}
        </section>
      )}

      <section className="share-section">
        <h3 className="share-h">People with access</h3>
        {access.restricted && (
          <p className="share-note">
            <Icon name="lock" size={14} /> Restricted. Access from parent folders doesn’t apply here.
          </p>
        )}
        <ul className="grants">
          {access.direct.map((g) => (
            <GrantRow
              key={g.id}
              grant={g}
              isSelf={g.principal?.id === me.user.id}
              editable={isManager}
              onRole={(role) => changeRole.mutate({ g, role })}
              onRemove={() => revoke.mutate(g)}
            />
          ))}
          {access.inherited.map((g) => (
            <InheritedRow key={`${g.id}-${g.from.id}`} grant={g} />
          ))}
          {access.direct.length === 0 && access.inherited.length === 0 && <li className="grants-empty">Only admins can see this right now.</li>}
        </ul>
      </section>

      {isManager && node.kind === 'folder' && node.parent_id && <RestrictSection node={node} access={access} />}

      {isManager && <LinksSection node={node} />}
    </div>
  )
}

/** Services can't be managers: they'd be able to reshare. */
function RoleSelect({ value, onChange, label, disabled, noManager }: { value: ItemRole; onChange: (r: ItemRole) => void; label: string; disabled?: boolean; noManager?: boolean }) {
  return (
    <Select value={value} onChange={(e) => onChange(e.target.value as ItemRole)} aria-label={label} disabled={disabled} className="role-select">
      {ROLES.filter((r) => !noManager || r !== 'manager').map((r) => (
        <option key={r} value={r} title={ROLE_HINT[r]}>
          {ROLE_LABEL[r]}
        </option>
      ))}
    </Select>
  )
}

function principalName(g: Grant) {
  if (g.principal_type === 'all_staff') return 'All staff'
  return g.principal?.name ?? 'Unknown'
}

function GrantIcon({ g }: { g: Grant }) {
  if (g.principal_type === 'all_staff')
    return (
      <span className="principal-icon">
        <Icon name="globe" size={15} />
      </span>
    )
  if (g.principal_type === 'group')
    return (
      <span className="principal-icon">
        <Icon name="users" size={15} />
      </span>
    )
  return <Avatar name={g.principal?.name} size={28} />
}

function GrantRow({ grant: g, isSelf, editable, onRole, onRemove }: { grant: Grant; isSelf: boolean; editable: boolean; onRole: (r: ItemRole) => void; onRemove: () => void }) {
  const guest = g.principal?.base_role === 'guest'
  const service = g.principal?.kind === 'service'
  const script = g.principal?.script
  const effective = cappedRole(g.role, g.principal?.base_role)
  if (script) return <ScriptGrantRow grant={g} />
  return (
    <li className="grant">
      <GrantIcon g={g} />
      <span className="principal-text">
        <span className="principal-name">
          {principalName(g)}
          {isSelf && <span className="muted"> (you)</span>}
          {guest && <Badge tone="warn">Guest</Badge>}
          {service && <Badge>Service</Badge>}
        </span>
        <span className="principal-sub">
          {g.principal_type === 'group' ? `Group${g.principal?.member_count !== undefined ? ` of ${g.principal.member_count}` : ''}` : g.principal_type === 'all_staff' ? 'Everyone in the organisation, not guests' : (g.principal?.email ?? '')}
          {effective !== g.role && `. Acts as ${ROLE_LABEL[effective]} (guests can’t manage)`}
          {g.expires_at && <span title={formatDateTime(g.expires_at)}>{`. Access ends ${formatRelative(g.expires_at)}`}</span>}
        </span>
      </span>
      {editable ? (
        <>
          <RoleSelect value={g.role} onChange={onRole} label={`Role for ${principalName(g)}`} noManager={service} />
          <IconButton icon="x" label={`Remove ${principalName(g)}`} onClick={onRemove} />
        </>
      ) : (
        <span className="grant-role">{ROLE_LABEL[g.role]}</span>
      )}
    </li>
  )
}

// A script's identity: shown as the script it is, with what an admin
// approved it to do (for managers). Its access comes from the script being
// attached to the folder, so it can't be changed or removed here.
function ScriptGrantRow({ grant: g }: { grant: Grant }) {
  const script = g.principal?.script
  const rights = script?.rights ?? []
  return (
    <li className="grant" title="A script attached to this folder. Admins attach and detach it.">
      <span className="principal-icon">
        <Icon name="code" size={15} />
      </span>
      <span className="principal-text">
        <span className="principal-name">
          {script?.name} <Badge>Script</Badge>
        </span>
        <span className="principal-sub">{rights.length > 0 ? `Approved to: ${rights.join('; ')}` : 'Attached by an admin'}</span>
      </span>
      <span className="grant-role">{ROLE_LABEL[g.role]}</span>
    </li>
  )
}

function InheritedRow({ grant: g }: { grant: InheritedGrant }) {
  if (g.principal?.script) return <ScriptGrantRow grant={g} />
  return (
    <li className="grant is-inherited" title="Inherited. Change it on the folder it comes from.">
      <GrantIcon g={g} />
      <span className="principal-text">
        <span className="principal-name">{principalName(g)}</span>
        <span className="principal-sub">
          From <RouterLink to={`/f/${g.from.id}`}>{g.from.name || 'Drive'}</RouterLink>
        </span>
      </span>
      <span className="grant-role">{ROLE_LABEL[cappedRole(g.role, g.principal?.base_role)]}</span>
    </li>
  )
}

function RestrictSection({ node, access }: { node: DriveNode; access: Access }) {
  const qc = useQueryClient()
  const [confirming, setConfirming] = useState(false)
  const m = useMutation({
    mutationFn: (restricted: boolean) => api.updateNode(node.id, { restricted }),
    onSuccess: (n) => {
      patchNodeInCaches(qc, node.id, { restricted: n.restricted })
      setConfirming(false)
      toast(n.restricted ? `${node.name} is now restricted` : `${node.name} is no longer restricted`)
    },
    onError: (e) => toast(`Couldn’t change the restriction. ${errorMessage(e)}`, { tone: 'danger' }),
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: keys.access(node.id) })
      void qc.invalidateQueries({ queryKey: ['children'] })
    },
  })
  const losing = access.inherited.length
  return (
    <section className="share-section">
      <h3 className="share-h">Restriction</h3>
      <Switch
        checked={access.restricted}
        disabled={m.isPending}
        label="Restrict this folder"
        description="Stop access from parent folders at this folder. Use it for HR, contracts and other sensitive work."
        onChange={(v) => (v ? setConfirming(true) : m.mutate(false))}
      />
      {confirming && (
        <div className="warn-box" role="alert">
          <Icon name="alert" size={18} />
          <div>
            <p>
              <strong>
                {losing > 0 ? `${losing} ${losing === 1 ? 'person or group' : 'people and groups'} with access from parent folders will lose it.` : 'Access from parent folders will stop here.'}
              </strong>{' '}
              Only the access listed directly on this folder will remain. Admins can still open it, and every time they do is recorded.
            </p>
            <div className="warn-actions">
              <Button variant="danger" busy={m.isPending} onClick={() => m.mutate(true)}>
                Restrict folder
              </Button>
              <Button variant="ghost" onClick={() => setConfirming(false)}>
                Cancel
              </Button>
            </div>
          </div>
        </div>
      )}
    </section>
  )
}

function LinksSection({ node }: { node: DriveNode }) {
  const qc = useQueryClient()
  const { me } = useSession()
  const links = useQuery({ queryKey: keys.links(node.id), queryFn: () => api.links(node.id) })
  const [creating, setCreating] = useState(false)
  const [editing, setEditing] = useState<Link | null>(null)
  const caps = me.user.capabilities
  const guest = me.user.base_role === 'guest'
  const canView = !guest && caps.public_links
  const canUploadLink = !guest && caps.upload_links && !node.sealed && node.kind === 'folder'
  const revoke = useMutation({
    mutationFn: (l: Link) => api.revokeLink(l.id),
    onMutate: (l) => {
      qc.setQueryData<{ items: Link[] }>(keys.links(node.id), (d) => (d ? { items: d.items.map((x) => (x.id === l.id ? { ...x, revoked_at: new Date().toISOString() } : x)) } : d))
    },
    onSuccess: () => toast('Link revoked. It stops working immediately.'),
    onError: (e) => toast(`Couldn’t revoke the link. ${errorMessage(e)}`, { tone: 'danger' }),
    onSettled: () => void qc.invalidateQueries({ queryKey: keys.links(node.id) }),
  })

  const active = (links.data?.items ?? []).filter((l) => !l.revoked_at)
  const disabledReason = guest
    ? 'Guests can’t create share links.'
    : !canView && !canUploadLink
      ? 'Your account isn’t allowed to create share links. Ask a drive admin.'
      : null

  return (
    <section className="share-section">
      <div className="share-h-row">
        <h3 className="share-h">Share links</h3>
        <span className="share-h-tools">
          <RouterLink className="link-btn" to={sharingHref(node.id)} title="Who opened links here, from where, and what they downloaded">
            <Icon name="stats" size={14} /> Activity
          </RouterLink>
          {!creating && !disabledReason && (
            <Button size="s" icon="link" onClick={() => setCreating(true)}>
              Create link
            </Button>
          )}
        </span>
      </div>
      <p className="share-note muted">For clients and anyone outside the organisation. No account needed.</p>
      {disabledReason && <p className="share-note">{disabledReason}</p>}
      {creating && <CreateLink node={node} canView={canView} canUpload={canUploadLink} onDone={() => setCreating(false)} />}
      {links.isPending ? (
        <Spinner label="Loading links" />
      ) : links.isError ? (
        <p className="form-error">{errorMessage(links.error)}</p>
      ) : active.length === 0 ? (
        !creating && <p className="share-note muted">No active links.</p>
      ) : (
        <ul className="links">
          {active.map((l) => (
            <LinkRow key={l.id} link={l} onRevoke={() => revoke.mutate(l)} onEdit={node.sealed && l.mode === 'upload' ? undefined : () => setEditing(l)} />
          ))}
        </ul>
      )}
      {editing && <LinkEditDialog link={{ ...editing, node_name: editing.node_name ?? node.name }} onClose={() => setEditing(null)} />}
    </section>
  )
}

function LinkRow({ link: l, onRevoke, onEdit }: { link: Link; onRevoke: () => void; onEdit?: () => void }) {
  const [confirm, setConfirm] = useState(false)
  const [notify, setNotify] = useState(false)
  const notifyOn = useNotificationsOn() && l.mode === 'upload'
  return (
    <>
      <LinkRowMain link={l} onRevoke={onRevoke} onEdit={onEdit} confirm={confirm} setConfirm={setConfirm} notify={notifyOn ? notify : undefined} setNotify={setNotify} />
      {notifyOn && notify && (
        <li className="link-notify-row">
          <LinkNotifyPanel link={l} />
        </li>
      )}
    </>
  )
}

function LinkRowMain({
  link: l,
  onRevoke,
  onEdit,
  confirm,
  setConfirm,
  notify,
  setNotify,
}: {
  link: Link
  onRevoke: () => void
  onEdit?: () => void
  confirm: boolean
  setConfirm: (v: boolean) => void
  notify?: boolean
  setNotify: (v: boolean) => void
}) {
  const expired = l.expires_at && new Date(l.expires_at).getTime() < Date.now()
  const used = l.max_uses !== null && l.uses >= l.max_uses
  return (
    <li className={`link ${expired || used ? 'is-dead' : ''}`}>
      <span className="principal-icon">
        <Icon name={l.mode === 'upload' ? 'upload' : 'link'} size={15} />
      </span>
      <span className="principal-text">
        <span className="principal-name">
          {l.label && <span className="link-label">{l.label}</span>}
          <span className={l.slug ? 'link-slug' : 'link-token'}>{linkAddress(l)}</span>
          {l.has_password && (
            <Badge icon="lock" title="Password protected">
              Password
            </Badge>
          )}
          {expired && <Badge tone="danger">Expired</Badge>}
          {used && <Badge tone="danger">Used up</Badge>}
        </span>
        <span className="principal-sub">
          {`${MODE_LABEL[l.mode]}, `}
          {l.max_uses !== null ? `${l.uses} of ${l.max_uses} uses` : `${l.uses} ${l.uses === 1 ? 'use' : 'uses'}`}
          {l.expires_at ? `, ${expired ? 'expired' : 'expires'} ${formatRelative(l.expires_at)}` : ', no expiry'}
          {`, made by ${l.created_by.name}`}
        </span>
      </span>
      {l.url && (
        <IconButton
          icon="copy"
          label="Copy link"
          onClick={async () => toast((await copyText(l.url!)) ? 'Share link copied' : 'Couldn’t copy the link.')}
          title={l.url}
        />
      )}
      {notify !== undefined && (
        <IconButton
          icon="bell"
          label={l.notify_me ? 'Notifications for this link (you’re told)' : 'Notifications for this link'}
          pressed={notify}
          onClick={() => setNotify(!notify)}
          title="Who is told when files arrive"
        />
      )}
      {onEdit && <IconButton icon="pencil" label="Edit link" onClick={onEdit} title="Address, password, expiry, limits" />}
      <RouterLink className="icon-btn" to={sharingHref(l.node_id, l.id)} aria-label="Link activity" title="Who opened it, from where">
        <Icon name="stats" size={18} />
      </RouterLink>
      {confirm ? (
        <>
          <Button size="s" variant="danger" onClick={onRevoke} autoFocus>
            Revoke it
          </Button>
          <Button size="s" variant="ghost" onClick={() => setConfirm(false)}>
            Keep
          </Button>
        </>
      ) : (
        <Button size="s" variant="danger-ghost" onClick={() => setConfirm(true)} title={`Created ${formatDateTime(l.created_at)}`}>
          Revoke
        </Button>
      )}
    </li>
  )
}

function CreateLink({ node, canView, canUpload, onDone }: { node: DriveNode; canView: boolean; canUpload: boolean; onDone: () => void }) {
  const qc = useQueryClient()
  const [mode, setMode] = useState<LinkMode>(canView ? 'download' : 'upload')
  const [password, setPassword] = useState('')
  const [expires, setExpires] = useState('')
  const [maxUses, setMaxUses] = useState('')
  const [slug, setSlug] = useState('')
  const [message, setMessage] = useState('')
  const [label, setLabel] = useState('')
  const [notifyMe, setNotifyMe] = useState(true)
  const notifyOn = useNotificationsOn()
  const [created, setCreated] = useState<Link | null>(null)
  // The Create link button that had focus is gone: focus Copy, so focus doesn't fall
  // to the dialog's first field (the people search, whose list opens over the dialog).
  const createdRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (created) createdRef.current?.querySelector<HTMLButtonElement>('button')?.focus({ preventScroll: true })
  }, [created])
  const m = useMutation({
    mutationFn: () =>
      api.createLink(node.id, {
        mode,
        password: password || undefined,
        expires_at: endOfDayIso(expires),
        max_uses: maxUses ? Number(maxUses) : undefined,
        slug: slug || undefined,
        message: messageIsEmpty(message) ? undefined : message,
        label: label.trim() || undefined,
        notify_me: notifyOn && mode === 'upload' ? notifyMe : undefined,
      }),
    onSuccess: (l) => {
      setCreated(l)
      void qc.invalidateQueries({ queryKey: keys.links(node.id) })
      if (l.url) void copyText(l.url)
    },
  })

  if (created) {
    return (
      <div className="link-created" ref={createdRef}>
        <p>
          <strong>Link created and copied.</strong> {created.has_password ? 'Send the password separately.' : 'Anyone with this link can use it.'}
        </p>
        {created.url && (
          <div className="copy-field">
            <code>{created.url}</code>
            <Button size="s" icon="copy" onClick={async () => toast((await copyText(created.url!)) ? 'Share link copied' : 'Couldn’t copy')}>
              Copy
            </Button>
          </div>
        )}
        {notifyOn && created.mode === 'upload' && <LinkNotifyPanel link={created} />}
        <Button size="s" variant="ghost" onClick={onDone}>
          Close
        </Button>
      </div>
    )
  }

  const today = new Date().toISOString().slice(0, 10)
  return (
    <form
      className="link-form"
      onSubmit={(e) => {
        e.preventDefault()
        m.mutate()
      }}
    >
      <Segmented
        label="What the link allows"
        value={mode}
        onChange={setMode}
        options={[
          { value: 'view', label: 'View only', disabled: !canView },
          { value: 'download', label: 'View and download', disabled: !canView },
          ...(node.kind === 'folder' ? [{ value: 'upload' as LinkMode, label: 'Upload only', disabled: !canUpload, title: canUpload ? 'Clients can send files into this folder' : 'Not allowed for your account' }] : []),
        ]}
      />
      <p className="field-hint">
        {mode === 'upload'
          ? 'People with the link can send files into this folder. They can’t see what’s already in it.'
          : mode === 'view'
            ? 'People with the link can preview, but not download.'
            : 'People with the link can preview and download.'}
      </p>
      <Field label="Who is it for?" hint="Optional. Only you and your colleagues see it; notifications name the link by it." htmlFor="link-label">
        <TextInput id="link-label" maxLength={120} value={label} onChange={(e) => setLabel(e.target.value)} placeholder="Avengers Tower – structural drawings" />
      </Field>
      {notifyOn && mode === 'upload' && <Switch checked={notifyMe} onChange={setNotifyMe} label="Notify me when files arrive" description="In the bell. You can add colleagues once the link exists." />}
      <Field label="Message" hint="Optional. Shown at the top of the link’s page." htmlFor="link-message">
        <MessageEditor
          id="link-message"
          label="Message"
          value={message}
          onChange={setMessage}
          placeholder={mode === 'upload' ? 'What to send, and anything they should know.' : 'A note for whoever opens the link.'}
        />
      </Field>
      <Field label="Address" hint={slug ? 'A random address is made as well.' : 'Optional. A readable address, instead of random letters.'} error={slugError(slug)} htmlFor="link-slug">
        <SlugInput id="link-slug" value={slug} onChange={setSlug} name={node.name} />
      </Field>
      <div className="link-form-grid">
        <Field label="Password" hint="Optional" htmlFor="link-pw">
          <TextInput id="link-pw" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} />
        </Field>
        <Field label="Expires" hint="Optional, end of that day" htmlFor="link-exp">
          <TextInput id="link-exp" type="date" min={today} value={expires} onChange={(e) => setExpires(e.target.value)} />
        </Field>
        <Field label={mode === 'upload' ? 'Max uploads' : 'Max uses'} hint="Optional" htmlFor="link-max">
          <TextInput id="link-max" type="number" min={1} step={1} inputMode="numeric" value={maxUses} onChange={(e) => setMaxUses(e.target.value)} />
        </Field>
      </div>
      {m.isError && <p className="form-error">{errorMessage(m.error)}</p>}
      <div className="link-form-actions">
        <Button variant="ghost" onClick={onDone}>
          Cancel
        </Button>
        <Button variant="primary" type="submit" busy={m.isPending} disabled={!!slugError(slug)}>
          Create link
        </Button>
      </div>
    </form>
  )
}
