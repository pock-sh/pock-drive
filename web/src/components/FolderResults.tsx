// The results page's Folders group (group=folders): the folders whose name
// matches, best first (your pins, then the ones you open most, break ties),
// each with where it is, above the matches inside files.
import { useId } from 'react'
import { useNavigate } from 'react-router'
import { api } from '../api/client'
import type { SearchHit } from '../api/types'
import { hitPath } from '../lib/search'
import { pathLabel } from '../lib/searchRows'
import { useSession } from '../lib/session'
import { FileIcon } from './FileIcon'
import { Icon } from './Icon'
import { Marked } from './SearchBox'
import '../styles/search.css'

export function FolderResults({ folders, more, q, onMore }: { folders: (SearchHit & { pinned?: boolean })[]; more: number; q: string; onMore: () => void }) {
  const navigate = useNavigate()
  const { me } = useSession()
  const headId = useId()
  if (folders.length === 0) return null
  const open = (hit: SearchHit, i: number) => {
    api.searchOpened({ q, node_id: hit.node.id, rank: i + 1, section: 'folders', surface: 'page' }).catch(() => {})
    navigate(hitPath(hit, me.root_id, { open: 'select' }))
  }
  return (
    <section className="folder-results" aria-labelledby={headId}>
      <h2 id={headId} className="folder-results-h">
        Folders
      </h2>
      <ul className="folder-results-list">
        {folders.map((hit, i) => (
          <li key={hit.node.id}>
            <button type="button" className="folder-result" onClick={() => open(hit, i)}>
              <FileIcon kind="folder" mime="" name={hit.node.name} size={22} restricted={hit.node.restricted} />
              <span className="folder-result-text">
                <span className="folder-result-name">
                  <bdi>
                    <Marked text={hit.node.name} q={q} />
                  </bdi>
                  {hit.pinned && (
                    <span className="sq-badge" title="Pinned">
                      <Icon name="pin" size={12} />
                      <span className="sr-only">, pinned</span>
                    </span>
                  )}
                </span>
                <span className="folder-result-path">{pathLabel(hit.path, 4) || 'Drive'}</span>
              </span>
            </button>
          </li>
        ))}
      </ul>
      {more > 0 && (
        <button type="button" className="folder-results-more" onClick={onMore}>
          {more === 1 ? '1 more folder' : `${more} more folders`}
        </button>
      )}
    </section>
  )
}
