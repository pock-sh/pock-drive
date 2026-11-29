import { useEffect, useId, useRef, useState, type DragEvent, type ReactNode } from 'react'
import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { bareMime } from '../extensions/match'
import { api, coverUrl, downloadUrl, previewThumbUrl } from '../api/client'
import { flatten, keys } from '../api/queries'
import type { DriveNode, Version } from '../api/types'
import { useNodeActions } from '../lib/actions'
import { COVER_ACCEPT, isCoverCandidate, useCoverActions } from '../lib/covers'
import { dragHasFiles } from '../lib/dnd'
import { KIND_LABEL, ROLE_LABEL, fileKind, formatBytes, formatDateTime, formatRelative, kindLabel, plural } from '../lib/format'
import { copyText } from '../lib/keys'
import { capabilities, isBroken, resolveNode } from '../lib/shortcuts'
import { EventRow } from './Activity'
import { AskFolder } from './AskFolder'
import { IndexLine } from './IndexStatus'
import { RelatedFiles } from './RelatedFiles'
import { ConfirmDialog } from './Dialog'
import { FileIcon } from './FileIcon'
import { ProtectionActions, ProtectionRows } from './FolderProtection'
import { GeneratedAction, GeneratedRows } from './Generated'
import { Icon } from './Icon'
import { Preview } from './Preview'
import type { BrowserMode } from './NodeBrowser'
import { PinButton } from './PinButton'
import { LocationRow } from './Places'
import { toast } from './Toast'
import { ArchiveBadge, ArchiveSection, RestoreDialog } from './Archive'
import { archiveLine, needsRestore, useArchiveEnabled } from '../lib/archive'
import { generatedSize, isGenerated } from '../lib/generated'
import { ManagedRow } from './Managed'
import { ManagedFolderRow } from './ManagedFolder'
import { TagsSection, taggable } from './Tags'
import { Badge, Button, ErrorState, IconButton, Spinner, Switch } from './ui'

export type DetailsTarget = { kind: 'none' } | { kind: 'many'; nodes: DriveNode[] } | { kind: 'node'; node: DriveNode; isCurrentFolder?: boolean }

type Tab = 'details' | 'versions' | 'activity'

export function DetailsPanel({
  target,
  mode,
  onClose,
  onShare,
  onPreview,
  onDownload,
  onCopyLink,
  onShowOriginal,
  onRetarget,
  canRetarget,
  onTrash,
}: {
  target: DetailsTarget
  mode: BrowserMode
  onClose: () => void
  onShare: (n: DriveNode) => void
  onPreview: (n: DriveNode) => void
  onDownload: (n: DriveNode) => void
  onCopyLink: (n: DriveNode) => void
  onShowOriginal?: (n: DriveNode) => void
  /** "Change target…" on a shortcut, offered where canRetarget says the person may. */
  onRetarget?: (n: DriveNode) => void
  canRetarget?: (n: DriveNode) => boolean
  onTrash?: (n: DriveNode) => void
}) {
  return (
    <aside className="details" aria-label="Details">
      {target.kind === 'none' && (
        <>
          <PanelHead title="Details" onClose={onClose} />
          <p className="details-empty">Select an item to see its preview, history and who it’s shared with.</p>
        </>
      )}
      {target.kind === 'many' && <ManyDetails nodes={target.nodes} onClose={onClose} />}
      {target.kind === 'node' && (
        <NodeDetails
          key={target.node.id}
          node={target.node}
          isCurrentFolder={!!target.isCurrentFolder}
          trashed={mode === 'trash'}
          onClose={onClose}
          onShare={onShare}
          onPreview={onPreview}
          onDownload={onDownload}
          onCopyLink={onCopyLink}
          onShowOriginal={onShowOriginal}
          onRetarget={onRetarget && canRetarget?.(target.node) ? onRetarget : undefined}
          onTrash={onTrash}
        />
      )}
    </aside>
  )
}

