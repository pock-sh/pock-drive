import { useState } from 'react'
import { Link } from 'react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../api/client'
import { keys } from '../api/queries'
import type { ApiToken, CreatedToken } from '../api/types'
import { ConfirmDialog, Dialog } from '../components/Dialog'
import { DevicesPanel } from '../components/DevicesPanel'
import { FolderPicker } from '../components/FolderPicker'
import { Icon } from '../components/Icon'
import { toast } from '../components/Toast'
import { Badge, Button, EmptyState, ErrorState, Field, Spinner, Switch, TextInput } from '../components/ui'
import { endOfDayIso, formatDateTime, formatRelative } from '../lib/format'
import { copyText } from '../lib/keys'
import { useSession } from '../lib/session'

export function mcpUrl(): string {
  // Locally the API is reachable directly at drive-api.pock.test; elsewhere /mcp is served on the same origin.
  if (typeof window === 'undefined') return '/mcp'
  if (window.location.hostname === 'drive.pock.test') return 'https://drive-api.pock.test/mcp'
  return `${window.location.origin}/mcp`
}

/** Where Finder connects (Go → Connect to Server). */
export function davUrl(): string {
  if (typeof window === 'undefined') return '/dav'
  if (window.location.hostname === 'drive.pock.test') return 'https://drive-api.pock.test/dav'
  return `${window.location.origin}/dav`
}

