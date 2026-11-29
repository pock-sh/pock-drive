import { useState } from 'react'
import { Link } from 'react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../../api/client'
import { govApi, govKeys } from '../../api/governance'
import { keys } from '../../api/queries'
import type { ApiToken, CreatedToken, ManagedFolder, ServiceAccount, ServiceCapabilityKey, ServiceIn } from '../../api/types'
import '../../styles/managedFolders.css'
import { ConfirmDialog, Dialog } from '../../components/Dialog'
import { FolderPicker } from '../../components/FolderPicker'
import { Icon } from '../../components/Icon'
import { toast } from '../../components/Toast'
import { Badge, Button, EmptyState, ErrorState, Field, Spinner, Switch, TextInput } from '../../components/ui'
import { ROLE_LABEL, endOfDayIso, formatRelative, plural } from '../../lib/format'
import { copyText } from '../../lib/keys'
import { CAPS } from './PeopleTab'

// Service accounts: the render farm, an encoder, a bot. Admins make them, give
// them tokens, and share folders with them like with anyone (docs/api.md).

/** What a service may do: a person's capabilities, plus the service-only ones. */
export const SERVICE_CAPS: { key: ServiceCapabilityKey; label: string; hint: string }[] = [
  ...CAPS,
  {
    key: 'access_check',
    label: 'Check people’s access',
    hint: 'Ask what a person can open among the folders shared with it, so a site built on them shows each person only that',
  },
  {
    key: 'manage_databases',
    label: 'Manage databases',
    hint: 'Where it can edit a SQLite database, also register its statements, migrate its schema and edit rows directly (docs/databases.md)',
  },
  {
    key: 'managed_folders',
    label: 'Manage folder structure',
    hint: 'Claim folders it can edit, so that only it adds, renames, moves or removes items in them (docs/api.md, Managed folders)',
  },
  {
    key: 'publish_client_releases',
    label: 'Publish drive app releases',
    hint: 'Upload and publish signed releases of the desktop drive app; nothing else in the drive',
  },
]

