import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { api, thumbnailUrl } from '../api/client'
import { keys } from '../api/queries'
import type { DriveNode } from '../api/types'
import { folderOfPath, matchStrength } from '../lib/discover'
import { formatBytes, plural } from '../lib/format'
import { FileIcon } from './FileIcon'
import { Badge } from './ui'

/**
 * The details pane's "Duplicates" and "Related files" for one file: copies
 * of it anywhere the person can read, and files about the same thing. Says
 * nothing at all when there are none, so most files show no extra section.
 */
export function RelatedFiles({ node }: { node: DriveNode }) {
  const dups = useQuery({ queryKey: keys.duplicatesOf(node.id), queryFn: ({ signal }) => api.duplicatesOf(node.id, signal), staleTime: 60_000 })
  // Only files indexed by their contents have a vector to compare.
  const similar = useQuery({
    queryKey: keys.similar(node.id),
    queryFn: ({ signal }) => api.similar(node.id, 6, signal),
    enabled: node.index_state === 'indexed',
    staleTime: 60_000,
  })
  const exact = dups.data?.exact ?? []
  const near = dups.data?.near ?? []
  const related = similar.data?.items ?? []
  if (exact.length + near.length + related.length === 0) return null
  return (
    <div className="related">
      {exact.length + near.length > 0 && (
        <section className="related-sec" aria-label="Duplicates">
          <h3 className="related-h">Duplicates</h3>
          <p className="related-sub">
            {exact.length > 0 && `${plural(exact.length, 'exact copy', 'exact copies')}${dups.data!.reclaimable > 0 ? ` · ${formatBytes(dups.data!.reclaimable)} to free` : ''}`}
            {exact.length > 0 && near.length > 0 && ' · '}
            {near.length > 0 && plural(near.length, 'near copy', 'near copies')}
          </p>
          <ul className="related-list">
            {exact.map((it) => (
              <RelatedRow key={it.node.id} node={it.node} where={it.location?.name ?? 'A folder you can’t open'} tag="Exact copy" tone="neutral" />
            ))}
            {near.map((it) => (
              <RelatedRow
                key={it.node.id}
                node={it.node}
                where={it.location?.name ?? 'A folder you can’t open'}
                tag="Near copy"
                tone="neutral"
                tip="Almost the same contents: a revision or a re-export"
              />
            ))}
          </ul>
        </section>
      )}
      {related.length > 0 && (
        <section className="related-sec" aria-label="Related files">
          <h3 className="related-h">Related files</h3>
          <ul className="related-list">
            {related.map((it) => {
              const strength = matchStrength(it.similarity)
              return (
                <RelatedRow
                  key={it.node.id}
                  node={it.node}
                  where={folderOfPath(it.path) || 'Drive'}
                  tag={strength}
                  tone={strength === 'Strong' ? 'accent' : 'neutral'}
                  tip={strength === 'Strong' ? 'Very close in what it’s about' : 'About something similar'}
                />
              )
            })}
          </ul>
        </section>
      )}
    </div>
  )
}

function RelatedRow({ node: n, where, tag, tone, tip }: { node: DriveNode; where: string; tag: string; tone: 'neutral' | 'accent'; tip?: string }) {
  const [failed, setFailed] = useState(false)
  return (
    <li>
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
          <span className="rel-where">{where}</span>
        </span>
        <Badge tone={tone} title={tip}>
          {tag}
        </Badge>
      </Link>
    </li>
  )
}
