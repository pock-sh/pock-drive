import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { derivativeUrl } from '../../api/governance'
import { Icon } from '../../components/Icon'
import { toast } from '../../components/Toast'
import { Badge, Button } from '../../components/ui'
import { openFileQuery } from '../../lib/discover'
import { formatCount, formatDateTime, formatRelative } from '../../lib/format'
import { ViewerProblem } from '../ViewerProblem'
import type { ViewerProps } from '../types'
import { byAttention, plainLabel, READS_MAJOR, READS_MINOR, schemaLevel, STATE_LABEL, type ProjectDeliverable, type ProjectFloor, type ProjectPage } from './model'
import { OverviewModel } from './OverviewModel'
import { References } from './References'
import { loadProject, projectProblem, retryDelay, retryProject } from './query'
import { projectState, type ProjectViewState } from './state'
import './project.css'

// The project page: a project database (OPRJ) shown as the project it
// describes. Read-only. Everything comes from the file through the databases
// API and from drive files it names, each read as the signed-in person.

const DATABASE_VIEWER = 'drive.database'

export default function ProjectViewer(props: ViewerProps) {
  // The host draws the "view as" switch above the page, where the Database view has it too.
  const { node, signature, onChoose, alternatives } = props
  if (!node) return null
  const level = signature ? schemaLevel(signature.user_version) : null
  const canTable = alternatives.some((a) => a.id === DATABASE_VIEWER)
  const tableButton = canTable && onChoose ? (
    <Button size="s" icon="sheet" onClick={() => onChoose(DATABASE_VIEWER)}>
      Open as a database
    </Button>
  ) : null
  if (level && level.major !== READS_MAJOR) {
    return (
      <div className="project-page">
        <ViewerProblem title={`This project file is format ${level.label}`} actions={tableButton}>
          This page reads format {READS_MAJOR} project files. Its tables are still readable as a database.
        </ViewerProblem>
      </div>
    )
  }
  return <ProjectPageView {...props} newerMinor={level && level.minor > READS_MINOR ? level.label : null} tableButton={tableButton} />
}

function ProjectPageView({ node: n, fragment, onUnsupported, newerMinor, tableButton }: ViewerProps & { newerMinor: string | null; tableButton: ReactNode }) {
  const node = n!
  const version = node.current_version?.id
  const q = useQuery({
    queryKey: ['project-page', node.id, version ?? ''],
    queryFn: ({ signal }) => loadProject(node.id, version, signal),
    staleTime: Infinity,
    retry: retryProject,
    retryDelay,
    // A new version (a commit) refreshes the page without blanking it or losing the selection.
    placeholderData: keepPreviousData,
  })
  const problem = q.isError && !q.data ? projectProblem(q.error) : null
  const unsupported = problem?.unsupported ? problem.message : null
  useEffect(() => {
    if (unsupported) onUnsupported(unsupported)
  }, [unsupported, onUnsupported])

  // "Updated just now" when the file moves on while the page is open.
  const firstVersion = useRef(version)
  const [updatedAt, setUpdatedAt] = useState<number | null>(null)
  useEffect(() => {
    if (version === firstVersion.current) return
    firstVersion.current = version
    setUpdatedAt(Date.now())
    const t = setTimeout(() => setUpdatedAt(null), 10_000)
    return () => clearTimeout(t)
  }, [version])

  const [sel, setSel] = useState<ProjectViewState>(() => projectState.parse(fragment))

  if (problem && !problem.unsupported) {
    return (
      <div className="project-page">
        <ViewerProblem
          title="The project didn’t load"
          tone="warn"
          actions={
            <>
              <Button size="s" icon="refresh" onClick={() => void q.refetch()}>
                Try again
              </Button>
              {tableButton}
            </>
          }
        >
          {problem.message}
        </ViewerProblem>
      </div>
    )
  }
  if (!q.data) {
    return (
      <div className="project-page" aria-busy="true">
        <header className="project-head">
          <div className="project-title">
            <h2 className="project-name">{node.name.replace(/\.[^.]+$/, '')}</h2>
            <div className="skeleton project-skel-line" />
          </div>
        </header>
        <div className="project-stats" aria-hidden="true">
          {[0, 1, 2, 3].map((i) => (
            <div key={i} className="skeleton project-skel-stat" />
          ))}
        </div>
        <div className="skeleton project-skel-block" role="status" aria-label="Loading the project" />
      </div>
    )
  }
  return <ProjectBody page={q.data} node={node} sel={sel} setSel={setSel} newerMinor={newerMinor} updated={updatedAt !== null} refreshing={q.isFetching} />
}