export function ServicesTab() {
  const qc = useQueryClient()
  const services = useQuery({ queryKey: keys.adminServices, queryFn: ({ signal }) => api.adminServices(signal) })
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [newName, setNewName] = useState('')
  const create = useMutation({
    mutationFn: (name: string) => api.adminCreateService({ name }),
    onSuccess: (s) => {
      setNewName('')
      setSelectedId(s.id)
      void qc.invalidateQueries({ queryKey: keys.adminServices })
    },
    onError: (e) => toast(`Couldn’t create the service. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const items = services.data?.items ?? []
  const selected = items.find((s) => s.id === selectedId) ?? items[0] ?? null

  return (
    <>
      <section className="panel groups">
        <div className="groups-list">
          <form
            className="groups-new"
            onSubmit={(e) => {
              e.preventDefault()
              if (newName.trim()) create.mutate(newName.trim())
            }}
          >
            <TextInput placeholder="New service name" value={newName} onChange={(e) => setNewName(e.target.value)} aria-label="New service name" maxLength={80} />
            <Button type="submit" icon="plus" busy={create.isPending} disabled={!newName.trim()}>
              Create
            </Button>
          </form>
          {services.isPending ? (
            <Spinner label="Loading services" />
          ) : services.isError ? (
            <ErrorState error={services.error} onRetry={() => void services.refetch()} />
          ) : items.length === 0 ? (
            <p className="muted groups-empty">
              No services yet. A service account lets a program, like the render farm or an encoder, read and write the folders you share with it, without
              using anyone’s own account.
            </p>
          ) : (
            <ul role="listbox" aria-label="Services">
              {items.map((s) => (
                <li key={s.id}>
                  <button type="button" role="option" aria-selected={selected?.id === s.id} className={`group-item ${selected?.id === s.id ? 'is-on' : ''}`} onClick={() => setSelectedId(s.id)}>
                    <Icon name="cube" size={16} />
                    <span>{s.name}</span>
                    {s.disabled_at ? <Badge>Off</Badge> : <span className="muted">{s.folders}</span>}
                  </button>
                </li>
              ))}
            </ul>
          )}
        </div>
        <div className="groups-detail">{selected ? <ServiceDetail key={selected.id} service={selected} /> : <EmptyState icon="cube" title="Select a service" />}</div>
      </section>
      <ManagedFoldersAdmin />
    </>
  )
}

/** Every folder a service manages, with a way to stop it (an override). */
function ManagedFoldersAdmin() {
  const qc = useQueryClient()
  const folders = useQuery({ queryKey: keys.adminManagedFolders, queryFn: ({ signal }) => api.adminManagedFolders(signal) })
  const [releasing, setReleasing] = useState<ManagedFolder | null>(null)
  const release = useMutation({
    mutationFn: (f: ManagedFolder) => api.releaseManagedFolder(f.id),
    onSuccess: (_, f) => {
      toast(`${f.managed_by.name} no longer manages “${f.name}”`)
      setReleasing(null)
      void qc.invalidateQueries()
    },
    onError: (e) => toast(`Couldn’t stop it managing the folder. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const items = folders.data?.items ?? []
  if (folders.isPending || (!folders.isError && items.length === 0)) return null
  return (
    <section className="panel mf-admin" aria-labelledby="mf-admin-title">
      <h3 id="mf-admin-title">Managed folders</h3>
      <p className="muted">Only the service adds, renames, moves or removes items in these folders. Stopping it is recorded as an override.</p>
      {folders.isError ? (
        <ErrorState error={folders.error} onRetry={() => void folders.refetch()} />
      ) : (
        <ul>
          {items.map((f) => (
            <li key={f.id}>
              <Link className="mf-path" to={`/f/${f.id}`}>
                {f.path}
              </Link>
              <span className="mf-who">
                {f.managed_by.name} · since {formatRelative(f.since)}
                {f.trashed && ' · in the trash'}
              </span>
              <Button size="s" variant="ghost" onClick={() => setReleasing(f)} aria-label={`Stop ${f.managed_by.name} managing ${f.path}`}>
                Stop managing…
              </Button>
              {f.message && <p className="mf-message">{f.message}</p>}
            </li>
          ))}
        </ul>
      )}
      <ConfirmDialog
        open={!!releasing}
        onClose={() => setReleasing(null)}
        onConfirm={() => releasing && release.mutate(releasing)}
        busy={release.isPending}
        title="Stop the service managing this folder?"
        confirmLabel="Stop managing"
        danger
      >
        <p>
          Anyone who can edit “{releasing?.name}” will be able to add, rename, move and remove items in it, which may break what {releasing?.managed_by.name}{' '}
          expects to find. The service can claim it again.
        </p>
      </ConfirmDialog>
    </section>
  )
}

function ServiceDetail({ service: s }: { service: ServiceAccount }) {
  const qc = useQueryClient()
  const [name, setName] = useState(s.name)
  const [description, setDescription] = useState(s.description ?? '')
  const [confirmOff, setConfirmOff] = useState(false)
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<CreatedToken | null>(null)
  const [revoking, setRevoking] = useState<ApiToken | null>(null)
  const tokens = useQuery({ queryKey: keys.adminServiceTokens(s.id), queryFn: () => api.adminServiceTokens(s.id) })
  const access = useQuery({ queryKey: govKeys.personAccess(s.id), queryFn: ({ signal }) => govApi.personAccess(s.id, signal) })
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: keys.adminServices })
    void qc.invalidateQueries({ queryKey: keys.adminServiceTokens(s.id) })
  }
  const update = useMutation({
    mutationFn: (patch: ServiceIn) => api.adminUpdateService(s.id, patch),
    onSuccess: refresh,
    onError: (e) => toast(`Couldn’t save. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const revoke = useMutation({
    mutationFn: (t: ApiToken) => api.adminRevokeServiceToken(s.id, t.id),
    onSuccess: (_, t) => {
      toast(`Revoked “${t.name}”`)
      refresh()
    },
    onError: (e) => toast(`Couldn’t revoke. ${errorMessage(e)}`, { tone: 'danger' }),
  })
  const changed = name.trim() !== s.name || description.trim() !== (s.description ?? '')
  const grants = (access.data?.grants ?? []).filter((g) => g.via === 'direct')

  return (
    <div className="form-stack">
      <form
        className="form-stack"
        onSubmit={(e) => {
          e.preventDefault()
          if (name.trim() && changed) update.mutate({ name: name.trim(), description: description.trim() })
        }}
      >
        <div className="group-rename">
          <TextInput value={name} onChange={(e) => setName(e.target.value)} aria-label="Service name" className="group-name-input" maxLength={80} />
          {s.disabled_at ? (
            <Button icon="check" onClick={() => update.mutate({ disabled: false })} busy={update.isPending}>
              Turn on
            </Button>
          ) : (
            <Button variant="danger-ghost" icon="x" onClick={() => setConfirmOff(true)}>
              Turn off
            </Button>
          )}
        </div>
        <Field label="What it does" htmlFor="svc-desc" hint="So other admins know what this is, e.g. “Writes render frames to Renders”">
          <TextInput id="svc-desc" value={description} onChange={(e) => setDescription(e.target.value)} />
        </Field>
        {changed && (
          <div>
            <Button type="submit" variant="primary" size="s" disabled={!name.trim()} busy={update.isPending}>
              Save
            </Button>
          </div>
        )}
      </form>
      <p className="muted">
        {s.disabled_at ? <Badge tone="danger">Turned off {formatRelative(s.disabled_at)}</Badge> : null} Created {formatRelative(s.created_at)}
        {s.created_by ? ` by ${s.created_by.name}` : ''}. {s.last_used_at ? `Last used ${formatRelative(s.last_used_at)}.` : 'Not used yet.'}
      </p>

      <section className="share-section">
        <div className="share-h-row">
          <h3 className="share-h">Tokens</h3>
          <Button size="s" icon="plus" onClick={() => setCreating(true)} disabled={!!s.disabled_at}>
            New token
          </Button>
        </div>
        <p className="field-hint">The program signs in with a token. Keep two while you swap one for another, then revoke the old one.</p>
        {tokens.isPending ? (
          <Spinner label="Loading tokens" />
        ) : tokens.isError ? (
          <ErrorState error={tokens.error} />
        ) : tokens.data.items.length === 0 ? (
          <p className="muted">No tokens yet.</p>
        ) : (
          <ul className="grants">
            {tokens.data.items.map((t) => (
              <li key={t.id} className="grant">
                <Icon name="key" size={16} />
                <span className="principal-text">
                  <span className="principal-name">
                    {t.name} {t.prefix && <span className="muted">{t.prefix}…</span>}
                  </span>
                  <span className="principal-sub">
                    {t.read_only ? 'Read only' : 'Read and write'}
                    {t.root_node_id ? ` in ${t.root_node_name ?? 'one folder'}` : ''} · {t.last_used_at ? `used ${formatRelative(t.last_used_at)}` : 'never used'}
                    {t.expires_at ? ` · expires ${formatRelative(t.expires_at)}` : ''}
                  </span>
                </span>
                <Button size="s" variant="danger-ghost" onClick={() => setRevoking(t)}>
                  Revoke
                </Button>
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className="share-section">
        <h3 className="share-h">Folders</h3>
        <p className="field-hint">
          It can reach only folders shared with it: open a folder, choose Share, and add “{s.name}”. It isn’t staff, so folders shared with all staff stay
          out of its reach.
        </p>
        {access.isPending ? (
          <Spinner label="Loading folders" />
        ) : access.isError ? (
          <ErrorState error={access.error} />
        ) : grants.length === 0 ? (
          <p className="muted">Nothing shared with it yet.</p>
        ) : (
          <ul className="grants">
            {grants.map((g) => (
              <li key={g.id} className="grant">
                <Icon name="folder" size={16} />
                <span className="principal-text">
                  <Link className="principal-name" to={`/f/${g.node.id}`}>
                    {g.node.name}
                  </Link>
                  <span className="principal-sub">{g.node.path}</span>
                </span>
                <Badge>{ROLE_LABEL[g.role] ?? g.role}</Badge>
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className="share-section">
        <h3 className="share-h">What it may do</h3>
        <div className="form-stack">
          {SERVICE_CAPS.map((c) => (
            <Switch
              key={c.key}
              checked={!!s.capabilities[c.key]}
              onChange={(v) => update.mutate({ capabilities: { ...s.capabilities, [c.key]: v } })}
              label={c.label}
              description={c.hint}
            />
          ))}
          <Switch
            checked={!!s.guard_exempt}
            onChange={(v) => update.mutate({ guard_exempt: v })}
            label="Trusted with bulk changes"
            description="Many changes at once (thousands of frames, a re-encode) won’t pause it as a suspected mass delete or ransomware. Only for programs you trust."
          />
        </div>
      </section>

      {creating && (
        <CreateServiceTokenDialog
          service={s}
          onClose={() => setCreating(false)}
          onCreated={(t) => {
            setCreating(false)
            setCreated(t)
            refresh()
          }}
        />
      )}
      {created && <ServiceTokenCreatedDialog token={created} onClose={() => setCreated(null)} />}
      <ConfirmDialog
        open={!!revoking}
        onClose={() => setRevoking(null)}
        title={`Revoke “${revoking?.name}”?`}
        confirmLabel="Revoke token"
        danger
        onConfirm={() => {
          if (revoking) revoke.mutate(revoking)
          setRevoking(null)
        }}
      >
        <p>Anything using this token loses access immediately. This can’t be undone.</p>
      </ConfirmDialog>
      <ConfirmDialog
        open={confirmOff}
        onClose={() => setConfirmOff(false)}
        title={`Turn off “${s.name}”?`}
        confirmLabel="Turn off"
        danger
        onConfirm={() => {
          setConfirmOff(false)
          update.mutate({ disabled: true })
        }}
      >
        <p>
          Its {plural(s.tokens, 'token')} stop working at once. Its folders and tokens are kept, so turning it back on picks up where it left off.
        </p>
      </ConfirmDialog>
    </div>
  )
}

function CreateServiceTokenDialog({ service, onClose, onCreated }: { service: ServiceAccount; onClose: () => void; onCreated: (t: CreatedToken) => void }) {
  const [name, setName] = useState('')
  const [readOnly, setReadOnly] = useState(false)
  const [scope, setScope] = useState<{ id: string; name: string } | null>(null)
  const [picking, setPicking] = useState(false)
  const [expires, setExpires] = useState('')
  const m = useMutation({
    mutationFn: () => api.adminCreateServiceToken(service.id, { name: name.trim(), read_only: readOnly, root_node_id: scope?.id, expires_at: endOfDayIso(expires) }),
    onSuccess: onCreated,
  })
  const today = new Date().toISOString().slice(0, 10)
  return (
    <>
      <Dialog
        open={!picking}
        onClose={onClose}
        title={`New token for ${service.name}`}
        footer={
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button variant="primary" type="submit" form="svc-token-form" busy={m.isPending} disabled={!name.trim()}>
              Create token
            </Button>
          </>
        }
      >
        <form
          id="svc-token-form"
          className="form-stack"
          onSubmit={(e) => {
            e.preventDefault()
            if (name.trim()) m.mutate()
          }}
        >
          <Field label="Name" hint="Where it’s used, e.g. “render-farm prod”" htmlFor="svc-tok-name">
            <TextInput id="svc-tok-name" value={name} onChange={(e) => setName(e.target.value)} autoFocus data-autofocus maxLength={80} />
          </Field>
          <Switch checked={readOnly} onChange={setReadOnly} label="Read only" description="It can search and read, but can’t change anything." />
          <Field label="Folder" hint="Limit the token to one folder shared with the service." htmlFor="svc-tok-scope">
            <div className="scope-row" id="svc-tok-scope">
              <span>{scope ? scope.name : 'Every folder shared with it'}</span>
              <Button size="s" onClick={() => setPicking(true)}>
                {scope ? 'Change' : 'Choose folder'}
              </Button>
              {scope && (
                <Button size="s" variant="ghost" onClick={() => setScope(null)}>
                  Clear
                </Button>
              )}
            </div>
          </Field>
          <Field label="Expires" hint="Optional. Tokens without an expiry last until revoked." htmlFor="svc-tok-exp">
            <TextInput id="svc-tok-exp" type="date" min={today} value={expires} onChange={(e) => setExpires(e.target.value)} />
          </Field>
          {m.isError && <p className="form-error">{errorMessage(m.error)}</p>}
        </form>
      </Dialog>
      {picking && (
        <FolderPicker
          title="Limit the token to a folder"
          confirmLabel="Use this folder"
          requireUpload={false}
          onClose={() => setPicking(false)}
          onPick={(f) => {
            setScope(f)
            setPicking(false)
          }}
        />
      )}
    </>
  )
}

function ServiceTokenCreatedDialog({ token, onClose }: { token: CreatedToken; onClose: () => void }) {
  const copy = async () => toast((await copyText(token.token)) ? 'Token copied' : 'Couldn’t copy')
  return (
    <Dialog
      open
      onClose={onClose}
      title={`Token “${token.name}” created`}
      description="Copy it into the service’s settings now. It won’t be shown again."
      footer={
        <Button variant="primary" onClick={onClose}>
          I’ve saved it
        </Button>
      }
    >
      <div className="form-stack">
        <div className="copy-field is-secret">
          <code>{token.token}</code>
          <Button size="s" icon="copy" onClick={() => void copy()} data-autofocus>
            Copy
          </Button>
        </div>
        <p className="field-hint">
          Send it as <code>Authorization: Bearer …</code>. <Link to="/docs/services">How services use the API</Link>
        </p>
      </div>
    </Dialog>
  )
}