function PanelHead({ title, onClose, node }: { title: string; onClose: () => void; node?: DriveNode }) {
  return (
    <header className="details-head">
      {node && <HeadIcon node={node} />}
      <h2 className="details-title" title={title}>
        {title}
      </h2>
      <IconButton icon="x" label="Close details" onClick={onClose} />
    </header>
  )
}

/** A shortcut shows its original's icon with the corner arrow (or the broken-link badge). */
function HeadIcon({ node }: { node: DriveNode }) {
  const shown = resolveNode(node) ?? node
  const badge = node.kind === 'shortcut' ? (isBroken(node) ? 'broken' : 'shortcut') : undefined
  return <FileIcon kind={shown.kind} mime={shown.mime ?? ''} name={shown.name} size={22} restricted={shown.restricted} badge={badge} generated={!!node.generated} />
}

function ManyDetails({ nodes, onClose }: { nodes: DriveNode[]; onClose: () => void }) {
  const files = nodes.filter((n) => n.kind === 'file')
  const shortcuts = nodes.filter((n) => n.kind === 'shortcut').length
  const folders = nodes.length - files.length - shortcuts
  const size = files.reduce((s, n) => s + n.size, 0)
  return (
    <>
      <PanelHead title={`${plural(nodes.length, 'item')} selected`} onClose={onClose} />
      <dl className="info">
        {files.length > 0 && <InfoRow label="Files">{plural(files.length, 'file')}</InfoRow>}
        {folders > 0 && <InfoRow label="Folders">{plural(folders, 'folder')}</InfoRow>}
        {shortcuts > 0 && <InfoRow label="Shortcuts">{plural(shortcuts, 'shortcut')}</InfoRow>}
        {files.length > 0 && <InfoRow label="Total size">{formatBytes(size)}</InfoRow>}
      </dl>
    </>
  )
}

function NodeDetails({
  node,
  isCurrentFolder,
  trashed,
  onClose,
  onShare,
  onPreview,
  onDownload,
  onCopyLink,
  onShowOriginal,
  onRetarget,
  onTrash,
}: {
  node: DriveNode
  isCurrentFolder: boolean
  trashed: boolean
  onClose: () => void
  onShare: (n: DriveNode) => void
  onPreview: (n: DriveNode) => void
  onDownload: (n: DriveNode) => void
  onCopyLink: (n: DriveNode) => void
  onShowOriginal?: (n: DriveNode) => void
  onRetarget?: (n: DriveNode) => void
  onTrash?: (n: DriveNode) => void
}) {
  const isFile = node.kind === 'file'
  // Generated: read-only, no sharing, cover, versions or questions of its own; how it's made instead.
  const made = isGenerated(node)
  if (node.kind === 'shortcut') {
    return (
      <>
        <PanelHead title={node.name} node={node} onClose={onClose} />
        <NodeTabs node={node} isCurrentFolder={false}>
          {(
            <ShortcutInfo node={node} trashed={trashed} onPreview={onPreview} onDownload={onDownload} onShowOriginal={onShowOriginal} onRetarget={onRetarget} onTrash={onTrash} />
          )}
        </NodeTabs>
      </>
    )
  }
  return (
    <>
      <PanelHead title={node.name} node={node} onClose={onClose} />
      {/* The panel shows listed nodes and the open folder (GET /nodes/{id}). */}
      <NodeTabs node={node} isCurrentFolder={isCurrentFolder} tagsFromListing after={isFile && !trashed && !made ? <RelatedFiles node={node} /> : undefined}>
        {isFile && !trashed && (
          <div className="details-preview">
            <Preview node={node} />
          </div>
        )}
        {node.kind === 'folder' && !trashed && !made && <CoverSection folder={node} />}
        {!trashed && (
          <div className="details-actions">
            {isFile && (
              <Button size="s" icon="eye" onClick={() => onPreview(node)} disabled={!node.can.read}>
                Open
              </Button>
            )}
            {/* Not the whole drive as one zip, and a generated folder isn't zipped at all. */}
            {(isFile || (node.parent_id && !made)) && (
              <Button size="s" icon="download" onClick={() => onDownload(node)} disabled={!node.can.read} title={isFile ? undefined : 'Download this folder as a zip'}>
                Download
              </Button>
            )}
            {made && <GeneratedAction node={node} />}
            {!made && (
              <Button size="s" icon="share" onClick={() => onShare(node)}>
                {node.can.share ? 'Share' : 'Access'}
              </Button>
            )}
            <Button size="s" icon="link" variant="ghost" onClick={() => onCopyLink(node)}>
              Copy link
            </Button>
            <PinButton node={node} />
            {node.kind === 'folder' && !made && <ProtectionActions node={node} />}
          </div>
        )}
        {node.kind === 'folder' && !trashed && node.can.read && !made && <AskFolder key={node.id} folder={node} />}
      </NodeTabs>
    </>
  )
}


