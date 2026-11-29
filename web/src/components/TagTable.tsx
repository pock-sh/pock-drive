import { useMemo, useState } from 'react'
import type { DriveNode, SearchHit } from '../api/types'
import { emptySelection, type Selection } from '../lib/selection'
import { FileList } from './FileList'
import { LazyTagBoard } from './LazyTagBoard'
import { ColumnPicker, GroupLimitNote, useTagLayout, type TagViewControls } from './TagColumns'

// Search and saved views as a table with tag columns (sections when grouped),
// or as the board. The ranked list of hits with their passages stays the
// default; this is the layout for comparing items by their tags.

export type ResultsLayout = 'results' | 'list' | 'board'

export function TagTable({
  hits,
  layout,
  view,
  label,
  hasMore,
  loadingMore,
  loadError,
  onLoadMore,
  onOpen,
}: {
  hits: SearchHit[]
  layout: 'list' | 'board'
  view: TagViewControls
  label: string
  hasMore?: boolean
  loadingMore?: boolean
  loadError?: boolean
  onLoadMore?: () => void
  onOpen: (hit: SearchHit) => void
}) {
  const nodes = useMemo(() => hits.map((h) => h.node), [hits])
  const byId = useMemo(() => new Map(hits.map((h) => [h.node.id, h])), [hits])
  const [selection, setSelection] = useState<Selection>(emptySelection)
  const tl = useTagLayout({ nodes, columns: view.columns, groupBy: view.groupBy, hasMore, loadingMore, loadError, onLoadMore })
  const grouped = !!view.groupBy
  const open = (n: DriveNode) => {
    const h = byId.get(n.id)
    if (h) onOpen(h)
  }
  return (
    <div className="tv-table">
      <GroupLimitNote {...tl.note} />
      {layout === 'board' && view.groupBy ? (
        <LazyTagBoard nodes={tl.shown} name={view.groupBy} label={`${label}, by ${view.groupBy}`} onOpen={open} selection={selection} onSelectionChange={setSelection} folderId={view.folderId} />
      ) : (
        <FileList
          nodes={tl.nodes}
          view="list"
          selection={selection}
          onSelectionChange={setSelection}
          columns={['modified', 'size']}
          tagColumns={view.columns}
          tagSort={view.sort}
          columnPicker={<ColumnPicker available={tl.available} chosen={view.columns} onChange={view.onColumns} />}
          groups={tl.listGroups}
          onOpen={open}
          onKey={(e, focused) => {
            if (e.key === 'Enter' && focused) {
              e.preventDefault()
              open(focused)
            }
          }}
          // While grouped the layout loads pages and stops at 1,000.
          hasMore={grouped ? false : hasMore}
          loadingMore={loadingMore}
          onEndReached={grouped ? undefined : onLoadMore}
          label={label}
        />
      )}
    </div>
  )
}
