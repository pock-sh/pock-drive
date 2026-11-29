// The results page's filter chips: type, modified, owner, location. Each chip
// opens a small panel; every change goes straight into the URL (see
// lib/search), so filters are shareable and survive back/forward.
import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import {
  DATE_PRESET_LABEL,
  SEARCH_TYPES,
  SEARCH_TYPE_INFO,
  addDays,
  dateLabel,
  presetOf,
  presetRange,
  type SearchFilters,
  type SearchType,
} from '../lib/search'
import { Icon } from './Icon'
import { Button } from './ui'

export function FilterBar({
  filters,
  onChange,
  folderName,
  /** A folder the search can be scoped to when it isn't (the one you came from). */
  folderOffer,
}: {
  filters: SearchFilters
  onChange: (f: SearchFilters) => void
  folderName: string
  folderOffer?: { id: string; name: string } | null
}) {
  const set = (patch: Partial<SearchFilters>) => onChange({ ...filters, ...patch })
  const any = filters.types.length > 0 || !!filters.after || !!filters.before || !!filters.owner || !!filters.folder
  const typeLabel =
    filters.types.length === 0 ? 'Type' : filters.types.length === 1 ? SEARCH_TYPE_INFO[filters.types[0]!].label : `${SEARCH_TYPE_INFO[filters.types[0]!].label} +${filters.types.length - 1}`
  return (
    <div className="filters" role="group" aria-label="Filters">
      <FilterChip label={typeLabel} icon={filters.types.length === 1 ? SEARCH_TYPE_INFO[filters.types[0]!].icon : 'file'} on={filters.types.length > 0} panelLabel="File type">
        {() => <TypePanel value={filters.types} onChange={(types) => set({ types })} />}
      </FilterChip>
      <FilterChip label={filters.after || filters.before ? dateLabel(filters.after, filters.before) : 'Modified'} icon="clock" on={!!(filters.after || filters.before)} panelLabel="Modified">
        {(close) => (
          <DatePanel
            after={filters.after}
            before={filters.before}
            onChange={(after, before) => {
              set({ after, before })
              close()
            }}
          />
        )}
      </FilterChip>
      <FilterChip label={filters.owner === 'me' ? 'Owner: me' : filters.owner ? 'Owner: someone' : 'Owner'} icon="user" on={!!filters.owner} panelLabel="Owner">
        {(close) => (
          <Choices
            name="owner"
            value={filters.owner ?? ''}
            options={[
              { value: '', label: 'Anyone' },
              { value: 'me', label: 'Created by me' },
            ]}
            onChange={(v) => {
              set({ owner: v || null })
              close()
            }}
          />
        )}
      </FilterChip>
      {(filters.folder || folderOffer) && (
        <FilterChip label={filters.folder ? `In ${folderName}` : 'Everywhere'} icon={filters.folder ? 'folder' : 'drive'} on={!!filters.folder} panelLabel="Location">
          {(close) => (
            <Choices
              name="location"
              value={filters.folder ?? ''}
              options={[
                { value: '', label: 'Everywhere' },
                ...(filters.folder ? [{ value: filters.folder, label: `In ${folderName}` }] : folderOffer ? [{ value: folderOffer.id, label: `In ${folderOffer.name}` }] : []),
              ]}
              onChange={(v) => {
                set({ folder: v || null })
                close()
              }}
            />
          )}
        </FilterChip>
      )}
      {any && (
        <button type="button" className="link-btn filters-clear" onClick={() => onChange({ types: [], after: null, before: null, owner: null, folder: null })}>
          Clear filters
        </button>
      )}
    </div>
  )
}

