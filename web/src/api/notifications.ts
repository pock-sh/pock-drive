import { useQuery } from '@tanstack/react-query'
import { api, request } from './client'
import { keys } from './queries'

// Notifications: the bell (docs/guide-notifications.md, docs/api.md
// "Notifications"). The routes exist only when GET /config has
// `notifications: true`.

const v1 = '/api/v1'
const enc = encodeURIComponent

export type NotifyKind = 'link.upload' | 'share.received' | 'link.added'
export type NotifyView = 'inbox' | 'unread' | 'done'

export interface NotifyActor {
  kind: 'user' | 'link' | 'system'
  name?: string
  /** A name the visitor typed: shown as given, never checked. */
  given?: string
  visitor_no?: number
  /** Only for the folder's managers. */
  place?: string
  browser?: string
}

export interface NotifiedItem {
  id: string
  name: string
  kind: string
  size?: number
  mime?: string
  version_id?: string
  parent_id?: string
  thumbnail?: boolean
}

export interface NotifySegment {
  t: 'actor' | 'text' | 'subject' | 'link'
  v: string
}

export interface Notification {
  id: string
  kind: NotifyKind | string
  stage: 'open' | 'finished' | 'stopped'
  segments?: NotifySegment[]
  /** Plain text: render as text, never as HTML. */
  text: string
  body?: string
  href?: string
  secondary_href?: string
  subject?: { id: string; name: string; kind: string } | null
  actor?: NotifyActor
  link?: { id: string; label?: string | null } | null
  session_id?: string
  item_count: number
  new_since_read: number
  total_bytes?: number
  items?: NotifiedItem[]
  reason?: string
  why?: string
  subscription_id?: string | null
  first_at: string
  last_at: string
  seen: boolean
  read: boolean
  done: boolean
}

export interface NotifyPage {
  items: Notification[]
  next_cursor?: string | null
  unseen: number
  unread: number
}

export interface NotifyCounts {
  unseen: number
  unread: number
}

export interface LinkSubscriber {
  subscription_id: string
  user: { id: string; name: string }
  email: string
  added_by: { id: string; name: string } | null
  reason: string
  created_at: string
  paused: boolean
  you: boolean
}

export interface NotifyCandidate {
  id: string
  name: string
  email: string
  subscribed: boolean
}

export interface LinkSession {
  id: string
  stage: 'open' | 'finished' | 'stopped'
  who: NotifyActor
  link: { id: string; label?: string | null }
  folder: { id: string; name: string }
  files_started: number
  files_done: number
  bytes: number
  hidden: number
  items: NotifiedItem[]
  started_at: string
  last_file_at?: string | null
  finished_at?: string | null
  ended_by?: string | null
}

/** Whether the bell and its link settings are on (GET /config `notifications`). */
export function useNotificationsOn() {
  const c = useQuery({ queryKey: keys.config, queryFn: api.config, staleTime: Infinity })
  return c.data?.notifications === true
}

export const notifyKeys = {
  all: ['notifications'] as const,
  list: (view: NotifyView) => ['notifications', 'list', view] as const,
  count: ['notifications', 'count'] as const,
  subscribers: (linkId: string) => ['notifications', 'subscribers', linkId] as const,
  candidates: (scope: string, q: string) => ['notifications', 'candidates', scope, q] as const,
  session: (id: string) => ['notifications', 'session', id] as const,
}

export const notifyApi = {
  list: (view: NotifyView, cursor?: string) =>
    request<NotifyPage>('GET', `${v1}/notifications?view=${view}&limit=30${cursor ? `&cursor=${enc(cursor)}` : ''}`),
  count: () => request<NotifyCounts>('GET', `${v1}/notifications/count`),
  seen: () => request<{ unseen: number }>('POST', `${v1}/notifications/seen`, { body: {} }),
  read: (ids: string[]) => request<{ unread: number }>('POST', `${v1}/notifications/read`, { body: { ids } }),
  readAll: () => request<{ unread: number }>('POST', `${v1}/notifications/read`, { body: { all: true } }),
  patch: (id: string, p: { read?: boolean; done?: boolean }) => request<Notification>('PATCH', `${v1}/notifications/${enc(id)}`, { body: p }),
  stop: (subscriptionId: string) => request<void>('DELETE', `${v1}/notification-subscriptions/${enc(subscriptionId)}`),
  /** Undo your own Stop (within 10 minutes): the subscription comes back as it was. */
  restore: (subscriptionId: string) => request<void>('POST', `${v1}/notification-subscriptions/${enc(subscriptionId)}/restore`),
  subscribers: (linkId: string) => request<{ items: LinkSubscriber[] }>('GET', `${v1}/links/${enc(linkId)}/subscribers`),
  addSubscriber: (linkId: string, userId: string) => request<LinkSubscriber>('POST', `${v1}/links/${enc(linkId)}/subscribers`, { body: { user_id: userId } }),
  removeSubscriber: (linkId: string, userId: string) => request<void>('DELETE', `${v1}/links/${enc(linkId)}/subscribers/${enc(userId)}`),
  subscribe: (linkId: string) => request<LinkSubscriber>('PUT', `${v1}/links/${enc(linkId)}/subscription`),
  unsubscribe: (linkId: string) => request<void>('DELETE', `${v1}/links/${enc(linkId)}/subscription`),
  linkCandidates: (linkId: string, q: string) => request<{ items: NotifyCandidate[] }>('GET', `${v1}/links/${enc(linkId)}/subscribers/candidates?q=${enc(q)}`),
  folderCandidates: (folderId: string, q: string) => request<{ items: NotifyCandidate[] }>('GET', `${v1}/nodes/${enc(folderId)}/notify-candidates?q=${enc(q)}`),
  session: (id: string) => request<LinkSession>('GET', `${v1}/link-sessions/${enc(id)}`),
  sessionZipUrl: (id: string) => `${v1}/link-sessions/${enc(id)}/zip`,
}

/** Groups for the panel: Today, Yesterday, This week, Earlier (by last activity). */
export function groupByDay(items: Notification[], now = new Date()): { label: string; items: Notification[] }[] {
  const start = new Date(now)
  start.setHours(0, 0, 0, 0)
  const day = 86_400_000
  const label = (iso: string) => {
    const t = new Date(iso).getTime()
    if (t >= start.getTime()) return 'Today'
    if (t >= start.getTime() - day) return 'Yesterday'
    if (t >= start.getTime() - 6 * day) return 'This week'
    return 'Earlier'
  }
  const out: { label: string; items: Notification[] }[] = []
  for (const n of items) {
    const l = label(n.last_at)
    const last = out[out.length - 1]
    if (last && last.label === l) last.items.push(n)
    else out.push({ label: l, items: [n] })
  }
  return out
}

/** Moments worth a desktop alert: a new row, a finished batch, a row back after reading. */
export function alertWorthy(prev: Notification | undefined, next: Notification) {
  if (next.seen || next.read || next.done) return false
  if (!prev) return true
  return prev.stage !== next.stage || prev.read !== next.read
}
