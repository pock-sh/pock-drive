import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type FocusEvent as ReactFocusEvent, type KeyboardEvent as ReactKeyboardEvent } from 'react'
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate } from 'react-router'
import { api, errorMessage } from '../api/client'
import { keys } from '../api/queries'
import { alertWorthy, groupByDay, notifyApi, notifyKeys, type Notification, type NotifyPage, type NotifyView } from '../api/notifications'
import { formatBytes, formatRelative } from '../lib/format'
import { isTypingTarget } from '../lib/keys'
import { useOnePopover } from '../lib/popovers'
import { useMaybeSession } from '../lib/session'
import { FileIcon } from './FileIcon'
import { Icon } from './Icon'
import { toast } from './Toast'
import { Button, EmptyState, ErrorState, Segmented, Skeleton, Switch } from './ui'
import '../styles/notifications.css'

// The bell (docs/guide-notifications.md). One element in the top bar; the
// panel is a non-modal popover under it. Counts refresh when the event
// stream says "notification" (lib/live.ts), on focus, and after each action
// here: there is no polling loop.

/** Desktop alerts are one person's choice: kept per user on a shared browser. */
export const desktopKey = (userId: string) => `drive.notifications.desktop.${userId}`

function readDesktopPref(userId: string) {
  try {
    return localStorage.getItem(desktopKey(userId)) === '1'
  } catch {
    return false
  }
}

function writeDesktopPref(userId: string, on: boolean) {
  try {
    if (on) localStorage.setItem(desktopKey(userId), '1')
    else localStorage.removeItem(desktopKey(userId))
  } catch {
    // private window: the switch lasts this session only
  }
}

export function NotificationBell() {
  const config = useQuery({ queryKey: keys.config, queryFn: api.config, staleTime: Infinity })
  const session = useMaybeSession()
  if (!config.data?.notifications || !session) return null
  return <Bell userId={session.me.user.id} />
}

function Bell({ userId }: { userId: string }) {
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const buttonRef = useRef<HTMLButtonElement>(null)
  const panelId = useId()
  const count = useQuery({ queryKey: notifyKeys.count, queryFn: notifyApi.count, staleTime: 30_000, refetchOnWindowFocus: true })
  const unseen = count.data?.unseen ?? 0

  const close = useCallback((refocus: boolean) => {
    setOpen(false)
    if (refocus) buttonRef.current?.focus()
  }, [])
  // One top-bar popover at a time: opening the search (or `/`) closes this, and this closes the search.
  useOnePopover('bell', open, () => setOpen(false))

  // `n` toggles the panel from anywhere but a text field or a dialog.
  const openRef = useRef(open)
  openRef.current = open
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.key !== 'n') return
      if (isTypingTarget(e.target) || document.querySelector('dialog[open]')) return
      e.preventDefault()
      if (!openRef.current) return setOpen(true)
      // Closing from inside the panel: focus goes back to the bell, not to the page.
      const inside = !!document.activeElement?.closest('.notif-panel')
      close(inside)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [close])

  // Opening the bell clears the badge (seen), not unread. If that fails the badge stays; nothing else changes.
  useEffect(() => {
    if (!open || unseen === 0) return
    notifyApi
      .seen()
      .then(() => qc.setQueryData(notifyKeys.count, (c: { unseen: number; unread: number } | undefined) => (c ? { ...c, unseen: 0 } : c)))
      .catch(() => {})
  }, [open, unseen, qc])

  useDesktopAlerts(unseen, userId)
  const announce = useAnnouncement(unseen)

  const label = unseen > 0 ? `Notifications, ${unseen > 99 ? 'more than 99' : unseen} new` : 'Notifications'
  return (
    <div className="notif">
      <button
        ref={buttonRef}
        type="button"
        className={`notif-bell ${open ? 'is-open' : ''}`}
        aria-label={label}
        title="Notifications (N)"
        aria-expanded={open}
        aria-controls={open ? panelId : undefined}
        aria-haspopup="dialog"
        onClick={() => setOpen((o) => !o)}
      >
        <Icon name="bell" size={17} />
        {unseen > 0 && (
          <span className="notif-count" aria-hidden="true">
            {unseen > 99 ? '99+' : unseen}
          </span>
        )}
      </button>
      <span className="sr-only" role="status" aria-live="polite">
        {announce}
      </span>
      {open && <Panel id={panelId} userId={userId} onClose={close} anchor={buttonRef} />}
    </div>
  )
}