export function TokensPage() {
  const { me } = useSession()
  const qc = useQueryClient()
  const tokens = useQuery({ queryKey: keys.tokens, queryFn: api.tokens })
  const [creating, setCreating] = useState(false)
  const [created, setCreated] = useState<CreatedToken | null>(null)
  const [revoking, setRevoking] = useState<ApiToken | null>(null)
  const allowed = me.user.capabilities.api_access

  const revoke = useMutation({
    mutationFn: (t: ApiToken) => api.revokeToken(t.id),
    onSuccess: () => toast('Token revoked. Anything using it stops working now.'),
    onError: (e) => toast(`Couldn’t revoke the token. ${errorMessage(e)}`, { tone: 'danger' }),
    onSettled: () => void qc.invalidateQueries({ queryKey: keys.tokens }),
  })

  return (
    <div className="page">
      <header className="titleblock">
        <div className="titleblock-text">
          <h1 className="titleblock-name">API tokens</h1>
          <div className="titleblock-meta">
            <span>Tokens let scripts and AI agents use the drive as you: over the API or MCP, or mounted in Finder. They never get more access than you have.</span>
          </div>
        </div>
        <div className="toolbar">
          <Link className="btn btn-ghost btn-m" to="/docs/start#authenticate">
            <Icon name="doc" size={17} />
            <span>Using tokens</span>
          </Link>
          <Button icon="plus" onClick={() => setCreating(true)} disabled={!allowed}>
            Create token
          </Button>
          {allowed ? (
            <Link className="btn btn-primary btn-m" to="/connect">
              <Icon name="link" size={17} />
              <span>Connect an app</span>
            </Link>
          ) : null}
        </div>
      </header>
      {!allowed && <p className="page-note">Your account isn’t allowed to use the API. Ask a drive admin to turn on API access for you.</p>}
      <section className="panel">
        {tokens.isPending ? (
          <Spinner label="Loading tokens" />
        ) : tokens.isError ? (
          <ErrorState error={tokens.error} onRetry={() => void tokens.refetch()} />
        ) : tokens.data.items.length === 0 ? (
          <EmptyState icon="key" title="No tokens yet">
            <Link to="/connect">Connect an app</Link> to use the drive from Finder, File Explorer, an AI assistant or a script.
          </EmptyState>
        ) : (
          <table className="table">
            <thead>
              <tr>
                <th>Name</th>
                <th>Access</th>
                <th>Created</th>
                <th>Last used</th>
                <th>Expires</th>
                <th aria-label="Actions" />
              </tr>
            </thead>
            <tbody>
              {tokens.data.items.map((t) => {
                const expired = t.expires_at && new Date(t.expires_at).getTime() < Date.now()
                return (
                  <tr key={t.id} className={expired ? 'is-dead' : ''}>
                    <td>
                      <strong>{t.name}</strong>
                      {t.prefix && <span className="muted"> {t.prefix}…</span>}
                    </td>
                    <td>
                      <Badge tone={t.read_only ? 'neutral' : 'accent'}>{t.read_only ? 'Read only' : 'Read and write'}</Badge>
                      {t.root_node_id && <span className="muted"> in {t.root_node_name ?? 'one folder'}</span>}
                    </td>
                    <td title={formatDateTime(t.created_at)}>{formatRelative(t.created_at)}</td>
                    <td>{t.last_used_at ? formatRelative(t.last_used_at) : 'Never'}</td>
                    <td>{t.expires_at ? (expired ? <Badge tone="danger">Expired</Badge> : formatRelative(t.expires_at)) : 'Never'}</td>
                    <td className="table-act">
                      <Button size="s" variant="danger-ghost" onClick={() => setRevoking(t)}>
                        Revoke
                      </Button>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        )}
      </section>


      <section className="panel panel-section" aria-labelledby="devices-h">
        <h2 className="section-h" id="devices-h">
          Drive app devices
        </h2>
        <p className="section-lede">Computers where you linked the drive app to mount the drive as a disk. Unlink any you no longer use or don’t recognise.</p>
        <DevicesPanel scope="mine" />
      </section>

      {creating && (
        <CreateTokenDialog
          onClose={() => setCreating(false)}
          onCreated={(t) => {
            setCreating(false)
            setCreated(t)
            void qc.invalidateQueries({ queryKey: keys.tokens })
          }}
        />
      )}
      {created && <TokenCreatedDialog token={created} onClose={() => setCreated(null)} />}
      <ConfirmDialog
        open={!!revoking}
        onClose={() => setRevoking(null)}
        title={`Revoke “${revoking?.name ?? ''}”?`}
        confirmLabel="Revoke token"
        danger
        onConfirm={() => {
          if (revoking) revoke.mutate(revoking)
          setRevoking(null)
        }}
      >
        <p>Anything using this token loses access immediately. This can’t be undone.</p>
      </ConfirmDialog>
    </div>
  )
}

function CreateTokenDialog({ onClose, onCreated }: { onClose: () => void; onCreated: (t: CreatedToken) => void }) {
  const [name, setName] = useState('')
  const [readOnly, setReadOnly] = useState(true)
  const [scope, setScope] = useState<{ id: string; name: string } | null>(null)
  const [picking, setPicking] = useState(false)
  const [expires, setExpires] = useState('')
  const m = useMutation({
    mutationFn: () =>
      api.createToken({ name: name.trim(), read_only: readOnly, root_node_id: scope?.id, expires_at: endOfDayIso(expires) }),
    onSuccess: onCreated,
  })
  const today = new Date().toISOString().slice(0, 10)
  return (
    <>
      <Dialog
        open={!picking}
        onClose={onClose}
        title="Create an API token"
        footer={
          <>
            <Button variant="ghost" onClick={onClose}>
              Cancel
            </Button>
            <Button variant="primary" type="submit" form="token-form" busy={m.isPending} disabled={!name.trim()}>
              Create token
            </Button>
          </>
        }
      >
        <form
          id="token-form"
          className="form-stack"
          onSubmit={(e) => {
            e.preventDefault()
            if (name.trim()) m.mutate()
          }}
        >
          <Field label="Name" hint="So you recognise it later, e.g. “Claude on my laptop”" htmlFor="tok-name">
            <TextInput id="tok-name" value={name} onChange={(e) => setName(e.target.value)} autoFocus data-autofocus maxLength={80} />
          </Field>
          <Switch
            checked={readOnly}
            onChange={(v) => {
              setReadOnly(v)
            }}
            label="Read only"
            description="The token can search and read, but can’t change anything. Recommended for agents."
          />
          <Field label="Folder" hint="Limit the token to one folder and everything in it." htmlFor="tok-scope">
            <div className="scope-row" id="tok-scope">
              <span>{scope ? scope.name : 'Everything you can access'}</span>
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
          <Field label="Expires" hint="Optional. Tokens without an expiry last until revoked." htmlFor="tok-exp">
            <TextInput id="tok-exp" type="date" min={today} value={expires} onChange={(e) => setExpires(e.target.value)} />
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

function TokenCreatedDialog({ token, onClose }: { token: CreatedToken; onClose: () => void }) {
  const url = mcpUrl()
  const json = JSON.stringify({ mcpServers: { 'pock-drive': { type: 'http', url, headers: { Authorization: `Bearer ${token.token}` } } } }, null, 2)
  const cli = `claude mcp add --transport http pock-drive ${url} --header "Authorization: Bearer ${token.token}"`
  const copy = async (text: string, what: string) => toast((await copyText(text)) ? `${what} copied` : 'Couldn’t copy')
  return (
    <Dialog
      open
      onClose={onClose}
      title={`Token “${token.name}” created`}
      description="Copy it now. For your security it won’t be shown again."
      size="l"
      footer={
        <Button variant="primary" onClick={onClose}>
          I’ve saved it
        </Button>
      }
    >
      <div className="form-stack">
        <div className="copy-field is-secret">
          <code>{token.token}</code>
          <Button size="s" icon="copy" onClick={() => void copy(token.token, 'Token')} data-autofocus>
            Copy
          </Button>
        </div>
        <div>
          <h3 className="share-h">Connect in Finder</h3>
          <p className="field-hint">
            In Finder choose Go → Connect to Server (⌘K), enter this address, then sign in as a registered user with any name and this token as the password.
            {token.read_only && ' This token is read only, so Finder can’t save changes.'}
          </p>
          <div className="copy-field">
            <code>{davUrl()}</code>
            <Button size="s" icon="copy" onClick={() => void copy(davUrl(), 'Address')}>
              Copy
            </Button>
          </div>
        </div>
        <div>
          <h3 className="share-h">Connect an MCP client</h3>
          <p className="field-hint">Add this to your client’s MCP configuration (Claude Desktop, Cursor and others).</p>
          <div className="code-block">
            <pre>{json}</pre>
            <Button size="s" icon="copy" onClick={() => void copy(json, 'Configuration')}>
              Copy
            </Button>
          </div>
          <p className="field-hint">Or with Claude Code:</p>
          <div className="code-block">
            <pre>{cli}</pre>
            <Button size="s" icon="copy" onClick={() => void copy(cli, 'Command')}>
              Copy
            </Button>
          </div>
        </div>
      </div>
    </Dialog>
  )
}