function ShortcutInfo({
  node,
  trashed,
  onPreview,
  onDownload,
  onShowOriginal,
  onRetarget,
  onTrash,
}: {
  node: DriveNode
  trashed: boolean
  onPreview: (n: DriveNode) => void
  onDownload: (n: DriveNode) => void
  onShowOriginal?: (n: DriveNode) => void
  onRetarget?: (n: DriveNode) => void
  onTrash?: (n: DriveNode) => void
}) {
  const t = node.target
  const retarget = !trashed && onRetarget && (
    <Button size="s" icon="shortcut" variant="ghost" onClick={() => onRetarget(node)}>
      Change target…
    </Button>
  )
  if (!t) {
    return (
      <div className="sc-broken" role="note">
        <Icon name="link-broken" size={18} />
        <div>
          <strong>Original is unavailable</strong>
          <p>It was moved to trash or deleted, or it isn’t shared with you. The shortcut works again if the original comes back or is shared with you.</p>
          {!trashed && !node.sealed && onTrash && node.can.delete && (
            <Button size="s" variant="danger-ghost" icon="trash" onClick={() => onTrash(node)}>
              Delete shortcut
            </Button>
          )}
          {retarget}
        </div>
      </div>
    )
  }
  const caps = capabilities(node)
  return (
    <>
      {t.kind === 'file' && !trashed && (
        <div className="details-preview">
          <Preview node={t} />
        </div>
      )}
      {t.kind === 'folder' && !trashed && <CoverSection folder={t} readOnly />}
      <dl className="info sc-info">
        <InfoRow label="Shortcut to">
          <span className="sc-target">
            <FileIcon kind={t.kind} mime={t.mime ?? ''} name={t.name} size={16} restricted={t.restricted} />
            <span className="sc-target-name">{t.name}</span>
          </span>
        </InfoRow>
      </dl>
      {!trashed && (
        <div className="details-actions">
          {t.kind === 'file' && (
            <Button size="s" icon="eye" onClick={() => onPreview(node)} disabled={!t.can.read}>
              Open
            </Button>
          )}
          {caps.download && (t.kind === 'file' || t.parent_id) && (
            <Button size="s" icon="download" onClick={() => onDownload(node)} title={t.kind === 'file' ? undefined : 'Download the folder as a zip'}>
              Download
            </Button>
          )}
          {onShowOriginal && (
            <Button size="s" icon="shortcut" variant="ghost" onClick={() => onShowOriginal(node)}>
              Show original
            </Button>
          )}
          {retarget}
        </div>
      )}
    </>
  )
}

/**
 * A folder's cover: shown when set; pick, replace or remove with can.write,
 * or drop an image file on it. The drop is the cover's own: the browser's
 * upload drop ignores this area (data-cover-drop).
 */
