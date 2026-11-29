import { useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link, useParams } from 'react-router'
import { previewThumbUrl } from '../api/client'
import { notifyApi, notifyKeys, type LinkSession, type NotifiedItem } from '../api/notifications'
import { FileIcon } from '../components/FileIcon'
import { Icon } from '../components/Icon'
import { EmptyState, ErrorState, Skeleton } from '../components/ui'
import { formatBytes, formatDateTime, formatRelative, plural } from '../lib/format'
import '../styles/notifications.css'

// One visitor's batch through an upload link (/uploads/:id): what a
// link.upload notification opens. Only files the viewer can read are listed.

function whoText(s: LinkSession) {
  const w = s.who
  if (w.kind === 'user' && w.name) return w.name
  if (w.given) return `${w.given} (name given by the uploader)`
  return w.visitor_no ? `Visitor ${w.visitor_no}` : 'A visitor'
}

const STAGE: Record<LinkSession['stage'], string> = { open: 'Still uploading', finished: 'Finished', stopped: 'Stopped' }

/** The end time alone when the batch ended the day it started ("9:02 pm"). */
function endedAt(started: string, ended: string) {
  const a = new Date(started)
  const b = new Date(ended)
  return a.toDateString() === b.toDateString() ? b.toLocaleTimeString('en-AU', { hour: 'numeric', minute: '2-digit' }) : formatDateTime(ended)
}

/** The file's picture when the worker made one, else its type's icon, in the same box. */
function ItemThumb({ it }: { it: NotifiedItem }) {
  const [failed, setFailed] = useState(false)
  if (it.thumbnail && it.version_id && !failed) {
    return <img className="upload-session-thumb" src={previewThumbUrl({ id: it.id, version_id: it.version_id })} alt="" loading="lazy" decoding="async" onError={() => setFailed(true)} />
  }
  return (
    <span className="upload-session-thumb is-icon">
      <FileIcon kind={it.kind === 'folder' ? 'folder' : 'file'} mime={it.mime ?? ''} name={it.name} size={20} />
    </span>
  )
}

export function UploadSessionPage() {
  const { id = '' } = useParams()
  const q = useQuery({ queryKey: notifyKeys.session(id), queryFn: () => notifyApi.session(id), enabled: !!id })
  const s = q.data

  useEffect(() => {
    if (s) document.title = `Uploads to ${s.folder.name} · Pock Drive`
  }, [s])

  if (q.isPending) {
    return (
      <div className="upload-session" aria-busy="true">
        <Skeleton width="40%" height={20} />
        <Skeleton width="60%" />
      </div>
    )
  }
  if (q.isError || !s) {
    return (
      <div className="upload-session">
        <ErrorState error={q.error} onRetry={() => void q.refetch()} title="This upload isn’t available" />
      </div>
    )
  }
  const via = s.link.label ? `via ‘${s.link.label}’` : 'via an upload link'
  return (
    <div className="upload-session">
      <nav className="upload-session-crumbs" aria-label="Where this is">
        <Link to={`/f/${s.folder.id}`} dir="auto">
          <Icon name="folder" size={14} />
          <span>{s.folder.name}</span>
        </Link>
        <Icon name="chevron-right" size={13} />
        <span aria-current="page">Uploads from {s.who.name || s.who.given || (s.who.visitor_no ? `Visitor ${s.who.visitor_no}` : 'a visitor')}</span>
      </nav>
      <div className="upload-session-head">
        <div>
          <h1>
            {whoText(s)} →{' '}
            <Link to={`/f/${s.folder.id}`} dir="auto">
              {s.folder.name}
            </Link>
          </h1>
          <div className="upload-session-sub">
            {via} · {STAGE[s.stage]} · {plural(s.files_done, 'file')}, {formatBytes(s.bytes)} · started {formatDateTime(s.started_at)}
            {s.finished_at ? `, ended ${endedAt(s.started_at, s.finished_at)}` : s.last_file_at ? `, last file ${formatRelative(s.last_file_at)}` : ''}
            {s.who.place || s.who.browser ? ` · ${[s.who.place, s.who.browser].filter(Boolean).join(', ')}` : ''}
          </div>
          {s.hidden > 0 && <div className="upload-session-sub">{plural(s.hidden, 'file')} you can’t open now {s.hidden === 1 ? 'isn’t' : 'aren’t'} listed.</div>}
        </div>
        {s.items.length > 0 && (
          <a className="btn btn-primary btn-m" href={notifyApi.sessionZipUrl(s.id)} download>
            <Icon name="download" size={17} />
            <span>Download all</span>
          </a>
        )}
      </div>
      {s.items.length === 0 ? (
        <EmptyState icon="upload" title="No files to show">
          The files may still be arriving, or have been moved somewhere you can’t open.
        </EmptyState>
      ) : (
        <ul className="upload-session-files" aria-label="Files in this upload">
          {s.items.map((it) => (
            <li key={it.id}>
              <ItemThumb it={it} />
              <Link to={`/f/${it.parent_id ?? s.folder.id}?sel=${it.id}`} dir="auto">
                {it.name}
              </Link>
              {it.size !== undefined && <span className="upload-session-size">{formatBytes(it.size)}</span>}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
