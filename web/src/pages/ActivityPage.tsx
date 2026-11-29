import { Link, useSearchParams } from 'react-router'
import type { LiveActivity, LiveJob, LiveScope, LiveUpload } from '../api/types'
import { FileIcon } from '../components/FileIcon'
import { Icon } from '../components/Icon'
import { Badge, ErrorState, Segmented, Spinner } from '../components/ui'
import { formatBytes, formatDateTime, formatRelative, plural } from '../lib/format'
import { STAGE_LABEL, STATUS_LABEL, remoteUploads, unsettled, useLiveActivity } from '../lib/running'
import { useSession } from '../lib/session'
import type { UploadTask } from '../lib/upload'
import { useUploader, useUploadTasks } from '../lib/uploads'

const SCOPES = ['mine', 'all'] as const

/** What's running: uploads (this tab's and the server's) and file processing. */
export function ActivityPage() {
  const { me } = useSession()
  const isAdmin = me.user.base_role === 'admin'
  const [params, setParams] = useSearchParams()
  const scope: LiveScope = isAdmin && params.get('scope') === 'all' ? 'all' : 'mine'
  const { manager } = useUploader()
  const tasks = useUploadTasks(manager)
  // Someone is looking: poll fast (it pauses by itself in a hidden tab).
  const live = useLiveActivity(scope, true)
  const data = live.data ?? null

  return (
    <div className="page activity-page">
      <header className="titleblock">
        <div className="titleblock-text">
          <h1 className="titleblock-name">Running tasks</h1>
          <div className="titleblock-meta">
            <span>Uploads in progress and files being prepared for preview and search.</span>
            {live.isFetching && <Spinner size={13} label="Refreshing" />}
          </div>
        </div>
        {isAdmin && (
          <div className="toolbar">
            <Segmented<LiveScope>
              label="Whose tasks"
              value={scope}
              onChange={(v) => {
                const next = new URLSearchParams(params)
                if (v === 'all') next.set('scope', 'all')
                else next.delete('scope')
                setParams(next, { replace: true })
              }}
              options={SCOPES.map((s) => ({ value: s, label: s === 'mine' ? 'Mine' : 'Everyone' }))}
            />
          </div>
        )}
      </header>

      {live.isError && (
        <div className="panel">
          <ErrorState error={live.error} onRetry={() => void live.refetch()} title="Server activity didn’t load" />
        </div>
      )}

      <RunningSections tasks={tasks} live={data} scope={scope} meId={me.user.id} loading={live.isPending} />
    </div>
  )
}

