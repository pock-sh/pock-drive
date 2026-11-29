// /connect?for=mac|windows|mcp|api: a walk-through for connecting a
// computer, an AI assistant or a script. It makes a token suited to the
// connection, shows exactly what to paste where, and watches for the first use.

import { useState, type ReactNode } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { api, errorMessage } from '../api/client'
import { keys } from '../api/queries'
import type { CreatedToken } from '../api/types'
import { CodeBlock, CopyField, McpClientSnippet } from '../components/ConnectBlocks'
import { FolderPicker } from '../components/FolderPicker'
import { Icon, type IconName } from '../components/Icon'
import { Badge, Button, Field, Kbd, Segmented, Select, Spinner, Switch, TextInput } from '../components/ui'
import { apiSnippets, detectTarget, isTarget, tokenDefaults, usedSince, WINDOWS_SIZE_FIX, windowsNetUse, type Target } from '../lib/connect'
import { formatRelative } from '../lib/format'
import { useSession } from '../lib/session'
import { davUrl, mcpUrl } from './TokensPage'

const CHOICES: Record<Target, { icon: IconName; title: string; blurb: string; needsMount: boolean }> = {
  mac: { icon: 'monitor', title: 'Mac', blurb: 'Open the drive in Finder, like a network disk. Nothing to install.', needsMount: true },
  windows: { icon: 'panel', title: 'Windows', blurb: 'Map the drive to a letter in File Explorer. Nothing to install.', needsMount: true },
  mcp: { icon: 'cube', title: 'AI assistant (MCP)', blurb: 'Let Claude, Cursor or VS Code search and read your files.', needsMount: false },
  api: { icon: 'code', title: 'Scripts and the API', blurb: 'Call the drive’s HTTP API from your own code.', needsMount: false },
}

const STEPS = ['Choose', 'Create a key', 'Connect', 'Check']

export function ConnectPage() {
  const [params, setParams] = useSearchParams()
  const qc = useQueryClient()
  const raw = params.get('for')
  const target = isTarget(raw) ? raw : null
  const [token, setToken] = useState<CreatedToken | null>(null)
  const choose = (t: Target | null) => {
    setToken(null)
    setParams(t ? { for: t } : {}, { replace: false })
  }
  const check = useQuery({
    queryKey: keys.tokens,
    queryFn: api.tokens,
    enabled: !!token,
    refetchInterval: (q) => (token && !usedSince(q.state.data?.items.find((t) => t.id === token.id)?.last_used_at, token.created_at) ? 3000 : false),
  })
  const live = token ? check.data?.items.find((t) => t.id === token.id) : undefined
  const connected = !!token && usedSince(live?.last_used_at, token.created_at)
  const step = connected ? 3 : token ? 2 : target ? 1 : 0

  return (
    <div className="page connect">
      <header className="titleblock">
        <div className="titleblock-text">
          <h1 className="titleblock-name">Connect apps</h1>
          <div className="titleblock-meta">
            <span>
              Use the drive from Finder, File Explorer, an AI assistant or your own scripts. Each connection gets its own key, which you can revoke on the{' '}
              <Link to="/tokens">API tokens</Link> page.
            </span>
          </div>
        </div>
      </header>
      <div className="connect-body">
        <ol className="connect-steps" aria-label="Progress">
          {STEPS.map((s, i) => (
            <li key={s} className={i < step ? 'is-done' : i === step ? 'is-current' : ''} aria-current={i === step ? 'step' : undefined}>
              <span className="connect-step-n">{i < step ? <Icon name="check" size={13} /> : i + 1}</span>
              <span className="connect-step-label">{s}</span>
            </li>
          ))}
        </ol>
        {!target ? (
          <Choose onPick={choose} />
        ) : !token ? (
          <KeyStep
            target={target}
            onBack={() => choose(null)}
            onCreated={(t) => {
              setToken(t)
              void qc.invalidateQueries({ queryKey: keys.tokens })
            }}
          />
        ) : (
          <>
            <TokenBox token={token} />
            {target === 'mac' && <MacSteps />}
            {target === 'windows' && <WindowsSteps token={token} />}
            {target === 'mcp' && <McpSteps token={token} />}
            {target === 'api' && <ApiSteps token={token} />}
            <Check target={target} connected={connected} lastUsed={live?.last_used_at} onAnother={() => choose(null)} />
          </>
        )}
      </div>
    </div>
  )
}