function CoverSection({ folder, readOnly }: { folder: DriveNode; readOnly?: boolean }) {
  const covers = useCoverActions()
  const input = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState<'set' | 'remove' | null>(null)
  const [failed, setFailed] = useState<string | null>(null)
  const [over, setOver] = useState(false)
  const editable = !readOnly && capabilities(folder).cover
  const shown = !!folder.cover_id && failed !== folder.cover_id
  // No custom cover: a thumbnail.png inside stands in.
  const standIn = !folder.cover_id && folder.thumbnail_from && failed !== folder.thumbnail_from.version_id ? folder.thumbnail_from : null
  if (!editable && !shown && !standIn) return null

  const run = async (kind: 'set' | 'remove', p: () => Promise<boolean>) => {
    setBusy(kind)
    try {
      await p()
    } finally {
      setBusy(null)
    }
  }
  const setFrom = (file: File | undefined | null) => {
    if (file) void run('set', () => covers.fromFile(folder, file))
  }
  const drop = editable
    ? {
        'data-cover-drop': '',
        onDragOver: (e: DragEvent) => {
          if (!dragHasFiles(e)) return
          e.preventDefault()
          e.dataTransfer.dropEffect = busy ? 'none' : 'copy'
          setOver(true)
        },
        onDragLeave: (e: DragEvent) => {
          if (!(e.currentTarget as Node).contains(e.relatedTarget as Node | null)) setOver(false)
        },
        onDrop: (e: DragEvent) => {
          if (!dragHasFiles(e)) return
          e.preventDefault()
          setOver(false)
          if (busy) return
          const files = Array.from(e.dataTransfer.files)
          const img = files.find((f) => isCoverCandidate(f))
          if (!img) toast('Drop an image to use it as the cover.', { tone: 'danger' })
          else setFrom(img)
        },
      }
    : {}

  return (
    <section className={`cover ${over ? 'is-over' : ''} ${busy ? 'is-busy' : ''}`} aria-label="Folder cover" aria-busy={!!busy} {...drop}>
      {shown ? (
        <img className="cover-img" src={coverUrl(folder)} alt={`Cover of ${folder.name}`} onError={() => setFailed(folder.cover_id ?? null)} />
      ) : standIn ? (
        <img className="cover-img" src={previewThumbUrl(standIn)} alt={`Cover of ${folder.name}, from its thumbnail image`} onError={() => setFailed(standIn.version_id)} />
      ) : (
        <button type="button" className="cover-empty" onClick={() => input.current?.click()} disabled={!!busy}>
          <Icon name="image" size={20} />
          <span>Add a cover</span>
          <span className="cover-hint">Choose or drop an image</span>
        </button>
      )}
      {busy && (
        <div className="cover-busy" role="status">
          <Spinner size={14} />
          {busy === 'set' ? 'Setting cover…' : 'Removing cover…'}
        </div>
      )}
      {over && !busy && <div className="cover-drop">Drop to use as the cover</div>}
      {editable && standIn && (
        <div className="cover-actions">
          <Button size="s" variant="ghost" icon="image" onClick={() => input.current?.click()} disabled={!!busy}>
            Set a cover
          </Button>
        </div>
      )}
      {editable && folder.auto_thumbnail !== undefined && (
        <div className="cover-auto">
          <Switch
            checked={folder.auto_thumbnail}
            onChange={(v) => void covers.autoThumbnail(folder, v)}
            label="Use thumbnail.png"
            description="A thumbnail.png (or .jpg, .webp) in this folder is its cover when there’s no other, and the picture for files here that have no preview."
          />
        </div>
      )}
      {editable && shown && (
        <div className="cover-actions">
          <Button size="s" variant="ghost" icon="image" onClick={() => input.current?.click()} disabled={!!busy}>
            Change cover
          </Button>
          <Button size="s" variant="ghost" icon="x" onClick={() => void run('remove', () => covers.remove(folder))} disabled={!!busy}>
            Remove
          </Button>
        </div>
      )}
      {editable && (
        <input
          ref={input}
          type="file"
          accept={COVER_ACCEPT}
          hidden
          onChange={(e) => {
            const f = e.target.files?.[0]
            e.target.value = ''
            setFrom(f)
          }}
        />
      )}
    </section>
  )
}

