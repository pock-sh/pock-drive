import { useState } from 'react'
import { useQueries } from '@tanstack/react-query'
import { Link } from 'react-router'
import { api, isApiError } from '../../api/client'
import { keys } from '../../api/queries'
import { derivativeUrl } from '../../api/governance'
import { FileIcon } from '../../components/FileIcon'
import { Badge } from '../../components/ui'
import { plainLabel, type ProjectReference } from './model'

// The files a project refers to. Names come from the project file, never from
// the drive, so a file the person can't read isn't named beyond what the
// project row says; each drive file is looked up as the person (at most PAGE
// at a time) and shown as unavailable when the drive says no.

export const PAGE = 24

const WHERE: Record<ProjectReference['storage'], string> = { drive: 'Drive', s3: 'S3', https: 'Web' }

type RefStatus = 'ok' | 'missing' | 'locked' | 'failed' | 'checking' | 'elsewhere'

/**
 * What the page can honestly say about a reference. The drive answers 404 both
 * for an id that matches nothing and for a file in a folder the person can't
 * see (even an admin, in a restricted folder), so those read the same: "not in
 * the drive, or not shared with you". A file the drive shows but won't open is
 * "you can't open this file".
 */
export function referenceStatus(drive: boolean, q: { isError: boolean; error: unknown; isPending: boolean; data?: { node: { can: { read: boolean } } } }): RefStatus {
  if (!drive) return 'elsewhere'
  if (q.isError) return isApiError(q.error) && (q.error.status === 404 || q.error.status === 403) ? 'missing' : 'failed'
  if (q.data) return q.data.node.can.read ? 'ok' : 'locked'
  return 'checking'
}

export function References({ items, total, scoped, onShowAll }: { items: ProjectReference[]; total: number; scoped: string | null; onShowAll: () => void }) {
  const [shown, setShown] = useState(PAGE)
  const visible = items.slice(0, shown)
  const lookups = useQueries({
    queries: visible.map((r) => ({
      queryKey: keys.node(r.nodeId ?? ''),
      queryFn: () => api.node(r.nodeId!),
      enabled: r.storage === 'drive' && !!r.nodeId,
      retry: false,
      staleTime: 60_000,
    })),
  })
  return (
    <section className="project-section" aria-labelledby="project-refs-h">
      <div className="project-section-head">
        <h3 id="project-refs-h">
          References{scoped && <span className="project-muted"> · {scoped}</span>}
        </h3>
        {scoped && items.length < total && (
          <button type="button" className="project-clear" onClick={onShowAll}>
            Show all {total}
          </button>
        )}
      </div>
      {visible.length === 0 ? (
        <p className="project-empty">{total === 0 ? 'This project refers to no files yet.' : `Nothing here is about ${scoped}.`}</p>
      ) : (
        <ul className="project-refs">
          {visible.map((r, i) => {
            const q = lookups[i]!
            const drive = r.storage === 'drive' && !!r.nodeId
            const status = referenceStatus(drive, q)
            const ok = status === 'ok'
            return (
              <li key={r.key} className={status === 'missing' || status === 'locked' ? 'is-unavailable' : ''}>
                <span className="project-ref-thumb" aria-hidden="true">
                  {ok && q.data!.node.thumbnail ? <img src={derivativeUrl(r.nodeId!, 'thumbnail', r.versionId)} alt="" loading="lazy" /> : <FileIcon name={r.name} kind="file" mime="" size={18} />}
                </span>
                <span className="project-ref-text">
                  {ok ? (
                    <Link to={`/n/${encodeURIComponent(r.nodeId!)}`}>{r.name}</Link>
                  ) : (
                    <span>{r.name}</span>
                  )}
                  <span className="project-muted">{plainLabel(r.role)}</span>
                </span>
                <span className="project-ref-where">
                  {status === 'missing' ? (
                    // The drive answers the same for a file that isn't there and one the person may not see: so does this.
                    <Badge icon="link-broken" title="The drive has no file with this id that you can open. It may have been deleted, or not shared with you.">
                      Not in the drive, or not shared with you
                    </Badge>
                  ) : status === 'locked' ? (
                    <Badge icon="lock">You can’t open this file</Badge>
                  ) : status === 'failed' ? (
                    <Badge tone="warn">Couldn’t check</Badge>
                  ) : status === 'checking' ? (
                    <span className="project-muted">Checking…</span>
                  ) : (
                    <Badge>{WHERE[r.storage]}</Badge>
                  )}
                </span>
              </li>
            )
          })}
        </ul>
      )}
      {items.length > shown && (
        <button type="button" className="project-clear" onClick={() => setShown((n) => n + PAGE)}>
          Show {Math.min(PAGE, items.length - shown)} more of {items.length - shown}
        </button>
      )}
    </section>
  )
}
