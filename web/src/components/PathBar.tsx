import { useContext, useEffect, useRef, useState, type FormEvent } from 'react'
import { Link, useNavigate } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { api, errorMessage, isApiError } from '../api/client'
import { keys } from '../api/queries'
import { MoveHoverContext } from '../lib/dragmove'
import { hasMod } from '../lib/keys'
import { driveUrl, joinPath, parsePathInput, type Crumb } from '../lib/paths'
import { Icon } from './Icon'
import { IconButton, Spinner } from './ui'

/**
 * Go to what the path bar was given. Folders open; files open their folder
 * with the file previewed. Returns an error to show inline, or null.
 */
export function useOpenPath() {
  const navigate = useNavigate()
  const qc = useQueryClient()
  return async (raw: string): Promise<string | null> => {
    const parsed = parsePathInput(raw)
    if (!parsed.ok) return parsed.error
    const { segments } = parsed.target
    const path = joinPath(segments)
    if (segments.length === 0) {
      navigate('/')
      return null
    }
    try {
      const node = await api.resolve({ path })
      // A folder: its path URL.
      if (node.kind === 'folder') {
        qc.setQueryData(keys.resolve(path), node)
        navigate(driveUrl(segments))
      } else navigate(`/n/${node.id}`)
      return null
    } catch (e) {
      if (isApiError(e) && e.status === 404) return 'Nothing is at that path, or you don’t have access to it.'
      return errorMessage(e)
    }
  }
}

/**
 * Breadcrumbs that turn into an editable path: click the bar's empty space,
 * the pencil, or press ⌘L / Ctrl+L. Every segment is a link and a move drop
 * target; the browser around it handles the drag.
 */
export function PathBar({ crumbs, editValue }: { crumbs: Crumb[]; editValue: string }) {
  const hover = useContext(MoveHoverContext)
  const [editing, setEditing] = useState(false)
  const [value, setValue] = useState(editValue)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const input = useRef<HTMLInputElement>(null)
  const openPath = useOpenPath()

  const start = () => {
    setValue(editValue)
    setError(null)
    setEditing(true)
  }
  const stop = () => {
    setEditing(false)
    setError(null)
    setBusy(false)
  }

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || !hasMod(e) || e.shiftKey || e.altKey || e.key.toLowerCase() !== 'l') return
      if (document.querySelector('dialog[open]')) return
      e.preventDefault()
      start()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  useEffect(() => {
    if (!editing) return
    input.current?.focus()
    input.current?.select()
  }, [editing])

  // Navigating elsewhere closes the editor.
  useEffect(() => stop(), [editValue])

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    if (value.trim() === editValue) return stop()
    setBusy(true)
    setError(null)
    const err = await openPath(value)
    setBusy(false)
    if (err) {
      setError(err)
      input.current?.focus()
    } else setEditing(false)
  }

  if (editing) {
    return (
      <form className="crumbs crumbs-edit" onSubmit={(e) => void submit(e)} role="search" aria-label="Go to a path">
        <div className="crumbs-field">
          <Icon name="folder" size={15} />
          <input
            ref={input}
            className="crumbs-input"
            value={value}
            spellCheck={false}
            autoComplete="off"
            aria-label="Path"
            aria-invalid={!!error}
            aria-describedby={error ? 'crumbs-error' : undefined}
            placeholder="/Projects/…"
            onChange={(e) => {
              setValue(e.target.value)
              setError(null)
            }}
            onKeyDown={(e) => {
              e.stopPropagation()
              if (e.key === 'Escape') {
                e.preventDefault()
                stop()
              }
            }}
            onBlur={(e) => {
              // Leaving the field (not for its own buttons) cancels, unless there's an error to read.
              if (!busy && !error && !e.currentTarget.form?.contains(e.relatedTarget as Node | null)) stop()
            }}
          />
          {busy && <Spinner size={14} label="Opening" />}
          <IconButton icon="x" label="Cancel (Esc)" size={15} onClick={stop} />
        </div>
        {error && (
          <p className="crumbs-error" id="crumbs-error" role="alert">
            {error}
          </p>
        )}
      </form>
    )
  }

  return (
    <nav
      className="crumbs"
      aria-label="Breadcrumb"
      onClick={(e) => {
        // The bar's empty space edits the path; segments are links.
        if (!(e.target as HTMLElement).closest('a, button')) start()
      }}
      title="Click to type a path"
    >
      <ol>
        {crumbs.map((c, i) => {
          const dropId = c.driveId
          const state = dropId && hover?.id === dropId ? (hover.ok ? 'is-drop' : 'is-refused') : ''
          return (
            <li key={c.key}>
              {c.href ? (
                <Link
                  to={c.href}
                  data-drop-crumb={dropId}
                  data-drop-name={c.label}
                  className={state}
                  aria-current={c.current ? 'page' : undefined}
                  draggable={false}
                  title={c.label}
                >
                  <span>{c.label}</span>
                </Link>
              ) : (
                <span className="crumb-hidden" title="You don’t have access to this folder">
                  {c.label || '…'}
                </span>
              )}
              {i < crumbs.length - 1 && <Icon name="chevron-right" size={13} />}
            </li>
          )
        })}
      </ol>
      <IconButton className="crumbs-edit-btn" icon="pencil" label={`Type a path (${hasModLabel()}L)`} size={14} onClick={start} />
    </nav>
  )
}

function hasModLabel() {
  return typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent) ? '⌘' : 'Ctrl+'
}