/** Details / Versions / Activity for one item. `children` goes above the info list on the Details tab, `after` below it. */
/** `tagsFromListing`: `node` came from a listing or GET /nodes/{id}, so a missing `tags` field means none (see TagsSection). */
export function NodeTabs({
  node,
  isCurrentFolder = false,
  tagsFromListing = false,
  children,
  after,
}: {
  node: DriveNode
  isCurrentFolder?: boolean
  tagsFromListing?: boolean
  children?: ReactNode
  after?: ReactNode
}) {
  const [tab, setTab] = useState<Tab>('details')
  const uid = useId()
  const isFile = node.kind === 'file'
  // A generated entry has no versions or activity of its own (reads are recorded on its item).
  const made = !!node.generated
  const tabs: { id: Tab; label: string }[] = made
    ? [{ id: 'details', label: 'Details' }]
    : [{ id: 'details', label: 'Details' }, ...(isFile ? [{ id: 'versions' as Tab, label: 'Versions' }] : []), { id: 'activity', label: 'Activity' }]
  const current = tabs.some((t) => t.id === tab) ? tab : 'details'
  return (
    <>
      <div className="tabs" role="tablist" aria-label="Detail sections">
        {tabs.map((t) => (
          <button
            key={t.id}
            type="button"
            role="tab"
            id={`${uid}-tab-${t.id}`}
            aria-selected={current === t.id}
            aria-controls={`${uid}-panel`}
            className={`tab ${current === t.id ? 'is-on' : ''}`}
            onClick={() => setTab(t.id)}
          >
            {t.label}
          </button>
        ))}
      </div>
      <div className="details-body" role="tabpanel" id={`${uid}-panel`} aria-labelledby={`${uid}-tab-${current}`}>
        {current === 'details' && (
          <>
            {children}
            <Info node={node} isCurrentFolder={isCurrentFolder} />
            {!made && <ArchiveSection node={node} />}
            {/* Keyed: a hint or half-typed tag belongs to one node, never the next. */}
            {taggable(node) && !made && <TagsSection key={node.id} node={node} fromListing={tagsFromListing} />}
            {after}
          </>
        )}
        {current === 'versions' && <Versions node={node} />}
        {current === 'activity' && <ActivityList nodeId={node.id} />}
      </div>
    </>
  )
}

function InfoRow({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="info-row">
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  )
}

function Info({ node, isCurrentFolder }: { node: DriveNode; isCurrentFolder: boolean }) {
  const shortcut = node.kind === 'shortcut'
  const shown = resolveNode(node)
  const k = shown ? fileKind(shown.kind, shown.mime, shown.name) : null
  const v = node.current_version
  return (
    <dl className="info">
      <InfoRow label="Kind">
        {shortcut
          ? k
            ? `Shortcut to ${KIND_LABEL[k].toLowerCase()}`
            : 'Shortcut'
          : kindLabel(node.kind, node.mime, node.name)}
        {node.generated && <span className="info-sub">Generated, read-only</span>}
        {/* "application/octet-stream" only says the type wasn't known: the kind above says more. */}
        {node.kind === 'file' && node.mime && bareMime(node.mime) !== 'application/octet-stream' && <span className="info-sub">{node.mime}</span>}
      </InfoRow>
      {node.kind === 'folder' && !node.generated && <ProtectionRows node={node} />}
      {isGenerated(node) && <GeneratedRows node={node} />}
      {shortcut && shown?.kind === 'file' && <InfoRow label="Size">{formatBytes(shown.size)}</InfoRow>}
      {node.kind === 'file' && (
        <InfoRow label="Size">
          {node.generated ? generatedSize(node) : formatBytes(node.size)}
          {node.generated && !node.generated.size_exact && <span className="info-sub">estimate</span>}
        </InfoRow>
      )}
      {v && <InfoRow label="Version">v{v.number}</InfoRow>}
      {/* A generated entry isn't edited or created by anyone: "Last made" says when. */}
      {!node.generated && (
        <>
          <InfoRow label="Modified">
            <span title={formatDateTime(node.updated_at)}>{formatRelative(node.updated_at, undefined, { past: true })}</span>
            {node.updated_by?.name && <span className="info-sub">by {node.updated_by.name}</span>}
          </InfoRow>
          <InfoRow label="Created">
            <span title={formatDateTime(node.created_at)}>{formatDateTime(node.created_at)}</span>
            {node.created_by?.name && <span className="info-sub">by {node.created_by.name}</span>}
          </InfoRow>
        </>
      )}
      <InfoRow label="Your access">
        {ROLE_LABEL[node.role]}
        {node.restricted && (
          <Badge tone="warn" icon="lock" title="Access from parent folders stops at this folder">
            Restricted
          </Badge>
        )}
      </InfoRow>
      {node.managed && <ManagedRow node={{ ...node, managed: node.managed }} />}
      {node.managed_tree && <ManagedFolderRow node={{ ...node, managed_tree: node.managed_tree }} />}
      {node.kind === 'file' && !node.generated && (
        <InfoRow label="Search">
          <IndexLine node={node} />
        </InfoRow>
      )}
      {!node.trashed_at && !node.generated && <LocationRow node={node} />}
      {node.trashed_at && <InfoRow label="Trashed">{formatDateTime(node.trashed_at)}</InfoRow>}
      {/* A shortcut has no link of its own to hand out. */}
      {!shortcut && (
      <div className="info-row info-uri">
        <dt>{isCurrentFolder ? 'Link to this folder' : 'Link'}</dt>
        <dd>
          <code className="uri" title={node.uri}>
            {node.uri}
          </code>
          <IconButton
            icon="copy"
            label="Copy link"
            size={15}
            onClick={async () => toast((await copyText(node.uri)) ? 'Link copied. It keeps working after renames and moves.' : 'Couldn’t copy the link.')}
          />
        </dd>
      </div>
      )}
    </dl>
  )
}