function ProjectBody({
  page,
  node,
  sel,
  setSel,
  newerMinor,
  updated,
  refreshing,
}: {
  page: ProjectPage
  node: NonNullable<ViewerProps['node']>
  sel: ProjectViewState
  setSel: (s: ProjectViewState) => void
  newerMinor: string | null
  updated: boolean
  refreshing: boolean
}) {
  // Heading ids unique per page (two project viewers, or one in a dialog over another, can be on screen).
  const hid = useId()
  // A selection the file no longer has is dropped.
  const space =sel.space ? page.spaces.find((s) => s.id === sel.space) ?? null : null
  const floor = sel.floor ? page.floors.find((f) => f.id === sel.floor) ?? null : space ? page.floors.find((f) => space.floors.includes(f.id)) ?? null : null
  const floorSpaces = useMemo(() => (floor ? page.spaces.filter((s) => s.floors.includes(floor.id)) : []), [floor, page.spaces])
  const spaceIds = new Set(space ? [space.id] : floorSpaces.map((s) => s.id))
  const inSelection = (floors: string[], spaces: string[]) =>
    !floor && !space ? true : space ? spaces.includes(space.id) || (spaces.length === 0 && floors.some((f) => space.floors.includes(f))) : floors.includes(floor!.id) || spaces.some((s) => spaceIds.has(s))
  const deliverables = page.deliverables.filter((d) => (!floor && !space) || (d.spaceId !== null && spaceIds.has(d.spaceId))).sort(byAttention)
  const references = page.references.filter((r) => inSelection(r.floors, r.spaces))
  const ready = page.deliverables.filter((d) => d.state === 'ready').length
  const selectionName = space?.name ?? floor?.name ?? null

  const copyLink = () => {
    const frag = projectState.serialize({ floor: space ? null : floor?.id ?? null, space: space?.id ?? null })
    const href = node.parent_id ? `${location.origin}/f/${encodeURIComponent(node.parent_id)}${openFileQuery(node.id, frag || null)}` : `${location.origin}/n/${encodeURIComponent(node.id)}`
    void navigator.clipboard?.writeText(href).then(
      () => toast(selectionName ? `Link copied · opens at ${selectionName}` : 'Link copied'),
      () => toast('Couldn’t copy the link', { tone: 'danger' }),
    )
  }

  return (
    <div className="project-page">
      <header className="project-head">
        <div className="project-title">
          <h2 className="project-name">{page.name}</h2>
          {page.address.length > 0 && <p className="project-address">{page.address.join(', ')}</p>}
          <p className="project-facts">
            {page.revision !== null && <span>Revision {page.revision}</span>}
            {page.updatedAt && <span title={formatDateTime(page.updatedAt)}>Updated {formatRelative(page.updatedAt, undefined, { past: true })}</span>}
            {page.grade && <span>Grade {page.grade}</span>}
            {page.areaSqm !== null && <span>{formatCount(Math.round(page.areaSqm))} m²</span>}
            {updated && (
              <Badge tone="accent" icon="refresh">
                Updated just now
              </Badge>
            )}
            {refreshing && <span className="sr-only">Refreshing</span>}
          </p>
          {page.tags.length > 0 && (
            <ul className="project-tags" aria-label="Tags">
              {page.tags.map((t) => (
                <li key={t}>{t}</li>
              ))}
            </ul>
          )}
        </div>
        <div className="project-head-tools">
          <Button size="s" variant="ghost" icon="link" onClick={copyLink}>
            Copy link
          </Button>
          {page.folderId && page.folderId !== node.parent_id && (
            <Link className="btn btn-ghost btn-s" to={`/f/${encodeURIComponent(page.folderId)}`}>
              Project folder
            </Link>
          )}
        </div>
      </header>
      {newerMinor && (
        <p className="project-note" role="note">
          This project file is format {newerMinor}; this page shows what format {READS_MAJOR}.{READS_MINOR} has.
        </p>
      )}
      {page.description && <p className="project-description">{page.description}</p>}

      <dl className="project-stats">
        <Stat label="Floors" value={page.floors.length} />
        <Stat label="Spaces" value={page.spaces.length} />
        <Stat label="Deliverables" value={page.deliverables.length} note={page.deliverables.length ? `${ready} ready` : undefined} />
        <Stat label="References" value={page.references.length} />
      </dl>

      <div className="project-building">
        <section className="project-floors" aria-labelledby={`${hid}-floors`}>
          <h3 id={`${hid}-floors`}>Floors</h3>
          {page.floors.length === 0 ? (
            <p className="project-empty">No floors yet.</p>
          ) : (
            <FloorList floors={page.floors} selected={floor?.id ?? null} onSelect={(id) => setSel({ floor: id, space: null })} />
          )}
          {floor && (
            <div className="project-spaces">
              <h4>
                Spaces on {floor.name}
                {floor.band && (
                  <span className="project-band">
                    {' '}
                    · {floor.band.minY.toFixed(1)}–{floor.band.maxY.toFixed(1)} m
                  </span>
                )}
              </h4>
              {floorSpaces.length === 0 ? (
                <p className="project-empty">No spaces on this floor.</p>
              ) : (
                <ul className="project-chips">
                  {floorSpaces.map((s) => (
                    <li key={s.id}>
                      <button type="button" aria-pressed={space?.id === s.id} onClick={() => setSel({ floor: floor.id, space: space?.id === s.id ? null : s.id })}>
                        {s.name}
                        {s.nla !== null && <span className="project-muted"> · {formatCount(Math.round(s.nla))} m²</span>}
                      </button>
                    </li>
                  ))}
                </ul>
              )}
              <button type="button" className="project-clear" onClick={() => setSel({ floor: null, space: null })}>
                Whole building
              </button>
            </div>
          )}
        </section>
        <section className={`project-model-col ${page.model ? 'has-model' : ''}`} aria-labelledby={`${hid}-model`}>
          <h3 id={`${hid}-model`}>Overview model</h3>
          <div className={`project-model ${page.model ? '' : 'is-empty'}`}>
            <OverviewModel model={page.model} />
          </div>
        </section>
      </div>

      <Deliverables items={deliverables} total={page.deliverables.length} scoped={selectionName} />
      <References items={references} total={page.references.length} scoped={selectionName} onShowAll={() => setSel({ floor: null, space: null })} />

      <section className="project-section" aria-labelledby={`${hid}-changes`}>
        <h3 id={`${hid}-changes`}>Recent changes</h3>
        {page.changes.length === 0 ? (
          <p className="project-empty">No changes are recorded in this file{page.updatedAt ? `; it was last updated ${formatRelative(page.updatedAt, undefined, { past: true })}` : ''}.</p>
        ) : (
          <ol className="project-changes">
            {page.changes.map((c) => (
              <li key={c.revision}>
                <span className="project-rev">Rev {c.revision}</span>
                <span className="project-change-what">
                  {plainLabel(c.type)}
                  {c.collection && <span className="project-muted"> · {c.collection}</span>}
                </span>
                {c.at && (
                  <time className="project-muted" dateTime={c.at} title={formatDateTime(c.at)}>
                    {formatRelative(c.at, undefined, { past: true })}
                  </time>
                )}
              </li>
            ))}
          </ol>
        )}
      </section>
    </div>
  )
}

