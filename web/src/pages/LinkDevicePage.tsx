// /link?code=ABCD-EFGH — approve (or deny) a drive app asking to be linked.
// The desktop app opens this page; signing in keeps the URL, so the person
// lands straight back here.

import { useEffect, useState, type ReactNode } from 'react'
import { useMutation, useQuery } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router'
import { api, errorMessage, isApiError } from '../api/client'
import { keys } from '../api/queries'
import type { DeviceLink } from '../api/types'
import { Icon, type IconName } from '../components/Icon'
import { Wordmark } from '../components/Wordmark'
import { Button, Field, Spinner, TextInput } from '../components/ui'
import { appLabel, formatCountdown, isCompleteCode, normalizeCode } from '../lib/devices'
import { useSession } from '../lib/session'

export function LinkDevicePage() {
  const [params, setParams] = useSearchParams()
  const raw = params.get('code') ?? ''
  const code = raw ? normalizeCode(raw) : ''
  const setCode = (c: string) => setParams(c ? { code: c } : {}, { replace: true })
  return (
    <main className="signin link-page">
      <div className="signin-card link-card">
        <Wordmark size="l" />
        {code ? <LinkRequest key={code} code={code} onChangeCode={() => setCode('')} /> : <CodeForm onSubmit={setCode} />}
      </div>
      <p className="signin-foot">
        Linking lets the Pock Drive app on a computer open your files as a disk. <Link to="/tokens">Manage your devices</Link>
      </p>
    </main>
  )
}

function CodeForm({ onSubmit }: { onSubmit: (code: string) => void }) {
  const [value, setValue] = useState('')
  const ok = isCompleteCode(value)
  return (
    <form
      className="signin-body"
      onSubmit={(e) => {
        e.preventDefault()
        if (ok) onSubmit(normalizeCode(value))
      }}
    >
      <h1 className="signin-title">Link the drive app</h1>
      <p className="signin-lede">Type the code the Pock Drive app is showing on your computer.</p>
      <Field label="Code" htmlFor="link-code">
        <TextInput
          id="link-code"
          className="link-code-input"
          value={value}
          onChange={(e) => setValue(e.target.value)}
          placeholder="ABCD-EFGH"
          autoFocus
          autoComplete="off"
          autoCapitalize="characters"
          spellCheck={false}
          maxLength={12}
        />
      </Field>
      <Button variant="primary" type="submit" disabled={!ok} className="signin-cta">
        Continue
      </Button>
    </form>
  )
}

type Outcome = { kind: 'linked' | 'denied' | 'expired' | 'invalid' | 'forbidden'; message?: string }

/** Map an API refusal to a final state, or null when it's worth retrying. */
function outcomeFor(e: unknown): Outcome | null {
  if (!isApiError(e)) return null
  if (e.status === 404) return { kind: 'invalid' }
  if (e.status === 410) return { kind: 'expired' }
  if (e.status === 403) return { kind: 'forbidden', message: e.message }
  return null
}

function outcomeOfStatus(l: DeviceLink, now: number): Outcome | null {
  switch (l.status) {
    case 'approved':
    case 'claimed':
      return { kind: 'linked' }
    case 'denied':
      return { kind: 'denied' }
    case 'expired':
      return { kind: 'expired' }
    default:
      return new Date(l.expires_at).getTime() <= now ? { kind: 'expired' } : null
  }
}

function useNow(active: boolean) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) return
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [active])
  return now
}