function Choose({ onPick }: { onPick: (t: Target) => void }) {
  const { me } = useSession()
  const caps = me.user.capabilities
  const here = detectTarget(typeof navigator === 'undefined' ? '' : navigator.userAgent)
  const shown = Object.keys(CHOICES) as Target[]
  return (
    <section className="connect-grid" aria-label="What do you want to connect?">
      {shown.map((t) => {
        const c = CHOICES[t]
        const blocked =
          !caps.api_access
              ? 'Your account isn’t allowed to use tokens. Ask a drive admin to turn on API access.'
              : c.needsMount && !caps.mount
                ? 'Your account can’t mount the drive. Ask a drive admin to turn on Mount.'
                : null
        return (
          <button key={t} type="button" className="connect-card" onClick={() => onPick(t)} disabled={!!blocked}>
            <span className="connect-card-icon">
              <Icon name={c.icon} size={22} />
            </span>
            <span className="connect-card-title">
              {c.title}
              {t === here && !blocked && <Badge tone="accent">This computer</Badge>}
            </span>
            <span className="connect-card-blurb">{blocked ?? c.blurb}</span>
            {!blocked && (
              <span className="connect-card-go" aria-hidden="true">
                <Icon name="chevron-right" size={18} />
              </span>
            )}
          </button>
        )
      })}
    </section>
  )
}

const EXPIRY = [
  { days: 0, label: 'Never' },
  { days: 30, label: 'In 30 days' },
  { days: 90, label: 'In 90 days' },
  { days: 365, label: 'In a year' },
]

function KeyStep({ target, onBack, onCreated }: { target: Target; onBack: () => void; onCreated: (t: CreatedToken) => void }) {
  const d = tokenDefaults(target)
  const [name, setName] = useState(d.name)
  const [readOnly, setReadOnly] = useState(d.readOnly)
  const [scope, setScope] = useState<{ id: string; name: string } | null>(null)
  const [picking, setPicking] = useState(false)
  const [days, setDays] = useState(0)
  const disk = target === 'mac' || target === 'windows'
  const m = useMutation({
    mutationFn: () =>
      api.createToken({
        name: name.trim(),
        read_only: readOnly,
        root_node_id: scope?.id,
        expires_at: days ? new Date(Date.now() + days * 86_400_000).toISOString() : undefined,
      }),
    onSuccess: onCreated,
  })
  // What "More options" is set to, so it can stay closed.
  const extras = [
    scope ? `Only “${scope.name}”` : 'Everything you can access',
    days ? `expires ${EXPIRY.find((x) => x.days === days)!.label.toLowerCase()}` : 'never expires',
  ]
    .filter(Boolean)
    .join(' · ')
  return (
    <section className="connect-box">
      <h2 className="connect-box-h">Create a key for {CHOICES[target].title}</h2>
      <p className="section-lede">
        {disk
          ? 'Your computer signs in with this key instead of your password. It sees exactly what you can see.'
          : 'The key works as you, but never with more access than you have. Keep it secret, like a password.'}
      </p>
      <form
        className="form-stack connect-form"
        onSubmit={(e) => {
          e.preventDefault()
          if (name.trim()) m.mutate()
        }}
      >
        <Field label="Name" hint="So you recognise it on the API tokens page." htmlFor="cx-name">
          <TextInput id="cx-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={80} autoFocus />
        </Field>
        <Switch
          checked={readOnly}
          onChange={(v) => {
            setReadOnly(v)
                      }}
          label="Read only"
          description={
            disk
              ? 'Open and copy files, but not save, rename or delete them.'
              : 'Search and read, but not change anything. Recommended for assistants.'
          }
        />
        <details className="connect-options">
          <summary>
            <span>More options</span>
            <span className="muted">{extras}</span>
          </summary>
          <div className="form-stack">
            <Field label="Folder" hint="Optional: limit the key to one folder and everything in it." htmlFor="cx-scope">
              <div className="scope-row" id="cx-scope">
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
            <Field label="Expires" htmlFor="cx-exp">
              <Select id="cx-exp" value={days} onChange={(e) => setDays(Number(e.target.value))}>
                {EXPIRY.map((x) => (
                  <option key={x.days} value={x.days}>
                    {x.label}
                  </option>
                ))}
              </Select>
            </Field>
          </div>
        </details>
        {m.isError && <p className="form-error">{errorMessage(m.error)}</p>}
        <div className="connect-actions">
          <Button variant="ghost" icon="chevron-left" onClick={onBack}>
            Back
          </Button>
          <Button variant="primary" type="submit" busy={m.isPending} disabled={!name.trim()}>
            Create key
          </Button>
        </div>
      </form>
      {picking && (
        <FolderPicker
          title="Limit the key to a folder"
          confirmLabel="Use this folder"
          requireUpload={false}
          onClose={() => setPicking(false)}
          onPick={(f) => {
            setScope(f)
            setPicking(false)
          }}
        />
      )}
    </section>
  )
}

