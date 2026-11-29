import { useMemo, type ReactNode } from 'react'
import { api } from '../api/client'
import { flatten, keys, usePaged } from '../api/queries'
import { NodeBrowser } from '../components/NodeBrowser'
import { EmptyState } from '../components/ui'
import { formatCount } from '../lib/format'
import { RecentPage } from './RecentPage'

const COPY = {
  shared: {
    title: 'Shared with me',
    label: 'Items shared with you',
    empty: (
      <EmptyState icon="inbox" title="Nothing shared with you yet">
        Files and folders people share with you directly show up here, even when you can’t see the folder they’re in.
      </EmptyState>
    ),
  },
  recent: {
    title: 'Recent',
    label: 'Recently changed in the drive',
    empty: (
      <EmptyState icon="clock" title="No recent changes">
        Files that you or your colleagues add or change will show up here.
      </EmptyState>
    ),
  },
} as const

export function CollectionPage({ kind }: { kind: 'shared' | 'recent' }) {
  // Recent has two views: what you opened (yours alone) and what changed in the drive.
  if (kind === 'recent') return <RecentPage changed={(header) => <CollectionList kind="recent" header={header} />} />
  return <CollectionList kind={kind} />
}

function CollectionList({ kind, header }: { kind: 'shared' | 'recent'; header?: ReactNode }) {
  const q = usePaged(kind === 'shared' ? keys.shared : keys.recent, kind === 'shared' ? api.shared : api.recent)
  const nodes = useMemo(() => flatten(q.data), [q.data])
  const c = COPY[kind]
  return (
    <NodeBrowser
      key={kind}
      mode="collection"
      nodes={nodes}
      loading={q.isPending}
      error={q.isError ? q.error : null}
      onRetry={() => void q.refetch()}
      hasMore={q.hasNextPage}
      loadingMore={q.isFetchingNextPage}
      onLoadMore={() => void q.fetchNextPage()}
      columns={['modified', 'modifiedBy', 'size']}
      title={c.title}
      meta={q.data ? <span>{`${formatCount(nodes.length)}${q.hasNextPage ? '+' : ''} ${nodes.length === 1 ? 'item' : 'items'}`}</span> : undefined}
      label={c.label}
      listHeader={header}
      empty={c.empty}
    />
  )
}