/** The drive counts unseen rows to at most this many: a count of 100 means "100 or more". */
export const COUNT_CAP = 100

/** What the bell says when the unseen count goes from `before` up to `now`. */
export function announcement(before: number, now: number): string {
  // At the cap the real number is unknown: say what the badge says (99+).
  if (now >= COUNT_CAP) return 'More than 99 new notifications'
  const n = now - before
  return `${n} new notification${n === 1 ? '' : 's'}`
}

/** A polite "2 new notifications" when the count goes up (not on load). */
function useAnnouncement(unseen: number) {
  const prev = useRef<number | null>(null)
  const [text, setText] = useState('')
  useEffect(() => {
    if (prev.current !== null && unseen > prev.current) {
      setText(announcement(prev.current, unseen))
    }
    prev.current = unseen
  }, [unseen])
  return text
}

function Panel({ id, userId, onClose, anchor }: { id: string; userId: string; onClose: (refocus: boolean) => void; anchor: React.RefObject<HTMLButtonElement | null> }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [view, setView] = useState<NotifyView>('inbox')
  const panelRef = useRef<HTMLDivElement>(null)
  const listRef = useRef<HTMLUListElement>(null)
  const [desktop, setDesktop] = useState(() => readDesktopPref(userId) && typeof Notification !== 'undefined' && Notification.permission === 'granted')

  const q = useInfiniteQuery({
    queryKey: notifyKeys.list(view),
    queryFn: ({ pageParam }) => notifyApi.list(view, pageParam || undefined),
    initialPageParam: '',
    getNextPageParam: (p: NotifyPage) => p.next_cursor || undefined,
  })
  const items = q.data?.pages.flatMap((p) => p.items) ?? []
  const unread = q.data?.pages[0]?.unread ?? 0

  const refresh = () => void qc.invalidateQueries({ queryKey: notifyKeys.all })
  const patch = useMutation({
    mutationFn: ({ id, p }: { id: string; p: { read?: boolean; done?: boolean } }) => notifyApi.patch(id, p),
    onSettled: refresh,
    onError: (e) => toast(errorMessage(e), { tone: 'danger' }),
  })
  const readAll = useMutation({ mutationFn: notifyApi.readAll, onSettled: refresh, onError: (e) => toast(errorMessage(e), { tone: 'danger' }) })
  const stop = useMutation({
    mutationFn: (n: Notification) => notifyApi.stop(n.subscription_id!),
    onSuccess: (_, n) => {
      const sid = n.subscription_id!
      toast('Stopped. You won’t be told about this link’s uploads any more.', {
        action: {
          label: 'Undo',
          onClick: () =>
            notifyApi
              .restore(sid)
              .then(() => {
                refresh()
                toast('You’ll be told about this link’s uploads again.')
              })
              .catch((e: unknown) => toast(errorMessage(e), { tone: 'danger' })),
        },
      })
    },
    onSettled: refresh,
    onError: (e) => toast(errorMessage(e), { tone: 'danger' }),
  })

  const done = (n: Notification) => {
    patch.mutate({ id: n.id, p: { done: !n.done } })
    if (!n.done) toast('Moved to Done.', { action: { label: 'Undo', onClick: () => patch.mutate({ id: n.id, p: { done: false } }) } })
  }
  const toggleRead = (n: Notification) => patch.mutate({ id: n.id, p: { read: !n.read } })
  const openRow = (n: Notification) => {
    if (!n.read) patch.mutate({ id: n.id, p: { read: true } })
    onClose(false)
    if (n.href) navigate(n.href)
  }

  // Outside click closes; focus starts in the panel.
  useEffect(() => {
    panelRef.current?.focus()
    const onDown = (e: MouseEvent) => {
      const t = e.target as Node
      if (panelRef.current?.contains(t) || anchor.current?.contains(t)) return
      onClose(false)
    }
    document.addEventListener('mousedown', onDown)
    return () => document.removeEventListener('mousedown', onDown)
  }, [onClose, anchor])

  const rows = () => Array.from(listRef.current?.querySelectorAll<HTMLElement>('[data-notif-row]') ?? [])

  // Keyboard focus never falls out of the panel: when the row it was on goes
  // (Done, back to the inbox, a refresh), it moves to the row now in that
  // place (the next), else the one before, else the panel itself. Otherwise it
  // drops to <body> and J, K and Escape stop working with the panel still open.
  const lastRow = useRef<{ id: string; index: number } | null>(null)
  const onFocusIn = (e: ReactFocusEvent<HTMLDivElement>) => {
    const row = (e.target as HTMLElement).closest('.notif-row')?.querySelector<HTMLElement>('[data-notif-row]')
    if (!row) return
    lastRow.current = { id: row.dataset.notifRow ?? '', index: rows().indexOf(row) }
  }
  useLayoutEffect(() => {
    const last = lastRow.current
    const panel = panelRef.current
    if (!last || !panel) return
    const active = document.activeElement
    if (active && active !== document.body && active.isConnected) return
    const list = rows()
    if (list.some((r) => r.dataset.notifRow === last.id)) return
    const to = list[Math.min(last.index, list.length - 1)]
    lastRow.current = null
    if (to) to.focus()
    else panel.focus()
  })
  const onKeyDown = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      onClose(true)
      return
    }
    if (isTypingTarget(e.target) || e.metaKey || e.ctrlKey || e.altKey) return
    const list = rows()
    const at = list.findIndex((r) => r.contains(document.activeElement))
    const move = (to: number) => {
      e.preventDefault()
      list[Math.max(0, Math.min(list.length - 1, to))]?.focus()
    }
    if (e.key === 'j' || e.key === 'ArrowDown') return move(at + 1)
    if (e.key === 'k' || e.key === 'ArrowUp') return move(at < 0 ? 0 : at - 1)
    const n = at >= 0 ? items.find((x) => x.id === list[at]?.dataset.notifRow) : undefined
    if (!n) return
    if (e.key === 'e') {
      e.preventDefault()
      done(n)
    } else if (e.key === 'u') {
      e.preventDefault()
      toggleRead(n)
    }
  }

  const toggleDesktop = async (on: boolean) => {
    if (!on) {
      writeDesktopPref(userId, false)
      setDesktop(false)
      return
    }
    if (typeof Notification === 'undefined') {
      toast('This browser can’t show desktop alerts.', { tone: 'danger' })
      return
    }
    const p = Notification.permission === 'granted' ? 'granted' : await Notification.requestPermission()
    if (p !== 'granted') {
      toast('Desktop alerts are blocked for this site in your browser’s settings.', { tone: 'danger' })
      return
    }
    writeDesktopPref(userId, true)
    setDesktop(true)
  }

  return (
    <div
      id={id}
      ref={panelRef}
      className="notif-panel"
      role="dialog"
      aria-label="Notifications"
      tabIndex={-1}
      onKeyDown={onKeyDown}
      onFocus={onFocusIn}
      onBlur={(e) => {
        // Focus moved on to something else on the page (Tab, `/`): a non-modal popover closes.
        // Not when the window loses focus or a row it was on goes away (no new target).
        const to = e.relatedTarget as Node | null
        if (!to || panelRef.current?.contains(to) || anchor.current?.contains(to)) return
        onClose(false)
      }}
    >
      <div className="notif-head">
        <h2 className="notif-title">Notifications</h2>
        <Button size="s" variant="ghost" icon="check" disabled={view === 'done' || unread === 0} busy={readAll.isPending} onClick={() => readAll.mutate()}>
          Mark all read
        </Button>
      </div>
      <div className="notif-tabs">
        <Segmented
          label="Show"
          value={view}
          onChange={setView}
          options={[
            { value: 'inbox', label: 'Inbox' },
            { value: 'unread', label: unread > 0 ? `Unread (${unread > 99 ? '99+' : unread})` : 'Unread' },
            { value: 'done', label: 'Done' },
          ]}
        />
      </div>
      <div className="notif-body">
        {q.isPending ? (
          <div className="notif-skeleton" aria-busy="true" aria-label="Loading notifications">
            {[0, 1, 2].map((i) => (
              <div key={i} className="notif-skel-row">
                <Skeleton width="80%" />
                <Skeleton width="50%" height={10} />
              </div>
            ))}
          </div>
        ) : q.isError ? (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        ) : items.length === 0 ? (
          <EmptyState icon="bell" title={view === 'done' ? 'Nothing in Done' : view === 'unread' ? 'All read' : 'Nothing new'}>
            {view === 'done' ? 'Notifications you mark done stay here for 90 days.' : 'Uploads through your links and things shared with you show up here.'}
          </EmptyState>
        ) : (
          <ul ref={listRef} className="notif-list" aria-label={view === 'done' ? 'Done' : view === 'unread' ? 'Unread' : 'Inbox'}>
            {groupByDay(items).map((g) => (
              <li key={g.label} className="notif-group">
                <h3 className="notif-group-label">{g.label}</h3>
                <ul>
                  {g.items.map((n) => (
                    <Row key={n.id} n={n} onOpen={openRow} onDone={done} onToggleRead={toggleRead} onStop={(x) => stop.mutate(x)} onClose={() => onClose(false)} />
                  ))}
                </ul>
              </li>
            ))}
          </ul>
        )}
        {q.hasNextPage && (
          <div className="notif-more">
            <Button size="s" variant="ghost" busy={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
              Show older
            </Button>
          </div>
        )}
      </div>
      <div className="notif-foot">
        <Switch
          checked={desktop}
          onChange={(v) => void toggleDesktop(v)}
          label="Desktop alerts"
          description="When the drive is in a background tab. This browser only."
        />
      </div>
    </div>
  )
}

