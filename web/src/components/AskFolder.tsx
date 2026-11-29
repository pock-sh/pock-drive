import { useId, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { api } from '../api/client'
import { keys } from '../api/queries'
import type { DriveNode, Passage } from '../api/types'
import { folderOfPath, passageHref } from '../lib/discover'
import { citeLabel } from '../lib/format'
import { Icon } from './Icon'
import { Button, ErrorState, Spinner, TextInput } from './ui'

/**
 * "Ask this folder": the passages under a folder that best answer a
 * question, each with its file, page and a link that opens the file there.
 * It retrieves; it doesn't write an answer (that's for the person, or their
 * own model through MCP).
 */
export function AskFolder({ folder }: { folder: DriveNode }) {
  const [open, setOpen] = useState(false)
  const [draft, setDraft] = useState('')
  const [asked, setAsked] = useState('')
  const inputId = useId()
  const q = useQuery({
    queryKey: keys.passages(folder.id, asked),
    queryFn: ({ signal }) => api.passages(folder.id, asked, 8, signal),
    enabled: asked.length > 0,
    staleTime: 60_000,
  })
  const where = folder.parent_id ? folder.name : 'the drive'

  if (!open) {
    return (
      <button type="button" className="ask-open" onClick={() => setOpen(true)}>
        <Icon name="search" size={15} />
        <span>Ask {folder.parent_id ? 'this folder' : 'the drive'}</span>
        <span className="ask-open-hint">Find the passages that answer a question</span>
      </button>
    )
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    setAsked(draft.trim())
  }
  const passages = q.data?.passages ?? []
  return (
    <section className="ask" aria-label={`Ask ${where}`}>
      <form className="ask-form" onSubmit={submit} role="search">
        <label htmlFor={inputId} className="ask-label">
          Ask {where}
        </label>
        <div className="ask-row">
          <TextInput
            id={inputId}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            placeholder="e.g. What width do the fire stairs need?"
            autoFocus
            enterKeyHint="search"
          />
          <Button type="submit" size="s" variant="primary" disabled={!draft.trim()} busy={q.isFetching}>
            Ask
          </Button>
        </div>
      </form>
      {asked && q.isPending && <Spinner size={14} label="Looking through the files" />}
      {q.isError && <ErrorState error={q.error} onRetry={() => void q.refetch()} />}
      {q.data && !q.data.semantic && (
        <p className="ask-note" role="note">
          Matched by keywords only: meaning-based search is unavailable right now.
        </p>
      )}
      {q.data && passages.length === 0 && <p className="ask-note">Nothing in here answers that. Files that were just added can take a minute to be readable.</p>}
      {passages.length > 0 && (
        <ol className="passages">
          {passages.map((p, i) => (
            <PassageRow key={`${p.node_id}-${i}`} p={p} />
          ))}
        </ol>
      )}
    </section>
  )
}

function PassageRow({ p }: { p: Passage }) {
  // A character or paragraph offset tells a reader nothing: plain text and
  // documents cite no position.
  const at = p.page ? `p. ${p.page}` : citeLabel(p.locator)
  return (
    <li className="passage">
      <Link className="passage-cite" to={passageHref(p)} title={`Open ${p.name}${p.page ? ` at page ${p.page}` : ''}`}>
        <span className="passage-name">{p.name}</span>
        {at && <span className="locator">{at}</span>}
      </Link>
      <p className="passage-text">{p.text}</p>
      <span className="passage-where">{folderOfPath(p.path)}</span>
    </li>
  )
}
