import { useState } from 'react'
import { useSearchParams } from 'react-router'
import type { Graph, Transform } from '../../api/transforms'
import { Button, EmptyState } from '../../components/ui'
import { formatDateTime, formatRelative } from '../../lib/format'
import { stepsSummary } from '../../lib/transformGraph'
import { TransformEditor } from './TransformEditor'
import { ClassBadge, LoadState, useBindings, useTransforms } from './TransformsShared'

/** Admin › Transforms: the recipes. `?t=<id>` opens one, `?t=new` a new one. */
export function TransformsTab() {
  const transforms = useTransforms()
  const [params, setParams] = useSearchParams()
  const [seed, setSeed] = useState<{ name: string; graph: Graph } | undefined>()
  const open = params.get('t')
  const bindings = useBindings(!!open && open !== 'new')
  const go = (t: string | null) => setParams(t ? { t } : {}, { replace: false })

  return (
    <section className="panel">
      <LoadState query={transforms} label="Loading transforms">
        {() => {
          const items = transforms.data?.items ?? []
          const rules = bindings.data?.items ?? []
          if (open) {
            const t = open === 'new' ? null : (items.find((x) => x.id === open) ?? null)
            if (open !== 'new' && !t)
              return (
                <EmptyState icon="generated" title="This transform doesn’t exist" action={<Button onClick={() => go(null)}>All transforms</Button>}>
                  It may have been deleted.
                </EmptyState>
              )
            return (
              <TransformEditor
                key={open === 'new' ? `new-${seed?.name ?? ''}` : open}
                transform={t}
                seed={open === 'new' ? seed : undefined}
                bindings={rules}
                onClose={() => {
                  setSeed(undefined)
                  go(null)
                }}
                onSaved={(saved) => {
                  setSeed(undefined)
                  go(saved.id)
                }}
                onDuplicate={(s) => {
                  setSeed(s)
                  go('new')
                }}
              />
            )
          }
          return (
            <>
              <p className="section-lede">
                A transform makes files from other files: it reads some files of a folder, runs steps on them, and lists what it makes. Rules apply it to
                folders.
              </p>
              <div className="panel-bar">
                <span className="panel-bar-gap" />
                <Button
                  variant="primary"
                  icon="plus"
                  onClick={() => {
                    setSeed(undefined)
                    go('new')
                  }}
                >
                  New transform
                </Button>
              </div>
              {items.length === 0 ? (
                <EmptyState icon="generated" title="No transforms yet">
                  Make one to resize textures, convert models, or anything a provider offers; then add a rule to apply it to folders.
                </EmptyState>
              ) : (
                <TransformTable items={items} onOpen={go} />
              )}
            </>
          )
        }}
      </LoadState>
    </section>
  )
}

function TransformTable({ items, onOpen }: { items: Transform[]; onOpen: (id: string) => void }) {
  return (
    <div className="table-wrap">
      <table className="table tf-table">
        <thead>
          <tr>
            <th>Name</th>
            <th>Runs</th>
            <th>Steps</th>
            <th>Rules</th>
            <th>Changed</th>
          </tr>
        </thead>
        <tbody>
          {items.map((t) => {
            const n = t.binding_count
            return (
              <tr key={t.id} className="tf-click" onClick={() => onOpen(t.id)}>
                <td>
                  <button type="button" className="tf-link tf-strong" onClick={(e) => (e.stopPropagation(), onOpen(t.id))}>
                    {t.name}
                  </button>
                </td>
                <td>
                  <ClassBadge cls={t.class} />
                </td>
                <td className="tf-mono-cell">{stepsSummary(t.graph)}</td>
                <td>{n === 0 ? <span className="muted">None</span> : n}</td>
                <td title={formatDateTime(t.updated_at)}>{formatRelative(t.updated_at, undefined, { past: true })}</td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}
