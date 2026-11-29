import { memo, useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useVirtualizer } from '@tanstack/react-virtual'
import { api, isApiError } from '../api/client'
import { keys } from '../api/queries'
import type { PendingUpload } from '../api/types'
import { formatBytes, formatCount, plural } from '../lib/format'
import { formatEta, noThroughput, sample, secondsLeft, type Throughput } from '../lib/throughput'
import { fingerprint, summarize, type UploadManager, type UploadTask } from '../lib/upload'
import { useUploader, useUploadTasks } from '../lib/uploads'
import { FileIcon } from './FileIcon'
import { Icon } from './Icon'
import { SpeedChart } from './SpeedChart'
import { toast } from './Toast'
import { IconButton } from './ui'

export function UploadTray() {
  const { manager } = useUploader()
  const tasks = useUploadTasks(manager)
  const pending = useUnfinished(tasks)
  return <UploadPanel manager={manager} tasks={tasks} unfinished={pending.length > 0 ? <Unfinished items={pending} manager={manager} /> : null} unfinishedCount={pending.length} />
}

/** Uploads left unfinished in an earlier visit (a reload, a closed laptop)
 *  that this tab isn't already working on. */
function useUnfinished(tasks: readonly UploadTask[]) {
  const q = useQuery({ queryKey: keys.pendingUploads, queryFn: api.pendingUploads, staleTime: 60_000, retry: false })
  const qc = useQueryClient()
  const settled = tasks.filter((t) => t.status === 'done' || t.status === 'canceled').length
  useEffect(() => {
    if (settled > 0) void qc.invalidateQueries({ queryKey: keys.pendingUploads })
  }, [settled, qc])
  return useMemo(() => {
    const here = new Set(tasks.filter((t) => t.status !== 'done' && t.status !== 'canceled').map((t) => `${t.parentId}|${t.size}`))
    return (q.data ?? []).filter((u) => !here.has(`${u.parent_id}|${u.size}`))
  }, [q.data, tasks])
}

function Unfinished({ items, manager }: { items: PendingUpload[]; manager: UploadManager }) {
  const qc = useQueryClient()
  const input = useRef<HTMLInputElement>(null)
  const [picking, setPicking] = useState<PendingUpload | null>(null)

  const choose = (u: PendingUpload) => {
    setPicking(u)
    input.current?.click()
  }
  const picked = (file: File | undefined) => {
    const u = picking
    setPicking(null)
    if (!file || !u) return
    if (u.fingerprint && fingerprint(file, file.name, '') !== u.fingerprint) {
      toast(`That isn’t the same file. Choose “${u.name}” (${formatBytes(u.size)}) as it was when the upload started.`, { tone: 'danger' })
      return
    }
    manager.add([{ file, name: file.name, parentId: u.parent_id ?? '' }])
  }
  const discard = async (u: PendingUpload) => {
    try {
      await api.abortUpload(u.upload_id)
    } catch (e) {
      if (!(isApiError(e) && e.isNotFound)) toast(`Couldn’t discard “${u.name}”.`, { tone: 'danger' })
    }
    void qc.invalidateQueries({ queryKey: keys.pendingUploads })
  }

  return (
    <div className="tray-unfinished">
      <p className="tray-unfinished-note">Choose the same file again to carry on where it stopped. Unfinished uploads are kept for 7 days.</p>
      <ul>
        {items.map((u) => {
          const frac = u.size > 0 ? u.uploaded_bytes / u.size : 0
          return (
            <li key={u.upload_id} className="task task-unfinished">
              <FileIcon kind="file" mime={u.mime} name={u.name} size={18} />
              <div className="task-main">
                <div className="task-name">{u.name}</div>
                <div className="task-status">
                  <span>
                    {formatBytes(u.uploaded_bytes)} of {formatBytes(u.size)} sent
                  </span>
                </div>
                <div className="task-bar" aria-hidden="true">
                  <span style={{ transform: `scaleX(${frac})` }} />
                </div>
              </div>
              <div className="task-act">
                <button type="button" className="chip-btn" onClick={() => choose(u)}>
                  Resume
                </button>
                <IconButton icon="x" label={`Discard ${u.name}`} size={15} onClick={() => void discard(u)} />
              </div>
            </li>
          )
        })}
      </ul>
      <input
        ref={input}
        type="file"
        hidden
        onChange={(e) => {
          picked(e.target.files?.[0])
          e.target.value = ''
        }}
      />
    </div>
  )
}