/** A chip that opens a panel below it; Esc or a click outside closes it and focus returns to the chip. */
function FilterChip({ label, icon, on, panelLabel, children }: { label: string; icon: string; on: boolean; panelLabel: string; children: (close: () => void) => ReactNode }) {
  const [open, setOpen] = useState(false)
  const wrap = useRef<HTMLDivElement>(null)
  const btn = useRef<HTMLButtonElement>(null)
  const panelId = useId()
  const close = () => {
    setOpen(false)
    btn.current?.focus()
  }
  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => {
      if (!wrap.current?.contains(e.target as Node)) setOpen(false)
    }
    window.addEventListener('mousedown', onDown, true)
    return () => window.removeEventListener('mousedown', onDown, true)
  }, [open])
  return (
    <div
      className="filter"
      ref={wrap}
      onKeyDown={(e) => {
        if (e.key === 'Escape' && open) {
          e.stopPropagation()
          close()
        }
      }}
    >
      <button ref={btn} type="button" className={`filter-chip ${on ? 'is-on' : ''}`} aria-expanded={open} aria-controls={open ? panelId : undefined} onClick={() => setOpen((o) => !o)}>
        <Icon name={icon} size={14} />
        <span>{label}</span>
        <Icon name="chevron-down" size={13} />
      </button>
      {open && (
        <div className="filter-panel" id={panelId} role="dialog" aria-label={panelLabel}>
          {children(close)}
        </div>
      )}
    </div>
  )
}

function TypePanel({ value, onChange }: { value: SearchType[]; onChange: (v: SearchType[]) => void }) {
  const toggle = (t: SearchType) => onChange(value.includes(t) ? value.filter((x) => x !== t) : [...value, t])
  return (
    <div className="filter-options">
      {SEARCH_TYPES.map((t, i) => (
        <label key={t} className="filter-option">
          <input type="checkbox" checked={value.includes(t)} onChange={() => toggle(t)} autoFocus={i === 0} />
          <Icon name={SEARCH_TYPE_INFO[t].icon} size={15} />
          <span>{SEARCH_TYPE_INFO[t].label}</span>
        </label>
      ))}
      {value.length > 0 && (
        <button type="button" className="link-btn filter-reset" onClick={() => onChange([])}>
          Any type
        </button>
      )}
    </div>
  )
}

function Choices({ name, value, options, onChange }: { name: string; value: string; options: { value: string; label: string }[]; onChange: (v: string) => void }) {
  return (
    <div className="filter-options" role="radiogroup">
      {options.map((o) => (
        <label key={o.value} className="filter-option">
          <input type="radio" name={name} checked={o.value === value} onChange={() => onChange(o.value)} autoFocus={o.value === value} />
          <span>{o.label}</span>
        </label>
      ))}
    </div>
  )
}

/** Presets, or a custom range: the "to" day is included (the URL's `before` is the day after). */
function DatePanel({ after, before, onChange }: { after: string | null; before: string | null; onChange: (after: string | null, before: string | null) => void }) {
  const current = presetOf(after, before)
  const [custom, setCustom] = useState(current === 'custom')
  const [from, setFrom] = useState(after ?? '')
  const [to, setTo] = useState(before ? addDays(before, -1) : '')
  const bad = !!from && !!to && to < from
  return (
    <div className="filter-options" role="radiogroup">
      {(['any', 'today', '7d', '30d', 'year'] as const).map((p) => (
        <label key={p} className="filter-option">
          <input
            type="radio"
            name="modified"
            checked={!custom && current === p}
            autoFocus={!custom && current === p}
            onChange={() => {
              const r = presetRange(p)
              onChange(r.after, r.before)
            }}
          />
          <span>{DATE_PRESET_LABEL[p]}</span>
        </label>
      ))}
      <label className="filter-option">
        <input type="radio" name="modified" checked={custom} onChange={() => setCustom(true)} autoFocus={custom} />
        <span>{DATE_PRESET_LABEL.custom}</span>
      </label>
      {custom && (
        <form
          className="filter-range"
          onSubmit={(e) => {
            e.preventDefault()
            if (!bad && (from || to)) onChange(from || null, to ? addDays(to, 1) : null)
          }}
        >
          <label>
            From
            <input type="date" className="input" value={from} max={to || undefined} onChange={(e) => setFrom(e.target.value)} />
          </label>
          <label>
            To
            <input type="date" className="input" value={to} min={from || undefined} onChange={(e) => setTo(e.target.value)} />
          </label>
          {bad && <p className="form-error">The end is before the start.</p>}
          <Button size="s" variant="primary" type="submit" disabled={bad || (!from && !to)}>
            Apply
          </Button>
        </form>
      )}
    </div>
  )
}