export function Versions({ node }: { node: DriveNode }) {
  const actions = useNodeActions()
  const archiveOn = useArchiveEnabled()
  const q = useQuery({ queryKey: keys.versions(node.id), queryFn: () => api.versions(node.id) })
  const [restoring, setRestoring] = useState<Version | null>(null)
  const [busy, setBusy] = useState(false)
  const [asking, setAsking] = useState<Version | null>(null)
  if (q.isPending) return <Spinner label="Loading versions" />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  const items = [...q.data.items].sort((a, b) => b.number - a.number)
  if (items.length === 0) return <p className="details-empty">No versions yet.</p>
  const currentId = node.current_version?.id ?? items[0]!.id
  const nextNumber = items[0]!.number + 1
  return (
    <>
      <ol className="versions">
        {items.map((v) => {
          const current = v.id === currentId
          const deep = needsRestore(v.archive)
          return (
            <li key={v.id} className="version">
              <span className="version-num">v{v.number}</span>
              <div className="version-main">
                <span>
                  {formatDateTime(v.created_at)}
                  {current && <Badge tone="accent">Current</Badge>}
                  <ArchiveBadge archive={v.archive} />
                </span>
                <span className="version-meta">
                  {formatBytes(v.size)}
                  {v.created_by?.name ? `, by ${v.created_by.name}` : ''}
                </span>
                {deep && v.archive && (
                  <span className="version-archive">
                    {v.archive.state === 'restoring' ? (
                      archiveLine(v.archive)
                    ) : (
                      <>
                        In deep archive. Restore it first.{' '}
                        {node.can.read && (
                          <button type="button" className="link-btn" onClick={() => setAsking(v)} aria-label={`Restore v${v.number} from deep archive`}>
                            Restore
                          </button>
                        )}
                      </>
                    )}
                  </span>
                )}
              </div>
              {!current && !node.sealed && node.can.write && (
                <Button size="s" variant="ghost" icon="restore" onClick={() => setRestoring(v)} disabled={deep} title={deep ? 'Restore it from deep archive first' : `Make v${v.number} the current version`}>
                  Restore
                </Button>
              )}
              {deep ? (
                <span className="icon-btn" role="link" aria-disabled="true" aria-label={`Download version ${v.number}`} title="Restore this file to download it">
                  <Icon name="download" size={16} />
                </span>
              ) : (
                <a
                  className="icon-btn"
                  href={downloadUrl(node.id, { version: v.id })}
                  download
                  aria-label={`Download version ${v.number}`}
                  title={`Download v${v.number}`}
                  onClick={
                    archiveOn
                      ? (e) => {
                          // The cached version may predate an archive by policy: check with the server first.
                          e.preventDefault()
                          void actions.downloadVersion(node, v)
                        }
                      : undefined
                  }
                >
                  <Icon name="download" size={16} />
                </a>
              )}
            </li>
          )
        })}
      </ol>
      {asking && <RestoreDialog node={node} version={asking.id} onClose={() => setAsking(null)} />}
      {!node.can.write && items.length > 1 && <p className="versions-note">Editors of this file can restore an earlier version.</p>}
      <ConfirmDialog
        open={!!restoring}
        onClose={() => setRestoring(null)}
        title={restoring ? `Restore v${restoring.number}?` : 'Restore?'}
        confirmLabel="Restore"
        busy={busy}
        onConfirm={async () => {
          if (!restoring) return
          setBusy(true)
          const ok = await actions.restoreVersion(node, restoring)
          setBusy(false)
          if (ok) setRestoring(null)
        }}
      >
        {restoring && (
          <p>
            This adds v{nextNumber} with the contents of v{restoring.number} from {formatDateTime(restoring.created_at)}. Nothing is lost: every version stays in the history, and people with a link see the restored file.
          </p>
        )}
      </ConfirmDialog>
    </>
  )
}