function TokenBox({ token }: { token: CreatedToken }) {
  return (
    <section className="connect-box">
      <h2 className="connect-box-h">
        <span className="connect-box-n">1</span>
        Copy your key
        {token.read_only && <Badge>Read only</Badge>}
      </h2>
      <p className="section-lede">It won’t be shown again. If you lose it, revoke it on the API tokens page and make another.</p>
      <CopyField value={token.token} what="Key" secret />
    </section>
  )
}

function Instructions({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="connect-box">
      <h2 className="connect-box-h">
        <span className="connect-box-n">2</span>
        {title}
      </h2>
      {children}
    </section>
  )
}

function MacSteps() {
  return (
    <Instructions title="Connect in Finder">
      <ol className="connect-list">
        <li>
          In Finder, choose <strong>Go → Connect to Server</strong> (<Kbd>⌘</Kbd> <Kbd>K</Kbd>).
        </li>
        <li>
          Enter this address and click <strong>Connect</strong>:
          <CopyField value={davUrl()} what="Address" />
        </li>
        <li>
          Choose <strong>Registered User</strong>. For the name, anything works (your email is fine). For the password, paste your key. Tick{' '}
          <strong>Remember this password in my keychain</strong>, then click <strong>Connect</strong>.
        </li>
        <li>
          The drive opens in a new window and stays in the sidebar under <strong>Locations</strong>. Files others shared with you are in{' '}
          <strong>Shared with me</strong>.
        </li>
      </ol>
      <details className="connect-more">
        <summary>Reconnect automatically when you log in</summary>
        <p>
          Open <strong>System Settings → General → Login Items</strong>, click <strong>+</strong> under “Open at Login”, and choose the drive in the sidebar.
        </p>
      </details>
    </Instructions>
  )
}