function Stat({ label, value, note }: { label: string; value: number; note?: string }) {
  return (
    <div className="project-stat">
      <dt>{label}</dt>
      <dd>
        {formatCount(value)}
        {note && <span className="project-muted"> · {note}</span>}
      </dd>
    </div>
  )
}

/** The building's floors, top first. ↑/↓ move between them, Home/End jump, Esc clears. */
function FloorList({ floors, selected, onSelect }: { floors: ProjectFloor[]; selected: string | null; onSelect: (id: string | null) => void }) {
  const list = useRef<HTMLUListElement>(null)
  const onKey = (e: KeyboardEvent<HTMLUListElement>) => {
    const buttons = [...(list.current?.querySelectorAll<HTMLButtonElement>('button[data-floor]') ?? [])]
    const at = buttons.indexOf(document.activeElement as HTMLButtonElement)
    let next = -1
    if (e.key === 'ArrowDown') next = Math.min(at + 1, buttons.length - 1)
    else if (e.key === 'ArrowUp') next = Math.max(at - 1, 0)
    else if (e.key === 'Home') next = 0
    else if (e.key === 'End') next = buttons.length - 1
    else if (e.key === 'Escape' && selected) {
      e.preventDefault()
      e.stopPropagation()
      onSelect(null)
      return
    } else return
    e.preventDefault()
    // Arrow keys move here, not to the next file in the preview.
    e.stopPropagation()
    const b = buttons[next]
    if (b) {
      b.focus()
      onSelect(b.dataset.floor ?? null)
    }
  }
  return (
    <ul className="project-floor-list" ref={list} onKeyDown={onKey} aria-label="Floors, top first">
      {floors.map((f) => (
        <li key={f.id}>
          <button type="button" data-floor={f.id} aria-pressed={selected === f.id} onClick={() => onSelect(selected === f.id ? null : f.id)}>
            <span className="project-floor-name">{f.name}</span>
            <span className="project-muted">
              {f.elevationM !== null ? `${f.elevationM.toFixed(1)} m` : f.band ? `${f.band.minY.toFixed(1)} m` : ''}
              {f.gfa !== null ? ` · ${formatCount(Math.round(f.gfa))} m²` : ''}
            </span>
          </button>
        </li>
      ))}
    </ul>
  )
}