const KIND_ICON: Record<string, string> = { 'link.upload': 'upload', 'share.received': 'share', 'link.added': 'users' }

function Row({
  n,
  onOpen,
  onDone,
  onToggleRead,
  onStop,
  onClose,
}: {
  n: Notification
  onOpen: (n: Notification) => void
  onDone: (n: Notification) => void
  onToggleRead: (n: Notification) => void
  onStop: (n: Notification) => void
  onClose: () => void
}) {
  const [why, setWhy] = useState(false)
  const items = n.items ?? []
  const more = n.item_count - items.length
  return (
    <li className={`notif-row ${n.read ? '' : 'is-unread'}`}>
      <span className="notif-icon" aria-hidden="true">
        <Icon name={KIND_ICON[n.kind] ?? 'bell'} size={16} />
      </span>
      <div className="notif-main">
        <a
          href={n.href ?? '#'}
          className="notif-open"
          data-notif-row={n.id}
          onClick={(e) => {
            e.preventDefault()
            onOpen(n)
          }}
        >
          <span className="notif-text">
            {n.segments?.length
              ? // Names (people, folders) set their own direction, isolated from the sentence.
                n.segments.map((s, i) =>
                  s.t === 'text' ? (
                    <span key={i}>{s.v}</span>
                  ) : (
                    <strong key={i} dir="auto">
                      {s.v}
                    </strong>
                  ),
                )
              : n.text}
          </span>
          {!n.read && <span className="sr-only"> (unread)</span>}
        </a>
        {n.body && <div className="notif-sub">{n.body}</div>}
        {items.length > 0 && (
          <ul className="notif-files" aria-label="Files">
            {items.map((it) => (
              <li key={it.id}>
                <Link to={it.kind === 'folder' ? `/f/${it.id}` : `/f/${it.parent_id ?? ''}?sel=${it.id}`} onClick={onClose} className="notif-file">
                  <FileIcon kind={it.kind === 'folder' ? 'folder' : 'file'} mime={it.mime ?? ''} name={it.name} size={13} />
                  <span className="notif-file-name" dir="auto">
                    {it.name}
                  </span>
                  {it.size !== undefined && it.kind !== 'folder' && <span className="notif-file-size">{formatBytes(it.size)}</span>}
                </Link>
              </li>
            ))}
            {more > 0 &&
              (n.kind === 'share.received' && n.href ? (
                // Everything one person shared: the rest are in their folder, or under Shared with me.
                <li className="notif-file-more">
                  <Link to={n.href} onClick={onClose} className="notif-link">
                    and {more.toLocaleString('en-US')} more{n.href === '/shared' ? ' in Shared with me' : ''}
                  </Link>
                </li>
              ) : (
                <li className="notif-file-more">and {more.toLocaleString('en-US')} more</li>
              ))}
          </ul>
        )}
        <div className="notif-meta">
          <time dateTime={n.last_at} title={new Date(n.last_at).toLocaleString()}>
            {formatRelative(n.last_at)}
          </time>
          {n.why && (
            <button type="button" className="notif-link" aria-expanded={why} onClick={() => setWhy((w) => !w)}>
              Why am I seeing this?
            </button>
          )}
          {n.subscription_id && (
            // Always there (not a hover-only ✕), and named: it ends a subscription.
            <button type="button" className="notif-link" aria-label="Stop these notifications" onClick={() => onStop(n)}>
              Stop
            </button>
          )}
        </div>
        {why && n.why && <p className="notif-why">{n.why}</p>}
      </div>
      <div className="notif-actions">
        <button type="button" className="notif-act" onClick={() => onToggleRead(n)} aria-label={n.read ? 'Mark unread' : 'Mark read'} title={n.read ? 'Mark unread (U)' : 'Mark read (U)'}>
          <Icon name={n.read ? 'minus-circle' : 'check-circle'} size={16} />
        </button>
        <button type="button" className="notif-act" onClick={() => onDone(n)} aria-label={n.done ? 'Move back to inbox' : 'Done'} title={n.done ? 'Move back to inbox' : 'Done (E)'}>
          <Icon name={n.done ? 'restore' : 'check'} size={16} />
        </button>
      </div>
    </li>
  )
}