function WindowsSteps({ token }: { token: CreatedToken }) {
  const [how, setHow] = useState<'explorer' | 'cmd'>('explorer')
  return (
    <Instructions title="Connect in File Explorer">
      <Segmented
        label="How to connect"
        value={how}
        onChange={setHow}
        options={[
          { value: 'explorer', label: 'File Explorer' },
          { value: 'cmd', label: 'Command line' },
        ]}
      />
      {how === 'explorer' ? (
        <ol className="connect-list">
          <li>
            Open File Explorer, right-click <strong>This PC</strong> and choose <strong>Map network drive…</strong> (on Windows 11, choose{' '}
            <strong>Show more options</strong> first).
          </li>
          <li>
            Pick a drive letter. In <strong>Folder</strong>, enter:
            <CopyField value={davUrl()} what="Address" />
          </li>
          <li>
            Tick <strong>Reconnect at sign-in</strong> and <strong>Connect using different credentials</strong>, then click <strong>Finish</strong>.
          </li>
          <li>
            When Windows asks you to sign in, enter any user name (for example <code>pock</code>) and paste your key as the password. Tick{' '}
            <strong>Remember my credentials</strong>.
          </li>
        </ol>
      ) : (
        <>
          <p className="field-hint">In Command Prompt or PowerShell (change W to any free letter):</p>
          <CodeBlock code={windowsNetUse(davUrl(), token.token)} what="Command" />
        </>
      )}
      <details className="connect-more">
        <summary>Files over 50 MB won’t open or copy</summary>
        <p>
          Windows 10 limits WebDAV files to 50 MB. Run this in a Command Prompt opened as administrator to raise it to 4 GB, the most Windows allows (Windows 11
          already does):
        </p>
        <CodeBlock code={WINDOWS_SIZE_FIX} what="Commands" />
        <p>Upload bigger files through the web app.</p>
      </details>
      <details className="connect-more">
        <summary>“The folder you entered does not appear to be valid”</summary>
        <p>Windows needs its WebClient service. In a Command Prompt opened as administrator:</p>
        <CodeBlock code={'sc config webclient start= auto\nnet start webclient'} what="Commands" />
        <p>
          Then try again. If folders open slowly, turn off <strong>Automatically detect settings</strong> in Internet Options → Connections → LAN settings.
        </p>
      </details>
    </Instructions>
  )
}

function McpSteps({ token }: { token: CreatedToken }) {
  return (
    <Instructions title="Add the drive to your assistant">
      <McpClientSnippet url={mcpUrl()} token={token.token} />
      <p className="field-hint">
        Then ask it something like “Search Pock Drive for the latest floor plans”. The configuration holds your key, so don’t commit it to a shared repository.
      </p>
      <p>
        <Link className="btn btn-secondary btn-m" to="/docs/mcp">
          <Icon name="doc" size={16} />
          <span>What the assistant can do</span>
        </Link>
      </p>
    </Instructions>
  )
}

function ApiSteps({ token }: { token: CreatedToken }) {
  const [lang, setLang] = useState<'shell' | 'python'>('shell')
  const s = apiSnippets(window.location.origin, token.token)
  return (
    <Instructions title="Call the API">
      <p className="section-lede">
        Send the key as <code>Authorization: Bearer …</code> to <code>{window.location.origin}/api/v1</code>. Keep it in an environment variable or a secret
        manager, never in code.
      </p>
      <Segmented
        label="Language"
        value={lang}
        onChange={setLang}
        options={[
          { value: 'shell', label: 'curl' },
          { value: 'python', label: 'Python' },
        ]}
      />
      <CodeBlock code={lang === 'shell' ? s.shell : s.python} what="Example" />
      <p>
        <Link className="btn btn-secondary btn-m" to="/docs/start">
          <Icon name="doc" size={16} />
          <span>Read the API docs</span>
        </Link>
      </p>
    </Instructions>
  )
}

const WAITING: Record<Target, string> = {
  mac: 'Waiting for Finder to connect…',
  windows: 'Waiting for File Explorer to connect…',
  mcp: 'Waiting for your assistant to use the drive…',
  api: 'Waiting for your first request…',
}

function Check({ target, connected, lastUsed, onAnother }: { target: Target; connected: boolean; lastUsed?: string | null; onAnother: () => void }) {
  const navigate = useNavigate()
  return (
    <section className={`connect-box connect-check ${connected ? 'is-ok' : ''}`} aria-live="polite">
      {connected ? (
        <>
          <Icon name="check-circle" size={24} />
          <div className="connect-check-text">
            <strong>Connected</strong>
            <span className="muted">The key was used {lastUsed ? formatRelative(lastUsed) : 'just now'}. You’re all set.</span>
          </div>
        </>
      ) : (
        <>
          <Spinner size={18} label="Checking" />
          <div className="connect-check-text">
            <strong>{WAITING[target]}</strong>
            <span className="muted">This updates by itself once the key is used.</span>
          </div>
        </>
      )}
      <div className="connect-actions">
        <Button variant="ghost" onClick={onAnother}>
          Connect something else
        </Button>
        <Button variant={connected ? 'primary' : 'secondary'} onClick={() => navigate('/tokens')}>
          Done
        </Button>
      </div>
    </section>
  )
}