/** Empty pages read through on their own before the person is asked to go on. */
const EMPTY_RUN = 5

/**
 * A node's activity, newest first. The server leaves out events on items
 * the caller can't read, a window at a time, so a page can be short or
 * empty and still have more after it: only a missing cursor is the end.
 * Empty pages are read through on their own, up to EMPTY_RUN in a row for
 * each time the person asks, then "Show earlier activity" goes on.
 */
export function ActivityList({ nodeId }: { nodeId: string }) {
  const [routine, setRoutine] = useState(false)
  // How many pages were loaded when the person last asked for more.
  const [askedAt, setAskedAt] = useState(0)
  const q = useInfiniteQuery({
    queryKey: keys.activity(nodeId, routine),
    queryFn: ({ pageParam }) => api.activity(nodeId, { cursor: pageParam, include_routine: routine || undefined }),
    initialPageParam: null as string | null,
    getNextPageParam: (p) => p.next_cursor ?? undefined,
  })
  const events = flatten(q.data)
  const pages = q.data?.pages ?? []
  let emptyRun = 0
  for (let i = pages.length - 1; i >= askedAt && pages[i]!.items.length === 0; i--) emptyRun++
  const reading = emptyRun > 0 && emptyRun < EMPTY_RUN && q.hasNextPage && !q.isFetchNextPageError
  useEffect(() => {
    if (reading && !q.isFetching) void q.fetchNextPage()
  }, [reading, q])
  const earlier = () => {
    setAskedAt(pages.length)
    void q.fetchNextPage()
  }
  return (
    <div className="activity">
      <div className="activity-head">
        <Switch
          checked={routine}
          onChange={(v) => {
            setRoutine(v)
            setAskedAt(0)
          }}
          label="Show views and listings"
        />
      </div>
      {q.isPending || (events.length === 0 && reading) ? (
        <Spinner label="Loading activity" />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : events.length === 0 ? (
        !q.hasNextPage && <p className="details-empty">No activity yet.</p>
      ) : (
        <ol className="events">
          {events.map((e) => (
            <EventRow key={e.id} event={e} />
          ))}
        </ol>
      )}
      {q.hasNextPage && !(events.length === 0 && reading) && (
        <Button size="s" variant="ghost" busy={q.isFetchingNextPage} onClick={earlier}>
          Show earlier activity
        </Button>
      )}
    </div>
  )
}
