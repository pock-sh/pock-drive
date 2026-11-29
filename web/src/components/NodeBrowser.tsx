import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent, type KeyboardEvent as ReactKeyboardEvent, type ReactNode } from 'react'
import { useLocation, useNavigate, useSearchParams } from 'react-router'
import { useQueryClient } from '@tanstack/react-query'
import { api, type SortKey, type SortOrder } from '../api/client'
import { keys, useNode } from '../api/queries'
import type { DriveNode, NodeWithPath, PathSegment } from '../api/types'
import { useNodeActions } from '../lib/actions'
import { collectDrop, dragHasFiles, dropRefusal, fromFileInput } from '../lib/dnd'
import { treeLocked, treeRefusal } from '../lib/managedTree'
import { COVER_ACCEPT, coverSource, useCoverActions } from '../lib/covers'
import { MoveHoverContext, dropEffectFor, dropMode, endNodeDrag, isNodeDrag, judgeNodeDrop, nodeDrag, type DropMode, type DropTarget, type DropVerdict } from '../lib/dragmove'
import { pinKeyTarget, pinnable, usePinActions, usePins } from '../lib/pins'
import { useRecordVisit } from '../lib/visits'
import { downloadLabel, downloadable } from '../lib/download'
import { formatBytes, plural } from '../lib/format'
import { copyText, hasMod, isMacPlatform } from '../lib/keys'
import { driveUrl, joinPath, locationTarget } from '../lib/paths'
import { stepState } from '../lib/preview'
import { clearSelection, emptySelection, reconcile, selectOnly, selectedInOrder, type Selection } from '../lib/selection'
import { useSession } from '../lib/session'
import { capabilities, isBroken, openAction, resolveNode, shownKind, useShowOriginal } from '../lib/shortcuts'
import { usePref } from '../lib/theme'
import { useUploader } from '../lib/uploads'
import { SUGGEST_NOTE, takesChanges } from '../lib/generated'
import { ConfirmDialog } from './Dialog'
import { DetailsPanel, type DetailsTarget } from './DetailsPanel'
import { FileList, type Column, type FileListHandle } from './FileList'
import { FolderPicker } from './FolderPicker'
import { useArchivePolicyMenu } from './Archive'
import { useFolderPolicyMenu } from './FolderPolicy'
import { Icon } from './Icon'
import { processNowItems } from './IndexStatus'
import { Menu, MenuButton, type MenuAnchor, type MenuItem } from './Menu'
import { NewFolderDialog } from './NewFolderDialog'
import { PinButton } from './PinButton'
import { PlacesView } from './Places'
import { PreviewModal } from './PreviewModal'
import { ShareDialog } from './ShareDialog'
import { TagDialog, taggable } from './Tags'
import { LazyTagBoard } from './LazyTagBoard'
import { ColumnPicker, GroupByButton, GroupLimitNote, useTagLayout, type TagViewControls } from './TagColumns'
import { sharingHref } from '../lib/links'
import { toast } from './Toast'
import { Button, ErrorState, IconButton, Segmented, Skeleton } from './ui'
import { useScriptActions } from '../scripts/ActionSlot'

export type BrowserMode = 'folder' | 'collection' | 'trash'

export interface NodeBrowserProps {
  mode: BrowserMode
  folder?: DriveNode
  /** The open folder's ancestors (for refusing moves into a folder's own subfolders). */
  path?: PathSegment[]
  nodes: DriveNode[]
  loading: boolean
  error: unknown
  onRetry: () => void
  hasMore?: boolean
  loadingMore?: boolean
  /** The last page failed: grouping stops loading until Retry. */
  loadMoreError?: boolean
  onLoadMore?: () => void
  sort?: { key: SortKey; order: SortOrder; onChange: (key: SortKey) => void }
  columns: Column[]
  title: ReactNode
  crumbs?: ReactNode
  meta?: ReactNode
  empty: ReactNode
  label: string
  /** ?sel=<id>: select this item and show its details (from search / stable URIs). */
  initialSelect?: string | null
  /** Open the preview at this locator fragment (e.g. "page=3") once selected (?at=). */
  initialFragment?: string | null
  onUp?: () => void
  /**
   * Files have path URLs here (/drive/Projects/plan.pdf#page=3): the preview
   * follows the address instead of ?preview=. previewId is the file the path
   * names; urlFor is a listed item's address (null: none, use ?preview=).
   */
  filePaths?: { previewId: string | null; urlFor: (n: DriveNode) => string | null; folderUrl: string }
  /** Beside the layout controls (the Filter button). */
  toolbarExtra?: ReactNode
  /** Above the list (active filters). */
  listHeader?: ReactNode
  /** A sheet beside the list (the filter panel); it takes its own column on wide screens. */
  aside?: ReactNode
  /** Tag columns, sorting by them, grouping and the board. */
  tagView?: TagViewControls
  /** Extra row-menu items for the selected items (Recently opened: "Remove from recent"). */
  rowItems?: (list: DriveNode[]) => MenuItem[]
}

interface DragState {
  targetId: string | null
  targetName: string
  /** Over something that takes no uploads from here. */
  note?: string
  /** The open folder is generated and takes suggested changes (write-backs). */
  suggest?: boolean
}

interface MoveState {
  id: string
  /** A row in the list, a breadcrumb segment, or (shortcuts only) the open folder itself. */
  where: 'row' | 'crumb' | 'here'
  mode: DropMode
  verdict: DropVerdict
}

function sameMove(a: MoveState | null, b: MoveState) {
  return !!a && a.id === b.id && a.mode === b.mode && a.verdict.ok === b.verdict.ok && (a.verdict.ok ? a.verdict.label : a.verdict.reason) === (b.verdict.ok ? b.verdict.label : b.verdict.reason)
}

