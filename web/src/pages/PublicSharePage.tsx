import { useEffect, useMemo, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useParams } from 'react-router'
import { api, errorMessage, isApiError, publicApi } from '../api/client'
import { keys as queryKeys } from '../api/queries'
import type { PublicLinkInfo, PublicNode } from '../api/types'
import { Dialog } from '../components/Dialog'
import { FileIcon } from '../components/FileIcon'
import { LinkMessage } from '../components/MessageEditor'
import { Icon } from '../components/Icon'
import { MediaPreview, type MediaSource } from '../components/Preview'
import { UploadPanel } from '../components/UploadTray'
import { Wordmark } from '../components/Wordmark'
import { Button, EmptyState, Field, Spinner, TextInput } from '../components/ui'
import { batchOutcome, thanksDetail, thanksHeadline, type BatchOutcome } from '../lib/uploadOutcome'
import { collectDrop, dragHasFiles, fromFileInput } from '../lib/dnd'
import { formatBytes, formatRelative, KIND_LABEL, fileKind, plural } from '../lib/format'
import { useArchiveEnabled, zipRefusal } from '../lib/archive'
import { downloadUrl } from '../lib/keys'
import { sharingHref } from '../lib/links'
import { sentKey, useSentFiles } from '../lib/sentFiles'
import { summarize, UploadManager, xhrPut } from '../lib/upload'
import { useUploadTasks } from '../lib/uploads'

/** /s/{token}: standalone, works signed-out, no app chrome. */
export function PublicSharePage() {
  const { token = '' } = useParams()
  const info = useQuery({
    queryKey: ['public', token],
    queryFn: () => publicApi.info(token),
    retry: false,
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  })

  let body
  if (info.isPending) {
    body = (
      <div className="public-center">
        <Spinner size={22} label="Opening link" />
      </div>
    )
  } else if (info.isError) {
    const e = info.error
    if (isApiError(e) && e.code === 'link_password_required') body = <PasswordForm token={token} />
    else if (isApiError(e) && (e.status === 410 || e.code === 'link_expired'))
      body = (
        <EmptyState icon="clock" title="This link has expired">
          Ask the person who sent it for a new one.
        </EmptyState>
      )
    else if (isApiError(e) && e.status === 404)
      body = (
        <EmptyState icon="link" title="This link doesn’t work">
          It may have been revoked, used up, or typed incorrectly. Ask the person who sent it for a new one.
        </EmptyState>
      )
    else body = <EmptyState icon="alert" title="This link didn’t open">{errorMessage(e)}</EmptyState>
  } else if (info.data.requires_password && !info.data.node) {
    body = <PasswordForm token={token} name={info.data.name} />
  } else if (!info.data.node) {
    body = <EmptyState icon="alert" title="This link didn’t open">The shared item is no longer available.</EmptyState>
  } else if (info.data.mode === 'upload') {
    body = <UploadShare token={token} info={info.data} folder={info.data.node} />
  } else if (info.data.node.kind === 'folder') {
    body = <FolderShare token={token} info={info.data} root={info.data.node} />
  } else {
    body = <FileShare token={token} info={info.data} node={info.data.node} />
  }

  const upload = info.data?.mode === 'upload' && !!info.data.node
  return (
    <div className={`public ${upload ? 'public-is-upload' : ''}`}>
      <header className="public-head">
        <Wordmark />
        <span className="public-head-note">{upload ? 'Secure file transfer' : 'Shared with you through Pock Drive'}</span>
      </header>
      {info.data?.member && <MemberBar member={info.data.member} />}
      <main className="public-main">{body}</main>
      <footer className="public-foot">
        <span>Pock Drive. Links can be revoked at any time by the sender.</span>
      </footer>
    </div>
  )
}

/**
 * Someone signed in who can open the item: they skip the password, and if
 * they can share it they get the link's activity and settings one click away.
 */
