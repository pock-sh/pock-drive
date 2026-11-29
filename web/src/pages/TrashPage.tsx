import { useMemo } from 'react'
import { api } from '../api/client'
import { flatten, keys, usePaged } from '../api/queries'
import { NodeBrowser } from '../components/NodeBrowser'
import { EmptyState } from '../components/ui'
import { formatCount } from '../lib/format'

export function TrashPage() {
  const q = usePaged(keys.trash, api.trash)
  const nodes = useMemo(() => flatten(q.data), [q.data])
  return (
    <NodeBrowser
      mode="trash"
      nodes={nodes}
      loading={q.isPending}
      error={q.isError ? q.error : null}
      onRetry={() => void q.refetch()}
      hasMore={q.hasNextPage}
      loadingMore={q.isFetchingNextPage}
      onLoadMore={() => void q.fetchNextPage()}
      columns={['trashed', 'modifiedBy', 'size']}
      title="Trash"
      meta={
        <span>
          {q.data ? `${formatCount(nodes.length)}${q.hasNextPage ? '+' : ''} ${nodes.length === 1 ? 'item' : 'items'}. ` : ''}
          Items you manage that were moved to trash. Restore them, or delete them forever.
        </span>
      }
      label="Trashed items"
      empty={
        <EmptyState icon="trash" title="Trash is empty">
          Deleted files and folders you manage wait here until someone restores them or deletes them forever.
        </EmptyState>
      }
    />
  )
}
