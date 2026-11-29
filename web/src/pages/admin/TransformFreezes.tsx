import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router'
import { useNode } from '../../api/queries'
import { tfApi, tfKeys, type Freeze, type FreezeState } from '../../api/transforms'
import type { PersonRef } from '../../api/types'
import { Dialog } from '../../components/Dialog'
import { DeleteFreezeDialog, FreezeBar, FreezeDialog, freezeCounts, retryError } from '../../components/FolderProtection'
import { toast } from '../../components/Toast'
import { Badge, Button, EmptyState, ErrorState, Spinner } from '../../components/ui'
import { formatDateTime, formatRelative, plural } from '../../lib/format'
import { useSession } from '../../lib/session'
import { LoadState } from './TransformsShared'

export { freezeCounts }

const STATE: Record<FreezeState, { label: string; tone: 'accent' | 'neutral' | 'danger' }> = {
  building: { label: 'Building', tone: 'accent' },
  ready: { label: 'Ready', tone: 'neutral' },
  failed: { label: 'Failed', tone: 'danger' },
}

export function FreezeStateBadge({ state }: { state: FreezeState }) {
  const s = STATE[state] ?? { label: state, tone: 'neutral' as const }
  return (
    <Badge tone={s.tone} icon={state === 'ready' ? 'check' : state === 'failed' ? 'alert' : 'refresh'}>
      {s.label}
    </Badge>
  )
}

/** Who froze it: "You", their name, or nothing for a removed account. */
function usePersonName(who: PersonRef | null) {
  const { me } = useSession()
  if (!who) return null
  return who.id === me.user.id ? 'You' : who.name || null
}

/** The folder's path as the API gives it; "…" stands for folders above it you can't open. */
function freezePath(f: Pick<Freeze, 'folder_path'>): string | null {
  return f.folder_path || null
}

/** Admin › Transforms › Freezes: frozen folders, how far each got, and what failed. Refreshes while any is building. */
export function TransformFreezes() {
  const [params, setParams] = useSearchParams()
  const [creating, setCreating] = useState(false)
  const freezes = useQuery({
    queryKey: tfKeys.freezes,
    queryFn: ({ signal }) => tfApi.freezes(undefined, signal),
    refetchInterval: (q) => (q.state.data?.items?.some((f) => f.state === 'building') ? 3000 : false),
    retry: false,
  })
  const openId = params.get('f')
  const folderParam = params.get('folder')
  const items = (freezes.data?.items ?? []).slice().sort((a, b) => b.created_at.localeCompare(a.created_at))
  const open = items.find((f) => f.id === openId) ?? (folderParam ? items.find((f) => f.folder_id === folderParam) : undefined)
  const go = (id: string | null) => setParams(id ? { f: id } : {})
  const building = items.filter((f) => f.state === 'building').length

  return (
    <section className="panel">
      <p className="section-lede">
        A frozen folder keeps its generated files exactly as they were when it was frozen, so links into it keep serving the same bytes. Seal a folder before
        freezing it so its own files can’t change either.
      </p>
      <div className="panel-bar">
        <span className="muted tf-live" role="status">
          {building > 0 && (
            <>
              <Spinner size={13} /> {plural(building, 'freeze')} building · refreshing
            </>
          )}
        </span>
        <span className="panel-bar-gap" />
        <Button variant="primary" icon="clock" onClick={() => setCreating(true)}>
          Freeze a folder…
        </Button>
      </div>
      <LoadState query={freezes} label="Loading freezes">
        {() =>
          items.length === 0 ? (
            <EmptyState icon="clock" title="No frozen folders">
              Freeze a folder to publish it: its generated files then stay as they are, whatever changes later.
            </EmptyState>
          ) : (
            <div className="table-wrap">
              <table className="table tf-table">
                <thead>
                  <tr>
                    <th>Folder</th>
                    <th>State</th>
                    <th>Files</th>
                    <th>Frozen by</th>
                    <th>When</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((f) => (
                    <FreezeRow key={f.id} freeze={f} onOpen={() => go(f.id)} />
                  ))}
                </tbody>
              </table>
            </div>
          )
        }
      </LoadState>
      {open && <FreezeDrawer freeze={open} onClose={() => go(null)} />}
      {creating && <FreezeDialog onClose={() => setCreating(false)} onCreated={(f) => go(f.id)} />}
    </section>
  )
}

function FreezeRow({ freeze: f, onOpen }: { freeze: Freeze; onOpen: () => void }) {
  const by = usePersonName(f.created_by)
  const path = freezePath(f)
  return (
    <tr className="tf-click" onClick={onOpen}>
      <td>
        <button type="button" className="tf-link tf-path" onClick={(e) => (e.stopPropagation(), onOpen())}>
          {path ?? 'A folder you can’t open'}
        </button>
      </td>
      <td>
        <FreezeStateBadge state={f.state} />
      </td>
      <td>
        <span className="tf-policy">{freezeCounts(f)}</span>
        {f.state === 'building' && f.captured && f.total > 0 && <FreezeBar freeze={f} />}
      </td>
      <td>{by ?? <span className="muted">—</span>}</td>
      <td title={formatDateTime(f.captured_at ?? f.created_at)}>{formatRelative(f.captured_at ?? f.created_at, undefined, { past: true })}</td>
    </tr>
  )
}