function MemberBar({ member }: { member: NonNullable<PublicLinkInfo['member']> }) {
  return (
    <div className="public-member" role="region" aria-label="Signed in">
      <Icon name="user" size={16} />
      <span className="public-member-text">
        <strong>Signed in as {member.name}.</strong>{' '}
        {member.skipped_password ? 'You skipped the password because you can open this in the drive.' : 'You can open this in the drive.'}
        {member.can_manage && ' Your visits aren’t counted in the link’s activity.'}
      </span>
      <span className="public-member-actions">
        {member.can_manage && member.link_id && (
          <>
            <a className="btn btn-primary btn-s" href={sharingHref(member.node_id, member.link_id)}>
              <Icon name="stats" size={15} />
              <span>Activity</span>
            </a>
            <a className="btn btn-secondary btn-s" href={sharingHref(member.node_id, member.link_id, { edit: true })}>
              <Icon name="pencil" size={15} />
              <span>Edit link</span>
            </a>
          </>
        )}
        <a className="btn btn-ghost btn-s" href={`/n/${member.node_id}`}>
          <Icon name="external" size={15} />
          <span>Open in Drive</span>
        </a>
      </span>
    </div>
  )
}

function PasswordForm({ token, name }: { token: string; name?: string }) {
  const qc = useQueryClient()
  const [pw, setPw] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  return (
    <form
      className="public-card public-password"
      onSubmit={async (e) => {
        e.preventDefault()
        if (!pw) return
        setBusy(true)
        setError(null)
        try {
          await publicApi.unlock(token, pw)
          await qc.invalidateQueries({ queryKey: ['public', token] })
        } catch (err) {
          setError(isApiError(err) && (err.status === 401 || err.status === 403) ? 'That password isn’t right.' : errorMessage(err))
        } finally {
          setBusy(false)
        }
      }}
    >
      <Icon name="lock" size={26} />
      <h1 className="public-title">{name ? `“${name}” is password protected` : 'This link is password protected'}</h1>
      <p className="muted">Enter the password the sender gave you.</p>
      <Field label="Password" error={error} htmlFor="pub-pw">
        <TextInput id="pub-pw" type="password" autoFocus value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="current-password" />
      </Field>
      <Button variant="primary" type="submit" busy={busy} disabled={!pw}>
        Open
      </Button>
    </form>
  )
}

export function sourceFor(token: string, n: PublicNode, canDownload: boolean, root = false, usesLimited = false): MediaSource {
  // The link's own item is addressed without node_id.
  const nodeId = root ? undefined : n.id
  return {
    posterSrc: root && n.thumbnail !== false ? publicApi.cardUrl(token) : undefined,
    // By version, as the drive's own pages: what a viewer kept about the bytes (an archive's
    // listing) is never applied to a newer version the owner uploaded meanwhile.
    id: `${n.id}:${n.version ?? ''}`,
    name: n.name,
    mime: n.mime,
    size: n.size,
    kind: n.kind,
    src: publicApi.contentUrl(token, { nodeId, disposition: 'inline' }),
    resolveSrc: (signal) => publicApi.signedContentUrl(token, { nodeId, disposition: 'inline' }, signal),
    thumbnailSrc: root ? publicApi.thumbnailUrl(token) : n.thumbnail === false ? null : publicApi.thumbnailUrl(token, n.id),
    textKey: ['public-text', token, n.id],
    downloadHref: canDownload ? publicApi.downloadUrl(token, nodeId) : undefined,
    // Saving part of a file (an archive entry) counts as a download of it; a use-limited link offers none.
    resolveDownloadSrc: canDownload && !usesLimited ? (signal) => publicApi.signedContentUrl(token, { nodeId, disposition: 'attachment' }, signal) : undefined,
    downloadsCounted: usesLimited,
  }
}

export const ARCHIVED_NOTE = 'This file is archived. Ask the person who shared it with you to restore it.'
export const ARCHIVED_ZIP_NOTE = 'Some files in this folder are archived, so it can’t be downloaded as one zip. Ask the person who shared it with you to restore them.'

/** An archived original can't be opened from a link: its stored picture (never the original) and a plain sentence. */
export function PublicArchived({ source }: { source: MediaSource }) {
  const [broken, setBroken] = useState(false)
  return (
    <div className="archived-open is-large">
      <div className="preview preview-image is-large">
        {source.thumbnailSrc && !broken ? (
          <img src={source.thumbnailSrc} alt={`Thumbnail of ${source.name}`} onError={() => setBroken(true)} />
        ) : (
          <FileIcon kind={source.kind} mime={source.mime} name={source.name} size={72} />
        )}
      </div>
      <p className="public-archived">{ARCHIVED_NOTE}</p>
    </div>
  )
}

