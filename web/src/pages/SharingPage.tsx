import { useQuery } from '@tanstack/react-query'
import { Link, useParams, useSearchParams } from 'react-router'
import { api } from '../api/client'
import { keys } from '../api/queries'
import { Icon } from '../components/Icon'
import { ShareActivityView } from '../components/ShareActivityView'
import { ErrorState, Spinner } from '../components/ui'

/** /sharing/:id — the share links on a folder or file, and who used them. */
export function SharingPage() {
  const { id = '' } = useParams()
  const [params, setParams] = useSearchParams()
  const linkId = params.get('link')
  const edit = params.get('edit') === '1' ? linkId : null
  const node = useQuery({ queryKey: keys.node(id), queryFn: () => api.node(id) })

  const set = (next: { link?: string | null; edit?: boolean }) => {
    const p = new URLSearchParams(params)
    if (next.link !== undefined) {
      if (next.link) p.set('link', next.link)
      else p.delete('link')
    }
    if (!next.edit) p.delete('edit')
    setParams(p, { replace: true })
  }

  if (node.isPending)
    return (
      <div className="page page-center">
        <Spinner size={22} label="Loading" />
      </div>
    )
  if (node.isError)
    return (
      <div className="page">
        <ErrorState error={node.error} onRetry={() => void node.refetch()} />
      </div>
    )
  const n = node.data.node
  const path = node.data.path
  const folderHref = n.kind === 'folder' ? `/f/${n.id}` : `/n/${n.id}`
  return (
    <div className="page sharing-page">
      <header className="titleblock">
        <div className="titleblock-text">
          <nav className="sharing-crumbs" aria-label="Location">
            {path.map((s, i) => (
              <span key={`${s.id}-${i}`}>
                {s.id ? <Link to={`/f/${s.id}`}>{s.name || 'Drive'}</Link> : <span>{s.name || 'Drive'}</span>}
                <Icon name="chevron-right" size={12} />
              </span>
            ))}
          </nav>
          <h1 className="titleblock-name">Sharing: {n.name}</h1>
          <div className="titleblock-meta">
            <span>Who opened its share links, from where, and what they looked at. Links on everything inside are included.</span>
          </div>
        </div>
        <Link className="btn btn-secondary btn-m" to={folderHref}>
          <Icon name={n.kind === 'folder' ? 'folder' : 'file'} size={17} />
          <span>Open {n.kind === 'folder' ? 'folder' : 'file'}</span>
        </Link>
      </header>
      {!n.can.share && !n.can.manage ? (
        <div className="panel">
          <ErrorState error={new Error('Only people who can share this can see its link activity.')} title="Not yours to see" />
        </div>
      ) : (
        <div className="panel">
          <ShareActivityView nodeId={n.id} linkId={linkId} onLink={(l) => set({ link: l })} editId={edit} onEditDone={() => set({ edit: false })} />
        </div>
      )}
    </div>
  )
}