/** One freeze in a side sheet: counts, failures, and Delete / Try again. */
function FreezeDrawer({ freeze: listed, onClose }: { freeze: Freeze; onClose: () => void }) {
  const qc = useQueryClient()
  const { me } = useSession()
  const isAdmin = me.user.base_role === 'admin'
  const [deleting, setDeleting] = useState(false)
  const detail = useQuery({
    queryKey: tfKeys.freeze(listed.id),
    queryFn: ({ signal }) => tfApi.freeze(listed.id, signal),
    refetchInterval: (q) => ((q.state.data ?? listed).state === 'building' ? 3000 : false),
    retry: false,
  })
  const f = detail.data ?? listed
  const folder = useNode(f.folder_id)
  const path = freezePath(f)
  const by = usePersonName(f.created_by)
  const name = folder.data?.node.name ?? path?.split('/').pop() ?? 'this folder'
  // Failed freezes can be cleared by the folder's managers too; a working one only by an admin.
  const canDelete = isAdmin || (f.state === 'failed' && !!folder.data?.node.can.manage)
  const retry = useMutation({
    mutationFn: () => tfApi.retryFreeze(f.id),
    onSuccess: (next) => {
      toast(`Freezing “${name}” again`)
      qc.setQueryData(tfKeys.freeze(f.id), next)
      void qc.invalidateQueries({ queryKey: tfKeys.freezes })
    },
    onError: (e) => toast(retryError(e), { tone: 'danger' }),
  })
  return (
    <Dialog
      open
      onClose={onClose}
      size="l"
      className="tf-drawer"
      title={path ?? 'Frozen folder'}
      description={<FreezeStateBadge state={f.state} />}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>
            Close
          </Button>
          {canDelete && (
            <Button variant="danger-ghost" icon="trash" onClick={() => setDeleting(true)}>
              Delete
            </Button>
          )}
          {f.state === 'failed' && (folder.data?.node.can.manage || isAdmin) && (
            <Button variant="primary" icon="refresh" busy={retry.isPending} onClick={() => retry.mutate()}>
              Try again
            </Button>
          )}
        </>
      }
    >
      {detail.isError && !detail.data ? (
        <ErrorState error={detail.error} onRetry={() => void detail.refetch()} />
      ) : (
        <div className="form-stack">
          <dl className="tf-dl">
            <dt>Folder</dt>
            <dd>
              {path ? (
                <Link to={`/f/${f.folder_id}`} className="tf-path">
                  {path}
                </Link>
              ) : (
                <span className="muted">A folder you can’t open</span>
              )}
              {folder.data?.node.sealed ? <span className="info-sub">Sealed</span> : <span className="info-sub">Not sealed: its own files can still change.</span>}
            </dd>
            <dt>Files</dt>
            <dd>
              {freezeCounts(f)}
              {f.state === 'building' && f.captured && f.total > 0 && <FreezeBar freeze={f} />}
            </dd>
            <dt>{f.captured_at ? 'Frozen' : 'Started'}</dt>
            <dd>
              <span>{formatDateTime(f.captured_at ?? f.created_at)}</span>
              {by && <span className="info-sub">by {by}</span>}
              {f.captured_at && <span className="info-sub">Started {formatDateTime(f.created_at)}</span>}
            </dd>
          </dl>
          {f.state === 'building' && (
            <p className="tf-note" role="status">
              Still building. Files already made can be opened through the folder now; point links at it once it says Ready.
            </p>
          )}
          {f.state === 'ready' && (
            <p className="tf-note" role="status">
              <span>
                Ready: links into <Link to={`/f/${f.folder_id}`}>{name}</Link> serve these files until an admin deletes the freeze.
              </span>
            </p>
          )}
          {f.problem && (
            <div className="tf-note is-warn" role="alert">
              <span>{f.problem}</span>
            </div>
          )}
          {f.error && (
            <div className="tf-note is-danger" role="alert">
              <pre className="tf-error">{f.error}</pre>
            </div>
          )}
          {(f.failures?.length ?? 0) > 0 && (
            <section>
              <h3 className="section-h">Couldn’t be made</h3>
              <ul className="tf-plain tf-failures">
                {f.failures!.map((x, i) => (
                  <li key={`${x.item_id}-${x.path}-${i}`}>
                    <Link to={`/f/${x.item_id}`} className="tf-path">
                      {x.path}
                    </Link>
                    <pre className="tf-error">{x.error}</pre>
                  </li>
                ))}
              </ul>
            </section>
          )}
        </div>
      )}
      {deleting && <DeleteFreezeDialog freeze={f} folderName={name} folderPath={path} onClose={() => setDeleting(false)} onDeleted={onClose} />}
    </Dialog>
  )
}
