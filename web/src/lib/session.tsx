import { createContext, useContext, type ReactNode } from 'react'
import type { QueryClient } from '@tanstack/react-query'
import { api } from '../api/client'
import { keys } from '../api/queries'
import type { Config, Me } from '../api/types'
import { dismissAll } from '../components/Toast'
import { forgetSignatures } from '../viewers/signature'
import { resetVisitRecording } from './visits'

export interface Session {
  config: Config
  me: Me
  signOut: () => Promise<void>
}

const SessionCtx = createContext<Session | null>(null)

export function SessionProvider({ value, children }: { value: Session; children: ReactNode }) {
  return <SessionCtx.Provider value={value}>{children}</SessionCtx.Provider>
}

export function useSession(): Session {
  const s = useContext(SessionCtx)
  if (!s) throw new Error('useSession outside SessionProvider')
  return s
}

export function useIsAdmin() {
  return useSession().me.user.base_role === 'admin'
}

/** The session where there may be none (public share pages). */
export function useMaybeSession(): Session | null {
  return useContext(SessionCtx)
}

/**
 * Forgets the signed-in session after sign-out. The session query is set to
 * nobody in place, so the app watching it drops to sign-in; clearing the whole
 * cache instead would detach that watcher and leave the old page showing.
 * Everything else cached for the old session goes; the site config stays.
 */
export function endSession(qc: QueryClient, config: Config | undefined) {
  qc.setQueryData(keys.me, null)
  if (config !== undefined) qc.setQueryData(keys.config, config)
  const keep = [JSON.stringify(keys.me), JSON.stringify(keys.config)]
  qc.removeQueries({ predicate: (q) => !keep.includes(JSON.stringify(q.queryKey)) })
  qc.getMutationCache().clear()
  // What is kept in memory outside the query cache for the person goes too:
  // toasts with their Undo actions, what was read of their files, the
  // history recorder's state. (Browser storage is kept per user id.)
  dismissAll()
  forgetSignatures()
  resetVisitRecording()
}

let checking: Promise<void> | null = null

/**
 * A 401 from the private API. Usually the session expired: back to sign-in.
 * But a 401 can also answer a request sent under the session before — one
 * still in flight while the person signed out and someone signed in, or one
 * from a tab whose session was ended in another tab where someone else then
 * signed in. Signing the person now there out for it was the stray sign-out
 * with no logout call. So ask who is signed in first: the same person, stay;
 * someone else, switch to them cleanly; nobody, sign-in.
 */
export function handleUnauthenticated(qc: QueryClient): Promise<void> {
  const was = qc.getQueryData<Me | null>(keys.me)
  if (!was) return Promise.resolve()
  checking ??= api
    .me()
    .then(
      (now) => {
        if (now.user.id === was.user.id) return
        endSession(qc, qc.getQueryData<Config>(keys.config))
        qc.setQueryData(keys.me, now)
      },
      () => {
        qc.setQueryData(keys.me, null)
      },
    )
    .finally(() => {
      checking = null
    })
  return checking
}

