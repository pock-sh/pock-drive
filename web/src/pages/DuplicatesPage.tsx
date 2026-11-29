import { useState } from 'react'
import { useInfiniteQuery } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router'
import { api, thumbnailUrl } from '../api/client'
import { keys, useNode } from '../api/queries'
import type { DuplicateGroup, DuplicateItem, DuplicateKind } from '../api/types'
import { FileIcon } from '../components/FileIcon'
import { FolderPicker } from '../components/FolderPicker'
import { Badge, Button, EmptyState, ErrorState, Segmented, Spinner } from '../components/ui'
import { formatBytes, formatCount, formatRelative, plural } from '../lib/format'
import { useSession } from '../lib/session'

/**
 * Duplicates: sets of exact copies (same bytes, biggest saving first) and of
 * near copies (revisions, re-exports). Admins look across the drive; anyone
 * else picks a folder. Only files the person can open are counted or shown.
 */
export function DuplicatesPage() {
  const { me } = useSession()
  const isAdmin = me.user.base_role === 'admin'
  const [params, setParams] = useSearchParams()
  const kind: DuplicateKind = params.get('kind') === 'near' ? 'near' : 'exact'
  const folder = params.get('folder')
  const [picking, setPicking] = useState(false)
  const folderNode = useNode(folder)
  const scoped = !!folder || isAdmin
  const q = useInfiniteQuery({
    queryKey: keys.duplicates(kind, folder),
    queryFn: ({ pageParam, signal }) => api.duplicates({ kind, folder_id: folder, cursor: pageParam, limit: 50 }, signal),
    initialPageParam: null as string | null,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    enabled: scoped,
    staleTime: 60_000,
  })
  const set = (patch: Record<string, string | null>) => {
    const next = new URLSearchParams(params)
    for (const [k, v] of Object.entries(patch)) {
      if (v) next.set(k, v)
      else next.delete(k)
    }
    setParams(next, { replace: true })
  }
  const first = q.data?.pages[0]
  const groups = q.data?.pages.flatMap((p) => p.groups) ?? []
  const where = folder ? (folderNode.data?.node.parent_id ? folderNode.data.node.name : 'Drive') : 'the whole drive'

  return (
    <div className="dups-page">
      <header className="titleblock">
        <div className="titleblock-text">
          <h1 className="titleblock-name">Duplicates</h1>
          <div className="titleblock-meta">
            {scoped && <span>In {where}</span>}
            {first && kind === 'exact' && (
              <span>
                {plural(first.total_groups, 'set')} · {formatCount(first.total_files)} files · <strong>{formatBytes(first.total_reclaimable)}</strong> could be freed
              </span>
            )}
            {first && kind === 'near' && (
              <span>
                {plural(first.total_groups, 'set')} of near copies · {formatCount(first.total_files)} files
              </span>
            )}
            {q.isFetching && <Spinner size={13} />}
          </div>
        </div>
        <div className="titleblock-actions">
          <Button size="s" variant="ghost" icon="folder" onClick={() => setPicking(true)}>
            {folder ? 'Change folder' : 'Choose a folder'}
          </Button>
          {folder && isAdmin && (
            <Button size="s" variant="ghost" icon="x" onClick={() => set({ folder: null })}>
              Whole drive
            </Button>
          )}
        </div>
      </header>
      <div className="dups-bar">
        <Segmented
          label="Kind of duplicate"
          value={kind}
          onChange={(v) => set({ kind: v === 'near' ? 'near' : null })}
          options={[
            { value: 'exact', label: 'Exact copies', title: 'Files with exactly the same bytes' },
            { value: 'near', label: 'Near copies', title: 'Files whose contents are almost the same: revisions, re-exports' },
          ]}
        />
        <p className="dups-note">
          {kind === 'exact'
            ? 'The same file saved more than once. Biggest savings first; oldest copy first in each set.'
            : 'Revisions and re-exports with almost the same contents, most alike first. Exact copies are on the other tab.'}
        </p>
      </div>
      {!scoped ? (
        <div className="page-center">
          <EmptyState icon="copy" title="Pick a folder to check" action={<Button onClick={() => setPicking(true)}>Choose a folder</Button>}>
            Duplicates are found among the files in a folder and everything inside it that you can open.
          </EmptyState>
        </div>
      ) : q.isPending ? (
        <div className="page-center">
          <Spinner size={20} label="Looking for duplicates" />
        </div>
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : groups.length === 0 ? (
        <div className="page-center">
          <EmptyState icon="check" title={kind === 'exact' ? 'No exact copies' : 'No near copies'}>
            {kind === 'near' ? 'Near copies are found once files are indexed by their contents.' : `Every file in ${where} is one of a kind.`}
          </EmptyState>
        </div>
      ) : (
        <>
          <ol className="dup-groups">
            {groups.map((g, i) => (
              <Group key={g.sha256 ?? `${g.items[0]?.node.id}-${i}`} group={g} kind={kind} rootId={me.root_id} />
            ))}
          </ol>
          {q.hasNextPage && (
            <div className="results-more">
              <Button onClick={() => void q.fetchNextPage()} busy={q.isFetchingNextPage}>
                Show more sets
              </Button>
            </div>
          )}
        </>
      )}
      {picking && (
        <FolderPicker
          title="Look for duplicates in"
          confirmLabel="Look here"
          startId={folder}
          requireUpload={false}
          onPick={(f) => {
            setPicking(false)
            set({ folder: f.id })
          }}
          onClose={() => setPicking(false)}
        />
      )}
    </div>
  )
}

function Group({ group: g, kind, rootId }: { group: DuplicateGroup; kind: DuplicateKind; rootId: string }) {
  return (
    <li className="dup-group">
      <div className="dup-head">
        {kind === 'exact' ? (
          <>
            <span className="dup-title">
              {plural(g.items.length, 'copy', 'copies')} of {formatBytes(g.size ?? 0)}
            </span>
            {!!g.reclaimable && <Badge tone="accent">{formatBytes(g.reclaimable)} to free</Badge>}
          </>
        ) : (
          <>
            <span className="dup-title">{plural(g.items.length, 'near copy', 'near copies')}</span>
            <Badge title="How alike the least alike two are">{(g.similarity ?? 0) >= 0.985 ? 'Almost identical' : 'Very similar'}</Badge>
          </>
        )}
      </div>
      <ul className="dup-items">
        {g.items.map((it, i) => (
          <DupRow key={it.node.id} item={it} original={i === 0} rootId={rootId} />
        ))}
      </ul>
    </li>
  )
}

function DupRow({ item, original, rootId }: { item: DuplicateItem; original: boolean; rootId: string }) {
  const n = item.node
  const [failed, setFailed] = useState(false)
  const loc = item.location
  return (
    <li className="dup-item">
      <Link className="rel-row" to={`/n/${n.id}`} title={`Open ${n.name}`}>
        <span className="rel-thumb">
          {n.thumbnail && !failed ? (
            <img src={thumbnailUrl(n)} alt="" loading="lazy" decoding="async" onError={() => setFailed(true)} />
          ) : (
            <FileIcon kind={n.kind} mime={n.mime} name={n.name} size={20} restricted={n.restricted} />
          )}
        </span>
        <span className="rel-text">
          <span className="rel-name">{n.name}</span>
          <span className="rel-where">
            {formatBytes(n.size)} · added {formatRelative(n.created_at)}
            {n.created_by?.name ? ` by ${n.created_by.name}` : ''}
          </span>
        </span>
        {original && <Badge title="The oldest copy in the set">Oldest</Badge>}
      </Link>
      {loc ? (
        <Link className="result-loc" to={loc.id === rootId ? '/' : `/f/${loc.id}`} title={`Open ${loc.name}`}>
          <span>{loc.id === rootId ? 'Drive' : loc.name}</span>
        </Link>
      ) : (
        <span className="result-loc muted">A folder you can’t open</span>
      )}
    </li>
  )
}
