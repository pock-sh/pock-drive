import { useEffect, useId, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { api } from '../api/client'
import { useDebounced } from '../lib/debounce'
import type { Group, User } from '../api/types'
import { Icon } from './Icon'
import { Avatar, Badge, Spinner } from './ui'

export type Principal = { type: 'user'; user: User } | { type: 'group'; group: Group } | { type: 'all_staff' }

/** Combobox: people, groups and (optionally) All staff, from /api/v1/principals. */
export function PrincipalPicker({
  onPick,
  allowGroups = true,
  allowAllStaff = true,
  excludeIds,
  placeholder = 'Add people, groups or all staff',
  autoFocus,
}: {
  onPick: (p: Principal) => void
  allowGroups?: boolean
  allowAllStaff?: boolean
  excludeIds?: ReadonlySet<string>
  placeholder?: string
  autoFocus?: boolean
}) {
  const [q, setQ] = useState('')
  const [open, setOpen] = useState(false)
  const [active, setActive] = useState(0)
  const dq = useDebounced(q.trim(), 180)
  const listId = useId()
  const inputRef = useRef<HTMLInputElement>(null)
  // Leaving the field closes the list a moment later (so a click on an option
  // still lands). Coming back cancels it, and so does unmounting: a timer that
  // outlives the picker would set state on a page that is gone.
  const closeTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const cancelClose = () => {
    clearTimeout(closeTimer.current)
    closeTimer.current = undefined
  }
  useEffect(() => cancelClose, [])

  const res = useQuery({
    queryKey: ['principals', dq],
    queryFn: ({ signal }) => api.principals(dq, signal),
    enabled: open && dq.length > 0,
    staleTime: 30_000,
  })

  const options: Principal[] = []
  const showAll = allowAllStaff && (dq === '' || 'all staff everyone'.includes(dq.toLowerCase()))
  if (showAll) options.push({ type: 'all_staff' })
  for (const u of res.data?.users ?? []) if (!excludeIds?.has(u.id)) options.push({ type: 'user', user: u })
  if (allowGroups) for (const g of res.data?.groups ?? []) if (!excludeIds?.has(g.id)) options.push({ type: 'group', group: g })

  useEffect(() => setActive(0), [dq])

  const pick = (p: Principal | undefined) => {
    if (!p) return
    onPick(p)
    setQ('')
    setOpen(false)
    inputRef.current?.focus()
  }

  const expanded = open && (options.length > 0 || dq.length > 0)

  return (
    <div className="combo">
      <div className="combo-input">
        <Icon name="search" size={16} />
        <input
          ref={inputRef}
          role="combobox"
          aria-expanded={expanded}
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={expanded && options[active] ? `${listId}-${active}` : undefined}
          value={q}
          autoFocus={autoFocus}
          placeholder={placeholder}
          onChange={(e) => {
            setQ(e.target.value)
            setOpen(true)
          }}
          onFocus={() => {
            cancelClose()
            setOpen(true)
          }}
          onBlur={() => {
            cancelClose()
            closeTimer.current = setTimeout(() => {
              closeTimer.current = undefined
              setOpen(false)
            }, 120)
          }}
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown') {
              e.preventDefault()
              setOpen(true)
              setActive((a) => Math.min(options.length - 1, a + 1))
            } else if (e.key === 'ArrowUp') {
              e.preventDefault()
              setActive((a) => Math.max(0, a - 1))
            } else if (e.key === 'Enter') {
              if (expanded) {
                e.preventDefault()
                pick(options[active])
              }
            } else if (e.key === 'Escape' && expanded) {
              e.preventDefault()
              e.stopPropagation()
              setOpen(false)
            }
          }}
        />
        {res.isFetching && <Spinner size={14} />}
      </div>
      {expanded && (
        <ul className="combo-list" id={listId} role="listbox">
          {options.map((p, i) => (
            <li
              key={p.type === 'user' ? p.user.id : p.type === 'group' ? p.group.id : 'all'}
              id={`${listId}-${i}`}
              role="option"
              aria-selected={i === active}
              className={`combo-opt ${i === active ? 'is-active' : ''}`}
              onMouseDown={(e) => e.preventDefault()}
              onMouseEnter={() => setActive(i)}
              onClick={() => pick(p)}
            >
              <PrincipalLabel p={p} />
            </li>
          ))}
          {options.length === 0 && dq && !res.isFetching && <li className="combo-none">No one matches “{dq}”.</li>}
        </ul>
      )}
    </div>
  )
}

export function PrincipalLabel({ p }: { p: Principal }) {
  if (p.type === 'all_staff') {
    return (
      <>
        <span className="principal-icon">
          <Icon name="globe" size={15} />
        </span>
        <span className="principal-text">
          <span className="principal-name">All staff</span>
          <span className="principal-sub">Everyone in the organisation. Guests are never included.</span>
        </span>
      </>
    )
  }
  if (p.type === 'group') {
    return (
      <>
        <span className="principal-icon">
          <Icon name="users" size={15} />
        </span>
        <span className="principal-text">
          <span className="principal-name">{p.group.name}</span>
          <span className="principal-sub">Group of {p.group.member_count}</span>
        </span>
      </>
    )
  }
  return (
    <>
      <Avatar name={p.user.name} size={26} />
      <span className="principal-text">
        <span className="principal-name">{p.user.name}</span>
        <span className="principal-sub">{p.user.kind === 'service' ? p.user.description || 'Service account' : p.user.email}</span>
      </span>
      {p.user.base_role === 'guest' && <Badge tone="warn">Guest</Badge>}
      {p.user.kind === 'service' && <Badge>Service</Badge>}
    </>
  )
}