function FileShare({ token, info, node }: { token: string; info: PublicLinkInfo; node: PublicNode }) {
  const qc = useQueryClient()
  const k = fileKind(node.kind, node.mime, node.name)
  return (
    <div className="public-file">
      <div className="public-file-head">
        <FileIcon kind={node.kind} mime={node.mime} name={node.name} size={30} />
        <div>
          <h1 className="public-title">{node.name}</h1>
          <p className="muted">
            {KIND_LABEL[k]}, {formatBytes(node.size)}
            {info.expires_at ? `. Link expires ${formatRelative(info.expires_at)}` : ''}
          </p>
        </div>
        {info.mode === 'download' && !node.archived && (
          <a className="btn btn-primary btn-m" href={publicApi.downloadUrl(token)}>
            <Icon name="download" size={17} />
            <span>Download</span>
          </a>
        )}
      </div>
      <LinkMessage html={info.message} className="public-message" />
      {/* A load that fails may be a file archived since this page opened (409 `archived`): look the link up again. */}
      <div className="public-preview" onErrorCapture={() => void qc.invalidateQueries({ queryKey: ['public', token] })}>
        {node.archived ? <PublicArchived source={sourceFor(token, node, false, true)} /> : <MediaPreview source={sourceFor(token, node, info.mode === 'download', true, !!info.uses_limited)} large />}
      </div>
    </div>
  )
}

function FolderShare({ token, info, root }: { token: string; info: PublicLinkInfo; root: PublicNode }) {
  const qc = useQueryClient()
  const [stack, setStack] = useState<{ id: string | null; name: string }[]>([{ id: null, name: root.name }])
  const current = stack[stack.length - 1]!
  const [viewed, setViewing] = useState<PublicNode | null>(null)
  const [zipNote, setZipNote] = useState<string | null>(null)
  // Only when archive tiers are on can a zip be refused for archived files: then it is checked first.
  const archiveOn = useArchiveEnabled(info.mode === 'download')
  const list = useQuery({
    queryKey: ['public-children', token, current.id],
    queryFn: () => publicApi.children(token, current.id),
  })
  const items = useMemo(
    () => [...(list.data ?? [])].sort((a, b) => (a.kind === b.kind ? a.name.localeCompare(b.name, undefined, { numeric: true }) : a.kind === 'folder' ? -1 : 1)),
    [list.data],
  )
  const canDownload = info.mode === 'download'
  // The dialog shows the item as the listing has it now: a refetch can flip it to archived.
  const viewing = viewed && (items.find((i) => i.id === viewed.id) ?? viewed)
  return (
    <div className="public-folder">
      <nav className="crumbs" aria-label="Folder path">
        <ol>
          {stack.map((s, i) => (
            <li key={`${s.id}-${i}`}>
              {i < stack.length - 1 ? (
                <button type="button" className="link-btn" onClick={() => setStack(stack.slice(0, i + 1))}>
                  {s.name}
                </button>
              ) : (
                <span aria-current="page">{s.name}</span>
              )}
              {i < stack.length - 1 && <Icon name="chevron-right" size={13} />}
            </li>
          ))}
        </ol>
      </nav>
      <div className="public-folder-head">
        <div>
          <h1 className="public-title">{current.name}</h1>
          {info.expires_at && <p className="muted">Link expires {formatRelative(info.expires_at)}</p>}
        </div>
        {canDownload && items.length > 0 && (
          <a
            className="btn btn-primary btn-m"
            href={publicApi.zipUrl(token, current.id)}
            download
            title={`Download everything in “${current.name}” as one zip`}
            onClick={
              archiveOn
                ? (e) => {
                    // A zip that has archived files in it answers 409 JSON, which a plain link shows as a failed download.
                    e.preventDefault()
                    const href = e.currentTarget.href
                    setZipNote(null)
                    void zipRefusal(href).then((refused) => {
                      if (refused) setZipNote(ARCHIVED_ZIP_NOTE)
                      else downloadUrl(href)
                    })
                  }
                : undefined
            }
          >
            <Icon name="download" size={17} />
            <span>Download all</span>
          </a>
        )}
      </div>
      {stack.length === 1 && <LinkMessage html={info.message} className="public-message" />}
      {zipNote && (
        <p className="form-error" role="alert">
          {zipNote}
        </p>
      )}
      <div className="public-list" role="list">
        {list.isPending ? (
          <Spinner label="Loading" />
        ) : list.isError ? (
          <p className="form-error">{errorMessage(list.error)}</p>
        ) : items.length === 0 ? (
          <p className="muted">This folder is empty.</p>
        ) : (
          items.map((n) => (
            <div key={n.id} role="listitem" className="public-row">
              <button
                type="button"
                className="public-row-main"
                onClick={() => (n.kind === 'folder' ? setStack([...stack, { id: n.id, name: n.name }]) : setViewing(n))}
              >
                <FileIcon kind={n.kind} mime={n.mime} name={n.name} />
                <span className="public-row-name">{n.name}</span>
                {n.archived && <span className="archive-tag archive-tag-deep">Deep archive</span>}
                <span className="muted">{n.kind === 'folder' ? 'Folder' : formatBytes(n.size)}</span>
              </button>
              {canDownload && n.kind === 'file' && !n.archived && (
                <a className="icon-btn" href={publicApi.downloadUrl(token, n.id)} aria-label={`Download ${n.name}`} title="Download">
                  <Icon name="download" size={17} />
                </a>
              )}
            </div>
          ))
        )}
      </div>
      {viewing && (
        <Dialog
          open
          onClose={() => setViewing(null)}
          title={viewing.name}
          size="l"
          className="dialog-preview"
          bodyOnErrorCapture={() => void qc.invalidateQueries({ queryKey: ['public-children', token] })}
          footer={
            canDownload && !viewing.archived ? (
              <a className="btn btn-primary btn-m" href={publicApi.downloadUrl(token, viewing.id)}>
                <Icon name="download" size={17} />
                <span>Download</span>
              </a>
            ) : undefined
          }
        >
          {viewing.archived ? <PublicArchived source={sourceFor(token, viewing, false)} /> : <MediaPreview source={sourceFor(token, viewing, canDownload, false, !!info.uses_limited)} large />}
        </Dialog>
      )}
    </div>
  )
}

