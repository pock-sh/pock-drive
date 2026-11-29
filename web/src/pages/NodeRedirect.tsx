import { useEffect, useState } from 'react'
import { useLocation, useNavigate, useParams } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import { api, downloadUrl, isApiError } from '../api/client'
import { keys, useNode } from '../api/queries'
import { Button, EmptyState, ErrorState, Spinner } from '../components/ui'
import { PreviewModal } from '../components/PreviewModal'
import { ShareDialog } from '../components/ShareDialog'
import { downloadUrl as startDownload } from '../lib/keys'
import { stepState } from '../lib/preview'
import type { DriveNode } from '../api/types'
import { linkLocator, openFileQuery } from '../lib/discover'
import { driveFolderUrl, driveParentUrl } from '../lib/paths'
import { useSession } from '../lib/session'

/** Stable URIs (/n/<id>) survive renames and moves: resolve to the item's folder.
 *  A file's #page=N or #t=S (or ?page=N, older citation links) opens its preview there. */
export function NodeRedirect() {
  const { id = '' } = useParams()
  const location = useLocation()
  const at = linkLocator(location.search, location.hash)
  const version = new URLSearchParams(location.search).get('version')
  const { me } = useSession()
  const navigate = useNavigate()
  const q = useNode(id)

  useEffect(() => {
    if (!q.data || version) return
    const { node, path } = q.data
    // Straight to the path URL where every folder above is visible; else the permalink (/f/<id>).
    if (node.kind === 'folder') navigate(driveFolderUrl(path, node, me.root_id) ?? `/f/${node.id}`, { replace: true })
    else {
      const parentReadable = path.length > 0 && path[path.length - 1]!.id === node.parent_id
      // A file's stable link opens its preview over the folder it's in.
      if (node.parent_id && parentReadable) navigate(`${driveParentUrl(path, me.root_id) ?? `/f/${node.parent_id}`}${openFileQuery(node.id, at)}`, { replace: true })
      else navigate(`/shared`, { replace: true })
    }
  }, [q.data, me.root_id, navigate, at, version])

  if (q.isError) {
    return (
      <div className="page-center">
        {isApiError(q.error) && q.error.status === 404 ? (
          <EmptyState icon="lock" title="This item isn’t available" action={<Button onClick={() => navigate('/')}>Go to Drive</Button>}>
            It doesn’t exist, or you don’t have access to it.
          </EmptyState>
        ) : (
          <ErrorState error={q.error} onRetry={() => void q.refetch()} />
        )}
      </div>
    )
  }
  if (version && q.data) {
    const { node, path } = q.data
    const parent = driveParentUrl(path, me.root_id) ?? '/shared'
    return <VersionReview key={node.id + version} node={node} version={version} at={at ?? undefined} close={() => navigate(parent, { replace: true })} />
  }
  return (
    <div className="page-center">
      <Spinner size={22} label="Opening" />
    </div>
  )
}

function VersionReview({ node, version, at, close }: { node: DriveNode; version: string; at?: string; close: () => void }) {
  const [sharing, setSharing] = useState(false)
  const current = node.current_version?.id === version ? node.current_version : null
  const history = useQuery({ queryKey: keys.versions(node.id), queryFn: () => api.versions(node.id),
    enabled: !current && node.can.read && node.kind === 'file' })
  const v = current ?? history.data?.items.find(item => item.id === version)
  if (!v || !node.can.read || node.kind !== 'file') {
    if (history.isFetching) return <div className="page-center"><Spinner label="Opening version" /></div>
    if (history.isError) return <ErrorState error={history.error} onRetry={() => void history.refetch()} />
    return <EmptyState icon="lock" title="This version is unavailable" action={<Button onClick={close}>Close</Button>} />
  }
  return <>
    <PreviewModal node={{ ...node, current_version: v, mime: v.mime, size: v.size }} step={stepState([node.id], node.id)}
      fragment={at} onClose={close} onStep={() => {}} onShare={() => setSharing(true)}
      onDownload={() => startDownload(downloadUrl(node.id, { version }))} />
    {sharing && <ShareDialog node={node} onClose={() => setSharing(false)} />}
  </>
}