function Deliverables({ items, total, scoped }: { items: ProjectDeliverable[]; total: number; scoped: string | null }) {
  const [kind, setKind] = useState<'all' | 'still' | 'tour'>('all')
  const shown = items.filter((d) => kind === 'all' || d.kind === kind)
  const hid = useId()
  return (
    <section className="project-section" aria-labelledby={hid}>
      <div className="project-section-head">
        <h3 id={hid}>
          Deliverables{scoped && <span className="project-muted"> · {scoped}</span>}
        </h3>
        {total > 0 && (
          <div className="segmented" role="group" aria-label="Show">
            {(['all', 'still', 'tour'] as const).map((k) => (
              <button key={k} type="button" className={kind === k ? 'is-on' : ''} aria-pressed={kind === k} onClick={() => setKind(k)}>
                {k === 'all' ? 'All' : k === 'still' ? 'Stills' : 'Tours'}
              </button>
            ))}
          </div>
        )}
      </div>
      {shown.length === 0 ? (
        <p className="project-empty">{total === 0 ? 'No deliverables yet.' : scoped ? `No deliverables for ${scoped}.` : 'None of this kind.'}</p>
      ) : (
        <ul className="project-cards">
          {shown.map((d) => (
            <DeliverableCard key={d.id} d={d} />
          ))}
        </ul>
      )}
    </section>
  )
}

function stateTone(s: ProjectDeliverable['state']): 'accent' | 'warn' | 'neutral' {
  return s === 'ready' ? 'accent' : s === 'retired' || s === 'unknown' ? 'neutral' : 'warn'
}

function DeliverableCard({ d }: { d: ProjectDeliverable }) {
  const latest = d.media[0]
  const review = latest?.reviews[latest.reviews.length - 1]
  const [noPicture, setNoPicture] = useState(false)
  const picture =
    latest && latest.storage === 'drive' && latest.nodeId && !noPicture ? (
      // A permission-checked derivative: a file the person can't read simply has no picture here.
      <img src={derivativeUrl(latest.nodeId, 'thumbnail', latest.versionId)} alt="" loading="lazy" onError={() => setNoPicture(true)} />
    ) : (
      <span className="project-card-none">
        <Icon name={d.kind === 'tour' ? 'play' : 'image'} size={22} strokeWidth={1.4} />
        <span>{latest ? (latest.storage === 'drive' ? 'No preview' : 'Kept outside the drive') : 'Nothing made yet'}</span>
      </span>
    )
  return (
    <li className="project-card">
      {latest && latest.storage === 'drive' && latest.nodeId ? (
        <Link className="project-card-picture" to={`/n/${encodeURIComponent(latest.nodeId)}`} aria-label={`Open the latest ${latest.role} of ${d.name}`}>
          {picture}
        </Link>
      ) : (
        <div className="project-card-picture">{picture}</div>
      )}
      <div className="project-card-body">
        <strong>{d.name}</strong>
        <span className="project-muted">
          {d.kind === 'other' ? 'Deliverable' : d.kind === 'still' ? 'Still' : 'Tour'}
          {d.purpose && ` · ${d.purpose === 'modelReview' ? 'model review' : d.purpose}`}
          {d.media.length > 0 && ` · ${d.media.length} ${d.media.length === 1 ? 'version' : 'versions'}`}
        </span>
        <span className="project-card-badges">
          <Badge tone={stateTone(d.state)}>{STATE_LABEL[d.state]}</Badge>
          {review && <Badge>{review.decision ? `${review.stage}: ${review.decision}` : `In ${review.stage}`}</Badge>}
        </span>
      </div>
    </li>
  )
}

