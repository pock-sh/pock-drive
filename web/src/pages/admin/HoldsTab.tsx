import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { govApi, govKeys, type Hold } from '../../api/governance'
import { FolderPolicyDialog, PlaceHoldDialog, ReleaseHoldDialog, UsageBar } from '../../components/FolderPolicy'
import { FolderPicker } from '../../components/FolderPicker'
import { Badge, Button, EmptyState, ErrorState, Segmented, Spinner } from '../../components/ui'
import { formatDateTime, formatRelative } from '../../lib/format'
import { holdsOver, retentionLabel } from '../../lib/governance'
import { usePref } from '../../lib/theme'

type Folder = { id: string; name: string }

/** Admin → Holds & retention: legal holds, and every folder with a retention period or quota. */
export function HoldsTab() {
  const [show, setShow] = usePref<'active' | 'all'>('admin-holds', 'active', ['active', 'all'])
  const holds = useQuery({ queryKey: govKeys.holds(show === 'active'), queryFn: ({ signal }) => govApi.holds(show === 'active', signal) })
  const policies = useQuery({ queryKey: govKeys.policies, queryFn: ({ signal }) => govApi.policies(signal) })
  const [picking, setPicking] = useState<'hold' | 'policy' | null>(null)
  const [holdFor, setHoldFor] = useState<Folder | null>(null)
  const [policyFor, setPolicyFor] = useState<Folder | null>(null)
  const [releasing, setReleasing] = useState<Hold | null>(null)
  const list = holds.data?.items ?? []
  const pols = policies.data?.items ?? []

  return (
    <section className="panel">
      <p className="section-lede">
        A legal hold stops anything in a folder from being trashed, deleted forever or moved out, for disputes and investigations. Retention keeps content for a set time
        before it can be deleted forever; a quota caps what a folder can hold.
      </p>
      <div className="panel-bar">
        <Segmented
          label="Which holds"
          value={show}
          onChange={setShow}
          options={[
            { value: 'active', label: 'Active' },
            { value: 'all', label: 'All, with released' },
          ]}
        />
        <span className="panel-bar-gap" />
        <Button variant="primary" icon="lock" onClick={() => setPicking('hold')}>
          Place a hold…
        </Button>
      </div>
      {holds.isPending ? (
        <Spinner label="Loading holds" />
      ) : holds.isError ? (
        <ErrorState error={holds.error} onRetry={() => void holds.refetch()} />
      ) : list.length === 0 ? (
        <EmptyState icon="lock" title={show === 'active' ? 'No active holds' : 'No holds yet'}>
          Place one on a folder when its contents must be kept as they are.
        </EmptyState>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>Folder</th>
                <th>Reason</th>
                <th>Placed</th>
                <th>Status</th>
                <th className="table-act">
                  <span className="sr-only">Actions</span>
                </th>
              </tr>
            </thead>
            <tbody>
              {list.map((h) => (
                <tr key={h.id} className={h.released_at ? 'is-dead' : undefined}>
                  <td>
                    <FolderCell folder={h.node} />
                  </td>
                  <td className="gov-reason">{h.reason}</td>
                  <td title={formatDateTime(h.created_at)}>
                    {formatRelative(h.created_at)}
                    {h.created_by && <span className="info-sub"> by {h.created_by.name}</span>}
                  </td>
                  <td>
                    {h.released_at ? (
                      <span title={h.release_reason ?? undefined}>
                        Released {formatRelative(h.released_at)}
                        {h.released_by ? ` by ${h.released_by.name}` : ''}
                        {h.release_reason && <span className="info-sub gov-reason">“{h.release_reason}”</span>}
                      </span>
                    ) : (
                      <Badge tone="warn" icon="lock">
                        On hold
                      </Badge>
                    )}
                  </td>
                  <td className="table-act">
                    {!h.released_at && (
                      <Button size="s" variant="danger-ghost" onClick={() => setReleasing(h)}>
                        Release
                      </Button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <div className="panel-section">
        <div className="panel-bar">
          <div>
            <h2 className="section-h">Retention and quotas</h2>
            <p className="section-lede">Folders with a retention period or a quota. Nested ones all apply: the longest retention, and every quota above.</p>
          </div>
          <span className="panel-bar-gap" />
          <Button icon="plus" onClick={() => setPicking('policy')}>
            Set on a folder…
          </Button>
        </div>
        {policies.isPending ? (
          <Spinner label="Loading folder policies" />
        ) : policies.isError ? (
          <ErrorState error={policies.error} onRetry={() => void policies.refetch()} />
        ) : pols.length === 0 ? (
          <p className="muted">No folder has a retention period or quota yet.</p>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Folder</th>
                  <th>Retention</th>
                  <th>Quota</th>
                  <th>Holds</th>
                  <th>Changed</th>
                  <th className="table-act">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {pols.map((p) => (
                  <tr key={p.node.id}>
                    <td>
                      <FolderCell folder={p.node} />
                    </td>
                    <td>{retentionLabel(p.retention_days, p.effective_retention_days)}</td>
                    <td className="gov-usage-td">
                      <UsageBar used={p.used_bytes} quota={p.quota_bytes} compact />
                    </td>
                    <td>{holdsOver(p.node, p.holds, list) ? <Badge tone="warn" icon="lock">{holdsOver(p.node, p.holds, list)}</Badge> : <span className="muted">—</span>}</td>
                    <td title={formatDateTime(p.updated_at)}>
                      {formatRelative(p.updated_at)}
                      {p.updated_by && <span className="info-sub"> by {p.updated_by.name}</span>}
                    </td>
                    <td className="table-act">
                      <Button size="s" variant="ghost" onClick={() => setPolicyFor(p.node)}>
                        Edit
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {picking && (
        <FolderPicker
          title={picking === 'hold' ? 'Choose a folder to hold' : 'Choose a folder'}
          confirmLabel={picking === 'hold' ? 'Hold this folder' : 'Use this folder'}
          requireUpload={false}
          onClose={() => setPicking(null)}
          onPick={(f) => {
            if (picking === 'hold') setHoldFor(f)
            else setPolicyFor(f)
            setPicking(null)
          }}
        />
      )}
      {holdFor && <PlaceHoldDialog folder={holdFor} onClose={() => setHoldFor(null)} />}
      {policyFor && <FolderPolicyDialog folder={policyFor} onClose={() => setPolicyFor(null)} />}
      {releasing && <ReleaseHoldDialog hold={releasing} onClose={() => setReleasing(null)} />}
    </section>
  )
}

function FolderCell({ folder }: { folder: { id: string; name: string; path: string } }) {
  return (
    <span className="gov-folder">
      <Link to={`/f/${folder.id}`} className="gov-folder-name">
        {folder.name || 'Drive'}
      </Link>
      {folder.path && folder.path !== `/${folder.name}` && <span className="info-sub">{folder.path}</span>}
    </span>
  )
}
