import { useId, useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, NavLink, useNavigate } from 'react-router'
import { api, errorMessage, isApiError } from '../api/client'
import { keys } from '../api/queries'
import type { SavedSearch } from '../api/types'
import { describeSaved, draftFromSearch, suggestName } from '../lib/discover'
import type { SearchFilters } from '../lib/search'
import { Dialog } from './Dialog'
import { Icon } from './Icon'
import { toast } from './Toast'
import { Button, Field, Switch, TextInput } from './ui'

/** The person's saved searches and those shared with them; quiet when the server has none (or no support). */
export function useSavedSearches() {
  return useQuery({
    queryKey: keys.savedSearches,
    queryFn: ({ signal }) => api.savedSearches(signal),
    select: (d) => d.items,
    staleTime: 60_000,
    retry: (n, e) => !(isApiError(e) && e.status === 404) && n < 2,
  })
}

/** Pin or unpin one in the sidebar, updating the list at once. */
export function useSavedPin() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ s, pin }: { s: SavedSearch; pin: boolean }) => (pin ? api.pinSavedSearch(s.id) : api.unpinSavedSearch(s.id)),
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.savedSearches }),
    onError: (e) => toast(errorMessage(e), { tone: 'danger' }),
  })
}

/** What a view keeps besides the words and filters: tag filters, and (from the list's settings) tag columns and grouping. */
export interface ViewExtras {
  tags?: string[]
  columns?: string[]
  groupBy?: string
}

/** "Save search" on the search page ("Save as view" on a filtered folder): the words and filters, under a name, optionally in the sidebar. */
export function SaveSearchButton({ q, filters, label = 'Save search', ...extras }: { q: string; filters: SearchFilters; label?: string } & ViewExtras) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button size="s" variant="ghost" icon="pin" onClick={() => setOpen(true)} title="Keep this search under a name, as a smart folder">
        {label}
      </Button>
      {open && <SaveSearchDialog q={q} filters={filters} {...extras} onClose={() => setOpen(false)} />}
    </>
  )
}

function SaveSearchDialog({ q, filters, tags = [], columns, groupBy, onClose }: { q: string; filters: SearchFilters; onClose: () => void } & ViewExtras) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const nameId = useId()
  const [name, setName] = useState(() => suggestName(q, filters, tags))
  const [pinned, setPinned] = useState(true)
  const draft = draftFromSearch(q, filters, new Date(), tags)
  const body = { ...draft.body, ...(columns?.length ? { columns } : {}), ...(groupBy ? { group_by: groupBy } : {}) }
  const save = useMutation({
    mutationFn: () => api.createSavedSearch({ ...body, name: name.trim(), pinned }),
    onSuccess: (s) => {
      void qc.invalidateQueries({ queryKey: keys.savedSearches })
      onClose()
      toast(pinned ? `Saved “${s.name}” to your sidebar.` : `Saved “${s.name}”.`, { action: { label: 'Open', onClick: () => navigate(`/saved/${s.id}`) } })
    },
  })
  return (
    <Dialog
      open
      onClose={onClose}
      title="Save this search"
      description="A saved search runs again each time you open it, so it stays up to date. People you share it with see only what they can open."
      size="s"
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" busy={save.isPending} type="submit" form="save-search-form" disabled={!name.trim()}>
            Save
          </Button>
        </>
      }
    >
      <form
        id="save-search-form"
        onSubmit={(e) => {
          e.preventDefault()
          if (name.trim()) save.mutate()
        }}
      >
        <Field
          label="Name"
          htmlFor={nameId}
          error={save.isError ? errorMessage(save.error) : null}
          hint={draft.dropped.length ? `Dates are kept as “the last N days”; ${draft.dropped.join(' and ')} isn’t saved.` : undefined}
        >
          <TextInput id={nameId} value={name} autoFocus data-autofocus maxLength={200} onChange={(e) => setName(e.target.value)} />
        </Field>
        <Switch checked={pinned} onChange={setPinned} label="Show in my sidebar" />
      </form>
    </Dialog>
  )
}

/** "Smart folders" in the sidebar: the saved searches the person pinned. */
export function SmartFoldersNav() {
  const saved = useSavedSearches()
  const headId = useId()
  const pinned = (saved.data ?? []).filter((s) => s.pinned)
  if (pinned.length === 0) return null
  return (
    <section className="pins smart" aria-labelledby={headId}>
      <h2 className="nav-label" id={headId}>
        Smart folders
      </h2>
      <ul className="pins-list">
        {pinned.map((s) => (
          <li key={s.id} className="pin">
            <NavLink to={`/saved/${s.id}`} className={({ isActive }) => `nav-item ${isActive ? 'is-active' : ''}`} title={describeSaved(s)}>
              <Icon name="search" size={17} />
              <span>{s.name}</span>
            </NavLink>
          </li>
        ))}
      </ul>
    </section>
  )
}

/** Every saved search the person can open, for the search page before anything is typed. */
export function SavedSearchList() {
  const saved = useSavedSearches()
  const pin = useSavedPin()
  const items = saved.data ?? []
  if (items.length === 0) return null
  return (
    <section className="saved-list" aria-label="Saved searches">
      <h2 className="section-h">Saved searches</h2>
      <ul>
        {items.map((s) => (
          <li key={s.id} className="saved-item">
            <Link to={`/saved/${s.id}`} className="saved-link">
              <Icon name="search" size={16} />
              <span className="saved-text">
                <span className="saved-name">{s.name}</span>
                <span className="saved-desc">
                  {describeSaved(s)}
                  {!s.mine && ` · shared by ${s.created_by.name}`}
                </span>
              </span>
            </Link>
            <Button
              size="s"
              variant="ghost"
              icon="pin"
              onClick={() => pin.mutate({ s, pin: !s.pinned })}
              title={s.pinned ? 'Remove from your sidebar' : 'Show in your sidebar'}
              aria-pressed={s.pinned}
            >
              {s.pinned ? 'Unpin' : 'Pin'}
            </Button>
          </li>
        ))}
      </ul>
    </section>
  )
}
