import { useState, type FormEvent } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, errorMessage } from '../api/client'
import { keys } from '../api/queries'
import type { Config } from '../api/types'
import { Wordmark } from '../components/Wordmark'
import { Avatar, Badge, Button, Field, Spinner } from '../components/ui'
import { getBrand } from '../lib/brand'
import { BASE_ROLE_LABEL } from '../lib/format'

export function SignInPage({ config }: { config: Config }) {
  const brand = getBrand(config)
  return (
    <main className="signin">
      <div className="signin-card">
        <Wordmark size="m" config={config} />
        {config.auth_mode === 'dev' ? (
          <DevSignIn />
        ) : config.auth_mode === 'oidc' ? (
          <OidcSignIn config={config} />
        ) : (
          <LocalSignIn config={config} />
        )}
      </div>
      <p className="signin-foot">
        {brand.name} — authorized accounts only.
        {brand.url ? (
          <>
            {' '}
            <a href={brand.url} target="_blank" rel="noreferrer">
              {brand.url.replace(/^https?:\/\//, '')}
            </a>
          </>
        ) : null}
      </p>
    </main>
  )
}

function LocalSignIn({ config }: { config: Config }) {
  const qc = useQueryClient()
  const [identifier, setIdentifier] = useState('')
  const [password, setPassword] = useState('')
  const onSignin = typeof window !== 'undefined' && window.location.pathname === '/signin'
  const failure = onSignin ? new URLSearchParams(window.location.search).get('error') : null
  const next = typeof window !== 'undefined' && !onSignin ? window.location.pathname + window.location.search : '/'

  const login = useMutation({
    mutationFn: () => api.localLogin(identifier.trim(), password),
    onSuccess: () => qc.invalidateQueries({ queryKey: keys.me }),
  })

  function submit(e: FormEvent) {
    e.preventDefault()
    if (!identifier.trim() || !password) return
    login.mutate()
  }

  return (
    <form className="signin-body" onSubmit={submit}>
      <h1 className="signin-title">Sign in</h1>
      <p className="signin-lede">Enter your username or email and password.</p>
      {(failure || login.isError) && (
        <p className="form-error" role="alert">
          {login.isError ? errorMessage(login.error) : failure}
        </p>
      )}
      <Field label="Username or email" htmlFor="signin-identifier">
        <input
          id="signin-identifier"
          className="input"
          type="text"
          autoComplete="username"
          autoFocus
          required
          value={identifier}
          onChange={(e) => setIdentifier(e.target.value)}
        />
      </Field>
      <Field label="Password" htmlFor="signin-password">
        <input
          id="signin-password"
          className="input"
          type="password"
          autoComplete="current-password"
          required
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
      </Field>
      <Button type="submit" variant="primary" size="m" className="signin-cta" disabled={login.isPending || !identifier.trim() || !password}>
        {login.isPending ? 'Signing in…' : 'Sign in'}
      </Button>
      {config.oidc && (
        <a className="btn btn-l signin-cta" href={`/auth/login${next && next !== '/' ? `?next=${encodeURIComponent(next)}` : ''}`}>
          <span>Continue with SSO</span>
        </a>
      )}
    </form>
  )
}

function OidcSignIn({ config }: { config: Config }) {
  const brand = getBrand(config)
  const onSignin = typeof window !== 'undefined' && window.location.pathname === '/signin'
  const failure = onSignin ? new URLSearchParams(window.location.search).get('error') : null
  const next = typeof window !== 'undefined' && !onSignin ? window.location.pathname + window.location.search : '/'
  return (
    <div className="signin-body">
      <h1 className="signin-title">Sign in to {brand.name}</h1>
      <p className="signin-lede">Continue with your single sign-on provider. You’ll come straight back here.</p>
      {failure && (
        <p className="form-error" role="alert">
          {failure}
        </p>
      )}
      <a className="btn btn-primary btn-l signin-cta" href={`/auth/login${next && next !== '/' ? `?next=${encodeURIComponent(next)}` : ''}`}>
        <span>Continue with SSO</span>
      </a>
    </div>
  )
}

function DevSignIn() {
  const qc = useQueryClient()
  const users = useQuery({ queryKey: ['dev-users'], queryFn: api.devUsers })
  const [picked, setPicked] = useState<string | null>(null)
  const login = useMutation({
    mutationFn: (id: string) => api.devLogin(id),
    onSuccess: () => qc.invalidateQueries({ queryKey: keys.me }),
  })

  return (
    <div className="signin-body">
      <h1 className="signin-title">Sign in as</h1>
      <p className="signin-lede">Development mode: choose a seeded person. Their role and sharing apply exactly as in production.</p>
      {users.isPending && (
        <div className="signin-loading">
          <Spinner label="Loading people" />
        </div>
      )}
      {users.isError && (
        <p className="form-error" role="alert">
          {errorMessage(users.error)}
        </p>
      )}
      {users.data && (
        <ul className="signin-people" aria-label="Seeded people">
          {users.data.map((u) => (
            <li key={u.id}>
              <button
                type="button"
                className={`signin-person ${picked === u.id ? 'is-busy' : ''}`}
                disabled={login.isPending}
                onClick={() => {
                  setPicked(u.id)
                  login.mutate(u.id)
                }}
              >
                <Avatar name={u.name} size={32} />
                <span className="signin-person-text">
                  <span className="signin-person-name">{u.name}</span>
                  <span className="signin-person-email">{u.email}</span>
                </span>
                <Badge tone={u.base_role === 'admin' ? 'accent' : u.base_role === 'guest' ? 'warn' : 'neutral'}>{BASE_ROLE_LABEL[u.base_role]}</Badge>
                {picked === u.id && login.isPending && <Spinner size={14} />}
              </button>
            </li>
          ))}
        </ul>
      )}
      {login.isError && (
        <p className="form-error" role="alert">
          {errorMessage(login.error)}
        </p>
      )}
      {users.data?.length === 0 && <p className="muted">No seeded people. Run the API’s dev seed first.</p>}
      {users.isError && (
        <Button icon="refresh" onClick={() => void users.refetch()}>
          Try again
        </Button>
      )}
    </div>
  )
}
