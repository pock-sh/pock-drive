import { useEffect, useMemo, useState } from 'react'
import { flatten, useChildren, useNode } from '../api/queries'
import type { DriveNode } from '../api/types'
import { useSession } from '../lib/session'
import { Dialog } from './Dialog'
import { FileIcon } from './FileIcon'
import { Icon } from './Icon'
import { rememberDestination } from '../lib/destinations'
import { QuickDestinations } from './QuickDestinations'
import { Button, ErrorState, Spinner } from './ui'

/**
 * Browse folders and pick one (move or copy destination, token scope), or
 * with `pick="item"` any file or folder (a shortcut's new target): folders
 * open on click, a file is chosen on click, and confirming with no file
 * chosen picks the open folder.
 */
export function FolderPicker({
  title,
  confirmLabel,
  startId,
  disabledIds,
  blockedNote = 'A folder can’t be moved into itself.',
  note,
  onPick,
  onClose,
  requireUpload = true,
  pick = 'folder',
  quick = false,
}: {
  title: string
  confirmLabel: string
  startId?: string | null
  disabledIds?: ReadonlySet<string>
  /** Shown when the open folder is one of `disabledIds`. */
  blockedNote?: string
  note?: string
  onPick: (folder: { id: string; name: string }) => void
  onClose: () => void
  requireUpload?: boolean
  pick?: 'folder' | 'item'
  /** Show the person's pinned and recently picked folders as one-click chips (move, copy, shortcut). */
  quick?: boolean
}) {
  const { me } = useSession()
  const items = pick === 'item'
  const [currentId, setCurrentId] = useState<string>(startId ?? me.root_id)
  const [chosen, setChosen] = useState<DriveNode | null>(null)
  const node = useNode(currentId)
  const children = useChildren(currentId, 'name', 'asc')
  const all = flatten(children.data)
  const rows = useMemo(() => all.filter((n) => n.kind === 'folder' || (items && !n.generated)), [all, items])

  // Folders (and folder shortcuts) sort first; keep paging only while the last page had no files (all of them when files can be picked).
  const lastPage = children.data?.pages[children.data.pages.length - 1]
  const onlyFolders = lastPage ? lastPage.items.every((n) => n.kind !== 'file') : false
  useEffect(() => {
    if (children.hasNextPage && (onlyFolders || items) && !children.isFetchingNextPage) void children.fetchNextPage()
  }, [children, onlyFolders, items])

  const open = (id: string) => {
    setChosen(null)
    setCurrentId(id)
  }
  const here = node.data?.node
  const path = node.data?.path ?? []
  const blocked = disabledIds?.has(currentId)
  const canPick = chosen ? true : !!here && !blocked && (!requireUpload || here.can.upload) && (!items || !!here.parent_id)
  const picked = chosen ?? here

  return (
    <Dialog
      open
      onClose={onClose}
      title={title}
      size="m"
      footer={
        <>
          {note && <p className="picker-note">{note}</p>}
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" disabled={!canPick} onClick={() => {
              if (!picked) return
              if (quick) rememberDestination(me.user.id, picked.id)
              onPick({ id: picked.id, name: picked.name || 'Drive' })
            }}
            data-autofocus
          >
            {confirmLabel}
          </Button>
        </>
      }
    >
      <nav className="picker-crumbs" aria-label="Folder path">
        {path.map((seg, i) =>
          seg.id ? (
            <span key={seg.id} className="picker-crumb">
              <button type="button" className="link-btn" onClick={() => open(seg.id!)}>
                {i === 0 ? 'Drive' : seg.name}
              </button>
              <Icon name="chevron-right" size={13} />
            </span>
          ) : (
            <span key={`x${i}`} className="picker-crumb muted">
              … <Icon name="chevron-right" size={13} />
            </span>
          ),
        )}
        <strong>{here ? (here.parent_id ? here.name : 'Drive') : '…'}</strong>
      </nav>
      {quick && <QuickDestinations userId={me.user.id} disabledIds={disabledIds} onOpen={open} />}
      <div className="picker-list" role="listbox" aria-label={items ? 'Items' : 'Folders'}>
        {node.isError ? (
          <ErrorState error={node.error} />
        ) : children.isPending ? (
          <div className="picker-loading">
            <Spinner label={items ? 'Loading items' : 'Loading folders'} />
          </div>
        ) : rows.length === 0 ? (
          <p className="picker-empty">
            {items ? 'Nothing inside.' : 'No folders inside.'} {canPick ? `${confirmLabel} to use this one.` : ''}
          </p>
        ) : (
          rows.map((f) => (
            <PickerRow
              key={f.id}
              node={f}
              disabled={!!disabledIds?.has(f.id)}
              selected={chosen?.id === f.id}
              onOpen={() => (f.kind === 'folder' ? open(f.id) : setChosen(chosen?.id === f.id ? null : f))}
            />
          ))
        )}
      </div>
      {!chosen && here && requireUpload && !here.can.upload && <p className="form-error">You can’t add items to this folder.</p>}
      {!chosen && blocked && <p className="form-error">{blockedNote}</p>}
      {items && <p className="picker-note">{chosen ? `Chosen: “${chosen.name}”.` : here?.parent_id ? `No file chosen: ${confirmLabel.toLowerCase()} picks the folder “${here.name}”.` : 'Choose a file, or open a folder.'}</p>}
    </Dialog>
  )
}

function PickerRow({ node, disabled, selected, onOpen }: { node: DriveNode; disabled: boolean; selected: boolean; onOpen: () => void }) {
  const folder = node.kind === 'folder'
  const shown = node.kind === 'shortcut' ? (node.target?.kind === 'folder' ? 'folder' : 'file') : node.kind
  return (
    <button
      type="button"
      role="option"
      aria-selected={selected}
      className={`picker-row${selected ? ' is-selected' : ''}`}
      disabled={disabled}
      onClick={onOpen}
      title={disabled ? (folder ? 'This is one of the items being moved' : 'This can’t be chosen') : folder ? `Open ${node.name}` : `Choose ${node.name}`}
    >
      <FileIcon kind={shown} mime={node.mime ?? ''} name={node.name} restricted={node.restricted} badge={node.kind === 'shortcut' ? 'shortcut' : undefined} />
      <span className="picker-name">{node.name}</span>
      {folder ? <Icon name="chevron-right" size={15} /> : selected ? <Icon name="check" size={15} /> : null}
    </button>
  )
}