/**
 * Desktop alerts, when the person turned them on in this browser: only while
 * the tab is hidden, only from one tab (a Web Lock picks the leader), one
 * alert per notification (tag = id), and only for moments worth it (a new
 * row, a finished batch, a row back after reading).
 */
function useDesktopAlerts(unseen: number, userId: string) {
  const leader = useRef(false)
  const known = useRef(new Map<string, Notification>())
  const primed = useRef(false)
  const navigate = useNavigate()

  useEffect(() => {
    const locks = (navigator as Navigator & { locks?: LockManager }).locks
    if (!locks) {
      leader.current = true
      return
    }
    const ctl = new AbortController()
    locks
      .request('drive-notifications-leader', { signal: ctl.signal }, () => {
        leader.current = true
        return new Promise<void>((resolve) => ctl.signal.addEventListener('abort', () => resolve()))
      })
      .catch(() => {})
    return () => {
      leader.current = false
      ctl.abort()
    }
  }, [])

  useEffect(() => {
    if (typeof Notification === 'undefined' || !readDesktopPref(userId) || Notification.permission !== 'granted') return
    let cancelled = false
    void notifyApi
      .list('inbox')
      .then((p) => {
        if (cancelled) return
        const fresh = p.items.filter((n) => alertWorthy(known.current.get(n.id), n))
        for (const n of p.items) known.current.set(n.id, n)
        // The first look only learns what's there.
        if (!primed.current) {
          primed.current = true
          return
        }
        if (!leader.current || !document.hidden) return
        for (const n of fresh.slice(0, 3)) {
          const a = new Notification(n.text, { body: n.body ?? '', tag: n.id })
          a.onclick = () => {
            window.focus()
            if (n.href) navigate(n.href)
            a.close()
          }
        }
      })
      .catch(() => {})
    return () => {
      cancelled = true
    }
  }, [unseen, navigate, userId])
}