/** Shared by the app tray and the public upload page. */
export function UploadPanel({
  manager,
  tasks,
  embedded = false,
  unfinished = null,
  unfinishedCount = 0,
}: {
  manager: UploadManager
  tasks: readonly UploadTask[]
  embedded?: boolean
  unfinished?: ReactNode
  unfinishedCount?: number
}) {
  const [collapsed, setCollapsed] = useState(false)
  const s = useMemo(() => summarize(tasks), [tasks])
  const offline = tasks.some((t) => t.offline && t.status === 'uploading')
  const speed = useThroughput(s.loaded, s.active > 0)
  const eta = offline ? null : formatEta(secondsLeft(speed, s.total - s.loaded))
  const conflicts = s.conflicts
  const prevActive = useRef(s.active)

  // Re-open the tray when a new batch starts.
  useEffect(() => {
    if (s.active > prevActive.current && collapsed) setCollapsed(false)
    prevActive.current = s.active
  }, [s.active, collapsed])

  // Leaving mid-upload loses the in-tab queue (the server keeps what's sent).
  const busy = s.active > 0
  useEffect(() => {
    if (!busy) return
    const warn = (e: BeforeUnloadEvent) => e.preventDefault()
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [busy])

  if (tasks.length === 0 && unfinishedCount === 0) return null

  const visible = tasks.filter((t) => t.status !== 'canceled' || t.error === 'Skipped' || t.attempts > 0)
  const skipped = tasks.filter((t) => t.status === 'canceled' && t.error === 'Skipped').length
  const pct = Math.round(s.fraction * 100)
  const title =
    s.active > 0
      ? offline
        ? 'Waiting for the network'
        : `Uploading ${plural(s.active, 'file')}`
      : conflicts > 0
        ? `${plural(conflicts, 'file')} need${conflicts === 1 ? 's' : ''} a decision`
        : tasks.length === 0
          ? `${plural(unfinishedCount, 'unfinished upload')}`
          : finishedTitle(s, skipped)

  return (
    <section className={`tray ${embedded ? 'tray-embedded' : ''} ${collapsed ? 'is-collapsed' : ''}`} aria-label="Uploads">
      <header className="tray-head">
        <div className="tray-title">
          <span>{title}</span>
          {s.active > 0 && (
            <span className="tray-sub">
              {formatBytes(s.loaded)} of {formatBytes(s.total)}
              {eta ? ` · ${eta}` : ''}
            </span>
          )}
        </div>
        <div className="tray-actions">
          {s.failed > 0 && (
            <button type="button" className="link-btn" onClick={() => manager.retryFailed()}>
              Retry failed
            </button>
          )}
          {s.active === 0 && conflicts === 0 && !embedded && tasks.length > 0 && (
            <button type="button" className="link-btn" onClick={() => manager.clearFinished()}>
              Clear
            </button>
          )}
          {s.active > 0 && (
            <button type="button" className="link-btn" onClick={() => manager.cancelAll()}>
              Cancel all
            </button>
          )}
          {!embedded && (
            <IconButton icon={collapsed ? 'chevron-up' : 'chevron-down'} label={collapsed ? 'Show uploads' : 'Hide uploads'} onClick={() => setCollapsed(!collapsed)} />
          )}
        </div>
        <div className="tray-progress" aria-hidden="true">
          <span style={{ transform: `scaleX(${s.active > 0 ? s.fraction : 1})` }} className={s.failed > 0 && s.active === 0 ? 'is-failed' : ''} />
        </div>
        {s.active > 0 && <span className="sr-only" role="status">{`${pct}% uploaded`}</span>}
      </header>
      {!collapsed && (
        <>
          {s.active > 0 && !offline && speed.history.length > 1 && <SpeedChart history={speed.history} current={speed.rate} />}
          {conflicts > 1 && (
            <div className="tray-conflicts">
              <span>
                {plural(conflicts, 'file')} already exist{conflicts === 1 ? 's' : ''}.
              </span>
              <button type="button" className="link-btn" onClick={() => manager.resolveAllConflicts('rename')}>
                Keep all
              </button>
              <button type="button" className="link-btn" onClick={() => manager.resolveAllConflicts('new_version')}>
                Replace all
              </button>
              <button type="button" className="link-btn" onClick={() => manager.resolveAllConflicts('skip')}>
                Skip all
              </button>
            </div>
          )}
          {unfinished}
          {visible.length > 0 && <TaskList manager={manager} tasks={visible} />}
        </>
      )}
    </section>
  )
}

/** Samples the batch's bytes sent once a second while uploads run; starts
 *  afresh with each batch. */
function useThroughput(loaded: number, active: boolean): Throughput {
  const [t, setT] = useState(noThroughput)
  const latest = useRef(loaded)
  latest.current = loaded
  useEffect(() => {
    if (!active) {
      setT(noThroughput)
      return
    }
    setT(sample(noThroughput, latest.current, Date.now()))
    const iv = setInterval(() => setT((prev) => sample(prev, latest.current, Date.now())), 1000)
    return () => clearInterval(iv)
  }, [active])
  return t
}

function TaskList({ manager, tasks }: { manager: UploadManager; tasks: readonly UploadTask[] }) {
  const ref = useRef<HTMLDivElement>(null)
  const v = useVirtualizer({
    count: tasks.length,
    getScrollElement: () => ref.current,
    estimateSize: (i) => (tasks[i]?.status === 'conflict' ? 86 : 52),
    getItemKey: (i) => tasks[i]?.id ?? i,
    overscan: 6,
  })
  return (
    <div className="tray-list" ref={ref}>
      <ul style={{ height: v.getTotalSize() }} className="tray-ul">
        {v.getVirtualItems().map((vi) => {
          const t = tasks[vi.index]!
          return (
            <li key={t.id} ref={v.measureElement} data-index={vi.index} style={{ transform: `translateY(${vi.start}px)` }} className="tray-li">
              <TaskRow task={t} manager={manager} />
            </li>
          )
        })}
      </ul>
    </div>
  )
}

/** "3 uploaded, 2 already here, 1 failed": every outcome of the batch, so a
 *  file left out is never silent. */
export function finishedTitle(s: { done: number; already: number; failed: number }, skipped = 0): string {
  const parts = [`${formatCount(s.done)} uploaded`]
  if (s.already > 0) parts.push(`${formatCount(s.already)} already here`)
  if (skipped > 0) parts.push(`${formatCount(skipped)} kept as they were`)
  if (s.failed > 0) parts.push(`${formatCount(s.failed)} failed`)
  return parts.join(', ')
}

const TaskRow = memo(function TaskRow({ task: t, manager }: { task: UploadTask; manager: UploadManager }) {
  const frac = t.size > 0 ? t.loaded / t.size : t.status === 'done' ? 1 : 0
  let status: string
  switch (t.status) {
    case 'checking':
      status = 'Checking whether it’s already there'
      break
    case 'queued':
      status = 'Waiting'
      break
    case 'uploading':
      status = t.offline
        ? `Offline: will carry on when you’re back online (${formatBytes(t.loaded)} sent)`
        : t.retrying
          ? `Couldn’t send it yet. Trying again… (${formatBytes(t.loaded)} of ${formatBytes(t.size)})`
          : `${t.resumed ? 'Resumed · ' : ''}${formatBytes(t.loaded)} of ${formatBytes(t.size)}`
      break
    case 'completing':
      status = 'Finishing'
      break
    case 'done':
      status = t.already
        ? `Already here${t.parentLabel ? ` in ${t.parentLabel}` : ''}: not sent again`
        : t.parentLabel
          ? `Uploaded to ${t.parentLabel}`
          : 'Uploaded'
      break
    case 'error':
      // A bare 5xx (HTTP/2 has no status text) leaves the message empty: never a blank row.
      status = t.error || 'Couldn’t upload it. Try again.'
      break
    case 'conflict':
      status = 'A file with this name already exists'
      break
    default:
      // 'Skipped' is the answer to "a file with this name already exists".
      status = t.error === 'Skipped' ? 'Not uploaded: you kept the file already there' : 'Canceled'
  }
  return (
    <div className={`task task-${t.status}${t.retrying && t.status === 'uploading' ? ' is-retrying' : ''}`} title={t.relativePath ?? t.name}>
      <FileIcon kind="file" mime={t.mime} name={t.name} size={18} />
      <div className="task-main">
        <div className="task-name">{t.name}</div>
        <div className="task-status">
          {t.status === 'done' && <Icon name="check" size={13} strokeWidth={2.2} />}
          {(t.status === 'error' || (t.retrying && t.status === 'uploading')) && <Icon name="alert" size={13} />}
          <span>{status}</span>
        </div>
        {(t.status === 'uploading' || t.status === 'completing') && (
          <div className="task-bar" role="progressbar" aria-label={`Uploading ${t.name}`} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(frac * 100)}>
            <span style={{ transform: `scaleX(${frac})` }} />
          </div>
        )}
        {t.status === 'conflict' && (
          <div className="task-choices">
            <button type="button" className="chip-btn" onClick={() => manager.resolveConflict(t.id, 'rename')} title="Upload with a numbered name">
              Keep both
            </button>
            <button type="button" className="chip-btn" onClick={() => manager.resolveConflict(t.id, 'new_version')} title="Add as a new version of the existing file">
              New version
            </button>
            <button type="button" className="chip-btn" onClick={() => manager.resolveConflict(t.id, 'skip')}>
              Skip
            </button>
          </div>
        )}
      </div>
      <div className="task-act">
        {(t.status === 'checking' || t.status === 'queued' || t.status === 'uploading') && (
          <IconButton icon="x" label={`Cancel ${t.name}`} size={15} onClick={() => manager.cancel(t.id)} />
        )}
        {(t.status === 'error' || (t.status === 'canceled' && t.error !== 'Skipped')) && (
          <IconButton icon="refresh" label={`Retry ${t.name}`} size={15} onClick={() => manager.retry(t.id)} />
        )}
      </div>
    </div>
  )
})