/** The three groups; split out so tests can render them from fixtures. */
export function RunningSections({ tasks, live, scope, meId, loading = false }: { tasks: readonly UploadTask[]; live: LiveActivity | null; scope: LiveScope; meId: string; loading?: boolean }) {
  const local = unsettled(tasks)
  const remote = live ? remoteUploads(tasks, live.uploads) : []
  const jobs = live?.processing ?? []
  const uploading = local.length + remote.length

  return (
    <>
      <section className="panel panel-section run-section" aria-labelledby="run-uploads">
        <h2 className="section-h" id="run-uploads">
          Uploading {uploading > 0 && <span className="run-count">{uploading}</span>}
        </h2>
        {uploading === 0 ? (
          <p className="run-empty">{loading ? 'Checking…' : 'Nothing uploading.'}</p>
        ) : (
          <ul className="run-list">
            {local.map((t) => (
              <LocalUploadRow key={t.id} task={t} />
            ))}
            {remote.map((u) => (
              <RemoteUploadRow key={u.upload_id} upload={u} showWho={scope === 'all' && u.user?.id !== meId} />
            ))}
          </ul>
        )}
        {remote.length > 0 && scope === 'mine' && (
          <p className="section-lede run-note">Unfinished uploads from earlier visits carry on when you choose the same file again in the upload tray.</p>
        )}
      </section>

      {live && (
        <section className="panel panel-section run-section" aria-labelledby="run-processing">
          <h2 className="section-h" id="run-processing">
            Processing {jobs.length > 0 && <span className="run-count">{jobs.length}</span>}
          </h2>
          {jobs.length === 0 ? (
            <p className="run-empty">Nothing processing. New files are checksummed, read for text and indexed for search here.</p>
          ) : (
            <ul className="run-list">
              {jobs.map((j) => (
                <JobRow key={`${j.version_id}-${j.stage}`} job={j} />
              ))}
            </ul>
          )}
        </section>
      )}

      {live?.queue && (
        <section className="panel panel-section run-section" aria-labelledby="run-queue">
          <h2 className="section-h" id="run-queue">
            Queue totals
          </h2>
          <p className="section-lede">Every person’s jobs, across the drive.</p>
          <div className="table-wrap">
            <table className="table table-compact run-queue">
              <thead>
                <tr>
                  <th scope="col">Stage</th>
                  <th scope="col" className="num">
                    Queued
                  </th>
                  <th scope="col" className="num">
                    Running
                  </th>
                  <th scope="col" className="num">
                    Failed (24 h)
                  </th>
                </tr>
              </thead>
              <tbody>
                {(['extract', 'embed', 'media', 'transcribe'] as const).map((s) => {
                  const q = live.queue![s]
                  if (!q) return null
                  return (
                    <tr key={s}>
                      <th scope="row">{STAGE_LABEL[s]}</th>
                      <td className="num">{q.queued}</td>
                      <td className="num">{q.running}</td>
                      <td className={`num ${q.failed_24h > 0 ? 'run-bad' : ''}`}>{q.failed_24h}</td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </>
  )
}

function Bar({ frac, label }: { frac: number; label: string }) {
  const pct = Math.round(Math.min(1, Math.max(0, frac)) * 100)
  return (
    <div className="task-bar" role="progressbar" aria-label={label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct}>
      <span style={{ transform: `scaleX(${pct / 100})` }} />
    </div>
  )
}

const LOCAL_STATUS: Record<string, string> = { queued: 'Waiting', uploading: 'Uploading', completing: 'Finishing', error: 'Failed', conflict: 'Name already used' }

function LocalUploadRow({ task: t }: { task: UploadTask }) {
  const frac = t.size > 0 ? t.loaded / t.size : 0
  const moving = t.status === 'uploading' || t.status === 'completing'
  return (
    <li className={`run run-${t.status}`}>
      <FileIcon kind="file" mime={t.mime} name={t.name} size={18} />
      <div className="run-main">
        <div className="run-name">{t.relativePath ?? t.name}</div>
        <div className="run-meta">
          <Badge tone={t.status === 'error' ? 'danger' : t.status === 'conflict' ? 'warn' : moving ? 'accent' : 'neutral'}>{t.offline ? 'Waiting for network' : LOCAL_STATUS[t.status]}</Badge>
          <span>
            {moving ? `${formatBytes(t.loaded)} of ${formatBytes(t.size)}` : formatBytes(t.size)}
            {t.parentLabel ? ` to ${t.parentLabel}` : ''}
          </span>
          <span className="run-where">This tab</span>
        </div>
        {moving && <Bar frac={frac} label={`Uploading ${t.name}`} />}
        {t.error && t.status === 'error' && <p className="run-error">{t.error}</p>}
      </div>
    </li>
  )
}

function RemoteUploadRow({ upload: u, showWho }: { upload: LiveUpload; showWho: boolean }) {
  const who = u.via_link ? 'Share link' : (u.user?.name ?? 'Someone')
  return (
    <li className="run">
      <FileIcon kind="file" mime="" name={u.name} size={18} />
      <div className="run-main">
        <div className="run-name">{u.name}</div>
        <div className="run-meta">
          <Badge>Unfinished</Badge>
          <span>
            {u.uploaded_bytes !== null ? `${formatBytes(u.uploaded_bytes)} of ${formatBytes(u.size)}` : formatBytes(u.size)} to{' '}
            <Link to={`/f/${u.parent_id}`}>{u.parent_name}</Link>
          </span>
          {showWho && <span className="run-who">{who}</span>}
          <time dateTime={u.created_at} title={formatDateTime(u.created_at)}>
            started {formatRelative(u.created_at)}
          </time>
        </div>
        {u.uploaded_bytes !== null && u.size > 0 && <Bar frac={u.uploaded_bytes / u.size} label={`${u.name} uploaded`} />}
      </div>
    </li>
  )
}

const JOB_TONE = { queued: 'neutral', running: 'accent', retrying: 'warn', failed: 'danger' } as const

function JobRow({ job: j }: { job: LiveJob }) {
  return (
    <li className={`run run-job-${j.status}`}>
      <FileIcon kind="file" mime="" name={j.name} size={18} />
      <div className="run-main">
        <div className="run-name">
          <Link to={`/n/${j.node_id}`}>{j.name}</Link>
        </div>
        <div className="run-meta">
          <Badge tone={JOB_TONE[j.status]} icon={j.status === 'failed' ? 'alert' : j.status === 'retrying' ? 'refresh' : undefined}>
            {STATUS_LABEL[j.status]}
          </Badge>
          <span className="run-stage">{STAGE_LABEL[j.stage]}</span>
          {j.attempts > 1 && <span>{plural(j.attempts, 'attempt')}</span>}
          <time dateTime={j.since} title={formatDateTime(j.since)}>
            {j.status === 'running' ? 'since' : j.status === 'queued' ? 'queued' : 'last tried'} {formatRelative(j.since)}
          </time>
        </div>
        {j.error && (j.status === 'failed' || j.status === 'retrying') && (
          <p className="run-error">
            <Icon name="alert" size={13} /> {j.error}
          </p>
        )}
      </div>
    </li>
  )
}