/** How many remembered files show before "Show all". */
const SENT_SHOWN = 6

function UploadShare({ token, info, folder }: { token: string; info: PublicLinkInfo; folder: PublicNode }) {
  const history = useSentFiles(token)
  // Which remembered file each upload in this tab is.
  const keys = useRef(new Map<string, string>())
  const finishedRef = useRef(history.finished)
  finishedRef.current = history.finished
  // With notifications on, the files of one batch share a session (one
  // notification for the people told about the link), and may carry the
  // name the visitor typed.
  const notifications = useQuery({ queryKey: queryKeys.config, queryFn: api.config, staleTime: Infinity }).data?.notifications === true
  const [uploaderName, setUploaderName] = useState('')
  const nameRef = useRef('')
  nameRef.current = uploaderName
  const sessionRef = useRef<string | undefined>(undefined)
  const notifyRef = useRef(notifications)
  notifyRef.current = notifications
  // The first file of a batch opens its session; files starting while it is
  // being opened wait for its id instead of each asking without one.
  const opening = useRef<Promise<void> | null>(null)
  const manager = useMemo(
    () =>
      new UploadManager(
        {
          // Upload links have no conflict choice: the server keeps both.
          init: async (r) => {
            while (notifyRef.current && sessionRef.current === undefined && opening.current) await opening.current
            const first = notifyRef.current && sessionRef.current === undefined
            const call = publicApi
              .initUpload(token, {
                name: r.name,
                size: r.size,
                mime: r.mime,
                fingerprint: r.fingerprint,
                session_id: sessionRef.current,
                uploader_name: nameRef.current.trim() || undefined,
              })
              .then((t) => {
                if (t.session_id) sessionRef.current = t.session_id
                return t
              })
            if (first) {
              const settled = call.then(
                () => undefined,
                () => undefined,
              )
              opening.current = settled
              void settled.then(() => {
                if (opening.current === settled) opening.current = null
              })
            }
            return call
          },
          partUrls: (init, numbers) => publicApi.uploadPartUrls(token, init.upload_id, numbers),
          complete: (init, parts) => publicApi.completeUpload(token, init.upload_id, parts),
          abort: (init) => publicApi.abortUpload(token, init.upload_id),
          put: xhrPut,
        },
        {
          fileConcurrency: 2,
          onComplete: (task) => {
            const key = keys.current.get(task.id)
            if (key) finishedRef.current(key)
          },
        },
      ),
    [token],
  )
  const tasks = useUploadTasks(manager)
  const s = summarize(tasks)
  const input = useRef<HTMLInputElement>(null)
  const [over, setOver] = useState(false)
  // Files chosen again after this browser already sent them: held until the person says.
  const [held, setHeld] = useState<File[]>([])
  // What the last batch came to: what went, and by name what didn't.
  const [thanks, setThanks] = useState<BatchOutcome | null>(null)
  const [showAll, setShowAll] = useState(false)

  const send = (files: File[]) => {
    if (files.length === 0) return
    const ids = manager.add(files.map((file) => ({ file, name: file.name, parentId: folder.id })))
    files.forEach((file, i) => keys.current.set(ids[i]!, sentKey(file, file.name)))
    history.started(files.map((file) => ({ key: sentKey(file, file.name), name: file.name, size: file.size })))
    setThanks(null)
  }

  const add = (files: File[]) => {
    const already = new Set(history.sent.filter((f) => f.done).map((f) => f.key))
    send(files.filter((f) => !already.has(sentKey(f, f.name))))
    const again = files.filter((f) => already.has(sentKey(f, f.name)))
    if (again.length > 0) setHeld((h) => [...h, ...again])
  }
  const addRef = useRef(add)
  addRef.current = add

  // Files can be dropped anywhere on the page, not only on the box.
  useEffect(() => {
    let depth = 0
    const enter = (e: globalThis.DragEvent) => {
      if (!dragHasFiles(e)) return
      e.preventDefault()
      depth++
      setOver(true)
    }
    const move = (e: globalThis.DragEvent) => {
      if (!dragHasFiles(e)) return
      e.preventDefault()
      if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy'
    }
    const leave = () => {
      depth = Math.max(0, depth - 1)
      if (depth === 0) setOver(false)
    }
    const drop = (e: globalThis.DragEvent) => {
      if (!dragHasFiles(e) || !e.dataTransfer) return
      e.preventDefault()
      depth = 0
      setOver(false)
      // Folder structure isn't kept on upload links: files land side by side.
      void collectDrop(e.dataTransfer).then((r) => addRef.current(r.files.map((f) => f.file)))
    }
    window.addEventListener('dragenter', enter)
    window.addEventListener('dragover', move)
    window.addEventListener('dragleave', leave)
    window.addEventListener('drop', drop)
    return () => {
      window.removeEventListener('dragenter', enter)
      window.removeEventListener('dragover', move)
      window.removeEventListener('dragleave', leave)
      window.removeEventListener('drop', drop)
    }
  }, [])

  // An upload the person cancelled isn't one that "didn't finish".
  const forget = history.forget
  useEffect(() => {
    for (const t of tasks) {
      if (t.status !== 'canceled') continue
      const key = keys.current.get(t.id)
      if (!key) continue
      keys.current.delete(t.id)
      forget(key)
    }
  }, [tasks, forget])

  // Every file has settled (sent, failed or cancelled): the batch is over.
  // Tell the link's subscribers once, with what arrived (the server marks the
  // batch "stopped" when some files never did); the next files, a retry
  // included, start a new batch. Then thank them for what went, and hand the
  // finished rows over to the remembered list; failed rows stay to retry.
  const settled = tasks.length > 0 && s.active === 0 && s.conflicts === 0
  useEffect(() => {
    if (!settled) return
    const sid = sessionRef.current
    sessionRef.current = undefined
    if (sid) void publicApi.finishUploadSession(token, sid, s.done).catch(() => {})
    if (s.done === 0) return
    setThanks(batchOutcome(manager.getSnapshot()))
    manager.clearFinished()
  }, [settled, s.done, manager, token])

  const inTab = new Set(tasks.map((t) => keys.current.get(t.id)))
  const done = history.sent.filter((f) => f.done)
  const unfinished = history.sent.filter((f) => !f.done && !inTab.has(f.key))
  const listed = showAll ? done : done.slice(0, SENT_SHOWN)

  return (
    <div className="public-upload">
      <header className="public-upload-head">
        <p className="public-eyebrow">Upload files</p>
        <h1 className="public-title public-title-xl">{folder.name}</h1>
        {/* What the sender wrote for them, if anything: nothing else is said here. */}
        <LinkMessage html={info.message} className="public-message public-message-lede" />
        {info.expires_at && <p className="public-closes">This link closes {formatRelative(info.expires_at)}.</p>}
      </header>

      <div className="public-upload-body">

        {thanks && (
          <div className={`public-sent-note${thanks.failed.length + thanks.stopped.length > 0 ? ' is-partial' : ''}`} role="status">
            <span className="thanks-mark">
              <Icon name={thanks.failed.length + thanks.stopped.length > 0 ? 'alert' : 'check'} size={18} strokeWidth={2} />
            </span>
            <div>
              <strong>{thanksHeadline(thanks)}</strong>
              {thanksDetail(thanks).map((line) => (
                <span key={line}>{line}</span>
              ))}
            </div>
          </div>
        )}

        {notifications && (
          <Field label="Your name" hint="Optional. Lets the recipient know who sent these files." htmlFor="public-uploader-name">
            <TextInput
              id="public-uploader-name"
              autoComplete="name"
              maxLength={80}
              value={uploaderName}
              onChange={(e) => setUploaderName(e.target.value)}
            />
          </Field>
        )}

        <div className={`public-drop ${over ? 'is-over' : ''}`} onClick={() => input.current?.click()}>
          <span className="public-drop-icon">
            <Icon name="upload" size={22} />
          </span>
          <strong>{over ? 'Drop to send' : 'Drop files anywhere on this page'}</strong>
          <span className="muted">Keep this page open until they finish.</span>
          <button
            type="button"
            className="btn btn-cta"
            onClick={(e) => {
              e.stopPropagation()
              input.current?.click()
            }}
          >
            <span>Choose files</span>
            <span className="btn-cta-tile">
              <Icon name="arrow-right" size={14} strokeWidth={2} />
            </span>
          </button>
        </div>
        <input
          ref={input}
          type="file"
          multiple
          hidden
          onChange={(e) => {
            if (e.target.files) add(fromFileInput(e.target.files).map((f) => f.file))
            e.target.value = ''
          }}
        />

        {held.length > 0 && (
          <div className="public-again" role="alert">
            <div>
              <strong>
                {held.length === 1 ? `“${held[0]!.name}” was already sent from this browser.` : `${held.length} of these were already sent from this browser.`}
              </strong>
              {held.length > 1 && <span className="public-again-names">{held.map((f) => f.name).join(', ')}</span>}
            </div>
            <span className="public-again-actions">
              <Button
                size="s"
                onClick={() => {
                  const files = held
                  setHeld([])
                  send(files)
                }}
              >
                Send again
              </Button>
              <Button size="s" variant="primary" onClick={() => setHeld([])}>
                {held.length === 1 ? 'Skip it' : 'Skip them'}
              </Button>
            </span>
          </div>
        )}

        <UploadPanel manager={manager} tasks={tasks} embedded />

        {unfinished.length > 0 && (
          <section className="public-sent" aria-label="Didn’t finish">
            <header className="public-sent-head">
              <h2>Didn’t finish</h2>
              <span className="muted">Choose the same file again and it carries on from where it stopped.</span>
            </header>
            <ul className="public-sent-list">
              {unfinished.map((f) => (
                <li key={f.key} className="public-sent-row is-unfinished">
                  <FileIcon kind="file" mime="" name={f.name} />
                  <span className="public-sent-name">{f.name}</span>
                  <span className="muted">{formatBytes(f.size)}</span>
                  <button type="button" className="icon-btn" aria-label={`Remove ${f.name} from this list`} title="Remove from this list" onClick={() => history.forget(f.key)}>
                    <Icon name="x" size={15} />
                  </button>
                </li>
              ))}
            </ul>
          </section>
        )}

        {done.length > 0 && (
          <section className="public-sent" aria-label="Already sent from this browser">
            <header className="public-sent-head">
              <h2>Already sent from this browser</h2>
              <span className="muted">
                {plural(done.length, 'file')}, {formatBytes(done.reduce((n, f) => n + f.size, 0))}
              </span>
              <button type="button" className="link-btn" title="Forgets this list on this device. The uploaded files remain on the server." onClick={history.clear}>
                Clear list
              </button>
            </header>
            <ul className="public-sent-list">
              {listed.map((f) => (
                <li key={f.key} className="public-sent-row">
                  <FileIcon kind="file" mime="" name={f.name} />
                  <span className="public-sent-name">{f.name}</span>
                  <span className="muted">{formatBytes(f.size)}</span>
                  <span className="public-sent-when">
                    <Icon name="check" size={14} strokeWidth={2} />
                    {formatRelative(f.at)}
                  </span>
                </li>
              ))}
            </ul>
            {done.length > SENT_SHOWN && (
              <button type="button" className="link-btn public-sent-more" onClick={() => setShowAll(!showAll)}>
                {showAll ? 'Show fewer' : `Show all ${done.length}`}
              </button>
            )}
            <p className="public-sent-foot">This list is kept on this device only, so you can see what you’ve already sent.</p>
          </section>
        )}
      </div>
    </div>
  )
}
