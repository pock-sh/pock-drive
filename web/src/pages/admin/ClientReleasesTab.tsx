import { useQuery } from '@tanstack/react-query'
import { api } from '../../api/client'
import { keys } from '../../api/queries'
import type { ClientRelease } from '../../api/types'
import { Badge, EmptyState, ErrorState, Spinner } from '../../components/ui'
import { formatBytes, formatDateTime } from '../../lib/format'

/**
 * Admin → Client releases: what each channel of the desktop drive app serves
 * and every release published, newest first. Read only: releases are signed
 * and published by the release pipeline (docs/api.md, Client releases).
 */
export function ClientReleasesTab() {
  const releases = useQuery({ queryKey: keys.clientReleases, queryFn: ({ signal }) => api.clientReleases(signal) })

  return (
    <section className="panel">
      <p className="section-lede">
        Releases of the desktop drive app. The release pipeline signs each one and publishes it to a channel; the app checks the signature before it installs
        anything. Stable is what the download link and most computers get; beta is for people trying the next version.
      </p>
      {releases.isPending ? (
        <Spinner label="Loading releases" />
      ) : releases.isError ? (
        <ErrorState error={releases.error} onRetry={() => void releases.refetch()} />
      ) : releases.data.items.length === 0 ? (
        <EmptyState icon="monitor" title="No releases yet">
          Releases appear here once the release pipeline publishes one.
        </EmptyState>
      ) : (
        <>
          <ul className="release-channels" aria-label="Channels">
            {releases.data.channels.map((c) => {
              const cur = releases.data.items.find((r) => r.channel === c && r.current)
              return (
                <li key={c}>
                  <strong>{channelLabel(c)}</strong> {cur ? <span>{cur.version}</span> : <span className="muted">nothing published</span>}
                </li>
              )
            })}
          </ul>
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Version</th>
                  <th>Channel</th>
                  <th>Files</th>
                  <th>Published</th>
                  <th>By</th>
                </tr>
              </thead>
              <tbody>
                {releases.data.items.map((r) => (
                  <ReleaseRow key={r.id} r={r} />
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </section>
  )
}

function ReleaseRow({ r }: { r: ClientRelease }) {
  return (
    <tr>
      <td>
        <strong>{r.version}</strong> {r.current && <Badge tone="accent">Current</Badge>} {r.rollback && <Badge tone="warn">Rollback</Badge>}
        {r.min_supported && <div className="muted">Requires {r.min_supported} or later to mount</div>}
      </td>
      <td>{channelLabel(r.channel)}</td>
      <td>
        {r.artifacts.map((a) => (
          <div key={`${a.platform}/${a.role}`} title={`SHA-256 ${a.sha256}`}>
            {a.platform} {a.role === 'installer' ? 'installer' : 'update'} <span className="muted">· {a.file} · {formatBytes(a.size)}</span>
          </div>
        ))}
      </td>
      <td title={`Signed with ${r.key_id}`}>{formatDateTime(r.published_at)}</td>
      <td>{r.created_by?.name ?? 'Unknown'}</td>
    </tr>
  )
}

function channelLabel(c: string): string {
  return c === 'stable' ? 'Stable' : c === 'beta' ? 'Beta' : c
}
