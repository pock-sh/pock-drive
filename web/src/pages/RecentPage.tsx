import { useState, type ReactNode } from 'react'
import { Link, useSearchParams } from 'react-router'
import { NodeBrowser } from '../components/NodeBrowser'
import { EmptyState } from '../components/ui'
import { formatCount } from '../lib/format'
import { useVisitActions, useVisits } from '../lib/visits'
import '../styles/pins.css'

/** Recent: "Recently opened" (the person's own, private history; the same words as the search box) and "Changed in the drive" (everyone's changes). */
export function RecentPage({ changed }: { changed: (header: ReactNode) => ReactNode }) {
  const [search] = useSearchParams()
  const visits = useVisits('all', 100)
  // A server without the history: just the changes, as before.
  if (visits.data === null) return <>{changed(null)}</>
  const view = search.get('view') === 'changed' ? 'changed' : 'opened'
  const tabs = <RecentTabs view={view} />
  if (view === 'changed') return <>{changed(tabs)}</>
  return <OpenedByMe tabs={tabs} />
}

function RecentTabs({ view }: { view: 'opened' | 'changed' }) {
  return (
    <nav className="tabs recent-tabs" aria-label="Recent">
      <Link to="?view=opened" replace className={`tab ${view === 'opened' ? 'is-on' : ''}`} aria-current={view === 'opened' ? 'page' : undefined}>
        Recently opened
      </Link>
      <Link to="?view=changed" replace className={`tab ${view === 'changed' ? 'is-on' : ''}`} aria-current={view === 'changed' ? 'page' : undefined}>
        Changed in the drive
      </Link>
    </nav>
  )
}

function OpenedByMe({ tabs }: { tabs: ReactNode }) {
  const visits = useVisits('all', 100)
  const { remove, clear, setPaused } = useVisitActions()
  const items = visits.data?.items ?? []
  const paused = !!visits.data?.paused
  return (
    <NodeBrowser
      key="opened"
      mode="collection"
      nodes={items}
      loading={visits.isPending}
      error={visits.isError ? visits.error : null}
      onRetry={() => void visits.refetch()}
      columns={['modified', 'size']}
      title="Recent"
      meta={visits.data ? <span>{`${formatCount(items.length)} ${items.length === 1 ? 'item' : 'items'}`}</span> : undefined}
      label="Folders and files you opened"
      rowItems={(list) => [{ label: list.length > 1 ? `Remove ${list.length} from Recently opened` : 'Remove from Recently opened', icon: 'x', onSelect: () => void remove(list) }]}
      listHeader={
        <>
          {tabs}
          <p className="recent-privacy">
            {paused ? 'Paused: the drive isn’t remembering what you open. ' : 'Only you can see this list. '}
            <button type="button" className="link-btn" onClick={() => void setPaused(!paused)}>
              {paused ? 'Resume' : 'Pause'}
            </button>
            {items.length > 0 && <ClearHistory onClear={() => void clear()} />}
          </p>
        </>
      }
      empty={
        <EmptyState icon="clock" title={paused ? 'Paused' : 'Nothing opened yet'}>
          {paused ? 'Resume to have the drive remember the folders and files you open.' : 'Folders you go to and files you preview show up here, newest first. Only you can see them.'}
        </EmptyState>
      }
    />
  )
}

/** Clearing can't be undone, so it asks once, in place. */
function ClearHistory({ onClear }: { onClear: () => void }) {
  const [asking, setAsking] = useState(false)
  if (!asking) {
    return (
      <>
        {' · '}
        <button type="button" className="link-btn" onClick={() => setAsking(true)}>
          Clear history…
        </button>
      </>
    )
  }
  return (
    <>
      {' · Clear everything you opened? It can’t be undone. '}
      <button
        type="button"
        className="link-btn"
        onClick={() => {
          setAsking(false)
          onClear()
        }}
      >
        Clear
      </button>
      <button type="button" className="link-btn" onClick={() => setAsking(false)}>
        Keep
      </button>
    </>
  )
}