export function NodeBrowser(props: NodeBrowserProps) {
  const { mode, folder, nodes } = props
  const navigate = useNavigate()
  const location = useLocation()
  const actions = useNodeActions()
  const { upload } = useUploader()
  const listRef = useRef<FileListHandle>(null)
  const [viewPref, setView] = usePref<'list' | 'grid' | 'map' | 'board'>('view', 'list', ['list', 'grid', 'map', 'board'])
  // The map shows a folder's places; elsewhere (search, trash, shared) it's the list.
  const mapAvailable = mode === 'folder' && !!folder
  const tagView = mode === 'trash' ? undefined : props.tagView
  const groupBy = tagView?.groupBy ?? ''
  // The board exists only while grouped; the grid doesn't group, so grouping shows the list.
  const view = (viewPref === 'map' && !mapAvailable) || (viewPref === 'board' && !groupBy) || (viewPref === 'grid' && groupBy) ? 'list' : viewPref
  // Grouping loads its own pages (up to 1,000); the map shows places, not groups.
  const layout = useTagLayout({
    nodes,
    columns: tagView?.columns ?? [],
    groupBy: view === 'map' ? '' : groupBy,
    hasMore: props.hasMore,
    loadingMore: props.loadingMore,
    loadError: props.loadMoreError,
    onLoadMore: props.onLoadMore,
  })
  const grouped = !!groupBy && view !== 'map'
  const [detailsPref, setDetailsPref] = usePref<'open' | 'closed'>('details', 'closed', ['open', 'closed'])
  const detailsOpen = detailsPref === 'open'
  const [selection, setSelection] = useState<Selection>(emptySelection)
  const [renamingId, setRenamingId] = useState<string | null>(null)
  const [menu, setMenu] = useState<{ anchor: MenuAnchor; node: DriveNode | null } | null>(null)
  const scripts = useScriptActions(mode === 'folder' ? folder : null, menu?.node)
  const [moving, setMoving] = useState<DriveNode[] | null>(null)
  const [copying, setCopying] = useState<DriveNode[] | null>(null)
  const [retargeting, setRetargeting] = useState<DriveNode | null>(null)
  const [retargetTo, setRetargetTo] = useState<{ shortcut: DriveNode; target: { id: string; name: string } } | null>(null)
  const [linking, setLinking] = useState<DriveNode[] | null>(null)
  const [sharing, setSharing] = useState<DriveNode | null>(null)
  const [purging, setPurging] = useState<DriveNode[] | null>(null)
  const [newFolder, setNewFolder] = useState(false)
  const [tagging, setTagging] = useState<DriveNode[] | null>(null)
  const [search, setSearch] = useSearchParams()
  // A link's own locator (?preview=<id>#page=2) counts until the person moves on.
  const [fragment, setFragment] = useState<string | undefined>(() => location.hash.slice(1) || undefined)
  const [drag, setDrag] = useState<DragState | null>(null)
  const [moveOver, setMoveOver] = useState<MoveState | null>(null)
  const qc = useQueryClient()
  const { me } = useSession()
  const covers = useCoverActions()
  const policyMenu = useFolderPolicyMenu()
  const archiveMenu = useArchivePolicyMenu()
  const showOriginal = useShowOriginal()
  const coverInput = useRef<HTMLInputElement>(null)
  const coverFor = useRef<DriveNode | null>(null)
  const pins = usePins()
  const pinActions = usePinActions()
  const pinsAvailable = Array.isArray(pins.data)
  const isPinned = (id: string) => !!pins.data?.some((n) => n.id === id)
  const dragDepth = useRef(0)

  // A move drag ended anywhere (dropped, Esc, left the window): drop the highlight.
  useEffect(() => nodeDrag.subscribe(() => !nodeDrag.get() && setMoveOver(null)), [])
  const fileInput = useRef<HTMLInputElement>(null)
  const dirInput = useRef<HTMLInputElement>(null)

  const ids = useMemo(() => nodes.map((n) => n.id), [nodes])
  const byId = useMemo(() => new Map(nodes.map((n) => [n.id, n])), [nodes])
  // What the preview steps through: files, and shortcuts to files.
  const files = useMemo(() => nodes.filter((n) => shownKind(n) === 'file'), [nodes])

  // Keep the selection valid as the list changes (live updates, deletes).
  useEffect(() => setSelection((s) => reconcile(s, ids)), [ids])

  // --- preview (?preview=<id>, or the file's own path) ----------------------
  // Opening pushes a history entry so Back closes it; stepping replaces it.
  const routed = props.filePaths
  const previewId = mode === 'trash' ? null : (routed?.previewId ?? search.get('preview'))
  useRecordVisit(previewId)
  const pushedPreview = useRef(false)
  useEffect(() => {
    if (!previewId) pushedPreview.current = false
  }, [previewId])
  // On a file's path the locator is the URL's fragment (#page=3, #t=83).
  const shownFragment = routed?.previewId ? location.hash.slice(1) || undefined : fragment

  // The file's own address (other query parameters kept, ?preview= dropped), or null.
  // ?viewer= (the "view as" choice) belongs to the file it was chosen on only.
  const fileHref = useCallback(
    (id: string, frag?: string) => {
      const n = byId.get(id)
      const url = n && routed?.urlFor(n)
      if (!url) return null
      const next = new URLSearchParams(search)
      next.delete('preview')
      if (id !== previewId) next.delete('viewer')
      const qs = next.toString()
      return `${url}${qs ? `?${qs}` : ''}${frag ? `#${frag}` : ''}`
    },
    [byId, routed, search, previewId],
  )

  const openPreview = useCallback(
    (id: string, frag?: string) => {
      setFragment(frag)
      const href = fileHref(id, frag)
      if (href) {
        if (previewId) navigate(href, { replace: true })
        else {
          pushedPreview.current = true
          navigate(href)
        }
        return
      }
      const next = new URLSearchParams(search)
      next.set('preview', id)
      if (id !== previewId) next.delete('viewer')
      if (previewId) setSearch(next, { replace: true })
      else {
        pushedPreview.current = true
        setSearch(next)
      }
    },
    [search, setSearch, previewId, fileHref, navigate],
  )

  // Back to the folder: its address when the preview is a path, else without ?preview= (or ?viewer=).
  const leavePreview = useCallback(() => {
    const next = new URLSearchParams(search)
    next.delete('preview')
    next.delete('viewer')
    if (routed?.previewId) {
      const qs = next.toString()
      navigate(`${routed.folderUrl}${qs ? `?${qs}` : ''}`, { replace: true })
    } else setSearch(next, { replace: true })
  }, [search, setSearch, routed, navigate])

  const closePreview = () => {
    setFragment(undefined)
    if (pushedPreview.current) {
      pushedPreview.current = false
      navigate(-1)
    } else leavePreview()
    requestAnimationFrame(() => listRef.current?.focus())
  }

  // ?preview=<id> (stable links, search) moves on to the file's address once it's listed.
  useEffect(() => {
    if (!routed || routed.previewId) return
    const id = search.get('preview')
    const href = id ? fileHref(id, fragment) : null
    if (href) navigate(href, { replace: true })
  }, [routed, search, fileHref, fragment, navigate])

  // Files the preview steps through: the listing's files, in its current sort.
  const fileIds = useMemo(() => files.map((n) => n.id), [files])
  const listed = previewId ? byId.get(previewId) : undefined
  // Not (yet) in the listing: a deep link to an item further down, or one shared on its own.
  const fetched = useNode(previewId && !listed ? previewId : null)
  const previewItem = listed ?? (fetched.data?.node.id === previewId ? fetched.data.node : undefined)
  // ?preview= may name a shortcut (it keeps the row selected); the modal shows its original.
  const previewNode = previewItem ? (resolveNode(previewItem) ?? undefined) : undefined
  const previewBroken = !!previewItem && isBroken(previewItem)
  const step = stepState(fileIds, previewId ?? '')

  // Keep the previewed file selected and in view behind the modal.
  const followed = useRef<string | null>(null)
  useEffect(() => {
    if (!previewId) {
      followed.current = null
      return
    }
    if (followed.current === previewId) return
    if (byId.has(previewId)) {
      followed.current = previewId
      setSelection(selectOnly(previewId))
      requestAnimationFrame(() => listRef.current?.scrollToId(previewId))
    } else if (props.hasMore && !props.loadingMore) props.onLoadMore?.()
  }, [previewId, byId, props.hasMore, props.loadingMore, props.onLoadMore])

  useEffect(() => {
    // A folder id, or one that isn't readable: drop the parameter.
    if (!previewId) return
    const bad = (!!previewNode && previewNode.kind !== 'file') || previewBroken || fetched.isError
    if (!bad) return
    if (fetched.isError) toast('That file doesn’t exist, or you don’t have access to it.', { tone: 'danger' })
    else if (previewBroken) toast('The original of this shortcut is unavailable.', { tone: 'danger' })
    leavePreview()
  }, [previewId, previewNode?.kind, previewBroken, fetched.isError, leavePreview])

  // Deep link: select an item (and maybe open it) once it's loaded.
  const applied = useRef<string | null>(null)
  useEffect(() => {
    const sel = props.initialSelect
    if (!sel || applied.current === sel) return
    if (byId.has(sel)) {
      applied.current = sel
      setSelection(selectOnly(sel))
      setDetailsPref('open')
      requestAnimationFrame(() => listRef.current?.scrollToId(sel))
      const n = byId.get(sel)!
      // One URL update: drop sel/at, and open the preview at the locator if there is one.
      const next = new URLSearchParams(search)
      next.delete('sel')
      next.delete('at')
      if (props.initialFragment && shownKind(n) === 'file') {
        setFragment(props.initialFragment)
        next.set('preview', sel)
      }
      setSearch(next, { replace: true })
    } else if (props.hasMore && !props.loadingMore) props.onLoadMore?.()
  }, [props.initialSelect, props.initialFragment, byId, props.hasMore, props.loadingMore, props, setDetailsPref, search, setSearch])

  // webkitdirectory isn't in React's attribute types.
  useEffect(() => {
    dirInput.current?.setAttribute('webkitdirectory', '')
    dirInput.current?.setAttribute('directory', '')
  }, [])

  const selected = useMemo(() => selectedInOrder(selection, ids).map((id) => byId.get(id)!), [selection, ids, byId])
  // A managed folder (lib/managedTree.ts) takes new items only from its service, or a confirmed override.
  const canUpload = mode === 'folder' && !!folder?.can.upload && !treeLocked(folder)
  // A generated folder whose rule keeps what you send: files go in as suggested changes; the folder doesn't change.
  const suggests = mode === 'folder' && takesChanges(folder)

  const trashItems = (list: DriveNode[]) => {
    void actions.trash(list)
  }
  // Zips of a selection are named after where they came from.
  const zipName = folder?.name ?? props.label

  /** "Change target…": a drive shortcut the person may edit, in a folder they may add to (when that folder is the one open). */
  const canRetarget = (n: DriveNode) => capabilities(n).retarget && !(mode === 'folder' && !!folder && n.parent_id === folder.id && !folder.can.upload)
  /** Where "Open" on a copy's toast goes: into a copied folder, else its folder with it selected. */
  const showCopy = (n: DriveNode | { id: string; kind: 'folder' }) => {
    const at = (id: string) => (id === me.root_id ? '/' : `/f/${id}`)
    if (n.kind === 'folder') navigate(at(n.id))
    else if ('parent_id' in n && n.parent_id) navigate(`${at(n.parent_id)}?sel=${encodeURIComponent(n.id)}`)
  }

  const open = useCallback(
    (n: DriveNode) => {
      if (mode === 'trash') return
      const a = openAction(n, me.root_id)
      // A subfolder of the open folder: straight to its path URL (others go by permalink, which moves on to theirs).
      const inPlace = n.kind === 'folder'
      const here = mode === 'folder' && folder && inPlace && n.parent_id === folder.id ? locationTarget(location.pathname) : null
      if (here) {
        const segs = [...here.segments, n.name]
        qc.setQueryData(keys.resolve(joinPath(segs)), n)
        navigate(driveUrl(segs))
      } else if (a.kind === 'folder') navigate(a.to)
      else if (a.kind === 'preview') openPreview(a.id)
      else toast('The original of this shortcut was moved to trash, deleted, or isn’t shared with you.', { tone: 'danger' })
    },
    [mode, navigate, openPreview, me.root_id, folder, location.pathname, qc],
  )

  const pickCover = (f: DriveNode) => {
    coverFor.current = f
    coverInput.current?.click()
  }
  const coverItems = (f: DriveNode): MenuItem[] =>
    capabilities(f).cover
      ? [
          { label: f.cover_id ? 'Change cover…' : 'Set cover…', icon: 'image', onSelect: () => pickCover(f) },
          ...(f.cover_id ? [{ label: 'Remove cover', icon: 'x', onSelect: () => void covers.remove(f) } satisfies MenuItem] : []),
        ]
      : []

  const startUpload = (picked: FileList | null) => {
    if (!picked || !folder) return
    void upload({ id: folder.id, name: folder.name }, { files: fromFileInput(picked), emptyDirs: [] }, suggests ? { suggest: true } : undefined)
  }

  const trashOrPurge = (list: DriveNode[]) => {
    // Generated entries go when their rule does, never one by one.
    if (list.length === 0 || list.some((n) => n.generated || n.sealed)) return
    if (mode !== 'trash' && list.some(treeLocked)) return
    if (mode === 'trash') setPurging(list)
    else if (list.every((n) => n.can.delete)) trashItems(list)
  }

  const pinItem = (n: DriveNode): MenuItem[] => {
    if (!pinsAvailable || !pinnable(n)) return []
    const pinned = isPinned(n.id)
    return [{ label: pinned ? 'Unpin from sidebar' : 'Pin to sidebar', icon: pinned ? 'pin-filled' : 'pin', onSelect: () => void pinActions.toggle(n, pinned), shortcut: 'Shift P' }]
  }

  const itemsFor = (target: DriveNode | null): MenuItem[] => {
    if (!target) {
      if (mode !== 'folder' || !folder) return []
      // A generated folder takes nothing in, has no sharing or pin of its own and isn't zipped: only its link.
      if (folder.generated) {
        return [
          { label: 'Copy link to this folder', icon: 'link', onSelect: () => void actions.copyLink(folder) },
          { label: detailsOpen ? 'Hide details' : 'Show details', icon: 'panel', onSelect: () => setDetailsPref(detailsOpen ? 'closed' : 'open'), shortcut: 'Space' },
        ]
      }
      const addItems: MenuItem[] = folder.sealed ? [] : [
        { label: 'New folder', icon: 'folder-plus', onSelect: () => setNewFolder(true), disabled: !canUpload },
        { label: 'Upload files', icon: 'upload', onSelect: () => fileInput.current?.click(), disabled: !canUpload },
        { label: 'Upload a folder', icon: 'folder', onSelect: () => dirInput.current?.click(), disabled: !canUpload },
        ...scripts.newItems,
        'separator',
      ]
      return [
        ...addItems,
        { label: folder.can.share ? 'Share this folder…' : 'See who has access', icon: 'share', onSelect: () => setSharing(folder) },
        { label: 'Copy link to this folder', icon: 'link', onSelect: () => void actions.copyLink(folder) },
        ...pinItem(folder),
        ...coverItems(folder),
        ...policyMenu.items(folder),
        ...archiveMenu.items(folder),
        ...(folder.parent_id ? [{ label: 'Download this folder as zip', icon: 'download', onSelect: () => actions.download([folder]), disabled: !folder.can.read } satisfies MenuItem] : []),
        ...scripts.folderItems,
      ]
    }
    const list = selected.length > 0 && selection.selected.has(target.id) ? selected : [target]
    const many = list.length > 1
    const sealed = list.some((n) => n.sealed)
    // In a managed folder the caller can't override: structure changes are off, and say why.
    const locked = list.find(treeLocked)
    const lockedHint = locked ? `Managed by ${locked.managed_tree!.managed_by.name}` : undefined
    if (mode === 'trash') {
      if (sealed) return []
      return [
        { label: many ? `Restore ${list.length} items` : 'Restore', icon: 'restore', onSelect: () => void actions.restore(list) },
        'separator',
        { label: 'Delete forever…', icon: 'trash', danger: true, onSelect: () => setPurging(list), shortcut: 'Delete' },
      ]
    }
    const allWrite = list.every((n) => n.can.write)
    const allDelete = list.every((n) => n.can.delete)
    // Generated entries are read-only by nature: their write actions are left out, not greyed.
    const fixed = list.some((n) => !!n.generated)
    const caps = capabilities(target)
    const kind = shownKind(target)
    const broken = isBroken(target)
    const items: MenuItem[] = []
    if (!many && caps.open) {
      items.push({ label: kind === 'folder' ? 'Open' : 'Preview', icon: kind === 'folder' ? 'folder' : 'eye', onSelect: () => open(target), shortcut: 'Enter' })
    }
    if (!many && caps.showOriginal) items.push({ label: 'Show original', icon: 'shortcut', onSelect: () => void showOriginal(target) })
    if ((!broken || many) && downloadable(list)) items.push({ label: downloadLabel(list), icon: 'download', onSelect: () => actions.download(list, zipName), disabled: !list.some((n) => capabilities(n).download) })
    items.push('separator')
    if (!many) {
      if (caps.share && !fixed) items.push({ label: target.can.share ? 'Share…' : 'See who has access', icon: 'share', onSelect: () => setSharing(target) })
      if (caps.share && !fixed && (target.can.share || target.can.manage) && target.kind !== 'shortcut') items.push({ label: 'Share links and activity', icon: 'stats', onSelect: () => navigate(sharingHref(target.id)) })
      if (caps.copyLink) items.push({ label: 'Copy link', icon: 'link', onSelect: () => void actions.copyLink(target) })
      const where = routed && target.parent_id === folder?.id ? locationTarget(routed.folderUrl) : null
      if (where) {
        // The path people type or paste back in the path bar (and the mount's folders under it).
        const text = joinPath([...where.segments, target.name])
        items.push({ label: 'Copy path', icon: 'copy', onSelect: () => void copyText(text).then((ok) => toast(ok ? 'Path copied' : 'Couldn’t copy the path', { tone: ok ? 'neutral' : 'danger' })) })
      }
      if (caps.pin) items.push(...pinItem(target))
      items.push(...coverItems(target))
      if (!fixed) items.push(...processNowItems(target, qc))
      if (kind === 'folder' && target.kind === 'folder' && !fixed) items.push(...policyMenu.items(target), ...archiveMenu.items(target))
      // An image becomes the cover of the folder it's in.
      if (mode === 'folder' && folder?.can.write && !folder.sealed && target.parent_id === folder.id && coverSource(target)) {
        items.push({ label: 'Use as folder cover', icon: 'image', onSelect: () => void covers.fromNode(folder, target) })
      }
      if (!fixed && !sealed) {
        items.push('separator')
        items.push({ label: 'Rename', icon: 'pencil', onSelect: () => setRenamingId(target.id), disabled: !target.can.write || !!locked, shortcut: 'F2', hint: lockedHint })
        if (canRetarget(target)) items.push({ label: 'Change target…', icon: 'shortcut', onSelect: () => setRetargeting(target), disabled: !!locked, hint: lockedHint })
      }
    }
    if (!many) items.push(...scripts.rowItems(target))
    if (fixed) {
      items.push({ label: detailsOpen ? 'Hide details' : 'Show details', icon: 'panel', onSelect: () => setDetailsPref(detailsOpen ? 'closed' : 'open'), shortcut: 'Space' })
      return items
    }
    if (list.every((n) => capabilities(n).shortcut)) items.push({ label: many ? `Create ${list.length} shortcuts…` : 'Create shortcut…', icon: 'shortcut', onSelect: () => setLinking(list) })
    if (!sealed) items.push({ label: 'Move to…', icon: 'move', onSelect: () => setMoving(list), disabled: !allWrite || !!locked, hint: lockedHint })
    // Copying out of a seal is fine: the copy isn't sealed.
    if (list.every((n) => capabilities(n).copy)) items.push({ label: many ? `Copy ${list.length} items to…` : 'Copy to…', icon: 'copy', onSelect: () => setCopying(list) })
    if (list.every(taggable)) items.push({ label: many ? `Tag ${list.length} items…` : 'Tag…', icon: 'tag', onSelect: () => setTagging(list), disabled: !allWrite })
    items.push({ label: detailsOpen ? 'Hide details' : 'Show details', icon: 'panel', onSelect: () => setDetailsPref(detailsOpen ? 'closed' : 'open'), shortcut: 'Space' })
    if (props.rowItems) items.push(...props.rowItems(list))
    if (sealed) return items
    items.push('separator')
    items.push({
      label: many ? `Move ${list.length} items to trash` : broken ? 'Delete shortcut' : 'Move to trash',
      icon: 'trash',
      danger: true,
      disabled: !allDelete || !!locked,
      hint: lockedHint,
      onSelect: () => trashItems(list),
      shortcut: isMacPlatform() ? '⌘⌫' : 'Delete',
    })
    return items
  }

  const onKey = (e: ReactKeyboardEvent, f: DriveNode | null) => {
    const target = f ?? selected[0] ?? null
    const mod = hasMod(e)
    if ((e.key === 'Enter' && !mod) || (e.key === 'ArrowDown' && mod)) {
      if (target) {
        e.preventDefault()
        open(target)
      }
    } else if (e.key === ' ') {
      e.preventDefault()
      setDetailsPref(detailsOpen ? 'closed' : 'open')
    } else if (e.key === 'Delete' || (e.key === 'Backspace' && mod)) {
      e.preventDefault()
      trashOrPurge(selected.length ? selected : target ? [target] : [])
    } else if (e.key === 'F2') {
      if (target?.can.write && !target.sealed && !treeLocked(target) && mode !== 'trash') {
        e.preventDefault()
        setRenamingId(target.id)
      }
    } else if (e.key === 'ArrowUp' && mod) {
      if (props.onUp) {
        e.preventDefault()
        props.onUp()
      }
    } else if ((e.key === 'F10' && e.shiftKey) || e.key === 'ContextMenu') {
      e.preventDefault()
      const r = target ? listRef.current?.rowRect(target.id) : null
      setMenu({ anchor: r ? { x: r.left + 48, y: r.bottom } : { x: 280, y: 180 }, node: target })
    } else if (e.key === 'Escape') {
      if (detailsOpen && selection.selected.size === 0) setDetailsPref('closed')
    } else if (e.key === 'P' && e.shiftKey && !mod && !e.altKey) {
      // Pin or unpin the highlighted folder, or this folder when the highlight isn't one.
      const t = pinKeyTarget(target, folder)
      if (pinsAvailable && t) {
        e.preventDefault()
        void pinActions.toggle(t, isPinned(t.id))
      }
    }
  }

  // --- drag and drop upload (files and folders) ---------------------------
  const dropTarget = (e: DragEvent): DragState | null => {
    const refused = (e.target as HTMLElement).closest?.<HTMLElement>('[data-drop-refusal]')
    if (refused?.dataset.dropRefusal) return { targetId: null, targetName: '', note: refused.dataset.dropRefusal }
    const row = (e.target as HTMLElement).closest<HTMLElement>('[data-folder-id]')
    if (row?.dataset.folderId) return { targetId: row.dataset.folderId, targetName: row.dataset.folderName ?? 'folder' }
    if (canUpload && folder) return { targetId: null, targetName: folder.name }
    if (suggests && folder) return { targetId: null, targetName: folder.name, suggest: true }
    const note = folder ? dropRefusal(folder) : null
    return note ? { targetId: null, targetName: '', note } : null
  }
  // --- drag items onto a folder to move them --------------------------------
  // Targets: folder rows/tiles here, and breadcrumb segments. Pinned folders
  // in the sidebar handle their own drops.
  const pathIds = (props.path ?? []).flatMap((s) => (s.id ? [s.id] : []))
  const moveTargetAt = (el: EventTarget | null, dmode: DropMode): (DropTarget & { where: MoveState['where'] }) | null => {
    const hit = (el as HTMLElement | null)?.closest?.<HTMLElement>('[data-drop-folder], [data-drop-crumb]')
    if (!hit) {
      // Shortcuts can go right here, next to their originals (the server picks a free name).
      // Moves can't, so the open folder isn't a move target.
      if (dmode === 'shortcut' && mode === 'folder' && folder && (el as HTMLElement | null)?.closest?.('.browser-list')) {
        return { where: 'here', id: folder.id, name: folder.name || 'Drive', can: folder.can, refusal: treeRefusal(folder) }
      }
      return null
    }
    const rowId = hit.dataset.dropFolder
    if (rowId) {
      const n = byId.get(rowId)
      if (!n) return null
      const ancestors = mode === 'folder' ? [...pathIds, ...(folder ? [folder.id] : [])] : n.parent_id ? [n.parent_id] : []
      return { where: 'row', id: n.id, name: n.name, can: n.can, ancestors, refusal: treeRefusal(n) }
    }
    const id = hit.dataset.dropCrumb!
    const cached = qc.getQueryData<NodeWithPath>(keys.node(id))
    // Learn whether we may add there; until then the server decides.
    if (!cached) void qc.prefetchQuery({ queryKey: keys.node(id), queryFn: () => api.node(id) })
    const index = pathIds.indexOf(id)
    return { where: 'crumb', id, name: hit.dataset.dropName ?? 'folder', can: cached?.node.can, ancestors: index >= 0 ? pathIds.slice(0, index) : undefined, refusal: treeRefusal(cached?.node) }
  }

  const moveDnd = {
    over(e: DragEvent) {
      const items = nodeDrag.get()
      e.preventDefault()
      // Read live: pressing or releasing Alt mid-drag switches between move and shortcut.
      const dmode = dropMode(e)
      const t = items ? moveTargetAt(e.target, dmode) : null
      if (!items || !t) {
        e.dataTransfer.dropEffect = 'none'
        setMoveOver(null)
        return
      }
      const next: MoveState = { id: t.id, where: t.where, mode: dmode, verdict: judgeNodeDrop(items, t, dmode) }
      e.dataTransfer.dropEffect = dropEffectFor(dmode, next.verdict)
      setMoveOver((m) => (sameMove(m, next) ? m : next))
    },
    leave(e: DragEvent) {
      if (!(e.currentTarget as Node).contains(e.relatedTarget as Node | null)) setMoveOver(null)
    },
    drop(e: DragEvent) {
      e.preventDefault()
      const items = nodeDrag.get()
      const dmode = dropMode(e)
      const t = items ? moveTargetAt(e.target, dmode) : null
      setMoveOver(null)
      endNodeDrag()
      if (!items || !t) return
      const verdict = judgeNodeDrop(items, t, dmode)
      if (!verdict.ok) return
      if (dmode === 'shortcut') void actions.shortcut([...items], { id: t.id, name: t.name })
      else void actions.move([...items], { id: t.id, name: t.name })
    },
  }

  // The details panel's cover takes its own image drops; uploads stay out of its way.
  const inCover = (e: DragEvent) => !!(e.target as HTMLElement).closest?.('[data-cover-drop]')

  const dnd =
    mode !== 'trash'
      ? {
          onDragEnter: (e: DragEvent) => {
            if (isNodeDrag(e)) return moveDnd.over(e)
            if (!dragHasFiles(e) || mode !== 'folder') return
            e.preventDefault()
            dragDepth.current++
            setDrag(inCover(e) ? null : (dropTarget(e) ?? { targetId: null, targetName: '' }))
          },
          onDragOver: (e: DragEvent) => {
            if (isNodeDrag(e)) return moveDnd.over(e)
            if (!dragHasFiles(e) || mode !== 'folder') return
            e.preventDefault()
            if (inCover(e)) return setDrag(null)
            const t = dropTarget(e)
            e.dataTransfer.dropEffect = t && !t.note ? 'copy' : 'none'
            setDrag((d) => (d && t && d.targetId === t.targetId && d.note === t.note ? d : (t ?? { targetId: null, targetName: '' })))
          },
          onDragLeave: (e: DragEvent) => {
            if (isNodeDrag(e)) return moveDnd.leave(e)
            if (!dragHasFiles(e) || mode !== 'folder') return
            dragDepth.current = Math.max(0, dragDepth.current - 1)
            if (dragDepth.current === 0) setDrag(null)
          },
          onDrop: (e: DragEvent) => {
            if (isNodeDrag(e)) return moveDnd.drop(e)
            if (!dragHasFiles(e) || mode !== 'folder') return
            e.preventDefault()
            dragDepth.current = 0
            setDrag(null)
            if (inCover(e)) return
            const t = dropTarget(e)
            if (t?.note) return void toast(t.note)
            if (!t || !folder) return
            const target = t.targetId ? { id: t.targetId, name: t.targetName } : { id: folder.id, name: folder.name }
            // Must read the DataTransfer synchronously, inside the event.
            void collectDrop(e.dataTransfer).then((r) => upload(target, r, t.suggest ? { suggest: true } : undefined))
          },
        }
      : {}
  const moveHover = useMemo(() => (moveOver ? { id: moveOver.id, ok: moveOver.verdict.ok } : null), [moveOver])

  const detailsTarget: DetailsTarget =
    selected.length > 1
      ? { kind: 'many', nodes: selected }
      : selected.length === 1
        ? { kind: 'node', node: selected[0]! }
        : folder
          ? { kind: 'node', node: folder, isCurrentFolder: true }
          : { kind: 'none' }

  const selectionSealed = selected.some((n) => n.sealed)
  const totalSelectedSize = selected.reduce((s, n) => s + (n.kind === 'file' ? n.size : 0), 0)
  const one = selected.length === 1 ? selected[0]! : null
  // Toolbar Download: the selection, else the open folder (not the whole drive).
  const downloadTargets = mode === 'trash' ? [] : selected.length > 0 ? selected : folder?.parent_id ? [folder] : []
  // Generated entries aren't zipped: the button stays put (no jump as the selection changes) and says so.
  const zipless = !downloadable(downloadTargets)
  const downloadTitle =
    downloadTargets.length === 0
      ? ''
      : zipless
        ? 'Generated items aren’t zipped: download their files one at a time'
        : selected.length === 0
          ? 'Download this folder as a zip'
          : one && shownKind(one) === 'file'
            ? `Download “${resolveNode(one)!.name}”`
            : downloadLabel(selected)

  return (
    <MoveHoverContext.Provider value={moveHover}>
    <div className={`browser ${detailsOpen ? 'has-details' : ''} ${props.aside ? 'has-aside' : ''}`} {...dnd}>
      <div className="browser-main">
        <header className="titleblock">
          <div className="titleblock-text">
            {props.crumbs}
            <h1 className="titleblock-name">{props.title}</h1>
            {props.meta && <div className="titleblock-meta">{props.meta}</div>}
          </div>
          <div className="toolbar" role="toolbar" aria-label="Folder actions">
            {suggests && (
              <Button icon="upload" onClick={() => fileInput.current?.click()} title={SUGGEST_NOTE}>
                Suggest a change
              </Button>
            )}
            {mode === 'folder' && folder && !folder.generated && (
              <>
                {!folder.sealed && (
                  <>
                    <Button icon="folder-plus" onClick={() => setNewFolder(true)} disabled={!canUpload} title={canUpload ? undefined : (treeRefusal(folder) ?? 'You can’t add to this folder')}>
                      New folder
                    </Button>
                    <MenuButton
                      label="Upload"
                      className="btn btn-primary btn-m"
                      disabled={!canUpload}
                      items={[
                        { label: 'Upload files', icon: 'upload', onSelect: () => fileInput.current?.click() },
                        { label: 'Upload a folder', icon: 'folder', onSelect: () => dirInput.current?.click() },
                      ]}
                    >
                      <Icon name="upload" size={17} />
                      <span>Upload</span>
                    </MenuButton>
                  </>
                )}
                {folder.can.share && <IconButton icon="share" label="Share this folder" onClick={() => setSharing(folder)} />}
                <PinButton node={folder} compact />
              </>
            )}
            {downloadTargets.length > 0 && (
              <Button icon="download" onClick={() => actions.download(downloadTargets, zipName)} disabled={zipless || !downloadTargets.some((n) => capabilities(n).download)} title={downloadTitle} aria-label={zipless ? undefined : downloadTitle}>
                Download
              </Button>
            )}
            {scripts.toolbar}
            <span className="toolbar-sep" />
            {props.toolbarExtra}
            {tagView && <GroupByButton available={layout.available} value={groupBy} onChange={tagView.onGroupBy} />}
            <Segmented
              label="Layout"
              value={view}
              onChange={setView}
              options={[
                { value: 'list', label: 'List', icon: 'list' },
                { value: 'grid', label: 'Grid', icon: 'grid', disabled: !!groupBy, title: groupBy ? 'The grid doesn’t group: use List or Board' : undefined },
                ...(mapAvailable ? [{ value: 'map' as const, label: 'Map', icon: 'map' as const, title: 'Map: everything located in this folder' }] : []),
                ...(groupBy ? [{ value: 'board' as const, label: 'Board', icon: 'board' as const, title: `Board: a column per ${groupBy}` }] : []),
              ]}
            />
            <IconButton icon="panel" label={detailsOpen ? 'Hide details' : 'Show details'} pressed={detailsOpen} onClick={() => setDetailsPref(detailsOpen ? 'closed' : 'open')} />
          </div>
        </header>
        {props.listHeader}
        {tagView && <GroupLimitNote {...layout.note} />}

        <div className="browser-list">
          {props.loading ? (
            <ListSkeleton />
          ) : props.error ? (
            <ErrorState error={props.error} onRetry={props.onRetry} />
          ) : view === 'map' && folder ? (
            <PlacesView folder={folder} onOpen={open} />
          ) : view === 'board' && groupBy ? (
            <LazyTagBoard
              nodes={layout.shown}
              name={groupBy}
              label={`${props.label}, by ${groupBy}`}
              onOpen={open}
              selection={selection}
              onSelectionChange={setSelection}
              onContextMenu={(pos, node) => setMenu({ anchor: pos, node })}
              folderId={tagView?.folderId}
            />
          ) : (
            <FileList
              ref={listRef}
              nodes={layout.nodes}
              view={view === 'grid' ? 'grid' : 'list'}
              selection={selection}
              onSelectionChange={setSelection}
              columns={props.columns}
              sort={props.sort}
              renamingId={renamingId}
              onRename={(n, name) => {
                setRenamingId(null)
                void actions.rename(n, name)
              }}
              onRenameCancel={() => setRenamingId(null)}
              onOpen={open}
              onContextMenu={(pos, node) => setMenu({ anchor: pos, node })}
              onKey={onKey}
              // While grouped the layout loads pages and stops at 1,000; the list mustn't page on past that.
              hasMore={grouped ? false : props.hasMore}
              loadingMore={props.loadingMore}
              onEndReached={grouped ? undefined : props.onLoadMore}
              label={props.label}
              dropTargetId={drag?.targetId ?? (moveOver?.where === 'row' && moveOver.verdict.ok ? moveOver.id : null)}
              refusedId={moveOver?.where === 'row' && !moveOver.verdict.ok ? moveOver.id : null}
              canDrag={mode !== 'trash'}
              empty={props.empty}
              tagColumns={tagView?.columns}
              tagSort={tagView?.sort}
              columnPicker={tagView && view === 'list' ? <ColumnPicker available={layout.available} chosen={tagView.columns} onChange={tagView.onColumns} /> : undefined}
              groups={layout.listGroups}
            />
          )}
          {moveOver && (
            <div className={`drop-hint ${moveOver.verdict.ok ? '' : 'is-refused'}`} aria-hidden="true">
              {!moveOver.verdict.ok && <Icon name="x-circle" size={15} />}
              {moveOver.verdict.ok ? moveOver.verdict.label : moveOver.verdict.reason}
            </div>
          )}
          {drag && mode === 'folder' && !drag.targetId && (
            <div className={`dropzone ${drag.targetName ? '' : 'is-blocked'}`} aria-hidden="true">
              <span className="crop crop-tl" />
              <span className="crop crop-tr" />
              <span className="crop crop-bl" />
              <span className="crop crop-br" />
              <div className="dropzone-label">
                {drag.suggest ? (
                  <>
                    <Icon name="upload" size={22} />
                    <strong>Drop to send to {drag.targetName} as suggested changes</strong>
                    <span>They go for processing. The files shown stay the generated ones.</span>
                  </>
                ) : drag.targetName ? (
                  <>
                    <Icon name="upload" size={22} />
                    <strong>Drop to upload to {drag.targetName}</strong>
                    <span>Folders keep their structure</span>
                  </>
                ) : (
                  <>
                    <Icon name="lock" size={22} />
                    <strong>You can’t upload here</strong>
                    <span>{drag.note ?? 'Ask a manager of this folder for Contributor access'}</span>
                  </>
                )}
              </div>
            </div>
          )}
          {drag?.targetId && <div className="drop-hint" aria-hidden="true">Drop to upload to {drag.targetName}</div>}
        </div>

        {selected.length > 1 && (
          <div className="selbar" role="region" aria-label="Selection">
            <span className="selbar-count">
              {plural(selected.length, 'item')} selected{totalSelectedSize > 0 ? `, ${formatBytes(totalSelectedSize)}` : ''}
            </span>
            {mode === 'trash' ? (
              !selectionSealed && (
                <>
                  <Button size="s" icon="restore" onClick={() => void actions.restore(selected)}>
                    Restore
                  </Button>
                  <Button size="s" variant="danger-ghost" icon="trash" onClick={() => setPurging(selected)}>
                    Delete forever
                  </Button>
                </>
              )
            ) : selected.some((n) => n.generated) ? (
              // Generated entries are read-only and aren't zipped: nothing acts on the selection as a whole.
              <span className="selbar-note">Generated items are read-only and aren’t zipped</span>
            ) : (
              <>
                <Button size="s" icon="download" onClick={() => actions.download(selected, zipName)} title="Download as one zip" disabled={!selected.some((n) => capabilities(n).download)}>
                  Download zip
                </Button>
                {!selectionSealed && (
                  <Button size="s" icon="move" onClick={() => setMoving(selected)} disabled={!selected.every((n) => n.can.write)}>
                    Move
                  </Button>
                )}
                {selected.every(taggable) && (
                  <Button size="s" icon="tag" onClick={() => setTagging(selected)} disabled={!selected.every((n) => n.can.write)} title="Add or remove tags on all of these">
                    Tag…
                  </Button>
                )}
                {!selectionSealed && (
                  <Button size="s" variant="danger-ghost" icon="trash" onClick={() => trashItems(selected)} disabled={!selected.every((n) => n.can.delete)}>
                    Trash
                  </Button>
                )}
              </>
            )}
            <IconButton icon="x" label="Clear selection" size={16} onClick={() => setSelection(clearSelection(selection))} />
          </div>
        )}
      </div>

      {props.aside}
      {detailsOpen && (
        <DetailsPanel
          target={detailsTarget}
          mode={mode}
          onClose={() => {
            setDetailsPref('closed')
            listRef.current?.focus()
          }}
          onShare={(n) => setSharing(n)}
          onPreview={(n) => openPreview(n.id)}
          onDownload={(n) => actions.download([n])}
          onCopyLink={(n) => void actions.copyLink(n)}
          onShowOriginal={(n) => void showOriginal(n)}
          onRetarget={(n) => setRetargeting(n)}
          canRetarget={canRetarget}
          onTrash={(n) => trashItems([n])}
        />
      )}

      <input ref={fileInput} type="file" multiple hidden onChange={(e) => (startUpload(e.target.files), (e.target.value = ''))} />
      <input ref={dirInput} type="file" multiple hidden onChange={(e) => (startUpload(e.target.files), (e.target.value = ''))} />
      <input
        ref={coverInput}
        type="file"
        accept={COVER_ACCEPT}
        hidden
        onChange={(e) => {
          const file = e.target.files?.[0]
          const f = coverFor.current
          e.target.value = ''
          coverFor.current = null
          if (file && f) void covers.fromFile(f, file)
        }}
      />

      {menu && <Menu anchor={menu.anchor} items={itemsFor(menu.node)} label={menu.node ? `Actions for ${menu.node.name}` : 'Folder actions'} onClose={() => setMenu(null)} />}
      {scripts.modal}

      {moving && (
        <FolderPicker
          title={moving.length === 1 ? `Move “${moving[0]!.name}”` : `Move ${moving.length} items`}
          quick
          confirmLabel="Move here"
          startId={folder?.id ?? moving[0]!.parent_id}
          disabledIds={new Set(moving.map((n) => n.id))}
          note="Moved items keep the access given to them directly, and take on the access of their new folder. Check sharing after moving into a restricted folder."
          onClose={() => setMoving(null)}
          onPick={(target) => {
            const list = moving
            setMoving(null)
            void actions.move(list, target)
          }}
        />
      )}

      {copying && (
        <FolderPicker
          title={copying.length === 1 ? `Copy “${copying[0]!.name}”` : `Copy ${copying.length} items`}
          quick
          confirmLabel="Copy here"
          startId={folder?.id ?? copying[0]!.parent_id}
          disabledIds={new Set(copying.filter((n) => n.kind === 'folder').map((n) => n.id))}
          blockedNote="A folder can’t be copied into itself."
          note="The copy takes the access of its new folder. Older versions, tags, sharing, seals and transform rules stay with the original."
          onClose={() => setCopying(null)}
          onPick={(dest) => {
            const list = copying
            setCopying(null)
            void actions.copy(list, dest, showCopy)
          }}
        />
      )}

      {retargeting && (
        <FolderPicker
          pick="item"
          title={`Change where “${retargeting.name}” points`}
          confirmLabel="Choose"
          startId={retargeting.target?.parent_id ?? folder?.id ?? retargeting.parent_id}
          disabledIds={new Set([retargeting.id])}
          blockedNote="A shortcut can’t point at itself."
          requireUpload={false}
          note="Pick a file, or open a folder and choose it."
          onClose={() => setRetargeting(null)}
          onPick={(target) => {
            const shortcut = retargeting
            setRetargeting(null)
            setRetargetTo({ shortcut, target })
          }}
        />
      )}

      {retargetTo && (
        <ConfirmDialog
          open
          title="Change target?"
          confirmLabel="Change target"
          onClose={() => setRetargetTo(null)}
          onConfirm={() => {
            const { shortcut, target } = retargetTo
            setRetargetTo(null)
            void actions.retarget(shortcut, target)
          }}
        >
          <p>
            “{retargetTo.shortcut.name}” points at {retargetTo.shortcut.target ? `“${retargetTo.shortcut.target.name}”` : 'an item that isn’t available'}. It will point at “{retargetTo.target.name}” instead.
          </p>
          <p className="muted">Its name and place stay the same; anyone opening it gets the new target straight away.</p>
        </ConfirmDialog>
      )}

      {tagging && <TagDialog ids={tagging.map((n) => n.id)} nodes={tagging} onClose={() => setTagging(null)} />}

      {linking && (
        <FolderPicker
          title={linking.length === 1 ? `Create a shortcut to “${resolveNode(linking[0]!)?.name ?? linking[0]!.name}”` : `Create ${linking.length} shortcuts`}
          quick
          confirmLabel="Create here"
          startId={folder?.id ?? linking[0]!.parent_id}
          note="A shortcut opens the original. It doesn’t share it: people need access to the original to open it."
          onClose={() => setLinking(null)}
          onPick={(dest) => {
            const list = linking
            setLinking(null)
            void actions.shortcut(list, dest)
          }}
        />
      )}


      {sharing && <ShareDialog node={sharing} onClose={() => setSharing(null)} />}
      {policyMenu.dialog}
      {archiveMenu.dialog}

      {newFolder && folder && (
        <NewFolderDialog
          parent={folder}
          onClose={() => setNewFolder(false)}
          onCreated={(n) => {
            setNewFolder(false)
            setSelection(selectOnly(n.id))
            requestAnimationFrame(() => {
              listRef.current?.scrollToId(n.id)
              listRef.current?.focus()
            })
          }}
        />
      )}

      <ConfirmDialog
        open={!!purging}
        onClose={() => setPurging(null)}
        title={purging && purging.length > 1 ? `Delete ${purging.length} items forever?` : 'Delete forever?'}
        confirmLabel="Delete forever"
        danger
        onConfirm={() => {
          const list = purging ?? []
          setPurging(null)
          void actions.purge(list)
        }}
      >
        <p>
          {purging && purging.length === 1 ? `“${purging[0]!.name}”` : 'These items'} and every version will be deleted. Anyone with a link to {purging && purging.length === 1 ? 'it' : 'them'}{' '}
          loses access. This can’t be undone.
        </p>
      </ConfirmDialog>

      {previewId && previewNode && previewNode.kind === 'file' && (
        <PreviewModal
          node={previewNode}
          tagsFromListing={previewNode === previewItem}
          step={step}
          fragment={shownFragment}
          onStep={(id) => openPreview(id)}
          onClose={closePreview}
          onShare={(n) => setSharing(n)}
          onDownload={(n) => actions.download([n])}
        />
      )}
    </div>
    </MoveHoverContext.Provider>
  )
}

function ListSkeleton() {
  return (
    <div className="fl-skeleton" aria-busy="true" aria-label="Loading">
      {Array.from({ length: 9 }, (_, i) => (
        <div key={i} className="fl-skel-row" style={{ opacity: 1 - i * 0.09 }}>
          <Skeleton width={20} height={20} />
          <Skeleton width={`${38 + ((i * 17) % 30)}%`} />
          <Skeleton width={72} />
          <Skeleton width={56} />
        </div>
      ))}
    </div>
  )
}

