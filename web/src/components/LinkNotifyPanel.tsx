import { useEffect, useId, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { errorMessage } from '../api/client'
import { keys } from '../api/queries'
import { notifyApi, notifyKeys, type NotifyCandidate } from '../api/notifications'
import type { Link } from '../api/types'
import { useSession } from '../lib/session'
import { toast } from './Toast'
import { Avatar, IconButton, Spinner, Switch, TextInput } from './ui'
import '../styles/notifications.css'

// Who an upload link tells about its uploads (docs/guide-notifications.md):
// your own switch, the people added, and "Also notify" — a search over
// people who can already see the folder (the server refuses anyone else).

export function LinkNotifyPanel({ link }: { link: Link }) {
  const qc = useQueryClient()
  const { me } = useSession()
  const subs = useQuery({ queryKey: notifyKeys.subscribers(link.id), queryFn: () => notifyApi.subscribers(link.id) })
  const people = subs.data?.items ?? []
  const mine = people.some((p) => p.you)
  const refresh = () => {
    void qc.invalidateQueries({ queryKey: notifyKeys.subscribers(link.id) })
    void qc.invalidateQueries({ queryKey: keys.links(link.node_id) })
  }
  const onError = (e: unknown) => toast(errorMessage(e), { tone: 'danger' })
  const mine_ = useMutation({ mutationFn: async (on: boolean) => {
      if (on) await notifyApi.subscribe(link.id)
      else await notifyApi.unsubscribe(link.id)
    }, onSettled: refresh, onError })
  const add = useMutation({
    mutationFn: (c: NotifyCandidate) => notifyApi.addSubscriber(link.id, c.id),
    onSuccess: (_s, c) => toast(`${c.name} will be told about uploads through this link.`),
    onSettled: refresh,
    onError,
  })
  const remove = useMutation({ mutationFn: (userId: string) => notifyApi.removeSubscriber(link.id, userId), onSettled: refresh, onError })
  const others = people.filter((p) => !p.you)

  return (
    <div className="link-notify">
      <Switch
        checked={mine}
        disabled={subs.isPending || mine_.isPending}
        onChange={(v) => mine_.mutate(v)}
        label="Notify me when files arrive"
        description="In the bell at the top of the drive."
      />
      {subs.isError && <p className="form-error">{errorMessage(subs.error)}</p>}
      {others.length > 0 && (
        <ul className="link-notify-people" aria-label="Also told about uploads">
          {others.map((p) => (
            <li key={p.subscription_id}>
              <Avatar name={p.user.name} size={22} />
              <span className="link-notify-who">
                <bdi>{p.user.name}</bdi>
                {p.paused && ' (paused: can’t see the folder now)'}
                <span className="link-notify-by">{p.added_by ? `Added by ${p.added_by.id === me.user.id ? 'you' : p.added_by.name}` : 'Turned it on themselves'}</span>
              </span>
              <IconButton icon="x" label={`Stop telling ${p.user.name}`} size={15} onClick={() => remove.mutate(p.user.id)} />
            </li>
          ))}
        </ul>
      )}
      <PeoplePicker linkId={link.id} onPick={(c) => add.mutate(c)} busy={add.isPending} />
    </div>
  )
}

function PeoplePicker({ linkId, onPick, busy }: { linkId: string; onPick: (c: NotifyCandidate) => void; busy: boolean }) {
  const id = useId()
  const [q, setQ] = useState('')
  const [debounced, setDebounced] = useState('')
  const [active, setActive] = useState(0)
  useEffect(() => {
    const t = setTimeout(() => setDebounced(q.trim()), 200)
    return () => clearTimeout(t)
  }, [q])
  const found = useQuery({
    queryKey: notifyKeys.candidates(linkId, debounced),
    queryFn: () => notifyApi.linkCandidates(linkId, debounced),
    enabled: debounced.length >= 2,
  })
  const options = (found.data?.items ?? []).filter((c) => !c.subscribed)
  const pick = (c: NotifyCandidate) => {
    onPick(c)
    setQ('')
    setDebounced('')
    setActive(0)
  }
  const showList = debounced.length >= 2
  return (
    <div>
      <label htmlFor={id} className="field-label">
        Also notify
      </label>
      <TextInput
        id={id}
        type="search"
        role="combobox"
        aria-expanded={showList && options.length > 0}
        aria-controls={`${id}-list`}
        aria-activedescendant={showList && options[active] ? `${id}-opt-${active}` : undefined}
        aria-autocomplete="list"
        placeholder="Search people by name or email"
        value={q}
        disabled={busy}
        onChange={(e) => {
          setQ(e.target.value)
          setActive(0)
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown') {
            e.preventDefault()
            setActive((a) => Math.min(a + 1, options.length - 1))
          } else if (e.key === 'ArrowUp') {
            e.preventDefault()
            setActive((a) => Math.max(a - 1, 0))
          } else if (e.key === 'Enter' && options[active]) {
            e.preventDefault()
            pick(options[active])
          } else if (e.key === 'Escape' && q) {
            e.preventDefault()
            e.stopPropagation()
            setQ('')
            setDebounced('')
          }
        }}
      />
      <p className="field-hint">Only people who can already see this folder can be added.</p>
      {showList &&
        (found.isPending ? (
          <Spinner label="Searching people" />
        ) : options.length === 0 ? (
          <p className="field-hint" role="status">
            No one who can see this folder matches.
          </p>
        ) : (
          <ul id={`${id}-list`} role="listbox" className="link-notify-results" aria-label="People">
            {options.map((c, i) => (
              <li key={c.id} role="presentation">
                <button type="button" role="option" id={`${id}-opt-${i}`} aria-selected={i === active} tabIndex={-1} onClick={() => pick(c)}>
                  <span dir="auto">{c.name}</span>
                  <small>{c.email}</small>
                </button>
              </li>
            ))}
          </ul>
        ))}
    </div>
  )
}