function LinkRequest({ code, onChangeCode }: { code: string; onChangeCode: () => void }) {
  const { me } = useSession()
  const link = useQuery({ queryKey: keys.deviceLink(code), queryFn: ({ signal }) => api.deviceLink(code, signal), retry: false, staleTime: 0, refetchOnWindowFocus: false })
  const [readOnly, setReadOnly] = useState(false)
  const [decided, setDecided] = useState<Outcome | null>(null)
  const decide = useMutation({
    mutationFn: (approve: boolean) => (approve ? api.approveDeviceLink(code, readOnly) : api.denyDeviceLink(code)),
    onSuccess: (l, approve) => setDecided(outcomeOfStatus(l, Date.now()) ?? { kind: approve ? 'linked' : 'denied' }),
    onError: (e) => {
      const o = outcomeFor(e)
      if (o) setDecided(o)
    },
  })
  const pending = link.data?.status === 'pending' && !decided
  const now = useNow(pending)

  if (link.isPending) return <Spinner label="Checking the code" />
  if (link.isError) {
    const o = outcomeFor(link.error)
    if (o) return <Result outcome={o} machine={null} onChangeCode={onChangeCode} />
    return (
      <Message icon="alert" title="This didn’t load" tone="warn">
        <p>{errorMessage(link.error)}</p>
        <Button onClick={() => void link.refetch()}>Try again</Button>
      </Message>
    )
  }
  const l = link.data
  const final = decided ?? outcomeOfStatus(l, now)
  if (final) return <Result outcome={final} machine={l.machine} readOnly={readOnly} onChangeCode={onChangeCode} />

  const left = new Date(l.expires_at).getTime() - now
  const busy = decide.isPending
  return (
    <div className="signin-body link-body">
      <h1 className="signin-title">
        Link <strong className="link-machine">{l.machine}</strong> to your Pock Drive?
      </h1>
      <p className="signin-lede">
        You’re signed in as {me.user.name} ({me.user.email}). The drive app on this computer will open your files as you.
      </p>
      <dl className="link-facts">
        <div>
          <dt>App</dt>
          <dd>
            {appLabel(l)}
            {l.app_version && <span className="muted"> {l.app_version}</span>}
          </dd>
        </div>
        <div>
          <dt>Code</dt>
          <dd className="link-code">{l.user_code}</dd>
        </div>
        <div>
          <dt>Requested from</dt>
          <dd>{l.ip || 'Unknown address'}</dd>
        </div>
        <div>
          <dt>Expires in</dt>
          <dd className={left < 60_000 ? 'link-expiry is-soon' : 'link-expiry'} aria-live="off">
            <time dateTime={l.expires_at}>{formatCountdown(left)}</time>
          </dd>
        </div>
      </dl>
      <p className="link-warning" role="note">
        <Icon name="alert" size={16} />
        <span>
          Only approve if you started this yourself, on your own computer, just now, and the code matches the app. If someone sent you this link, deny it.
        </span>
      </p>
      <label className="link-check">
        <input type="checkbox" checked={readOnly} onChange={(e) => setReadOnly(e.target.checked)} disabled={busy} />
        <span>
          <strong>Read only</strong>
          <span className="muted"> · This computer can open files but not save changes to the drive.</span>
        </span>
      </label>
      {decide.isError && !outcomeFor(decide.error) && (
        <p className="form-error" role="alert">
          {errorMessage(decide.error)}
        </p>
      )}
      <div className="link-actions">
        <Button onClick={() => decide.mutate(false)} disabled={busy}>
          Deny
        </Button>
        <Button variant="primary" onClick={() => decide.mutate(true)} busy={busy && decide.variables === true} disabled={busy}>
          Approve
        </Button>
      </div>
    </div>
  )
}

function Message({ icon, title, tone, children }: { icon: IconName; title: string; tone: 'good' | 'warn' | 'bad' | 'neutral'; children?: ReactNode }) {
  return (
    <div className={`signin-body link-result is-${tone}`} role="status">
      <span className="link-result-icon">
        <Icon name={icon} size={22} />
      </span>
      <h1 className="signin-title">{title}</h1>
      {children}
    </div>
  )
}

function sentence(s: string) {
  return s ? s.charAt(0).toUpperCase() + s.slice(1) + (/[.!?]$/.test(s) ? '' : '.') : s
}

function Result({ outcome, machine, readOnly, onChangeCode }: { outcome: Outcome; machine: string | null; readOnly?: boolean; onChangeCode: () => void }) {
  switch (outcome.kind) {
    case 'linked':
      return (
        <Message icon="check-circle" title={machine ? `${machine} is linked` : 'Linked'} tone="good">
          <p className="signin-lede">
            Return to the app. It finishes setting up on its own{readOnly ? ', with read-only access' : ''}. You can close this tab.
          </p>
        </Message>
      )
    case 'denied':
      return (
        <Message icon="x-circle" title="Request denied" tone="neutral">
          <p className="signin-lede">Nothing was linked{machine ? ` to ${machine}` : ''}. If that was a mistake, start linking again in the app.</p>
        </Message>
      )
    case 'expired':
      return (
        <Message icon="clock" title="This code has expired" tone="warn">
          <p className="signin-lede">Codes last 10 minutes and work once. Start linking again in the drive app to get a new one.</p>
          <Button onClick={onChangeCode}>Enter a new code</Button>
        </Message>
      )
    case 'invalid':
      return (
        <Message icon="alert" title="That code isn’t valid" tone="warn">
          <p className="signin-lede">Check it against the code the drive app shows, or start again in the app.</p>
          <Button onClick={onChangeCode}>Enter the code again</Button>
        </Message>
      )
    case 'forbidden':
      return (
        <Message icon="lock" title="You can’t link the drive app" tone="bad">
          <p className="signin-lede">{sentence(outcome.message || 'The drive app isn’t enabled for you. Ask a drive admin.')}</p>
        </Message>
      )
  }
}
